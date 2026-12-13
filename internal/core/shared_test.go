package core

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

var (
	carol = Caller{Acc: "acc_family", Sub: "per_carol"} // of the family, not a recipient
	zed   = Caller{Acc: "acc_other", Sub: "per_zed"}    // known in another account only
)

// seeAll makes the test's people known, as the server does on every verified request.
func (r *rig) seeAll(t *testing.T) {
	t.Helper()
	for c, name := range map[Caller]string{alice: "Alice", bob: "Даша", carol: "Carol", zed: "Zed", eve: "Eve"} {
		require.NoError(t, r.s.See(context.Background(), c, name))
	}
}

func onceAt(t *testing.T, s string) *schedule.Schedule {
	t.Helper()
	return &schedule.Schedule{Zone: "Europe/Warsaw", Once: local(t, s).UnixMilli()}
}

func TestKnownPeople(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	ps, err := r.s.People(ctx, alice)
	require.NoError(t, err)
	assert.Empty(t, ps)
	r.seeAll(t)
	r.clock.Advance(time.Minute)
	require.NoError(t, r.s.See(ctx, bob, "  Dasha  "), "the latest name counts")

	ps, err = r.s.People(ctx, alice)
	require.NoError(t, err)
	byID := map[string]Known{}
	for _, p := range ps {
		byID[p.ID] = p
	}
	assert.Equal(t, map[string]Known{
		alice.Sub: {ID: alice.Sub, Name: "Alice", Me: true},
		bob.Sub:   {ID: bob.Sub, Name: "Dasha"},
		carol.Sub: {ID: carol.Sub, Name: "Carol"},
	}, byID, "only the account's people; zed and eve are of another account")

	raw, err := r.st.People(ctx, alice.Acc)
	require.NoError(t, err)
	for _, p := range raw {
		assert.NotContains(t, string(p.Name), "Dasha", "names are sealed")
		assert.NotContains(t, string(p.Name), "Alice")
		assert.Positive(t, p.First)
		assert.GreaterOrEqual(t, p.Last, p.First)
	}
}

func TestResolveNames(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	r.seeAll(t)
	ids, err := r.s.Resolve(ctx, alice, []string{"ME", " даша ", "carol", "Alice"})
	require.NoError(t, err)
	assert.Equal(t, []string{alice.Sub, bob.Sub, carol.Sub, alice.Sub}, ids, "case-insensitive, Cyrillic too")
	ids, err = r.s.Resolve(ctx, alice, []string{bob.Sub})
	require.NoError(t, err)
	assert.Equal(t, []string{bob.Sub}, ids, "an id works too")

	var e *Error
	_, err = r.s.Resolve(ctx, alice, []string{"Zed"})
	require.ErrorAs(t, err, &e, "a person of another account is unknown here")
	assert.Equal(t, 422, e.Status)
	assert.Contains(t, e.Words, `Nobody called "Zed"`)
	for _, name := range []string{"Alice (you, per_alice)", "Даша (per_bob)", "Carol (per_carol)"} {
		assert.Contains(t, e.Words, name, "the error lists the known people")
	}
	assert.NotContains(t, e.Words, "Eve")

	require.NoError(t, r.s.See(ctx, Caller{Acc: alice.Acc, Sub: "per_carol2"}, "CAROL"))
	_, err = r.s.Resolve(ctx, alice, []string{"Carol"})
	require.ErrorAs(t, err, &e)
	assert.Contains(t, e.Words, "more than one person")
	assert.Contains(t, e.Words, "per_carol2")
	ids, err = r.s.Resolve(ctx, alice, []string{"per_carol2"})
	require.NoError(t, err, "the id settles it")
	assert.Equal(t, []string{"per_carol2"}, ids)
}

func TestSharedReminders(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	r.seeAll(t)
	var e *Error

	// Recipients must be known people of the same account.
	for name, who := range map[string][]string{
		"unknown":       {alice.Sub, "per_nobody"},
		"other account": {alice.Sub, zed.Sub},
		"nobody":        {},
	} {
		_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-11-28 12:00"), Recipients: &who})
		require.ErrorAs(t, err, &e, name)
		assert.Equal(t, 422, e.Status, name)
	}
	_, err := r.s.Create(ctx, zed, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-11-28 12:00"), Recipients: &[]string{carol.Sub}})
	require.ErrorAs(t, err, &e, "a person of another account is not a known person here")

	vb0, err := r.s.Version(ctx, bob)
	require.NoError(t, err)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Pick up Bella"), Schedule: onceAt(t, "2026-11-28 12:00"),
		Recipients: &[]string{alice.Sub, bob.Sub, bob.Sub}})
	require.NoError(t, err)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients, "repeats dropped")
	assert.Equal(t, alice.Sub, v.Owner)
	vb1, err := r.s.Version(ctx, bob)
	require.NoError(t, err)
	assert.Greater(t, vb1, vb0, "a recipient's list version moves")

	// Bob sees it and may do everything with it; Carol (same family) and Eve (same id elsewhere) see nothing.
	l, err := r.s.List(ctx, bob)
	require.NoError(t, err)
	require.Len(t, l.Items, 1)
	assert.Equal(t, v.ID, l.Items[0].ID)
	for _, other := range []Caller{carol, eve} {
		l, err := r.s.List(ctx, other)
		require.NoError(t, err)
		assert.Empty(t, l.Items)
		_, err = r.s.Get(ctx, other, v.ID)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = r.s.Update(ctx, other, v.ID, Input{Recipients: &[]string{other.Sub}})
		require.ErrorIs(t, err, ErrNotFound, "nobody adds themselves")
		for _, action := range []string{"pause", "resume", "done", "snooze"} {
			_, err = r.s.Action(ctx, other, v.ID, action, 0)
			require.ErrorIs(t, err, ErrNotFound, action)
		}
		require.ErrorIs(t, r.s.Delete(ctx, other, v.ID), ErrNotFound)
		h, err := r.s.History(ctx, other, "", 10)
		require.NoError(t, err)
		assert.Empty(t, h)
	}
	got, err := r.s.Update(ctx, bob, v.ID, Input{Title: ptr("Pick up Bella at 12")})
	require.NoError(t, err)
	assert.Equal(t, "Pick up Bella at 12", got.Title)
	got, err = r.s.Action(ctx, bob, v.ID, "pause", 0)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, got.Status)
	got, err = r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, got.Status, "the change is the reminder's, Alice sees it")
	_, err = r.s.Action(ctx, bob, v.ID, "resume", 0)
	require.NoError(t, err)

	// A snooze is the snoozer's own.
	got, err = r.s.Action(ctx, bob, v.ID, "snooze", 5)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-11-28 10:05").UnixMilli(), got.SnoozedUntil)
	got, err = r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Zero(t, got.SnoozedUntil, "Alice did not snooze")

	// Carol is added, Alice takes herself out: she made it, so she still sees it, but it rings her no more.
	va0, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	got, err = r.s.Update(ctx, alice, v.ID, Input{Recipients: &[]string{bob.Sub, carol.Sub}})
	require.NoError(t, err)
	assert.Equal(t, []string{bob.Sub, carol.Sub}, got.Recipients)
	assert.False(t, got.RingsMe)
	got, err = r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err, "the owner always sees it")
	assert.False(t, got.RingsMe)
	va1, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	assert.Greater(t, va1, va0, "the owner taken out gets a new list version too")
	got, err = r.s.Get(ctx, carol, v.ID)
	require.NoError(t, err)
	assert.True(t, got.RingsMe)

	// Bob takes Carol out again: she is not its owner, so she no longer sees it.
	_, err = r.s.Update(ctx, bob, v.ID, Input{Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	_, err = r.s.Get(ctx, carol, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = r.s.Update(ctx, bob, v.ID, Input{Recipients: &[]string{bob.Sub, carol.Sub}})
	require.NoError(t, err)

	// A reminder made only for someone else: theirs to be rung by, its owner's to see and change.
	only, err := r.s.Create(ctx, alice, Input{Title: ptr("For Dasha"), Schedule: onceAt(t, "2026-11-28 13:00"),
		Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	assert.False(t, only.RingsMe)
	got, err = r.s.Get(ctx, alice, only.ID)
	require.NoError(t, err)
	assert.False(t, got.RingsMe)
	got, err = r.s.Get(ctx, bob, only.ID)
	require.NoError(t, err)
	assert.True(t, got.RingsMe)
	_, err = r.s.Get(ctx, carol, only.ID)
	require.ErrorIs(t, err, ErrNotFound)

	// Any recipient deletes it, for everyone.
	require.NoError(t, r.s.Delete(ctx, carol, v.ID))
	_, err = r.s.Get(ctx, bob, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// byPerson groups ring items by their person.
func byPerson(items []contract.OutboxItem) map[string]contract.OutboxItem {
	out := map[string]contract.OutboxItem{}
	for _, it := range items {
		out[it.Person] = it
	}
	return out
}

// Each recipient's devices ring as their own call, with their own results and escalation; a decline by one
// recipient snoozes only their ring.
func TestEachRecipientRingsOnItsOwn(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Kids"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw",
		RRule: "FREQ=DAILY", Time: "07:30"}, Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	aliceCall, bobCall := CallID(v.ID, t0.UnixMilli(), alice.Sub), CallID(v.ID, t0.UnixMilli(), bob.Sub)
	assert.Equal(t, "hub:"+v.ID+":"+strconv.FormatInt(t0.UnixMilli(), 10)+":per_bob", bobCall)

	type ring struct {
		at   time.Duration
		item contract.OutboxItem
	}
	var rings []ring
	missed := map[time.Duration][]contract.OutboxItem{}
	tickAt := func(d time.Duration) {
		r.clock.Set(t0.Add(d))
		for _, it := range missed[d] {
			if r.run(t, it).State == store.RunRinging {
				r.result(t, it, contract.ResultMissed)
			}
		}
		r.tick(t)
		for _, it := range r.take(t) {
			rings = append(rings, ring{d, it})
			missed[d+RingFor] = append(missed[d+RingFor], it)
		}
	}
	tickAt(0)
	require.Len(t, rings, 2)
	first := byPerson([]contract.OutboxItem{rings[0].item, rings[1].item})
	assert.Equal(t, RingItemID(aliceCall, 1), first[alice.Sub].ID)
	assert.Equal(t, RingItemID(bobCall, 1), first[bob.Sub].ID, "Carol is not rung")
	assert.NotContains(t, first, carol.Sub)

	// Alice answers at 30 s: her call stops, Bob's goes on.
	r.clock.Set(t0.Add(30 * time.Second))
	r.result(t, first[alice.Sub], contract.ResultAnswered)
	assert.Equal(t, store.RunRinging, r.run(t, first[bob.Sub]).State)

	rings = nil
	for s := time.Second; s <= 5*time.Minute; s += time.Second {
		tickAt(s)
	}
	require.Len(t, rings, 2, "Bob alone, at 2 and 4 minutes")
	assert.Equal(t, []time.Duration{2 * time.Minute, 4 * time.Minute}, []time.Duration{rings[0].at, rings[1].at})
	for i, x := range rings {
		assert.Equal(t, RingItemID(bobCall, i+2), x.item.ID)
	}

	// Bob declines at 4:10: only Bob is rung again, 10 minutes later.
	r.clock.Set(t0.Add(4*time.Minute + 10*time.Second))
	require.NoError(t, r.s.Result(ctx, bob, contract.NotifyResult{ID: rings[1].item.ID, State: contract.ResultDeclined, Device: "Apple Watch"}))
	gb, err := r.s.Get(ctx, bob, v.ID)
	require.NoError(t, err)
	snoozeAt := t0.Add(14*time.Minute + 10*time.Second)
	assert.Equal(t, snoozeAt.UnixMilli(), gb.SnoozedUntil)
	ga, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Zero(t, ga.SnoozedUntil)

	rings = nil
	for s := 4*time.Minute + 11*time.Second; s <= 15*time.Minute; s += time.Second {
		tickAt(s)
	}
	require.Len(t, rings, 1)
	assert.Equal(t, RingItemID(CallID(v.ID, snoozeAt.UnixMilli(), bob.Sub), 1), rings[0].item.ID)
	assert.Equal(t, bob.Sub, rings[0].item.Person)
	run := r.run(t, rings[0].item)
	assert.True(t, run.Snooze)
	assert.Equal(t, bob.Sub, run.Owner)

	// History: every recipient sees who heard when.
	for _, c := range []Caller{alice, bob} {
		h, err := r.s.History(ctx, c, v.ID, 10)
		require.NoError(t, err)
		got := map[string]string{}
		for _, x := range h {
			got[x.Call] = x.Person + " " + x.State + " " + x.By
		}
		assert.Equal(t, map[string]string{
			aliceCall: "per_alice heard ",
			bobCall:   "per_bob snoozed Apple Watch",
			run.ID:    "per_bob ringing ",
		}, got, c.Sub)
	}
	h, err := r.s.History(ctx, carol, v.ID, 10)
	require.NoError(t, err)
	assert.Empty(t, h)
}

// A recipient taken out of a reminder that rings them stops ringing at once; done ends every recipient's call.
func TestTakenOutStopsRinging(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Kids"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw",
		RRule: "FREQ=DAILY", Time: "07:30"}, Recipients: &[]string{alice.Sub, bob.Sub, carol.Sub}})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	items := byPerson(r.pending(t))
	require.Len(t, items, 3)

	_, err = r.s.Update(ctx, alice, v.ID, Input{Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	assert.Equal(t, store.RunEnded, r.run(t, items[carol.Sub]).State, "Carol's call ends")
	assert.Equal(t, store.RunRinging, r.run(t, items[bob.Sub]).State)
	left := byPerson(r.pending(t))
	assert.NotContains(t, left, carol.Sub, "her waiting ring went back")
	assert.Len(t, left, 2)

	_, err = r.s.Action(ctx, bob, v.ID, "done", 0)
	require.NoError(t, err)
	for _, c := range []Caller{alice, bob} {
		assert.Equal(t, store.RunEnded, r.run(t, items[c.Sub]).State, c.Sub)
	}
	assert.Empty(t, r.pending(t))
}

// The owner of a reminder made only for others sees and changes it, but is never rung by it and has nothing to
// snooze; an owner who takes herself out of the recipients while it rings her stops ringing; nobody else of the
// family, nor the same id elsewhere, sees it.
func TestOwnerSeesButIsNotRung(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("For Dasha"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw",
		RRule: "FREQ=DAILY", Time: "07:30"}, Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 1, "on the owner's list")
	assert.False(t, l.Items[0].RingsMe)

	t0 := local(t, "2026-12-01 07:30")
	va0, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	r.clock.Set(t0)
	r.tick(t)
	items := r.take(t)
	require.Len(t, items, 1, "Bob alone is rung")
	assert.Equal(t, RingItemID(CallID(v.ID, t0.UnixMilli(), bob.Sub), 1), items[0].ID)
	assert.Equal(t, bob.Sub, items[0].Person)
	va1, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	assert.Greater(t, va1, va0, "a run moves the owner's list version too")
	_, err = r.st.Run(ctx, CallID(v.ID, t0.UnixMilli(), alice.Sub))
	require.ErrorIs(t, err, store.ErrNotFound, "no run for the owner")

	var e *Error
	_, err = r.s.Action(ctx, alice, v.ID, "snooze", 5)
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, "not_recipient", e.Code)
	assert.Contains(t, e.Words, "does not ring you")

	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	require.NotEmpty(t, h, "the owner sees who was rung")
	assert.Equal(t, bob.Sub, h[0].Person)

	vb0, err := r.s.Version(ctx, bob)
	require.NoError(t, err)
	got, err := r.s.Update(ctx, alice, v.ID, Input{Title: ptr("For Dasha, 07:30")})
	require.NoError(t, err)
	assert.Equal(t, "For Dasha, 07:30", got.Title)
	vb1, err := r.s.Version(ctx, bob)
	require.NoError(t, err)
	assert.Greater(t, vb1, vb0)
	_, err = r.s.Action(ctx, alice, v.ID, "done", 0)
	require.NoError(t, err, "the owner answers it for Bob: his call ends")
	assert.Equal(t, store.RunEnded, r.run(t, items[0]).State)
	got, err = r.s.Action(ctx, alice, v.ID, "pause", 0)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, got.Status)
	_, err = r.s.Action(ctx, alice, v.ID, "resume", 0)
	require.NoError(t, err)

	for _, other := range []Caller{carol, eve} {
		_, err = r.s.Get(ctx, other, v.ID)
		require.ErrorIs(t, err, ErrNotFound, other.Sub)
		l, err := r.s.List(ctx, other)
		require.NoError(t, err)
		assert.Empty(t, l.Items, other.Sub)
		_, err = r.s.Action(ctx, other, v.ID, "pause", 0)
		require.ErrorIs(t, err, ErrNotFound, other.Sub)
	}

	// The next day it rings Alice too; she takes herself out while it rings: her call ends, Bob's goes on.
	got, err = r.s.Update(ctx, alice, v.ID, Input{Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	assert.True(t, got.RingsMe)
	t1 := local(t, "2026-12-02 07:30")
	r.clock.Set(t1)
	r.tick(t)
	next := byPerson(r.take(t))
	require.Len(t, next, 2)
	got, err = r.s.Update(ctx, alice, v.ID, Input{Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	assert.False(t, got.RingsMe)
	assert.Equal(t, store.RunEnded, r.run(t, next[alice.Sub]).State)
	assert.Equal(t, store.RunRinging, r.run(t, next[bob.Sub]).State)
	r.result(t, next[alice.Sub], contract.ResultMissed)
	r.result(t, next[bob.Sub], contract.ResultMissed)
	for s := time.Second; s <= 5*time.Minute; s += 10 * time.Second {
		r.clock.Set(t1.Add(s))
		r.tick(t)
		for _, it := range r.take(t) {
			assert.Equal(t, bob.Sub, it.Person, it.ID)
		}
	}
	require.NoError(t, r.s.Delete(ctx, alice, v.ID), "the owner deletes it, for everyone")
	_, err = r.s.Get(ctx, bob, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// A ring of a run whose person is the reminder's owner but no longer its recipient ends the run (a call the
// update did not reach): seeing a reminder is not being rung by it.
func TestStaleOwnerRunEnds(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("For Dasha"), Schedule: onceAt(t, "2026-12-01 07:30"),
		Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	now := r.clock.Now().UnixMilli()
	call := CallID(v.ID, now, alice.Sub)
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: call, Acc: alice.Acc, Owner: alice.Sub, Reminder: v.ID, At: now,
		State: store.RunRinging, NextRing: now, Created: now}))
	r.tick(t)
	assert.Empty(t, r.pending(t), "the owner is not rung")
	run, err := r.st.Run(ctx, call)
	require.NoError(t, err)
	assert.Equal(t, store.RunEnded, run.State)
}

// The hub removes a person: every reminder they made goes, also those for others (nothing of theirs keeps ringing
// anyone); they leave the recipients of the others' reminders, one they alone were rung by goes, their call ends and
// their waiting rings go; the others keep the reminders made by others and still ring.
func TestPersonDeleteLeavesSharedReminders(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	shared, err := r.s.Create(ctx, alice, Input{Title: ptr("Shared"), Schedule: onceAt(t, "2026-12-01 07:30"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	forBob, err := r.s.Create(ctx, alice, Input{Title: ptr("For Bob"), Schedule: onceAt(t, "2026-12-01 07:30"),
		Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	byBob, err := r.s.Create(ctx, bob, Input{Title: ptr("By Bob for Alice"), Schedule: onceAt(t, "2026-12-01 07:30"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	byBobOnlyAlice, err := r.s.Create(ctx, bob, Input{Title: ptr("By Bob, only for Alice"), Schedule: onceAt(t, "2026-12-01 07:30"),
		Recipients: &[]string{alice.Sub}})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	items := r.pending(t)
	require.Len(t, items, 6)
	_, err = r.s.Action(ctx, bob, shared.ID, "snooze", 30) // Bob's snooze goes with him
	require.NoError(t, err)
	_, err = r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/x", For: []string{bob.Sub}})
	require.NoError(t, err)

	va, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	require.NoError(t, r.s.DeletePerson(ctx, bob.Acc, bob.Sub))
	require.NoError(t, r.s.DeletePerson(ctx, bob.Acc, bob.Sub), "twice is fine")

	for _, it := range r.pending(t) {
		assert.Equal(t, alice.Sub, it.Person, "Bob's waiting rings and links are gone: %s", it.ID)
	}
	_, err = r.st.Run(ctx, CallID(shared.ID, t0.UnixMilli(), bob.Sub))
	require.ErrorIs(t, err, store.ErrNotFound, "Bob's call ends at once")
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	got := map[string][]string{}
	for _, x := range l.Items {
		got[x.ID] = x.Recipients
		assert.Zero(t, x.SnoozedUntil)
		assert.Equal(t, alice.Sub, x.Owner)
	}
	assert.Equal(t, map[string][]string{shared.ID: {alice.Sub}}, got,
		"Bob leaves Alice's shared one; the one for Bob alone is gone, though Alice made it; what Bob made is gone")
	for _, id := range []string{forBob.ID, byBob.ID, byBobOnlyAlice.ID} {
		_, err = r.st.Reminder(ctx, alice.Acc, alice.Sub, id)
		require.ErrorIs(t, err, store.ErrNotFound, id)
		runs, err := r.st.Runs(ctx, alice.Acc, []string{id}, 10)
		require.NoError(t, err)
		assert.Empty(t, runs, "its runs went with it")
	}
	raw, err := r.st.Reminder(ctx, alice.Acc, alice.Sub, shared.ID)
	require.NoError(t, err)
	assert.Empty(t, raw.Snoozes)
	va2, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	assert.Greater(t, va2, va, "Alice's list changed")
	ps, err := r.s.People(ctx, alice)
	require.NoError(t, err)
	for _, p := range ps {
		assert.NotEqual(t, bob.Sub, p.ID, "Bob is no longer a known person")
	}
	_, err = r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 09:00"), Recipients: &[]string{bob.Sub}})
	var e *Error
	require.ErrorAs(t, err, &e, "nor a recipient")
	h, err := r.s.History(ctx, alice, shared.ID, 10)
	require.NoError(t, err)
	require.Len(t, h, 1, "Bob's runs went with him")
	assert.Equal(t, alice.Sub, h[0].Person)

	// A result for Bob's old ring changes nothing; Alice still rings, nothing rings Bob.
	for _, it := range items {
		if it.Person == bob.Sub {
			r.result(t, it, contract.ResultMissed)
		}
	}
	for _, it := range r.take(t) {
		r.result(t, it, contract.ResultMissed)
	}
	r.clock.Set(t0.Add(2 * time.Minute))
	r.tick(t)
	again := r.take(t)
	require.Len(t, again, 1, "only Alice's own shared reminder rings her again")
	for _, it := range again {
		assert.Equal(t, alice.Sub, it.Person, it.ID)
	}
}

func TestCallIDFits(t *testing.T) {
	long := strings.Repeat("p", 300)
	id := CallID("rem_abcdefghijklmnop", 99_999_999_999_999, long)
	assert.LessOrEqual(t, len(id), 128)
	assert.Equal(t, id, CallID("rem_abcdefghijklmnop", 99_999_999_999_999, long), "stable")
	assert.NotEqual(t, id, CallID("rem_abcdefghijklmnop", 99_999_999_999_999, long+"x"))
	assert.Equal(t, "hub:rem_abcdefghijklmnop:5:per_a-1.b_c", CallID("rem_abcdefghijklmnop", 5, "per_a-1.b_c"))
	assert.NotContains(t, CallID("rem_abcdefghijklmnop", 5, "a/b c"), "/", "a person id that needs escaping is hashed")
	plain := CallID("rem_abcdefghijklmnop", 99_999_999_999_999, strings.Repeat("p", 64))
	assert.LessOrEqual(t, len(plain), 128)
}
