package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *fakeClock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

type rig struct {
	s     *Service
	st    *store.Memory
	clock *fakeClock
	kek   []byte
}

func newRig(t *testing.T, start string) *rig {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	require.NoError(t, err)
	now, err := time.ParseInLocation("2006-01-02 15:04", start, loc)
	require.NoError(t, err)
	c := &fakeClock{now: now}
	st := store.NewMemory()
	kek := vault.NewDataKey()
	s, err := New(Config{Store: st, KEK: kek, Now: c.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)
	return &rig{s: s, st: st, clock: c, kek: kek}
}

func (r *rig) tick(t *testing.T) {
	t.Helper()
	require.NoError(t, r.s.Tick(context.Background()))
}

// pending is the outbox as the hub reads it.
func (r *rig) pending(t *testing.T) []contract.OutboxItem {
	t.Helper()
	items, err := r.s.Outbox().Pending(context.Background(), contract.OutboxMaxItems)
	require.NoError(t, err)
	return items
}

// take reads the outbox and acknowledges what it read, as the hub does.
func (r *rig) take(t *testing.T) []contract.OutboxItem {
	t.Helper()
	items := r.pending(t)
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	require.NoError(t, r.s.Outbox().Ack(context.Background(), ids))
	return items
}

// result reports what became of an item, as the hub does: with the identity of the item's account and person.
func (r *rig) result(t *testing.T, it contract.OutboxItem, state string) {
	t.Helper()
	require.NoError(t, r.s.Result(context.Background(), Caller{Acc: it.Account, Sub: it.Person},
		contract.NotifyResult{ID: it.ID, State: state, At: r.clock.Now().UTC().Format(time.RFC3339)}))
}

// run is the stored run of a ring item.
func (r *rig) run(t *testing.T, it contract.OutboxItem) store.Run {
	t.Helper()
	id, _, ok := parseRingItem(it.ID)
	require.True(t, ok, it.ID)
	run, err := r.st.Run(context.Background(), id)
	require.NoError(t, err)
	return run
}

func ptr[T any](v T) *T { return &v }

var (
	alice = Caller{Acc: "acc_family", Sub: "per_alice"}
	bob   = Caller{Acc: "acc_family", Sub: "per_bob"}
	eve   = Caller{Acc: "acc_other", Sub: "per_alice"} // the same person id in another account
)

func local(t *testing.T, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	require.NoError(t, err)
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	require.NoError(t, err)
	return v
}

func TestCreateValidates(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	sched := &schedule.Schedule{Zone: "Europe/Warsaw", Once: local(t, "2026-11-28 12:00").UnixMilli()}
	for name, in := range map[string]Input{
		"no title":          {Schedule: sched},
		"blank title":       {Title: ptr("  "), Schedule: sched},
		"invisible title":   {Title: ptr(string(rune(0x200B)) + string(rune(0xFEFF))), Schedule: sched},
		"long title":        {Title: ptr(strings.Repeat("я", MaxTitle+1)), Schedule: sched},
		"long text":         {Title: ptr("x"), Text: ptr(strings.Repeat("a", MaxText+1)), Schedule: sched},
		"no schedule":       {Title: ptr("x")},
		"past":              {Title: ptr("x"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", Once: local(t, "2026-11-28 09:00").UnixMilli()}},
		"bad rule":          {Title: ptr("x"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=HOURLY", Time: "07:00"}},
		"bad zone":          {Title: ptr("x"), Schedule: &schedule.Schedule{Zone: "Nowhere/City", Once: sched.Once}},
		"bad alert":         {Title: ptr("x"), Schedule: sched, Alert: ptr("sms")},
		"finished status":   {Title: ptr("x"), Schedule: sched, Status: ptr("finished")},
		"rule without time": {Title: ptr("x"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY"}},
	} {
		_, err := r.s.Create(ctx, alice, in)
		var e *Error
		require.ErrorAs(t, err, &e, name)
		assert.Equal(t, 422, e.Status, name)
	}
	v, err := r.s.Create(ctx, alice, Input{Title: ptr(strings.Repeat("я", MaxTitle)), Schedule: sched})
	require.NoError(t, err)
	assert.Equal(t, v.Title, v.Text, "the text defaults to the title")
	assert.True(t, ValidID(v.ID), v.ID)
	assert.Equal(t, "12:00", v.Schedule.Time)
	assert.Equal(t, "Once", v.Repeat)
}

func TestTheDataIsSealed(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Pick up Bella"), Text: ptr("At the gate at 16:00"), Emoji: ptr("🎒"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "16:00"}})
	require.NoError(t, err)
	raw, err := r.st.Reminder(ctx, alice.Acc, alice.Sub, v.ID)
	require.NoError(t, err)
	for _, field := range [][]byte{raw.Title, raw.Text, raw.Emoji} {
		assert.NotContains(t, string(field), "Bella")
		assert.NotContains(t, string(field), "gate")
		assert.NotContains(t, string(field), "🎒")
		assert.NotEmpty(t, field)
	}

	// The ring waiting in the outbox is sealed too.
	r.clock.Set(local(t, "2026-11-28 16:00"))
	r.tick(t)
	items, err := r.st.Items(ctx, 10)
	require.NoError(t, err)
	require.Len(t, items, 1)
	for _, s := range []string{"Bella", "gate", "per_alice\"", "call"} {
		assert.NotContains(t, string(items[0].Body), s)
	}
	require.Len(t, r.pending(t), 1, "and opens for the hub")

	// Delete drops the key first: whatever stayed behind no longer opens.
	a, err := r.st.Account(ctx, alice.Acc)
	require.NoError(t, err)
	require.NoError(t, r.s.DeleteAccount(ctx, alice.Acc))
	require.NoError(t, r.s.DeleteAccount(ctx, alice.Acc))
	_, err = r.st.Account(ctx, alice.Acc)
	require.ErrorIs(t, err, store.ErrNotFound)
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	assert.Empty(t, l.Items)
	assert.Empty(t, r.pending(t), "the account's waiting rings went with it")
	dk, err := vault.Unwrap(r.kek, a.Wrapped, alice.Acc)
	require.NoError(t, err, "the wrapped key was only ever in the account record")
	assert.Len(t, dk, 32)
}

// An item whose account key is gone can never be delivered: the outbox drops it instead of offering it forever.
func TestAnItemThatNoLongerOpensIsDropped(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	require.NoError(t, r.st.AddItem(ctx, store.Item{ID: "ring:x:1", Acc: "acc_gone", Person: "per_x", Created: 1, Body: []byte("junk")}))
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-11-28 10:01")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-11-28 10:01"))
	r.tick(t)
	items := r.pending(t)
	require.Len(t, items, 1)
	assert.Equal(t, alice.Sub, items[0].Person)
	left, err := r.st.Items(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, left, 1, "the dead item is gone")
}

func TestAPersonSeesOnlyTheirOwn(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	sched := &schedule.Schedule{Zone: "Europe/Warsaw", Once: local(t, "2026-11-28 12:00").UnixMilli()}
	a, err := r.s.Create(ctx, alice, Input{Title: ptr("Alice's secret"), Schedule: sched})
	require.NoError(t, err)
	_, err = r.s.Create(ctx, bob, Input{Title: ptr("Bob's"), Schedule: sched})
	require.NoError(t, err)

	for _, other := range []Caller{bob, eve} {
		l, err := r.s.List(ctx, other)
		require.NoError(t, err)
		for _, item := range l.Items {
			assert.NotEqual(t, a.ID, item.ID)
		}
		_, err = r.s.Get(ctx, other, a.ID)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = r.s.Update(ctx, other, a.ID, Input{Title: ptr("mine now")})
		require.ErrorIs(t, err, ErrNotFound)
		for _, action := range []string{"pause", "resume", "done", "snooze"} {
			_, err = r.s.Action(ctx, other, a.ID, action, 0)
			require.ErrorIs(t, err, ErrNotFound, action)
		}
		require.ErrorIs(t, r.s.Delete(ctx, other, a.ID), ErrNotFound)
		h, err := r.s.History(ctx, other, a.ID, 10)
		require.NoError(t, err)
		assert.Empty(t, h)
	}
	got, err := r.s.Get(ctx, alice, a.ID)
	require.NoError(t, err)
	assert.Equal(t, "Alice's secret", got.Title)

	// Each ring names only its own person.
	r.clock.Set(local(t, "2026-11-28 12:00"))
	r.tick(t)
	items := r.take(t)
	require.Len(t, items, 2)
	byPerson := map[string]string{}
	for _, it := range items {
		byPerson[it.Person] = it.Title
		assert.Equal(t, alice.Acc, it.Account)
	}
	assert.Equal(t, map[string]string{alice.Sub: "Alice's secret", bob.Sub: "Bob's"}, byPerson)

	// A result in another person's name changes nothing of the run.
	var aliceItem contract.OutboxItem
	for _, it := range items {
		if it.Person == alice.Sub {
			aliceItem = it
		}
	}
	require.NoError(t, r.s.Result(ctx, bob, contract.NotifyResult{ID: aliceItem.ID, State: contract.ResultAnswered}))
	require.NoError(t, r.s.Result(ctx, eve, contract.NotifyResult{ID: aliceItem.ID, State: contract.ResultAnswered}))
	assert.Equal(t, store.RunRinging, r.run(t, aliceItem).State)
}

// A ring is one call item: the emoji and the title on the ringing screen, the title and then the text read aloud,
// 45 s of ringing, not worth it after 10 minutes; its id names the reminder, the run, the person and the ring.
func TestTheRingItem(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Pills"), Text: ptr("The blue ones, two of them"), Emoji: ptr("💊"),
		Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	items := r.pending(t)
	require.Len(t, items, 1)
	call := CallID(v.ID, t0.UnixMilli(), alice.Sub)
	assert.Equal(t, contract.OutboxItem{ID: "ring:" + v.ID + ":" + itoa(t0.UnixMilli()) + ":per_alice:1",
		Account: alice.Acc, Person: alice.Sub, Kind: contract.NotifyCall, Title: "💊 Pills",
		Speech: "Pills. The blue ones, two of them", RingFor: 45,
		ExpiresAt: "2026-12-01T06:40:00Z", CreatedAt: "2026-12-01T06:30:00Z"}, items[0])
	run, n, ok := parseRingItem(items[0].ID)
	require.True(t, ok)
	assert.Equal(t, call, run)
	assert.Equal(t, 1, n)

	// The text alone when it is the title; long texts are cut to the contract's bounds.
	long, err := r.s.Create(ctx, alice, Input{Title: ptr(strings.Repeat("t", MaxTitle)), Text: ptr(strings.Repeat("x", 2000)),
		Schedule: onceAt(t, "2026-12-01 08:00")})
	require.NoError(t, err)
	plain, err := r.s.Create(ctx, alice, Input{Title: ptr("Call home?"), Schedule: onceAt(t, "2026-12-01 08:00")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 08:00"))
	r.tick(t)
	for _, it := range r.pending(t) {
		switch {
		case strings.Contains(it.ID, long.ID):
			assert.Equal(t, contract.ItemMaxTitle, len([]rune(it.Title)))
			assert.True(t, strings.HasSuffix(it.Title, "…"))
			assert.Equal(t, contract.ItemMaxSpeech, len([]rune(it.Speech)))
		case strings.Contains(it.ID, plain.ID):
			assert.Equal(t, "Call home?", it.Title)
			assert.Equal(t, "Call home?", it.Speech)
		}
	}
}

func TestRingItemIDs(t *testing.T) {
	run := CallID("rem_abcdefghijklmnop", 1764950400000, "per_a-1.b_c")
	id := RingItemID(run, 3)
	assert.Equal(t, "ring:rem_abcdefghijklmnop:1764950400000:per_a-1.b_c:3", id)
	got, n, ok := parseRingItem(id)
	require.True(t, ok)
	assert.Equal(t, run, got)
	assert.Equal(t, 3, n)
	got, n, ok = parseRingItem(RingItemID("hub:rem_abcdefghijklmnop:5", 1))
	require.True(t, ok, "a run of before recipients")
	assert.Equal(t, "hub:rem_abcdefghijklmnop:5", got)
	assert.Equal(t, 1, n)
	long := RingItemID(CallID("rem_abcdefghijklmnop", 99_999_999_999_999, strings.Repeat("p", 64)), MaxRings)
	assert.LessOrEqual(t, len(long), 128, "within the contract's id")
	assert.Regexp(t, `^[A-Za-z0-9._:-]{1,128}$`, long)
	for _, bad := range []string{"", "ring:", "ring:x", "ring:x:0", "ring:x:33", "ring:x:y", "link:x:1", "hub:rem:1:p:1", "ring::1"} {
		_, _, ok := parseRingItem(bad)
		assert.False(t, ok, bad)
	}
}

// Nobody answers: the hub reports every ring missed after it rang, and the run rings again 2 minutes after the
// previous ring, 5 times in all (at 0, 2, 4, 6 and 8 minutes); after the fifth it is unheard.
func TestEscalation(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Pills"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30"}})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	call := CallID(v.ID, t0.UnixMilli(), alice.Sub)

	r.clock.Set(t0.Add(-time.Second))
	r.tick(t)
	assert.Empty(t, r.pending(t), "not yet")

	var ringsAt []time.Duration
	missedAt := map[time.Duration]contract.OutboxItem{}
	for s := time.Duration(0); s <= 12*time.Minute; s += time.Second {
		r.clock.Set(t0.Add(s))
		if it, ok := missedAt[s]; ok {
			r.result(t, it, contract.ResultMissed)
		}
		r.tick(t)
		for _, it := range r.take(t) {
			ringsAt = append(ringsAt, s)
			assert.Equal(t, RingItemID(call, len(ringsAt)), it.ID)
			assert.Equal(t, "Pills", it.Title)
			missedAt[s+RingFor] = it
		}
	}
	assert.Equal(t, []time.Duration{0, 2 * time.Minute, 4 * time.Minute, 6 * time.Minute, 8 * time.Minute}, ringsAt)
	run, err := r.st.Run(ctx, call)
	require.NoError(t, err)
	assert.Equal(t, store.RunUnheard, run.State)
	assert.Equal(t, MaxRings, run.Rings)
	assert.Empty(t, run.Reason, "it rang; nobody answered")

	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, store.RunUnheard, h[0].State)
	assert.Equal(t, "Pills", h[0].Title)

	got, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, t0.UnixMilli(), got.LastRun)
	assert.Equal(t, local(t, "2026-12-02 07:30").UnixMilli(), got.Next[0])
}

func TestAnsweredStopsTheEscalation(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Pills"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	items := r.take(t)
	require.Len(t, items, 1)
	r.clock.Advance(20 * time.Second)
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: items[0].ID, State: contract.ResultAnswered,
		Device: "Apple Watch"}))
	r.result(t, items[0], contract.ResultAnswered) // the hub sends a result once; twice changes nothing
	run := r.run(t, items[0])
	assert.Equal(t, store.RunHeard, run.State)
	assert.Equal(t, "Apple Watch", run.ByDevice)
	assert.Equal(t, local(t, "2026-12-01 07:30").Add(20*time.Second).UnixMilli(), run.Acted)

	for range 15 {
		r.clock.Advance(time.Minute)
		r.tick(t)
	}
	assert.Empty(t, r.pending(t), "no ring after it was answered")
	got, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusFinished, got.Status)
	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, "Apple Watch", h[0].By)

	// A device name the hub never sends is not kept.
	require.NoError(t, r.st.ReplaceRun(ctx, store.Run{ID: run.ID, Acc: run.Acc, Owner: run.Owner, Reminder: run.Reminder,
		At: run.At, State: store.RunRinging, Rings: 1, Await: true}, store.RunHeard, 1))
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: items[0].ID, State: contract.ResultAnswered,
		Device: "Alice's watch"}))
	assert.Empty(t, r.run(t, items[0]).ByDevice)
}

// A late answer, after the run went unheard (the hub reported missed, then the person called back), still counts.
func TestALateAnswerCounts(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	_, err := r.s.Create(context.Background(), alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	first := r.take(t)[0]
	r.result(t, first, contract.ResultNoDevices)
	require.Equal(t, store.RunUnheard, r.run(t, first).State)
	r.result(t, first, contract.ResultAnswered)
	assert.Equal(t, store.RunHeard, r.run(t, first).State)
}

// The person declines: their call is snoozed for 10 minutes and rings again then, as a call of its own.
func TestDeclineSnoozes(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Oven"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	it := r.take(t)[0]
	r.clock.Advance(10 * time.Second)
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: it.ID, State: contract.ResultDeclined, Device: "iPhone"}))
	run := r.run(t, it)
	assert.Equal(t, store.RunSnoozed, run.State)
	assert.Equal(t, DefaultSnooze, run.Minutes)
	assert.Equal(t, "iPhone", run.ByDevice)

	got, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusScheduled, got.Status, "a snoozed one-off comes back")
	want := local(t, "2026-12-01 07:40").Add(10 * time.Second).UnixMilli()
	assert.Equal(t, want, got.SnoozedUntil)

	r.clock.Set(time.UnixMilli(want).Add(-time.Second))
	r.tick(t)
	assert.Empty(t, r.pending(t))
	r.clock.Set(time.UnixMilli(want))
	r.tick(t)
	items := r.take(t)
	require.Len(t, items, 1)
	assert.Equal(t, RingItemID(CallID(v.ID, want, alice.Sub), 1), items[0].ID, "the snooze rings as its own call")
	assert.True(t, r.run(t, items[0]).Snooze)
	got, err = r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusFinished, got.Status)
	assert.Zero(t, got.SnoozedUntil)
}

// A ring the hub could not deliver ends the run unheard, with the reason kept for the history and the tab; it does
// not ring again.
func TestUndeliveredEndsTheRunWithItsReason(t *testing.T) {
	for _, c := range []struct{ state, reason, want string }{
		{contract.ResultNoDevices, "", "no_devices"},
		{contract.ResultOff, "", "off"},
		{contract.ResultFailed, "", "failed"},
		{contract.ResultExpired, "", "expired"},
		{contract.ResultRefused, contract.RefusedPerson, "refused:person"}, // rate_limited is asked again: TestARateLimitedRingIsAskedAgain
		{contract.ResultRefused, "", "refused"},
	} {
		t.Run(c.want, func(t *testing.T) {
			r := newRig(t, "2026-12-01 07:00")
			ctx := context.Background()
			v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
			require.NoError(t, err)
			r.clock.Set(local(t, "2026-12-01 07:30"))
			r.tick(t)
			it := r.take(t)[0]
			require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: it.ID, State: c.state, Reason: c.reason}))
			run := r.run(t, it)
			assert.Equal(t, store.RunUnheard, run.State)
			assert.Equal(t, c.want, run.Reason)
			assert.False(t, run.Await)
			for range 12 {
				r.clock.Advance(time.Minute)
				r.tick(t)
			}
			assert.Empty(t, r.pending(t), "no ring again")
			h, err := r.s.History(ctx, alice, v.ID, 10)
			require.NoError(t, err)
			assert.Equal(t, c.want, h[0].Reason)
		})
	}
}

// Results that are not about the latest ring, or that come before the module recorded the ring, or of an item the
// module does not know.
func TestResultsOutOfOrder(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	first := r.take(t)[0]
	call := CallID(v.ID, t0.UnixMilli(), alice.Sub)

	// The result of a second ring before the module wrote it: the hub is asked to send it again.
	early := contract.NotifyResult{ID: RingItemID(call, 2), State: contract.ResultMissed}
	require.ErrorIs(t, r.s.Result(ctx, alice, early), ErrNotYet)
	r.result(t, first, contract.ResultMissed)
	r.clock.Set(t0.Add(ReRing))
	r.tick(t)
	second := r.take(t)
	require.Len(t, second, 1)
	assert.Equal(t, early.ID, second[0].ID)

	// A missed of the first ring again changes nothing; nor do results of items nobody made.
	r.result(t, first, contract.ResultMissed)
	run := r.run(t, second[0])
	assert.Equal(t, 2, run.Rings)
	assert.True(t, run.Await)
	for _, id := range []string{"ring:rem_nobody:1:per_alice:1", "link:abc:per_alice", "conformance-unknown-item", ""} {
		require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: id, State: contract.ResultMissed}), id)
	}
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: second[0].ID, State: contract.ResultDelivered}),
		"an alert's state on a call changes nothing")
	assert.Equal(t, run, r.run(t, second[0]))
}

// The hub never reports a ring (it was down for long): the run ends unheard once the wait is over, and rings no
// more.
func TestNoResultEndsTheRun(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	it := r.take(t)[0]
	r.clock.Set(t0.Add(ResultWait - time.Second))
	r.tick(t)
	assert.Equal(t, store.RunRinging, r.run(t, it).State, "still waiting")
	r.clock.Set(t0.Add(ResultWait))
	r.tick(t)
	run := r.run(t, it)
	assert.Equal(t, store.RunUnheard, run.State)
	assert.Equal(t, ReasonNoResult, run.Reason)
	assert.Empty(t, r.pending(t))
}

// A crash between writing a ring and recording it: the next tick asks for the same ring, which is the same item.
func TestARingWrittenTwiceIsOneItem(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	items := r.pending(t)
	require.Len(t, items, 1)
	run := r.run(t, items[0])
	before := run
	before.Rings, before.Await, before.NextRing, before.T0 = 0, false, run.T0, 0
	require.NoError(t, r.st.ReplaceRun(ctx, before, run.State, run.Rings)) // as if the run's write was lost
	r.clock.Advance(6 * time.Second)                                       // past the flood guard's duplicate window
	r.tick(t)
	again := r.pending(t)
	require.Len(t, again, 1)
	assert.Equal(t, items[0], again[0], "the first write stays")
	assert.Equal(t, 1, r.run(t, again[0]).Rings)
}

func TestCatchUpAfterARestart(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Daily"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30"}})
	require.NoError(t, err)
	once, err := r.s.Create(ctx, alice, Input{Title: ptr("Soon"), Schedule: onceAt(t, "2026-12-03 07:25")})
	require.NoError(t, err)

	// The worker was down from before 1 Dec 07:30 until 3 Dec 07:35.
	r.clock.Set(local(t, "2026-12-03 07:35"))
	for range 5 {
		r.tick(t)
	}
	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	var states []string
	for _, x := range h {
		states = append(states, time.UnixMilli(x.At).In(time.UTC).Format("02 15:04")+" "+x.State)
	}
	assert.Equal(t, []string{"03 06:30 ringing", "02 06:30 missed", "01 06:30 missed"}, states,
		"runs missed by more than 10 min are recorded, the one 5 min ago rings")
	h, err = r.s.History(ctx, alice, once.ID, 10)
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.Equal(t, store.RunRinging, h[0].State, "10 minutes late still rings")
	assert.Len(t, r.pending(t), 2)
}

func TestAStaleRingIsNotRung(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	t0 := local(t, "2026-12-01 07:30")
	r.clock.Set(t0)
	r.tick(t)
	it := r.take(t)[0]
	r.clock.Set(t0.Add(RingFor))
	r.result(t, it, contract.ResultMissed)
	r.clock.Set(local(t, "2026-12-01 09:00")) // the worker was away during the escalation
	r.tick(t)
	assert.Empty(t, r.pending(t), "a ring more than 10 minutes late is not asked for")
	h, err := r.s.History(ctx, alice, "", 10)
	require.NoError(t, err)
	assert.Equal(t, store.RunUnheard, h[0].State)
}

// The flood guard: at most 12 rings per person in 10 minutes, whatever the reminders; the rings held back count,
// so a run still ends.
func TestTheFloodGuard(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	for range 4 {
		_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
		require.NoError(t, err)
	}
	t0 := local(t, "2026-12-01 07:30")
	pending := map[time.Duration][]contract.OutboxItem{}
	asked := 0
	for s := time.Duration(0); s <= 15*time.Minute; s += time.Second {
		r.clock.Set(t0.Add(s))
		for _, it := range pending[s] {
			r.result(t, it, contract.ResultMissed)
		}
		r.tick(t)
		items := r.take(t)
		if s < personWindow {
			asked += len(items)
		}
		pending[s+RingFor] = items
	}
	assert.Equal(t, personCap, asked, "4 runs × 5 rings, cut to the person's 12 in 10 minutes")
	runs, err := r.st.Runs(ctx, alice.Acc, idsOf(t, r, alice), 100)
	require.NoError(t, err)
	require.Len(t, runs, 4)
	for _, run := range runs {
		assert.Equal(t, store.RunUnheard, run.State, run.ID)
		assert.Equal(t, MaxRings, run.Rings, "a held ring is asked again later, not lost or counted as unanswered")
		assert.Empty(t, run.Reason)
	}

	g := newGuard()
	ok := func(acc, author, person, reminder string, at time.Time) bool {
		yes, _ := g.ring(acc, author, person, reminder, at)
		return yes
	}
	assert.True(t, ok("a", "p", "p", "r", t0))
	yes, retry := g.ring("a", "p", "p", "r", t0.Add(4*time.Second))
	assert.False(t, yes, "the same reminder again within 5 s")
	assert.Equal(t, t0.Add(duplicateWithin), retry, "asks again when the 5 s are over")
	assert.True(t, ok("a", "p", "p", "r2", t0.Add(4*time.Second)), "another reminder")
	assert.True(t, ok("a", "q", "q", "r", t0.Add(4*time.Second)), "another person")
	assert.True(t, ok("b", "p", "p", "r", t0.Add(4*time.Second)), "the same person id in another account")
	assert.True(t, ok("a", "p", "p", "r", t0.Add(6*time.Second)))

	// Rings from others: at most othersCap of a person's personCap, at most authorShare of them one author's; the
	// person's own reminders have the rest, and nobody else can take it.
	g = newGuard()
	for i := range authorShare {
		require.True(t, ok("a", "sam", "bella", "s"+strconv.Itoa(i), t0))
	}
	yes, retry = g.ring("a", "sam", "bella", "sx", t0.Add(time.Minute))
	assert.False(t, yes, "Sam's share of Bella is used up")
	assert.Equal(t, t0.Add(personWindow), retry, "until the first of them leaves the window")
	for i := range othersCap - authorShare {
		require.True(t, ok("a", "alice", "bella", "a"+strconv.Itoa(i), t0), "another author has the rest of the others' share")
	}
	assert.False(t, ok("a", "carol", "bella", "c", t0), "the others' share of Bella is used up")
	for i := range personCap - othersCap {
		require.True(t, ok("a", "bella", "bella", "own"+strconv.Itoa(i), t0), "Bella's own have the rest")
	}
	assert.False(t, ok("a", "bella", "bella", "own_more", t0), "never more than the hub's 12 for a person")

	// An author: authorCap rings of their reminders for others in the window; another author is not held.
	g = newGuard()
	for i := range authorCap {
		require.True(t, ok("a", "sam", "p"+strconv.Itoa(i), "r", t0))
	}
	assert.False(t, ok("a", "sam", "p_new", "r", t0), "Sam's share is used up")
	assert.True(t, ok("a", "alice", "p_new", "r", t0), "another author of the family is not held")
	assert.True(t, ok("a", "p_new2", "p_new2", "r", t0), "nor anyone's own reminder")
	assert.True(t, ok("a", "sam", "p_new", "r", t0.Add(personWindow)), "the window moves on")
}

func idsOf(t *testing.T, r *rig, c Caller) []string {
	t.Helper()
	l, err := r.s.List(context.Background(), c)
	require.NoError(t, err)
	var ids []string
	for _, v := range l.Items {
		ids = append(ids, v.ID)
	}
	return ids
}

func TestActions(t *testing.T) {
	r := newRig(t, "2026-11-30 06:00") // a Monday
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("School"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR", Time: "07:30"}})
	require.NoError(t, err)
	assert.Equal(t, "Every weekday", v.Repeat)
	assert.Equal(t, []int64{local(t, "2026-11-30 07:30").UnixMilli(), local(t, "2026-12-01 07:30").UnixMilli(),
		local(t, "2026-12-02 07:30").UnixMilli()}, v.Next)

	v, err = r.s.Action(ctx, alice, v.ID, "done", 0)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-12-01 07:30").UnixMilli(), v.Next[0], "done skips the next run of a repeat")
	assert.Equal(t, store.StatusScheduled, v.Status)

	v, err = r.s.Action(ctx, alice, v.ID, "pause", 0)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, v.Status)
	assert.Empty(t, v.Next)
	_, err = r.s.Action(ctx, alice, v.ID, "snooze", 5)
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 409, e.Status)

	r.clock.Set(local(t, "2026-12-02 09:00"))
	v, err = r.s.Action(ctx, alice, v.ID, "resume", 0)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-12-03 07:30").UnixMilli(), v.Next[0], "a resumed reminder does not catch up")

	v, err = r.s.Action(ctx, alice, v.ID, "snooze", 0)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-12-02 09:10").UnixMilli(), v.SnoozedUntil)
	_, err = r.s.Action(ctx, alice, v.ID, "snooze", MaxSnooze+1)
	require.ErrorAs(t, err, &e)

	before := v.Version
	v, err = r.s.Update(ctx, alice, v.ID, Input{Title: ptr("School run"), Version: ptr(before)})
	require.NoError(t, err)
	assert.Equal(t, "School run", v.Title)
	_, err = r.s.Update(ctx, alice, v.ID, Input{Title: ptr("stale"), Version: ptr(before)})
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 409, e.Status)

	v, err = r.s.Update(ctx, alice, v.ID, Input{Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=SA", Time: "10:00"}})
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-12-05 10:00").UnixMilli(), v.Next[0])
	assert.Zero(t, v.SnoozedUntil, "a new schedule drops the snooze")

	ver, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	require.NoError(t, r.s.Delete(ctx, alice, v.ID))
	ver2, err := r.s.Version(ctx, alice)
	require.NoError(t, err)
	assert.Greater(t, ver2, ver)
	_, err = r.s.Get(ctx, alice, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// Done while it rings ends the call: its ring still waiting in the outbox goes back, the following runs stay.
func TestDoneWhileRingingEndsTheCall(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Daily"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30"}})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	items := r.pending(t)
	require.Len(t, items, 1)
	v, err = r.s.Action(ctx, alice, v.ID, "done", 0)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2026-12-02 07:30").UnixMilli(), v.Next[0], "the following run stays")
	assert.Equal(t, store.RunEnded, r.run(t, items[0]).State)
	assert.Empty(t, r.pending(t), "the waiting ring went back")
	r.result(t, items[0], contract.ResultMissed) // a ring the hub had taken already
	assert.Equal(t, store.RunEnded, r.run(t, items[0]).State)
	r.clock.Advance(3 * time.Minute)
	r.tick(t)
	assert.Empty(t, r.pending(t), "no ring again")
}

func TestAlertNone(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("quiet"), Alert: ptr(AlertNone), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	assert.Empty(t, r.pending(t))
	h, err := r.s.History(ctx, alice, "", 10)
	require.NoError(t, err)
	assert.Equal(t, store.RunSilent, h[0].State)
}

func TestPurge(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, v.ID, "done", 0)
	require.NoError(t, err)
	r.clock.Advance(29 * 24 * time.Hour)
	require.NoError(t, r.s.Purge(ctx))
	_, err = r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err, "kept for 30 days")
	r.clock.Advance(2 * 24 * time.Hour)
	require.NoError(t, r.s.Purge(ctx))
	_, err = r.s.Get(ctx, alice, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestClip(t *testing.T) {
	assert.Equal(t, "ab", clip("abc", 2))
	assert.Equal(t, "a", clip("aя", 2), "never half a rune")
	assert.Equal(t, "aя", clip("aя", 3))
	assert.Equal(t, "aя", clipChars("aя", 2))
	assert.Equal(t, "a…", clipChars("aяb", 2))
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// The 500-reminder bound holds under parallel requests: they are counted and written one at a time per account.
func TestTheBoundHoldsUnderConcurrency(t *testing.T) {
	r := newRig(t, "2026-11-28 10:00")
	ctx := context.Background()
	for range MaxReminders - 2 {
		_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-11-29 10:00")})
		require.NoError(t, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Go(func() {
			_, err := r.s.Create(ctx, alice, Input{Title: ptr("y"), Schedule: onceAt(t, "2026-11-29 10:00")})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	refused := 0
	for err := range errs {
		var e *Error
		if errors.As(err, &e) && e.Code == "too_many" {
			refused++
			continue
		}
		require.NoError(t, err)
	}
	assert.Equal(t, 14, refused)
	n, err := r.st.CountReminders(ctx, alice.Acc, alice.Sub)
	require.NoError(t, err)
	assert.Equal(t, MaxReminders, n)
}
