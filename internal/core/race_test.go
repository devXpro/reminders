package core

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/reminders/internal/store"
)

// A pause that lands while the worker starts a run: the worker read the reminder as due, the person paused it, then
// the worker wrote its runs. Nothing may ring.
func TestAPauseDuringARunsStartDoesNotRing(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Medicine"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-01 07:30"))
	due, err := r.st.DueReminders(ctx, r.clock.Now().UnixMilli(), batch)
	require.NoError(t, err)
	require.Len(t, due, 1)

	_, err = r.s.Action(ctx, alice, v.ID, "pause", 0)
	require.NoError(t, err)
	require.NoError(t, r.s.start(ctx, due[0]), "the worker's round, on what it read before the pause")
	r.tick(t)
	assert.Empty(t, r.pending(t), "nothing rings")
	runs, err := r.st.Runs(ctx, alice.Acc, []string{v.ID}, 10)
	require.NoError(t, err)
	assert.Empty(t, runs, "the runs written from the stale read are gone")

	// A run left ringing by a round that crashed before it moved the reminder on ends at its ring.
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: CallID(v.ID, due[0].Due, alice.Sub), Acc: alice.Acc,
		Owner: alice.Sub, Reminder: v.ID, At: due[0].Due, State: store.RunRinging, NextRing: r.clock.Now().UnixMilli(),
		Created: r.clock.Now().UnixMilli()}))
	r.tick(t)
	assert.Empty(t, r.pending(t), "a paused reminder's run does not ring")
	run, err := r.st.Run(ctx, CallID(v.ID, due[0].Due, alice.Sub))
	require.NoError(t, err)
	assert.Equal(t, store.RunEnded, run.State)
}

// A family deleted while its requests run: no request in flight gives it a new key, and what they wrote after the
// delete is swept.
func TestAFamilyDeletedDuringRequestsLeavesNothing(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-01 08:00")})
	require.NoError(t, err)
	require.NoError(t, r.s.DeleteAccount(ctx, alice.Acc))

	// Requests that were in flight.
	require.ErrorIs(t, r.s.See(ctx, carol, "Carol"), ErrGone, "no new key for a deleted family")
	_, err = r.s.Create(ctx, alice, Input{Title: ptr("y"), Schedule: onceAt(t, "2026-12-01 08:00")})
	require.ErrorIs(t, err, ErrGone)
	_, err = r.st.Account(ctx, alice.Acc)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = r.st.Bump(ctx, alice.Acc, bob.Sub) // a list version moved by a round that read the family before
	require.NoError(t, err)
	require.NoError(t, r.st.InsertRun(ctx, store.Run{ID: "hub:rem_late:1:per_bob", Acc: alice.Acc, Owner: bob.Sub,
		Reminder: "rem_late", State: store.RunRinging}))

	require.NoError(t, r.s.Sweep(ctx))
	_, err = r.st.Person(ctx, alice.Acc, bob.Sub)
	require.ErrorIs(t, err, store.ErrNotFound, "swept")
	_, err = r.st.Run(ctx, "hub:rem_late:1:per_bob")
	require.ErrorIs(t, err, store.ErrNotFound, "swept")
	_, err = r.st.Person(ctx, eve.Acc, eve.Sub)
	require.NoError(t, err, "another family stays")

	// Past GraveFor the family is forgotten: a family of that id would be a new one.
	r.clock.Advance(GraveFor + time.Second)
	require.NoError(t, r.s.Sweep(ctx))
	require.NoError(t, r.s.See(ctx, carol, "Carol"))
}

// A person deleted while the worker rings: a run written for them after the delete does not stay in the others'
// history.
func TestAPersonDeletedDuringARoundLeavesNoRun(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Recipients: &[]string{alice.Sub, bob.Sub},
		Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)
	require.NoError(t, r.s.DeletePerson(ctx, alice.Acc, bob.Sub))
	late := store.Run{ID: CallID(v.ID, local(t, "2026-12-01 07:30").UnixMilli(), bob.Sub), Acc: alice.Acc,
		Owner: bob.Sub, Reminder: v.ID, State: store.RunRinging}
	require.NoError(t, r.st.InsertRun(ctx, late))
	require.NoError(t, r.st.SeePerson(ctx, alice.Acc, bob.Sub, []byte("sealed"), 1)) // a request of theirs in flight

	require.NoError(t, r.s.Sweep(ctx))
	h, err := r.s.History(ctx, alice, v.ID, 10)
	require.NoError(t, err)
	assert.Empty(t, h)
	people, err := r.s.People(ctx, alice)
	require.NoError(t, err)
	for _, p := range people {
		assert.NotEqual(t, bob.Sub, p.ID, "no longer a known person")
	}
}
