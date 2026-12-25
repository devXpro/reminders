// Package core is what the module does with reminders, whoever asks: the MCP tools, the tab, the hub's results and
// the worker all go through it. Every method of a person's data takes the Caller, which only ever comes from a
// verified hub identity (acc and sub): a person sees and changes only the reminders they made or are a recipient of
// (only recipients are rung), and only their own settings; an account's owner is no exception. The module never
// talks to a device: it asks the hub to ring and to send links through its outbox (family-hub docs/CONTRACT.md,
// "Notifications").
package core

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// Limits of the model.
const (
	MaxTitle        = 200                      // characters
	MaxText         = contract.FormMaxTextarea // characters: what the hub's text area holds (4000)
	MaxReminders    = 500                      // per person
	MaxSnooze       = 24 * 60                  // minutes
	DefaultSnooze   = 10                       // minutes
	FinishedKeep    = 30 * 24 * time.Hour
	RunsKeep        = 30 * 24 * time.Hour
	nextCount       = 3
	maxHistoryLimit = 50
)

// Alerts of a reminder.
const (
	AlertCall = "call"
	AlertNone = "none"
)

// Caller is the person a request is for: the account and the person of a verified identity.
type Caller struct {
	Acc string
	Sub string
}

// Error is a refusal in words for a person, with the HTTP status and code the app API answers with.
type Error struct {
	Status int
	Code   string
	Words  string
}

func (e *Error) Error() string { return e.Words }

func invalid(format string, args ...any) error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Words: fmt.Sprintf(format, args...)}
}

func conflict(code, words string) error {
	return &Error{Status: http.StatusConflict, Code: code, Words: words}
}

// ErrNotFound is the answer for a reminder the caller does not have, whether it exists for someone
// else or not at all.
var ErrNotFound = &Error{Status: http.StatusNotFound, Code: "not_found", Words: "There is no such reminder."}

// Config is what a Service needs.
type Config struct {
	Store store.Store
	KEK   []byte
	Now   func() time.Time
	Log   *slog.Logger
}

// Service is the module's logic. It is safe for concurrent use.
type Service struct {
	st    store.Store
	kek   []byte
	now   func() time.Time
	log   *slog.Logger
	guard *guard // the flood guard of this process: the worker's rings, the main process's links
	// locks serialize the writes that count first (a reminder's people against MaxReminders, its calls against
	// MaxCallsForOthers) per account, by a hash of the account: a channel of one place each, so a wait ends with its
	// request. They are per process: the main process (which the hub runs once) makes and changes reminders; the
	// main process's results of declined calls and its forms take them too.
	locks [64]chan struct{}
	// seen is when each person (account|person) was last recorded by See, and under which name.
	seenMu sync.Mutex
	seen   map[string]seenAt
	usage  usageCache // the last answer of Usage
}

type seenAt struct {
	name string
	at   time.Time
}

// lockWait bounds how long a request waits for its account's lock.
const lockWait = 30 * time.Second

// errBusy: the account's lock was not free within lockWait, or the request ended first.
var errBusy = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Words: "The reminders are busy. Try again in a moment."}

// lockAccount takes the lock of acc, waiting at most lockWait and never past ctx, and returns its unlock.
func (s *Service) lockAccount(ctx context.Context, acc string) (func(), error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(acc))
	ch := s.locks[h.Sum32()%uint32(len(s.locks))]
	t := time.NewTimer(lockWait)
	defer t.Stop()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, errBusy
	case <-t.C:
		return nil, errBusy
	}
}

// New returns a Service.
func New(cfg Config) (*Service, error) {
	if len(cfg.KEK) != vault.KeySize {
		return nil, errors.New("core: the KEK must be 32 bytes")
	}
	s := &Service{st: cfg.Store, kek: cfg.KEK, now: cfg.Now, log: cfg.Log, guard: newGuard(), seen: map[string]seenAt{}}
	for i := range s.locks {
		s.locks[i] = make(chan struct{}, 1)
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s, nil
}

// Now is the service's clock.
func (s *Service) Now() time.Time { return s.now() }

// ErrGone refuses a request of an account deleted a moment before, that came in while it was being deleted.
var ErrGone = &Error{Status: http.StatusGone, Code: "gone", Words: "This family is being deleted."}

// box returns the account's data box; with create, an account without a key gets one, unless it was just deleted
// (ErrGone): no request still in flight makes a deleted family a new key.
func (s *Service) box(ctx context.Context, acc string, create bool) (*vault.Box, error) {
	a, err := s.st.Account(ctx, acc)
	if errors.Is(err, store.ErrNotFound) && create {
		switch buried, berr := s.st.Buried(ctx, acc, s.now().UnixMilli()); {
		case berr != nil:
			return nil, berr
		case buried:
			return nil, ErrGone
		}
		key := vault.NewDataKey()
		wrapped, werr := vault.Wrap(s.kek, key, acc)
		if werr != nil {
			return nil, werr
		}
		switch err = s.st.CreateAccount(ctx, store.Account{ID: acc, Wrapped: wrapped, Created: s.now().UnixMilli()}); {
		case err == nil:
			return vault.NewBox(key, acc)
		case errors.Is(err, store.ErrConflict): // made at the same moment by another request
			a, err = s.st.Account(ctx, acc)
		}
	}
	if err != nil {
		return nil, err
	}
	key, err := vault.Unwrap(s.kek, a.Wrapped, acc)
	if err != nil {
		return nil, errKeyBroken
	}
	return vault.NewBox(key, acc)
}

// errKeyBroken: the account's data key does not open with this KEK: most likely the module runs with another KEK
// than the one the data was sealed with (an operator's mistake, a restore). It fails closed: the account's waiting
// items stay in the outbox and its runs do not ring, with an error in the log, while the other accounts are served.
var errKeyBroken = errors.New("core: the account's data key does not open with this KEK")

// accountGone reports whether err says that an account has no data key any more (it was deleted).
func accountGone(err error) bool { return errors.Is(err, store.ErrNotFound) }

// GraveFor is how long a deleted account or person is remembered (store.Store.Bury): what requests and worker
// rounds still in flight write for them meanwhile is deleted again by Sweep. inFlight is how long such a request may
// still write after the delete (an identity lives 60 s; a database call times out after 30 s): of a person, Sweep
// deletes only what was written up to the delete plus inFlight, so a person let back in after that keeps what they
// make. (An account id is never given again: all of a deleted account goes.)
const (
	GraveFor = 5 * time.Minute
	inFlight = 90 * time.Second
)

// DeleteAccount deletes everything of the account; the data key goes first (crypto-shredding). The account is
// buried first: no request still in flight gives it a new key, and Sweep deletes what they write after.
func (s *Service) DeleteAccount(ctx context.Context, acc string) error {
	s.forget(acc, "")
	now := s.now()
	if err := s.st.Bury(ctx, acc, "", now.UnixMilli(), now.Add(GraveFor).UnixMilli()); err != nil {
		return err
	}
	return s.st.DeleteAccount(ctx, acc)
}

// Sweep deletes again, for every account and person deleted within GraveFor, what requests and worker rounds that
// were in flight at the delete wrote after it: a person record, a run, an outbox item. The worker calls it.
//
// It also takes out of the outbox the items the hub would only call expired: rings older than CatchUp (their
// expires_at), alerts older than a day. Their runs end by themselves (no_result).
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now()
	n, err := s.st.PurgeItems(ctx, now.Add(-CatchUp).UnixMilli(), now.Add(-contract.ItemAlertLifeMax*time.Second).UnixMilli())
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.Info("expired outbox items purged", "items", n)
	}
	graves, err := s.st.Graves(ctx, now.UnixMilli())
	if err != nil {
		return err
	}
	for _, g := range graves {
		if g.Sub == "" {
			err = s.st.DeleteAccount(ctx, g.Acc)
		} else {
			err = s.erasePerson(ctx, g.Acc, g.Sub, g.At+inFlight.Milliseconds())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Healthy reports whether the module can serve now.
func (s *Service) Healthy(ctx context.Context) error { return s.st.Ping(ctx) }

// Zone is the person's time zone: their setting, else schedule.DefaultZone.
func (s *Service) Zone(ctx context.Context, c Caller) (string, error) {
	p, err := s.st.Person(ctx, c.Acc, c.Sub)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return schedule.DefaultZone, nil
	case err != nil:
		return "", err
	case p.Zone == "":
		return schedule.DefaultZone, nil
	}
	return p.Zone, nil
}

// SetZone sets the person's time zone. Reminders keep their own zones.
func (s *Service) SetZone(ctx context.Context, c Caller, zone string) error {
	if _, err := schedule.LoadZone(zone); err != nil {
		return invalid("%s", err.Error())
	}
	if err := s.st.SetZone(ctx, c.Acc, c.Sub, zone); err != nil {
		return err
	}
	_, err := s.st.Bump(ctx, c.Acc, c.Sub)
	return err
}

var idEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "rem_" + idEncoding.EncodeToString(b[:])
}

// ValidID reports whether id has the shape of a reminder id.
func ValidID(id string) bool {
	if len(id) != 20 || !strings.HasPrefix(id, "rem_") {
		return false
	}
	_, err := idEncoding.DecodeString(id[4:])
	return err == nil
}

// cleanText is a text as the hub shows it in a tab (contract.CleanTabText: no control or format characters but "\n"
// and the two joiners), without white space around it. Every text a person writes is stored cleaned, so that one with
// nothing visible in it is refused here instead of breaking someone's tab; what is read is cleaned again, for the
// records of earlier versions.
func cleanText(s string) string { return strings.TrimSpace(contract.CleanTabText(s)) }

func checkTitle(t string) (string, error) {
	if !utf8.ValidString(t) {
		return "", invalid("The title is not valid text.")
	}
	switch t = cleanText(t); {
	case t == "":
		return "", invalid("The title is empty.")
	case utf8.RuneCountInString(t) > MaxTitle:
		return "", invalid("The title is longer than %d characters.", MaxTitle)
	}
	return t, nil
}

func checkText(t string) (string, error) {
	if !utf8.ValidString(t) {
		return "", invalid("The text is not valid text.")
	}
	if t = cleanText(t); utf8.RuneCountInString(t) > MaxText {
		return "", invalid("The text is longer than %d characters.", MaxText)
	}
	return t, nil
}

// emojiOf takes one emoji by the hub's rule of an emoji field (contract.ValidEmoji). One the hub would refuse (a
// keycap with an ASCII digit, a sequence over 16 bytes, text) is dropped rather than refusing the whole reminder: an
// assistant picks the emoji, and the reminder matters more. The forms, whose emoji field the hub checks, refuse it.
func emojiOf(e string) string {
	if e = strings.TrimSpace(e); !contract.ValidEmoji(e) {
		return ""
	}
	return e
}

func checkAlert(a string) (string, error) {
	switch a {
	case "":
		return AlertCall, nil
	case AlertCall, AlertNone:
		return a, nil
	}
	return "", invalid("The alert is call or none.")
}

// startOfDay is the local midnight of t in loc, in Unix ms.
func startOfDay(t time.Time, loc *time.Location) int64 {
	return schedule.LocalTime(loc, schedule.Civil(t, loc), 0, 0).UnixMilli()
}

// parseSchedule validates a schedule for storing: a one-off must lie ahead, a rule without a start starts today.
func (s *Service) parseSchedule(in schedule.Schedule) (schedule.Parsed, error) {
	p, err := schedule.Parse(in)
	if err != nil {
		return p, invalid("%s.", upperFirst(err.Error()))
	}
	now := s.now()
	if p.IsOnce() {
		if !time.UnixMilli(in.Once).After(now) {
			return p, invalid("That time has passed: %s.", schedule.Words(time.UnixMilli(in.Once), p.Loc, now))
		}
	} else if p.S.Start == 0 {
		p.S.Start = startOfDay(now, p.Loc)
	}
	p.S = p.Normal()
	return p, nil
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
