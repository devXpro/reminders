package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
)

// The ring (contract C5), through the hub: every ring of a run is one call item in the outbox, and the hub's result
// of it moves the run on (family-hub docs/CONTRACT.md, "Notifications").
const (
	RingFor  = 45 * time.Second // how long one ring rings on the person's devices (the item's ring_for)
	ReRing   = 2 * time.Minute  // a ring nobody answered rings again this long after the previous one was asked for
	MaxRings = 5                // at most, then the run is unheard
	// maxAttempts bounds a ring's number in its item id: MaxRings rings and the ones the hub refused as rate_limited
	// (asked again within CatchUp, at most once a minute).
	maxAttempts = 32
	// rateRetry is when a ring the hub refused as rate_limited is asked again.
	rateRetry = time.Minute
	// CatchUp: a run missed by more than this (the worker was down) is recorded as missed, not rung; a ring not
	// delivered within it is not worth it (the item's expires_at).
	CatchUp = 10 * time.Minute
	// ResultWait is how long a ring waits for the hub's result: past it the run ends unheard (no_result). The hub
	// reports every item, expired ones too, well within it.
	ResultWait = CatchUp + time.Minute
	batch      = 100
)

// Why an unheard run was not delivered, besides the hub's own results (contract.Result*).
const (
	ReasonLimited  = "limited"   // the flood guard held its ring back until it was too late
	ReasonNoResult = "no_result" // the hub never reported what became of a ring
)

// CallID names the run of reminder at Unix ms at for one recipient: "hub:<reminder>:<at>:<person>". A person id
// that is not short and plain (letters, digits, "_", ".", "-", at most 64) is named by a hash instead, so the id
// stays within 128 bytes and plain.
func CallID(reminder string, at int64, person string) string {
	return fmt.Sprintf("hub:%s:%d:%s", reminder, at, callPerson(person))
}

var plainPerson = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func callPerson(person string) string {
	if plainPerson.MatchString(person) {
		return person
	}
	sum := sha256.Sum256([]byte(person))
	return "h" + hex.EncodeToString(sum[:16])
}

// RingItemID is the outbox id of the n-th ring of a run: "ring:<reminder>:<at>:<person>:<n>". It is derived from
// the run, so a ring written again after a crash is the same item, which the hub takes once.
func RingItemID(run string, n int) string {
	return "ring:" + strings.TrimPrefix(run, "hub:") + ":" + strconv.Itoa(n)
}

// parseRingItem is the run and the ring of an item id of RingItemID.
func parseRingItem(id string) (run string, n int, ok bool) {
	rest, found := strings.CutPrefix(id, "ring:")
	i := strings.LastIndexByte(rest, ':')
	if !found || i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(rest[i+1:])
	if err != nil || n < 1 || n > maxAttempts {
		return "", 0, false
	}
	return "hub:" + rest[:i], n, true
}

// Tick is one round of the worker: it starts the runs of the reminders that came due and rings the runs whose ring
// is due.
func (s *Service) Tick(ctx context.Context) error {
	due, err := s.st.DueReminders(ctx, s.now().UnixMilli(), batch)
	if err != nil {
		return err
	}
	for _, r := range due {
		if err := s.start(ctx, r); err != nil {
			s.log.Error("a reminder's run could not start", "reminder", r.ID, "err", err)
		}
	}
	rings, err := s.st.DueRings(ctx, s.now().UnixMilli(), batch)
	if err != nil {
		return err
	}
	// A person's own rings first, then first rings before re-rings: when the flood guard has few places, they go to
	// what matters most. The store's fair order stays within each kind.
	rank := func(run store.Run) int { // 0: own and first, 1: own, 2: others' and first, 3: others'
		r := 2
		if run.Own {
			r = 0
		}
		if run.Rings-run.Refused > 0 {
			r++
		}
		return r
	}
	slices.SortStableFunc(rings, func(a, b store.Run) int { return rank(a) - rank(b) })
	for _, run := range rings {
		if err := s.ring(ctx, run); err != nil {
			s.log.Error("a call could not ring", "call", run.ID, "err", err)
		}
	}
	return nil
}

// start records the runs of a reminder that came due, one per person it rings, and moves the reminder on. A run of
// the schedule rings every recipient; a snooze rings only the recipient who snoozed. The runs are written first, so
// a crash between the writes rings them once and not never; their ids make a second write a no-op.
func (s *Service) start(ctx context.Context, r store.Reminder) error {
	now := s.now()
	at := r.Due
	scheduled := len(r.Next) > 0 && r.Next[0] <= at
	var people []string
	if scheduled {
		people = slices.Clone(r.Recipients)
	}
	snoozed, declines := map[string]bool{}, map[string]int{}
	var later []store.Snooze
	for _, z := range r.Snoozes {
		switch {
		case z.Until > at:
			later = append(later, z)
		case r.For(z.Person) && !slices.Contains(people, z.Person):
			people = append(people, z.Person)
			snoozed[z.Person], declines[z.Person] = true, z.Declines
		}
	}
	state, nextRing := store.RunRinging, now.UnixMilli()
	switch {
	case now.Sub(time.UnixMilli(at)) > CatchUp:
		state, nextRing = store.RunMissed, 0
	case r.Alert == AlertNone:
		state, nextRing = store.RunSilent, 0
	}
	var written []string // the runs this round wrote: a run written by an earlier round that crashed stays
	for _, person := range people {
		run := store.Run{ID: CallID(r.ID, at, person), Acc: r.Acc, Owner: person, Own: person == r.Owner, Reminder: r.ID, At: at,
			Snooze: snoozed[person], Declines: declines[person], State: state, NextRing: nextRing, Created: now.UnixMilli()}
		switch err := s.st.InsertRun(ctx, run); {
		case err == nil:
			written = append(written, run.ID)
		case !errors.Is(err, store.ErrConflict):
			return err
		}
	}
	r.Snoozes = later
	if scheduled {
		r.Cursor = r.Next[0]
	}
	if state != store.RunMissed && len(people) > 0 {
		r.LastRun = at
	}
	prev := r.Version
	r.Version++
	r.Updated = now.UnixMilli()
	s.arm(&r)
	if err := s.st.ReplaceReminder(ctx, r, prev); err != nil {
		if errors.Is(err, store.ErrConflict) {
			// Changed meanwhile (paused, done, deleted, given a new time): the runs written from what was read go,
			// and the next tick sees the new version. Unless another worker (at a handover of the lease) recorded
			// this very occurrence: then the runs are its, and stay.
			if now, err := s.st.Reminder(ctx, r.Acc, r.Owner, r.ID); err == nil && now.LastRun >= at {
				return nil
			}
			for _, id := range written {
				if err := s.st.DeleteRun(ctx, id); err != nil {
					return err
				}
			}
			return nil
		}
		return err
	}
	if err := s.bumpAll(ctx, r.Acc, r.Recipients, []string{r.Owner}); err != nil {
		return err
	}
	s.log.Info("run started", "reminder", r.ID, "at", at, "people", len(people), "state", state)
	return nil
}

// ring asks the hub to ring a run once more on the devices of its person, or ends it: when the hub never reported
// the previous ring, when it rang MaxRings times, or when the worker was away too long. A run whose person is no
// longer a recipient of the reminder (or whose reminder is gone) ends.
//
// The item is written before the run's change and has an id derived from the run and the ring: a crash between the
// two writes asks for the same ring again on the next tick, which the hub takes once.
func (s *Service) ring(ctx context.Context, run store.Run) error {
	now := s.now()
	switch {
	case run.Await:
		return s.endRun(ctx, run, store.RunUnheard, ReasonNoResult)
	case run.Rings-run.Refused >= MaxRings || now.Sub(time.UnixMilli(run.NextRing)) > CatchUp:
		return s.endRun(ctx, run, store.RunUnheard, "")
	}
	c := Caller{Acc: run.Acc, Sub: run.Owner}
	r, b, err := s.load(ctx, c, run.Reminder)
	if err == nil && (!r.For(run.Owner) || r.Status == store.StatusPaused || r.Alert == AlertNone) {
		// Its owner, taken out of the recipients (they see it, it no longer rings them); or paused or made list-only
		// meanwhile.
		err = ErrNotFound
	}
	if accountGone(err) { // its account was deleted: the run can never ring
		err = ErrNotFound
	}
	if errors.Is(err, ErrNotFound) {
		return s.endRun(ctx, run, store.RunEnded, "")
	}
	if err != nil {
		return err
	}
	v, err := view(b, r, run.Owner)
	if err != nil {
		return err
	}
	if ok, retry := s.guard.ring(run.Acc, r.Owner, run.Owner, run.Reminder, now); !ok {
		// Held back: not a ring nobody answered. The run asks again when a place frees up, unless that is past the
		// run's time by more than CatchUp, when a ring is not worth it any more.
		next := run
		next.NextRing = later(retry, now.Add(time.Second)).UnixMilli()
		if retry.Sub(time.UnixMilli(run.At)) > CatchUp {
			next.State, next.NextRing, next.Reason = store.RunUnheard, 0, ReasonLimited
		}
		if err := s.st.ReplaceRun(ctx, next, run.State, run.Rings); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		s.log.Info("ring held back by the flood guard", "call", run.ID, "ring", run.Rings+1, "state", next.State)
		return nil
	}
	next := run
	next.Rings++
	next.T0 = now.UnixMilli()
	if err := s.addItem(ctx, b, ringItem(run, next.Rings, v, now), now, run.Reminder, run.ID); err != nil {
		return err
	}
	next.Await = true
	next.NextRing = now.Add(ResultWait).UnixMilli()
	if err := s.st.ReplaceRun(ctx, next, run.State, run.Rings); err != nil {
		if errors.Is(err, store.ErrConflict) { // answered or ended meanwhile: take the ring back while it waits
			if err := s.st.DropRunItems(ctx, []string{run.ID}); err != nil {
				s.log.Warn("a ring could not be taken back", "call", run.ID, "err", err)
			}
			return nil
		}
		return err
	}
	s.log.Info("call rings", "call", run.ID, "ring", next.Rings)
	return nil
}

// ringItem is the call item of the n-th ring of run: the reminder's emoji and title on the ringing screen, its
// title and then its text read aloud on answer.
func ringItem(run store.Run, n int, v View, now time.Time) contract.OutboxItem {
	name, text := cleanText(v.Title), cleanText(v.Text)
	if name == "" { // a title of an earlier version with nothing visible in it: the hub needs one
		name = english.untitled
	}
	title := name
	if e := cleanText(v.Emoji); e != "" {
		title = e + " " + title
	}
	speech := name
	if v.Text != v.Title && text != "" {
		speech = sentence(name) + " " + text
	}
	return contract.OutboxItem{ID: RingItemID(run.ID, n), Account: run.Acc, Person: run.Owner, Kind: contract.NotifyCall,
		Title: clipChars(title, contract.ItemMaxTitle), Speech: clipChars(speech, contract.ItemMaxSpeech),
		RingFor: int(RingFor / time.Second), ExpiresAt: rfc3339(now.Add(CatchUp)), CreatedAt: rfc3339(now)}
}

// sentence ends s with a full stop unless it ends with a mark of its own, so that the text read after it is a
// sentence of its own.
func sentence(s string) string {
	r, _ := utf8.DecodeLastRuneInString(s)
	if strings.ContainsRune(".!?…:;", r) {
		return s
	}
	return s + "."
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// endRun ends a run in state (unheard with a reason, or ended); a run changed meanwhile stays as it is.
func (s *Service) endRun(ctx context.Context, run store.Run, state, reason string) error {
	next := run
	next.State, next.NextRing, next.Await, next.Reason = state, 0, false, reason
	if err := s.st.ReplaceRun(ctx, next, run.State, run.Rings); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	if state == store.RunUnheard {
		s.log.Info("call unheard", "call", run.ID, "rings", run.Rings, "reason", reason)
	}
	return nil
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// clipChars cuts s to at most n characters, ending it with "…" when it had to cut.
func clipChars(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// Purge deletes the finished one-offs older than FinishedKeep and the runs older than RunsKeep.
func (s *Service) Purge(ctx context.Context) error {
	now := s.now()
	n, err := s.st.PurgeReminders(ctx, now.Add(-FinishedKeep).UnixMilli())
	if err != nil {
		return err
	}
	m, err := s.st.PurgeRuns(ctx, now.Add(-RunsKeep).UnixMilli())
	if err != nil {
		return err
	}
	if n+m > 0 {
		s.log.Info("purged", "reminders", n, "runs", m)
	}
	return nil
}
