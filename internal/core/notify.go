package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// The outbox (family-hub docs/CONTRACT.md, "Notifications"): the worker writes the rings, the main process writes
// the links, and the main process serves them to the hub, which acknowledges what it has stored and later reports
// what became of each one (Result).

func itemWhere(id string) string { return "outbox.item/" + id }

// addItem seals it with the account's box and puts it in the outbox, in the order of created (the item's
// created_at, to the millisecond); reminder and run name a ring's run.
func (s *Service) addItem(ctx context.Context, b *vault.Box, it contract.OutboxItem, created time.Time, reminder, run string) error {
	raw, err := json.Marshal(it)
	if err != nil {
		return err
	}
	return s.st.AddItem(ctx, store.Item{ID: it.ID, Acc: it.Account, Person: it.Person, Reminder: reminder, Run: run,
		Created: created.UnixMilli(), Body: b.Seal(raw, itemWhere(it.ID))})
}

// Outbox is the module's outbox as the hub reads it: a Store of family-hub's pkg/contract/outbox.
type Outbox struct{ s *Service }

// Outbox returns the outbox of the service.
func (s *Service) Outbox() Outbox { return Outbox{s} }

// Pending returns the items not acknowledged yet, at most limit: the calls before the alerts, each in turns by
// account and oldest first within an account (store.Store's fair order), so that one family's backlog never holds
// back another family's calls; the hub takes them in this order. An item that no longer opens (its account's key is
// gone) is dropped: it could never be delivered.
func (o Outbox) Pending(ctx context.Context, limit int) ([]contract.OutboxItem, error) {
	items, err := o.s.st.Items(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]contract.OutboxItem, 0, len(items))
	boxes := map[string]*vault.Box{}
	broken := map[string]bool{}
	var dead []string
	for _, it := range items {
		if broken[it.Acc] {
			continue
		}
		b, ok := boxes[it.Acc]
		if !ok {
			b, err = o.s.box(ctx, it.Acc, false)
			switch {
			case accountGone(err): // deleted: its items are dropped below, and the other accounts' served
				b = nil
			case errors.Is(err, errKeyBroken): // kept for a KEK that opens it; the other accounts are served
				o.s.log.Error("outbox items of an account whose data key does not open with this KEK are held back")
				broken[it.Acc] = true
				continue
			case err != nil:
				return nil, err
			}
			boxes[it.Acc] = b
		}
		var item contract.OutboxItem
		raw, err := openItem(b, it)
		if err == nil {
			err = json.Unmarshal(raw, &item)
		}
		if err != nil || item.ID != it.ID {
			dead = append(dead, it.ID)
			continue
		}
		out = append(out, item)
	}
	if len(dead) > 0 {
		o.s.log.Warn("outbox items that no longer open are dropped", "items", len(dead))
		if err := o.s.st.AckItems(ctx, dead); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func openItem(b *vault.Box, it store.Item) ([]byte, error) {
	if b == nil {
		return nil, errors.New("core: the account is gone")
	}
	return b.Open(it.Body, itemWhere(it.ID))
}

// Ack forgets the items the hub has stored.
func (o Outbox) Ack(ctx context.Context, ids []string) error { return o.s.st.AckItems(ctx, ids) }

// ErrNotYet answers a result that came before the module recorded the ring it is about (the hub was faster than
// the worker's second write): the hub retries it a moment later.
var ErrNotYet = errors.New("core: the ring of this result is not recorded yet")

// Result takes the hub's result of an item it delivered to the person c (POST /hub/v1/notify/result). A result of
// an item the module does not know, or of another person's, changes nothing (the hub needs a 2xx for it all the
// same). A ring's result moves its run on:
//
//   - answered: the run is heard on that kind of device (also when it was unheard already: a late answer counts);
//   - declined: the person's call is snoozed for DefaultSnooze minutes (only theirs), up to MaxDeclines times in a
//     row; declined once more, it is not rung again until the reminder's next run (declined);
//   - missed: it rings again ReRing after the previous ring, up to MaxRings, then it is unheard;
//   - refused as rate_limited (the hub's limit per person): held like a ring the module's own guard holds back: asked
//     again in rateRetry while that is within CatchUp of the run's time, and not counted among its rings;
//   - no_devices, off, failed, expired, refused: the run ends unheard with that reason.
func (s *Service) Result(ctx context.Context, c Caller, res contract.NotifyResult) error {
	if strings.HasPrefix(res.ID, "link:") {
		s.log.Info("link result", "state", res.State, "reason", res.Reason)
		return nil
	}
	runID, n, ok := parseRingItem(res.ID)
	if !ok {
		s.log.Info("a result of an unknown item", "state", res.State)
		return nil
	}
	for range 5 {
		run, err := s.st.Run(ctx, runID)
		if errors.Is(err, store.ErrNotFound) {
			return nil // deleted meanwhile, with its reminder or its person
		}
		if err != nil {
			return err
		}
		if run.Acc != c.Acc || run.Owner != c.Sub {
			s.log.Warn("a ring's result names another person", "call", runID)
			return nil
		}
		next, snooze, err := s.settle(run, n, res)
		if err != nil || next == nil {
			return err
		}
		switch err := s.st.ReplaceRun(ctx, *next, run.State, run.Rings); {
		case errors.Is(err, store.ErrConflict):
			continue // changed meanwhile: read it again
		case err != nil:
			return err
		}
		s.log.Info("ring result", "call", runID, "ring", n, "result", res.State, "state", next.State)
		if snooze {
			return s.snoozeDeclined(ctx, *next)
		}
		return nil
	}
	return errors.New("core: the call kept changing")
}

// settle is the run after the result of its n-th ring, or nil when the result changes nothing; snooze says that
// the person declined, so their call rings again later.
func (s *Service) settle(run store.Run, n int, res contract.NotifyResult) (next *store.Run, snooze bool, err error) {
	now := s.now().UnixMilli()
	r := run
	r.Await = false
	switch res.State {
	case contract.ResultAnswered:
		if run.State != store.RunRinging && run.State != store.RunUnheard {
			return nil, false, nil
		}
		r.State, r.NextRing, r.Reason, r.Acted, r.ByDevice, r.By = store.RunHeard, 0, "", now, deviceKind(res.Device), nil
		return &r, false, nil
	case contract.ResultDeclined:
		if run.State != store.RunRinging {
			return nil, false, nil
		}
		if run.Declines >= MaxDeclines {
			r.State, r.NextRing, r.Acted, r.ByDevice, r.By = store.RunDeclined, 0, now, deviceKind(res.Device), nil
			return &r, false, nil
		}
		r.State, r.NextRing, r.Acted, r.Minutes, r.ByDevice, r.By = store.RunSnoozed, 0, now, DefaultSnooze, deviceKind(res.Device), nil
		return &r, true, nil
	case contract.ResultMissed, contract.ResultNoDevices, contract.ResultOff, contract.ResultFailed,
		contract.ResultExpired, contract.ResultRefused:
	default:
		return nil, false, nil // delivered (an alert's), or a state this module does not know
	}
	switch {
	case run.State != store.RunRinging || n < run.Rings:
		return nil, false, nil // over, or the result of an earlier ring
	case n > run.Rings:
		return nil, false, ErrNotYet
	}
	rateLimited := res.State == contract.ResultRefused && res.Reason == contract.RefusedRateLimited
	switch {
	case rateLimited && time.UnixMilli(now).Add(rateRetry).Sub(time.UnixMilli(run.At)) <= CatchUp:
		// The hub's limit, like the module's own: held, not unanswered; asked again (as a new item) in a minute.
		r.Refused++
		r.NextRing = time.UnixMilli(now).Add(rateRetry).UnixMilli()
	case res.State != contract.ResultMissed:
		r.State, r.NextRing, r.Reason = store.RunUnheard, 0, res.State
		if res.State == contract.ResultRefused && res.Reason != "" {
			r.Reason = res.State + ":" + clip(res.Reason, 32)
		}
	case run.Rings-run.Refused >= MaxRings:
		r.State, r.NextRing, r.Reason = store.RunUnheard, 0, ""
	default:
		r.NextRing = max(now, run.T0+ReRing.Milliseconds())
	}
	return &r, false, nil
}

// deviceKind keeps the two kinds of device the hub names; anything else is not kept.
func deviceKind(d string) string {
	switch d {
	case "iPhone", "Apple Watch":
		return d
	}
	return ""
}

// MaxDeclines is how many declined calls in a row snooze a reminder for the person; the next decline ends it for them
// until its next run, so that a person who keeps declining is not rung every 10 minutes forever.
const MaxDeclines = 3

// snoozeDeclined rings the person of a declined call (only them) again in DefaultSnooze minutes.
func (s *Service) snoozeDeclined(ctx context.Context, run store.Run) error {
	c := Caller{Acc: run.Acc, Sub: run.Owner}
	unlock, err := s.lockAccount(ctx, c.Acc)
	if err != nil {
		return err
	}
	defer unlock()
	r, b, err := s.load(ctx, c, run.Reminder)
	if errors.Is(err, ErrNotFound) {
		return nil // deleted meanwhile: nothing to ring again
	}
	if err != nil {
		return err
	}
	was := r.CallsOthers()
	err = s.snooze(ctx, &r, run.Owner, DefaultSnooze, run.Declines+1)
	if err == nil {
		err = s.capCalls(ctx, c, r, was)
	}
	if err == nil {
		_, err = s.save(ctx, b, r, run.Owner, nil)
	}
	var e *Error
	if errors.As(err, &e) {
		s.log.Info("a declined call was not snoozed", "call", run.ID, "why", e.Code)
		return nil
	}
	return err
}
