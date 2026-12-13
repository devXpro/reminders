package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
)

// fakeHub plays the hub's limit of 12 calls per person and module in 10 minutes: a call past it is refused
// (rate_limited), any other rings out unanswered. It counts what it refused per person.
type fakeHub struct {
	calls   map[string][]time.Time
	refused map[string]int
}

func newFakeHub() *fakeHub {
	return &fakeHub{calls: map[string][]time.Time{}, refused: map[string]int{}}
}

// round takes the outbox at now and reports every item: refused past the limit, missed (after RingFor) otherwise.
func (h *fakeHub) round(t *testing.T, r *rig, now time.Time, later map[time.Time][]contract.OutboxItem) {
	t.Helper()
	for _, it := range later[now] {
		r.result(t, it, contract.ResultMissed)
	}
	delete(later, now)
	for _, it := range r.take(t) {
		var kept []time.Time
		for _, at := range h.calls[it.Person] {
			if now.Sub(at) < 10*time.Minute {
				kept = append(kept, at)
			}
		}
		h.calls[it.Person] = kept
		if len(kept) >= 12 {
			h.refused[it.Person]++
			require.NoError(t, r.s.Result(context.Background(), Caller{Acc: it.Account, Sub: it.Person},
				contract.NotifyResult{ID: it.ID, State: contract.ResultRefused, Reason: contract.RefusedRateLimited}))
			continue
		}
		h.calls[it.Person] = append(kept, now)
		later[now.Add(RingFor)] = append(later[now.Add(RingFor)], it)
	}
}

// The verification's R1: others' rings to a person stay within the hub's 12 per person, with the person's own
// reminders served first, so the hub never refuses her own calls; and a ring the hub refuses as rate_limited is
// asked again, not the end of the run. Sam's 20 reminders for Bella at 08:00, Bella's own 4 at 08:01 to 08:06.
func TestOthersNeverMakeTheHubRefuseYourOwnCalls(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeM3(t)
	for i := range MaxCallsForOthers {
		_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("noise %d", i)), Recipients: &[]string{m3Bella.Sub},
			Schedule: onceAt(t, "2026-12-01 08:00")})
		require.NoError(t, err)
	}
	var own []string
	for i, at := range []string{"08:01", "08:03", "08:04", "08:06"} {
		v, err := r.s.Create(ctx, m3Bella, Input{Title: ptr(fmt.Sprintf("own %d", i)), Schedule: onceAt(t, "2026-12-01 "+at)})
		require.NoError(t, err)
		own = append(own, v.ID)
	}
	hub, later := newFakeHub(), map[time.Time][]contract.OutboxItem{}
	for at := local(t, "2026-12-01 08:00"); !at.After(local(t, "2026-12-01 08:30")); at = at.Add(time.Second) {
		r.clock.Set(at)
		r.tick(t)
		hub.round(t, r, at, later)
	}
	assert.Zero(t, hub.refused[m3Bella.Sub], "the module never asks the hub for more than it takes")
	runs, err := r.st.Runs(ctx, m3Bella.Acc, own, 100)
	require.NoError(t, err)
	require.Len(t, runs, len(own))
	for _, run := range runs {
		assert.NotEqual(t, "refused:"+contract.RefusedRateLimited, run.Reason, run.ID)
		assert.Positive(t, run.Rings, "her own reminder rang: %s", run.ID)
	}
}

// A ring the hub refuses as rate_limited is held, not an end: the run asks again while within CatchUp of its time,
// and the refusal is not counted among its rings.
func TestARateLimitedRingIsAskedAgain(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	items := r.take(t)
	require.Len(t, items, 1)
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: items[0].ID, State: contract.ResultRefused,
		Reason: contract.RefusedRateLimited}))
	run := r.run(t, items[0])
	assert.Equal(t, store.RunRinging, run.State)
	assert.Equal(t, 1, run.Refused)
	r.clock.Advance(time.Minute)
	r.tick(t)
	again := r.take(t)
	require.Len(t, again, 1, "asked again")
	assert.NotEqual(t, items[0].ID, again[0].ID, "as a new item: the hub drops an id it has seen")
	r.result(t, again[0], contract.ResultAnswered)
	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, store.RunHeard, h[0].State)
	assert.Equal(t, 1, h[0].Rings, "the refused one does not count")

	// Past CatchUp of its time, a refusal ends it as before.
	w, err := r.s.Create(ctx, alice, Input{Title: ptr("y"), Schedule: onceAt(t, "2026-12-01 08:00")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 08:00"))
	r.tick(t)
	items = r.take(t)
	require.Len(t, items, 1)
	r.clock.Set(local(t, "2026-12-01 08:10").Add(30 * time.Second))
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: items[0].ID, State: contract.ResultRefused,
		Reason: contract.RefusedRateLimited}))
	runs, err := r.st.Runs(ctx, alice.Acc, []string{w.ID}, 1)
	require.NoError(t, err)
	assert.Equal(t, store.RunUnheard, runs[0].State)
}

// The verification's R2: one other author cannot use up a person's share of others' rings: Sam's 6 unanswered
// reminders for Bella at 14:54 to 14:56 do not keep Alice's 15:00 "pick up the kids" from ringing her. Which held
// ring takes a freed place used to depend on the random ids, so the scenario runs 20 times.
func TestOneAuthorCannotTakeAllOfOthersShare(t *testing.T) {
	for trial := range 20 {
		r := newRig(t, "2026-12-01 14:00")
		ctx := context.Background()
		r.seeM3(t)
		for i, at := range []string{"14:54", "14:54", "14:55", "14:55", "14:56", "14:56"} {
			_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("noise %d", i)), Recipients: &[]string{m3Bella.Sub},
				Schedule: onceAt(t, "2026-12-01 "+at)})
			require.NoError(t, err)
		}
		kids, err := r.s.Create(ctx, m3Alice, Input{Title: ptr("Pick up the kids"), Recipients: &[]string{m3Bella.Sub},
			Schedule: onceAt(t, "2026-12-01 15:00")})
		require.NoError(t, err)
		rang := false
		later := map[time.Time][]contract.OutboxItem{}
		for at := local(t, "2026-12-01 14:54"); !at.After(local(t, "2026-12-01 15:12")); at = at.Add(time.Second) {
			r.clock.Set(at)
			for _, it := range later[at] {
				r.result(t, it, contract.ResultMissed)
			}
			r.tick(t)
			for _, it := range r.take(t) {
				if r.run(t, it).Reminder == kids.ID {
					rang = true
				}
				later[at.Add(RingFor)] = append(later[at.Add(RingFor)], it)
			}
		}
		require.True(t, rang, "Alice's reminder rang Bella (trial %d)", trial)
	}
}
