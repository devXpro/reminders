package core

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// A name never stands in for an id: someone named like another person's id does not take their reminders.
func TestANameNeverStandsInForAnID(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	require.NoError(t, r.s.See(ctx, carol, bob.Sub)) // Carol calls herself by Bob's id
	ids, err := r.s.Resolve(ctx, alice, []string{bob.Sub})
	require.NoError(t, err)
	assert.Equal(t, []string{bob.Sub}, ids)
	ids, err = r.s.Resolve(ctx, alice, []string{carol.Sub})
	require.NoError(t, err)
	assert.Equal(t, []string{carol.Sub}, ids)
}

// One family whose key no longer opens does not stall the others: its outbox items are dropped and its runs end,
// while another family's are served.
func TestABrokenKeyDoesNotStallOthers(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	for _, c := range []Caller{alice, eve} {
		_, err := r.s.Create(ctx, c, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
		require.NoError(t, err)
	}
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	require.Len(t, r.pending(t), 2)

	// Alice's family key is now wrapped with another KEK: it does not open.
	wrapped, err := vault.Wrap(vault.NewDataKey(), vault.NewDataKey(), alice.Acc)
	require.NoError(t, err)
	waiting, err := r.st.Items(ctx, 10)
	require.NoError(t, err)
	require.NoError(t, r.st.DeleteAccount(ctx, alice.Acc))
	require.NoError(t, r.st.CreateAccount(ctx, store.Account{ID: alice.Acc, Wrapped: wrapped}))
	for _, it := range waiting {
		require.NoError(t, r.st.AddItem(ctx, it)) // the outbox as it was
	}
	_, err = r.s.Create(ctx, alice, Input{Title: ptr("y"), Schedule: onceAt(t, "2026-12-01 08:00")})
	require.Error(t, err)

	items := r.pending(t)
	require.Len(t, items, 1, "the other family's ring is served, the broken one's held back")
	assert.Equal(t, eve.Acc, items[0].Account)
	all, err := r.st.Items(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, all, 2, "fails closed: the broken family's ring stays in the outbox for a KEK that opens it")

	// A run of an account without a key ends at its ring instead of failing every round.
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: "hub:rem_x:1:per_alice", Acc: alice.Acc, Owner: alice.Sub,
		Reminder: "rem_aaaaaaaaaaaaaaaa", State: store.RunRinging, NextRing: r.clock.Now().UnixMilli()}))
	require.NoError(t, r.st.DeleteAccount(ctx, alice.Acc))
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: "hub:rem_y:1:per_alice", Acc: alice.Acc, Owner: alice.Sub,
		Reminder: "rem_aaaaaaaaaaaaaaab", State: store.RunRinging, NextRing: r.clock.Now().UnixMilli()}))
	r.tick(t)
	run, err := r.st.Run(ctx, "hub:rem_y:1:per_alice")
	require.NoError(t, err)
	assert.Equal(t, store.RunEnded, run.State)
}

// A person who keeps declining is not rung every 10 minutes forever: MaxDeclines declines in a row snooze the call,
// the next one ends it until the reminder's next run. A snooze by hand starts the count again.
func TestDeclinesInARowEnd(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Stretch"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	declined := 0
	for range 90 { // minutes
		r.tick(t)
		for _, it := range r.take(t) {
			r.result(t, it, contract.ResultDeclined)
			declined++
		}
		r.clock.Advance(time.Minute)
	}
	assert.Equal(t, MaxDeclines+1, declined, "the first call and its snoozes")
	runs, err := r.st.Runs(ctx, alice.Acc, []string{v.ID}, 10)
	require.NoError(t, err)
	require.Len(t, runs, MaxDeclines+1)
	assert.Equal(t, store.RunDeclined, runs[0].State, "the latest")
	for _, run := range runs[1:] {
		assert.Equal(t, store.RunSnoozed, run.State)
	}
	got, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusFinished, got.Status, "the one-off is over")
	doc := r.tab(t, alice, "en")
	assert.Equal(t, "You declined", row(t, doc, SectionRecent, v.ID).Subtitle)
}

// The Edit form offers every person a reminder is for, also in a family of more people than the form's 20 options,
// and saving it keeps them.
func TestEditKeepsRecipientsPastTheOptions(t *testing.T) {
	m := moduleManifest(t)
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	require.NoError(t, r.s.See(ctx, alice, "Alice"))
	var late []string
	for i := range 24 {
		r.clock.Advance(time.Second)
		p := Caller{Acc: alice.Acc, Sub: "per_member" + string(rune('a'+i))}
		require.NoError(t, r.s.See(ctx, p, "Member "+string(rune('A'+i))))
		if i >= 19 {
			late = append(late, p.Sub)
		}
	}
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Team"), Recipients: &late, Schedule: onceAt(t, "2026-12-02 10:00")})
	require.NoError(t, err)
	opener := editOpener(v.ID)
	st, err := r.s.Form(ctx, alice, "en", FormEditReminder, opener)
	require.NoError(t, err)
	_, err = contract.ParseFormState(hubJSON(t, st), m.Forms[FormEditReminder])
	require.NoError(t, err)
	require.Equal(t, strings.Join(late, ","), st.Values[FieldFor], "every recipient is offered and picked")

	values := maps.Clone(st.Values)
	values[FieldTitle] = "Team meeting"
	_, err = post(r, alice, "en", FormEditReminder, opener, values)
	require.NoError(t, err)
	got, err := r.s.Get(ctx, alice, v.ID)
	require.NoError(t, err)
	assert.Equal(t, "Team meeting", got.Title)
	assert.Equal(t, late, got.Recipients, "nobody was lost")
}

// An emoji the hub would refuse does not cost the assistant the reminder: it is made, or changed, without it.
func TestABadEmojiIsDroppedNotFatal(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	keycap := "1" + string(rune(0xFE0F)) + string(rune(0x20E3))
	family := string([]rune{0x1F468, 0x200D, 0x1F469, 0x200D, 0x1F467, 0x200D, 0x1F466})
	for _, e := range []string{keycap, family, string(rune(0x202E)), "ab"} {
		v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Emoji: &e, Schedule: onceAt(t, "2026-12-01 08:00")})
		require.NoError(t, err)
		assert.Empty(t, v.Emoji)
		v, err = r.s.Update(ctx, alice, v.ID, Input{Emoji: ptr(string(rune(0x1F392)))})
		require.NoError(t, err)
		require.Equal(t, string(rune(0x1F392)), v.Emoji)
		v, err = r.s.Update(ctx, alice, v.ID, Input{Emoji: &e})
		require.NoError(t, err)
		assert.Empty(t, v.Emoji)
	}
}

// Making a reminder list-only stops its call that rings now; a run that slipped through ends at its ring.
func TestListOnlyStopsARingingCall(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: daily("07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	require.Len(t, r.take(t), 1)
	_, err = r.s.Update(ctx, alice, v.ID, Input{Alert: ptr(AlertNone)})
	require.NoError(t, err)
	runs, err := r.st.Runs(ctx, alice.Acc, []string{v.ID}, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, store.RunEnded, runs[0].State)

	// A ringing run whose reminder is list-only (written before the change was seen) does not ring again.
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: "hub:" + v.ID + ":1:per_alice", Acc: alice.Acc, Owner: alice.Sub,
		Reminder: v.ID, At: r.clock.Now().UnixMilli(), State: store.RunRinging, NextRing: r.clock.Now().UnixMilli()}))
	r.tick(t)
	assert.Empty(t, r.pending(t))
}

// At a handover of the worker's lease, the runs another worker recorded for the same occurrence stay.
func TestAHandoverKeepsTheOtherWorkersRuns(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	due, err := r.st.DueReminders(ctx, r.clock.Now().UnixMilli(), batch)
	require.NoError(t, err)
	require.Len(t, due, 1)
	stale := due[0]
	r.tick(t) // the other worker records the occurrence and moves the reminder on
	require.NoError(t, r.s.start(ctx, stale), "this worker's round, on what it read before")
	runs, err := r.st.Runs(ctx, alice.Acc, []string{v.ID}, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1, "the other worker's run stays")
	assert.Equal(t, store.RunRinging, runs[0].State)
}
