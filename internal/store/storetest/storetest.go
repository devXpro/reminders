// Package storetest is the behaviour every Store must have, run against the memory store in unit tests and
// against Mongo in the integration tests.
package storetest

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// Run runs the suite; open returns a fresh, empty store.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	t.Run("accounts", func(t *testing.T) { accounts(t, open(t)) })
	t.Run("people are apart", func(t *testing.T) { apart(t, open(t)) })
	t.Run("person delete", func(t *testing.T) { personDelete(t, open(t)) })
	t.Run("shared reminders", func(t *testing.T) { shared(t, open(t)) })
	t.Run("known people", func(t *testing.T) { known(t, open(t)) })
	t.Run("conditional writes", func(t *testing.T) { conditional(t, open(t)) })
	t.Run("due and purge", func(t *testing.T) { due(t, open(t)) })
	t.Run("lease", func(t *testing.T) { leases(t, open(t)) })
	t.Run("outbox", func(t *testing.T) { outbox(t, open(t)) })
	t.Run("fair order", func(t *testing.T) { fairOrder(t, open(t)) })
	t.Run("graves", func(t *testing.T) { graves(t, open(t)) })
	t.Run("usage", func(t *testing.T) { usage(t, open(t)) })
}

// usage: the bytes of each account's records, and of the records that are no account's (leases, graves).
func usage(t *testing.T, s store.Store) {
	ctx := context.Background()
	u, err := s.Usage(ctx)
	require.NoError(t, err)
	assert.Empty(t, u.Accounts)
	assert.Zero(t, u.Shared)

	require.NoError(t, s.CreateAccount(ctx, store.Account{ID: "acc_a", Wrapped: make([]byte, 40)}))
	require.NoError(t, s.CreateAccount(ctx, store.Account{ID: "acc_b", Wrapped: make([]byte, 40)}))
	before, err := s.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, before.Accounts["acc_a"], before.Accounts["acc_b"], "two alike accounts weigh alike")
	assert.Positive(t, before.Accounts["acc_a"])

	big := rem("rem_a", "acc_a", "per_a")
	big.Title = make([]byte, 1000)
	require.NoError(t, s.InsertReminder(ctx, big))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_a:1", Acc: "acc_a", Owner: "per_a", Reminder: "rem_a", State: store.RunHeard}))
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "ring:rem_a:1", Acc: "acc_a", Person: "per_a", Run: "hub:rem_a:1", Body: make([]byte, 500)}))
	require.NoError(t, s.SeePerson(ctx, "acc_a", "per_a", []byte("sealed"), 1))
	u, err = s.Usage(ctx)
	require.NoError(t, err)
	assert.Greater(t, u.Accounts["acc_a"]-before.Accounts["acc_a"], int64(1500), "the reminder, its run and ring, the person")
	assert.Equal(t, before.Accounts["acc_b"], u.Accounts["acc_b"], "another account's records do not count")
	assert.Zero(t, u.Shared)

	ok, err := s.Lease(ctx, "worker", "h1", 1, 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.Bury(ctx, "acc_c", "", 1, 2_000_000_000_000))
	u, err = s.Usage(ctx)
	require.NoError(t, err)
	assert.Positive(t, u.Shared, "the lease and the grave are no account's")
	assert.NotContains(t, u.Accounts, "acc_c", "a grave is not an account")

	require.NoError(t, s.DeleteAccount(ctx, "acc_a"))
	u, err = s.Usage(ctx)
	require.NoError(t, err)
	assert.NotContains(t, u.Accounts, "acc_a")
	assert.Equal(t, before.Accounts["acc_b"], u.Accounts["acc_b"])
}

func rem(id, acc, owner string) store.Reminder {
	return store.Reminder{ID: id, Acc: acc, Owner: owner, Recipients: []string{owner}, Title: []byte("sealed " + id), Status: store.StatusScheduled,
		Schedule: schedule.Schedule{Zone: "Europe/Warsaw", Once: 2_000_000_000_000}, Alert: "call", Next: []int64{2_000_000_000_000},
		Due: 2_000_000_000_000, Created: 1, Version: 1}
}

func accounts(t *testing.T, s store.Store) {
	ctx := context.Background()
	_, err := s.Account(ctx, "acc_a")
	require.ErrorIs(t, err, store.ErrNotFound)
	require.NoError(t, s.CreateAccount(ctx, store.Account{ID: "acc_a", Wrapped: []byte{1, 2}, Created: 5}))
	require.ErrorIs(t, s.CreateAccount(ctx, store.Account{ID: "acc_a", Wrapped: []byte{3}}), store.ErrConflict)
	a, err := s.Account(ctx, "acc_a")
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2}, a.Wrapped)

	require.NoError(t, s.CreateAccount(ctx, store.Account{ID: "acc_b", Wrapped: []byte{9}}))
	require.NoError(t, s.InsertReminder(ctx, rem("rem_a", "acc_a", "per_a")))
	require.NoError(t, s.InsertReminder(ctx, rem("rem_b", "acc_b", "per_b")))
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "ring:rem_a:1:per_a:1", Acc: "acc_a", Person: "per_a", Reminder: "rem_a", Body: []byte{1}}))
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "link:b", Acc: "acc_b", Person: "per_b", Body: []byte{2}}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_a:1", Acc: "acc_a", Owner: "per_a", Reminder: "rem_a", State: store.RunHeard}))
	_, err = s.Bump(ctx, "acc_a", "per_a")
	require.NoError(t, err)

	require.NoError(t, s.DeleteAccount(ctx, "acc_a"))
	require.NoError(t, s.DeleteAccount(ctx, "acc_a"), "a second delete is fine")
	_, err = s.Account(ctx, "acc_a")
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.Reminder(ctx, "acc_a", "per_a", "rem_a")
	require.ErrorIs(t, err, store.ErrNotFound)
	items, err := s.Items(ctx, 10)
	require.NoError(t, err)
	require.Len(t, items, 1, "the account's waiting items go")
	assert.Equal(t, "link:b", items[0].ID)
	_, err = s.Run(ctx, "hub:rem_a:1")
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.Person(ctx, "acc_a", "per_a")
	require.ErrorIs(t, err, store.ErrNotFound)

	_, err = s.Reminder(ctx, "acc_b", "per_b", "rem_b")
	require.NoError(t, err, "another account stays")
	_, err = s.Account(ctx, "acc_b")
	require.NoError(t, err)
}

func personDelete(t *testing.T, s store.Store) {
	ctx := context.Background()
	// per_a in acc_a goes; per_b of the same account and per_a of another account stay.
	for _, p := range [][2]string{{"acc_a", "per_a"}, {"acc_a", "per_b"}, {"acc_b", "per_a"}} {
		acc, sub := p[0], p[1]
		id := "rem_" + acc + "_" + sub
		require.NoError(t, s.InsertReminder(ctx, rem(id, acc, sub)))
		require.NoError(t, s.AddItem(ctx, store.Item{ID: "ring:" + id + ":1:1", Acc: acc, Person: sub, Reminder: id,
			Run: "hub:" + id + ":1", Body: []byte{1}}))
		require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:" + id + ":1", Acc: acc, Owner: sub, Reminder: id,
			State: store.RunRinging, NextRing: 1}))
		require.NoError(t, s.SetZone(ctx, acc, sub, "Europe/Warsaw"))
	}
	require.NoError(t, s.SeePerson(ctx, "acc_a", "per_a", []byte("sealed name"), 5))
	// Written after the delete's time: stays.
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "link:late", Acc: "acc_b", Person: "per_late", Created: 20, Body: []byte{1}}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:late", Acc: "acc_b", Owner: "per_late", State: store.RunHeard, Created: 20}))
	require.NoError(t, s.SeePerson(ctx, "acc_b", "per_late", []byte("sealed name"), 20))
	require.NoError(t, s.DeletePerson(ctx, "acc_b", "per_late", 10))
	_, err := s.Run(ctx, "hub:late")
	require.NoError(t, err, "a run written after the delete's time stays")
	_, err = s.Person(ctx, "acc_b", "per_late")
	require.NoError(t, err, "a person seen after it stays")
	require.NoError(t, s.DeletePerson(ctx, "acc_b", "per_late", 30))
	require.NoError(t, s.AckItems(ctx, []string{"link:late"}))
	_, err = s.Person(ctx, "acc_b", "per_late")
	require.ErrorIs(t, err, store.ErrNotFound)

	require.NoError(t, s.DeletePerson(ctx, "acc_a", "per_a", 10))
	require.NoError(t, s.DeletePerson(ctx, "acc_a", "per_a", 10), "a second delete is fine")
	require.NoError(t, s.DeletePerson(ctx, "acc_x", "per_x", 10), "so is one of nobody")

	_, err = s.Reminder(ctx, "acc_a", "per_a", "rem_acc_a_per_a")
	require.NoError(t, err, "reminders are the core's to take apart (it knows the other recipients)")
	items, err := s.Items(ctx, 10)
	require.NoError(t, err)
	var waiting []string
	for _, it := range items {
		waiting = append(waiting, it.ID)
	}
	assert.Equal(t, []string{"ring:rem_acc_a_per_b:1:1", "ring:rem_acc_b_per_a:1:1"}, waiting, "only the person's items go")
	_, err = s.Run(ctx, "hub:rem_acc_a_per_a:1")
	require.ErrorIs(t, err, store.ErrNotFound)
	runs, err := s.Runs(ctx, "acc_a", []string{"rem_acc_a_per_a"}, 10)
	require.NoError(t, err)
	assert.Empty(t, runs)
	_, err = s.Person(ctx, "acc_a", "per_a")
	require.ErrorIs(t, err, store.ErrNotFound)
	people, err := s.People(ctx, "acc_a")
	require.NoError(t, err)
	assert.Empty(t, people, "no longer a known person")

	rings, err := s.DueRings(ctx, 10, 10)
	require.NoError(t, err)
	var left []string
	for _, r := range rings {
		left = append(left, r.ID)
	}
	assert.ElementsMatch(t, []string{"hub:rem_acc_a_per_b:1", "hub:rem_acc_b_per_a:1"}, left, "the others still ring")
	for _, p := range [][2]string{{"acc_a", "per_b"}, {"acc_b", "per_a"}} {
		acc, sub := p[0], p[1]
		_, err := s.Reminder(ctx, acc, sub, "rem_"+acc+"_"+sub)
		require.NoError(t, err, p)
		_, err = s.Person(ctx, acc, sub)
		require.NoError(t, err, p)
	}
}

func apart(t *testing.T, s store.Store) {
	ctx := context.Background()
	require.NoError(t, s.InsertReminder(ctx, rem("rem_1", "acc_a", "per_a")))
	require.NoError(t, s.InsertReminder(ctx, rem("rem_2", "acc_a", "per_b")))
	require.ErrorIs(t, s.InsertReminder(ctx, rem("rem_1", "acc_a", "per_a")), store.ErrConflict)

	_, err := s.Reminder(ctx, "acc_a", "per_b", "rem_1")
	require.ErrorIs(t, err, store.ErrNotFound, "B does not see A's reminder by id")
	_, err = s.Reminder(ctx, "acc_x", "per_a", "rem_1")
	require.ErrorIs(t, err, store.ErrNotFound, "nor does another account")
	require.ErrorIs(t, s.DeleteReminder(ctx, "acc_a", "per_b", "rem_1"), store.ErrNotFound)
	other := rem("rem_1", "acc_x", "per_a")
	require.ErrorIs(t, s.ReplaceReminder(ctx, other, 1), store.ErrConflict, "another account cannot overwrite it")

	list, err := s.Reminders(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "rem_1", list[0].ID)

	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_1:1", Acc: "acc_a", Owner: "per_a", Reminder: "rem_1", At: 1}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_1:2", Acc: "acc_a", Owner: "per_a", Reminder: "rem_1", At: 2}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_2:1", Acc: "acc_a", Owner: "per_b", Reminder: "rem_2", At: 1}))
	runs, err := s.Runs(ctx, "acc_a", []string{"rem_1"}, 10)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	assert.Equal(t, "hub:rem_1:2", runs[0].ID, "newest first")
	runs, err = s.Runs(ctx, "acc_x", []string{"rem_1"}, 10)
	require.NoError(t, err)
	assert.Empty(t, runs, "another account sees no runs")
	runs, err = s.Runs(ctx, "acc_a", nil, 10)
	require.NoError(t, err)
	assert.Empty(t, runs, "no reminders, no runs")
	runs, err = s.Runs(ctx, "acc_a", []string{"rem_1", "rem_2"}, 2)
	require.NoError(t, err)
	assert.Len(t, runs, 2, "the limit")

	v1, err := s.Bump(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	v2, err := s.Bump(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	assert.Equal(t, v1+1, v2)
	require.NoError(t, s.SetZone(ctx, "acc_a", "per_a", "Europe/Kyiv"))
	p, err := s.Person(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	assert.Equal(t, "Europe/Kyiv", p.Zone)
	assert.Equal(t, v2, p.Version)
	_, err = s.Person(ctx, "acc_a", "per_b")
	require.ErrorIs(t, err, store.ErrNotFound)
}

func conditional(t *testing.T, s store.Store) {
	ctx := context.Background()
	r := rem("rem_1", "acc_a", "per_a")
	require.NoError(t, s.InsertReminder(ctx, r))
	r.Version = 2
	require.NoError(t, s.ReplaceReminder(ctx, r, 1))
	r.Version = 3
	require.ErrorIs(t, s.ReplaceReminder(ctx, r, 1), store.ErrConflict, "a stale version loses")
	got, err := s.Reminder(ctx, "acc_a", "per_a", "rem_1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), got.Version)

	run := store.Run{ID: "hub:rem_1:5", Acc: "acc_a", Owner: "per_a", Reminder: "rem_1", State: store.RunRinging, NextRing: 5}
	require.NoError(t, s.InsertRun(ctx, run))
	require.ErrorIs(t, s.InsertRun(ctx, run), store.ErrConflict)
	claimed := run
	claimed.Rings, claimed.Await = 1, true
	require.NoError(t, s.ReplaceRun(ctx, claimed, store.RunRinging, 0))
	require.ErrorIs(t, s.ReplaceRun(ctx, claimed, store.RunRinging, 0), store.ErrConflict, "the same ring is claimed once")
	got2, err := s.Run(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, got2.Rings)
	assert.True(t, got2.Await)
	ended := got2
	ended.State, ended.Await, ended.Reason, ended.ByDevice = store.RunUnheard, false, "no_devices", "iPhone"
	require.NoError(t, s.ReplaceRun(ctx, ended, store.RunRinging, 1))
	got3, err := s.Run(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, ended, got3)
}

// outbox: items are kept oldest first until acknowledged; a second write of an id changes nothing; a run that ends
// takes its waiting rings back; a deleted reminder takes its own.
func outbox(t *testing.T, s store.Store) {
	ctx := context.Background()
	items, err := s.Items(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, items)
	add := func(id string, created int64, run, reminder string) {
		t.Helper()
		require.NoError(t, s.AddItem(ctx, store.Item{ID: id, Acc: "acc_a", Person: "per_a", Reminder: reminder, Run: run,
			Created: created, Body: []byte(id)}))
	}
	add("c", 3, "hub:rem_1:1:per_a", "rem_1")
	add("a", 1, "", "")
	add("b", 3, "hub:rem_2:1:per_a", "rem_2")
	add("d", 4, "hub:rem_1:2:per_a", "rem_1")
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "a", Acc: "acc_a", Person: "per_a", Created: 9, Body: []byte("again")}),
		"a second write of an id is no error")
	ids := func() []string {
		t.Helper()
		items, err := s.Items(ctx, 10)
		require.NoError(t, err)
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	assert.Equal(t, []string{"b", "c", "d", "a"}, ids(), "the calls before the alerts, each oldest first, then by id")
	items, err = s.Items(ctx, 2)
	require.NoError(t, err)
	require.Len(t, items, 2, "the limit")
	items, err = s.Items(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, store.Item{ID: "a", Acc: "acc_a", Person: "per_a", Created: 1, Body: []byte("a")}, items[3], "the first write stays")

	require.NoError(t, s.AckItems(ctx, []string{"a", "nobody"}))
	require.NoError(t, s.AckItems(ctx, nil))
	assert.Equal(t, []string{"b", "c", "d"}, ids())
	require.NoError(t, s.DropRunItems(ctx, []string{"hub:rem_1:1:per_a", "hub:other"}))
	require.NoError(t, s.DropRunItems(ctx, nil))
	assert.Equal(t, []string{"b", "d"}, ids())
	require.NoError(t, s.DeleteRuns(ctx, "acc_x", "rem_1"))
	assert.Equal(t, []string{"b", "d"}, ids(), "another account's reminder of the same id takes nothing")
	require.NoError(t, s.DeleteRuns(ctx, "acc_a", "rem_1"))
	assert.Equal(t, []string{"b"}, ids())

	// Expired items go: rings by ringsBefore, alerts by alertsBefore.
	add("old-link", 5, "", "")
	add("new-link", 50, "", "")
	n, err := s.PurgeItems(ctx, 2, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"b", "new-link"}, ids(), "the ring of 3 is not before 2; the alert of 5 is older than 10")
	n, err = s.PurgeItems(ctx, 100, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"new-link"}, ids())
}

func due(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := rem("rem_a", "acc_a", "per_a")
	a.Due = 100
	b := rem("rem_b", "acc_b", "per_b")
	b.Due = 50
	c := rem("rem_c", "acc_a", "per_a")
	c.Due = 500
	p := rem("rem_p", "acc_a", "per_a")
	p.Due, p.Status = 10, store.StatusPaused
	z := rem("rem_z", "acc_a", "per_a")
	z.Due = 0
	f := rem("rem_f", "acc_a", "per_a")
	f.Status, f.Due, f.Finished = store.StatusFinished, 0, 10
	for _, r := range []store.Reminder{a, b, c, p, z, f} {
		require.NoError(t, s.InsertReminder(ctx, r))
	}
	list, err := s.DueReminders(ctx, 200, 10)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "rem_b", list[0].ID)
	assert.Equal(t, "rem_a", list[1].ID)
	list, err = s.DueReminders(ctx, 200, 1)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	n, err := s.PurgeReminders(ctx, 11)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, err = s.Reminder(ctx, "acc_a", "per_a", "rem_f")
	require.ErrorIs(t, err, store.ErrNotFound)

	for _, r := range []store.Run{
		{ID: "r1", Acc: "acc_a", Owner: "per_a", State: store.RunRinging, NextRing: 100, Created: 1},
		{ID: "r2", Acc: "acc_a", Owner: "per_a", State: store.RunRinging, NextRing: 300, Created: 1},
		{ID: "r3", Acc: "acc_a", Owner: "per_a", State: store.RunHeard, NextRing: 0, Created: 1},
		{ID: "r4", Acc: "acc_a", Owner: "per_a", State: store.RunUnheard, Created: 1000},
	} {
		require.NoError(t, s.InsertRun(ctx, r))
	}
	runs, err := s.DueRings(ctx, 200, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "r1", runs[0].ID)
	n, err = s.PurgeRuns(ctx, 500)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "only the old run that does not ring")
	require.NoError(t, s.DeleteRuns(ctx, "acc_a", "rem_none"))
}

func shared(t *testing.T, s store.Store) {
	ctx := context.Background()
	r := rem("rem_s", "acc_a", "per_a")
	r.Recipients = []string{"per_a", "per_b"}
	r.Snoozes = []store.Snooze{{Person: "per_b", Until: 77}}
	require.NoError(t, s.InsertReminder(ctx, r))
	require.NoError(t, s.InsertReminder(ctx, rem("rem_c", "acc_a", "per_c")))
	for _, p := range []string{"per_a", "per_b"} {
		got, err := s.Reminder(ctx, "acc_a", p, "rem_s")
		require.NoError(t, err, p)
		assert.Equal(t, []string{"per_a", "per_b"}, got.Recipients)
		assert.Equal(t, []store.Snooze{{Person: "per_b", Until: 77}}, got.Snoozes)
		list, err := s.Reminders(ctx, "acc_a", p)
		require.NoError(t, err)
		require.Len(t, list, 1, p)
		n, err := s.CountReminders(ctx, "acc_a", p)
		require.NoError(t, err)
		assert.Equal(t, 1, n, p)
	}
	n, err := s.CountReminders(ctx, "acc_b", "per_a")
	require.NoError(t, err)
	assert.Zero(t, n, "another account")
	n, err = s.CountCallsForOthers(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	assert.Equal(t, 1, n, "rem_s rings per_b")
	n, err = s.CountCallsForOthers(ctx, "acc_a", "per_c")
	require.NoError(t, err)
	assert.Zero(t, n, "only for herself")
	for id, mut := range map[string]func(*store.Reminder){
		"rem_paused": func(x *store.Reminder) { x.Status = store.StatusPaused },
		"rem_quiet":  func(x *store.Reminder) { x.Alert = "none" },
		"rem_self":   func(x *store.Reminder) { x.Recipients = []string{"per_a"} },
		"rem_other":  func(x *store.Reminder) { x.Owner = "per_x" },
		"rem_count":  func(*store.Reminder) {},
	} {
		x := rem(id, "acc_a", "per_a")
		x.Recipients = []string{"per_a", "per_b"}
		mut(&x)
		require.NoError(t, s.InsertReminder(ctx, x))
	}
	n, err = s.CountCallsForOthers(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	assert.Equal(t, 2, n, "rem_s and rem_count: not paused, quiet, only for herself or made by another")
	for _, id := range []string{"rem_paused", "rem_quiet", "rem_self", "rem_other", "rem_count"} {
		require.NoError(t, s.DeleteReminder(ctx, "acc_a", "per_a", id))
	}
	_, err = s.Reminder(ctx, "acc_a", "per_c", "rem_s")
	require.ErrorIs(t, err, store.ErrNotFound, "not a recipient")
	_, err = s.Reminder(ctx, "acc_b", "per_b", "rem_s")
	require.ErrorIs(t, err, store.ErrNotFound, "another account")
	require.ErrorIs(t, s.DeleteReminder(ctx, "acc_a", "per_c", "rem_s"), store.ErrNotFound)

	// Bob takes Alice out: as its owner she still sees it; Bob too, once he is out but owns it.
	r.Recipients, r.Snoozes, r.Version = []string{"per_b"}, nil, 2
	require.NoError(t, s.ReplaceReminder(ctx, r, 1))
	_, err = s.Reminder(ctx, "acc_a", "per_a", "rem_s")
	require.NoError(t, err, "the owner sees it, not a recipient")
	list, err := s.Reminders(ctx, "acc_a", "per_a")
	require.NoError(t, err)
	require.Len(t, list, 1, "the owner's list")
	r.Owner, r.Version = "per_c", 3
	require.NoError(t, s.ReplaceReminder(ctx, r, 2))
	_, err = s.Reminder(ctx, "acc_a", "per_a", "rem_s")
	require.ErrorIs(t, err, store.ErrNotFound, "neither owner nor recipient")
	list, err = s.Reminders(ctx, "acc_a", "per_c")
	require.NoError(t, err)
	require.Len(t, list, 2, "Carol's own and the one she owns now")
	r.Owner, r.Version = "per_a", 4
	require.NoError(t, s.ReplaceReminder(ctx, r, 3))
	other := r
	other.Acc = "acc_b"
	require.ErrorIs(t, s.ReplaceReminder(ctx, other, 4), store.ErrConflict, "not across accounts")

	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_s:1:per_a", Acc: "acc_a", Owner: "per_a", Reminder: "rem_s", At: 1}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:rem_s:1:per_b", Acc: "acc_a", Owner: "per_b", Reminder: "rem_s", At: 1}))
	runs, err := s.Runs(ctx, "acc_a", []string{"rem_s"}, 10)
	require.NoError(t, err)
	assert.Len(t, runs, 2, "every recipient's runs")
	require.NoError(t, s.DeleteReminder(ctx, "acc_a", "per_b", "rem_s"))
	require.NoError(t, s.DeleteRuns(ctx, "acc_a", "rem_s"))
	runs, err = s.Runs(ctx, "acc_a", []string{"rem_s"}, 10)
	require.NoError(t, err)
	assert.Empty(t, runs)
}

func known(t *testing.T, s store.Store) {
	ctx := context.Background()
	_, err := s.Bump(ctx, "acc_a", "per_z") // a list version alone does not make a known person
	require.NoError(t, err)
	require.NoError(t, s.SeePerson(ctx, "acc_a", "per_b", []byte("b1"), 20))
	require.NoError(t, s.SeePerson(ctx, "acc_a", "per_a", []byte("a1"), 10))
	require.NoError(t, s.SeePerson(ctx, "acc_b", "per_a", []byte("x"), 5))
	require.NoError(t, s.SetZone(ctx, "acc_a", "per_a", "Europe/Kyiv"))
	require.NoError(t, s.SeePerson(ctx, "acc_a", "per_a", []byte("a2"), 30))
	people, err := s.People(ctx, "acc_a")
	require.NoError(t, err)
	require.Len(t, people, 2)
	assert.Equal(t, "per_a", people[0].Sub, "first seen first")
	assert.Equal(t, []byte("a2"), people[0].Name, "the latest name")
	assert.Equal(t, int64(10), people[0].First)
	assert.Equal(t, int64(30), people[0].Last)
	assert.Equal(t, "Europe/Kyiv", people[0].Zone, "the settings stay")
	assert.Equal(t, "per_b", people[1].Sub)
	_, err = s.Bump(ctx, "acc_a", "per_b")
	require.NoError(t, err)
	p, err := s.Person(ctx, "acc_a", "per_b")
	require.NoError(t, err)
	assert.Equal(t, int64(20), p.First, "a bump keeps the known person")
	assert.Equal(t, []byte("b1"), p.Name)
}

func leases(t *testing.T, s store.Store) {
	ctx := context.Background()
	ok, err := s.Lease(ctx, "worker", "w1", 100, 115)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s.Lease(ctx, "worker", "w2", 110, 125)
	require.NoError(t, err)
	assert.False(t, ok, "held by w1")
	ok, err = s.Lease(ctx, "worker", "w1", 110, 125)
	require.NoError(t, err)
	assert.True(t, ok, "w1 renews")
	ok, err = s.Lease(ctx, "worker", "w2", 126, 140)
	require.NoError(t, err)
	assert.True(t, ok, "expired: w2 takes it")
	ok, err = s.Lease(ctx, "worker", "w1", 127, 142)
	require.NoError(t, err)
	assert.False(t, ok)
}

// fairOrder: the outbox and the worker's queues take the accounts in turns, so that one account's backlog never
// starves another's.
func fairOrder(t *testing.T, s store.Store) {
	ctx := context.Background()
	// acc_a floods the outbox with 30 alerts and 3 calls; acc_b has one alert and one call, written after them all.
	for i := range 30 {
		require.NoError(t, s.AddItem(ctx, store.Item{ID: fmt.Sprintf("link:a%02d", i), Acc: "acc_a", Person: "per_a",
			Created: int64(10 + i), Body: []byte{1}}))
	}
	for i := range 3 {
		require.NoError(t, s.AddItem(ctx, store.Item{ID: fmt.Sprintf("ring:a%d", i), Acc: "acc_a", Person: "per_a",
			Run: fmt.Sprintf("hub:a%d", i), Created: int64(20 + i), Body: []byte{1}}))
	}
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "link:b", Acc: "acc_b", Person: "per_b", Created: 100, Body: []byte{1}}))
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "ring:b", Acc: "acc_b", Person: "per_b", Run: "hub:b", Created: 101,
		Body: []byte{1}}))
	items, err := s.Items(ctx, 6)
	require.NoError(t, err)
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	// The calls in turns (acc_a's first, acc_b's first, acc_a's second...), then the alerts in turns, where acc_a's
	// alerts come after its calls: acc_b's alert is its second place, acc_a's first alert its fourth.
	assert.Equal(t, []string{"ring:a0", "ring:b", "ring:a1", "ring:a2", "link:b", "link:a00"}, ids)

	// The worker's queues: acc_a has 20 reminders and runs due before acc_b's one.
	for i := range 20 {
		r := rem(fmt.Sprintf("rem_a%02d", i), "acc_a", "per_a")
		r.Due = int64(10 + i)
		require.NoError(t, s.InsertReminder(ctx, r))
		require.NoError(t, s.InsertRun(ctx, store.Run{ID: fmt.Sprintf("hub:a%02d", i), Acc: "acc_a", Owner: "per_a",
			State: store.RunRinging, NextRing: int64(10 + i), Created: 1}))
	}
	b := rem("rem_b", "acc_b", "per_b")
	b.Due = 90
	require.NoError(t, s.InsertReminder(ctx, b))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:b", Acc: "acc_b", Owner: "per_b", State: store.RunRinging,
		NextRing: 90, Created: 1}))
	due, err := s.DueReminders(ctx, 100, 3)
	require.NoError(t, err)
	require.Len(t, due, 3)
	assert.Equal(t, []string{"rem_a00", "rem_b", "rem_a01"}, []string{due[0].ID, due[1].ID, due[2].ID})
	runs, err := s.DueRings(ctx, 100, 3)
	require.NoError(t, err)
	require.Len(t, runs, 3)
	assert.Equal(t, []string{"hub:a00", "hub:b", "hub:a01"}, []string{runs[0].ID, runs[1].ID, runs[2].ID})
}

// graves: a deleted account or person is remembered for a while, then forgotten.
func graves(t *testing.T, s store.Store) {
	ctx := context.Background()
	gs, err := s.Graves(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, gs)
	require.NoError(t, s.Bury(ctx, "acc_a", "", 1, 100))
	require.NoError(t, s.Bury(ctx, "acc_b", "per_b", 2, 200))
	require.NoError(t, s.Bury(ctx, "acc_b", "per_b", 3, 300), "again: the later times count")
	for acc, want := range map[string]bool{"acc_a": true, "acc_b": false, "acc_c": false} {
		got, err := s.Buried(ctx, acc, 50)
		require.NoError(t, err)
		assert.Equal(t, want, got, acc)
	}
	gs, err = s.Graves(ctx, 50)
	require.NoError(t, err)
	assert.ElementsMatch(t, []store.Grave{{Acc: "acc_a", At: 1, Until: 100}, {Acc: "acc_b", Sub: "per_b", At: 3, Until: 300}}, gs)
	gs, err = s.Graves(ctx, 250)
	require.NoError(t, err)
	assert.Equal(t, []store.Grave{{Acc: "acc_b", Sub: "per_b", At: 3, Until: 300}}, gs, "the past is forgotten")
	buried, err := s.Buried(ctx, "acc_a", 250)
	require.NoError(t, err)
	assert.False(t, buried)

	// DeleteRun: one run and its waiting items.
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:x", Acc: "acc_a", Owner: "per_a", State: store.RunRinging}))
	require.NoError(t, s.InsertRun(ctx, store.Run{ID: "hub:y", Acc: "acc_a", Owner: "per_a", State: store.RunRinging}))
	require.NoError(t, s.AddItem(ctx, store.Item{ID: "ring:x:1", Acc: "acc_a", Person: "per_a", Run: "hub:x", Body: []byte{1}}))
	require.NoError(t, s.DeleteRun(ctx, "hub:x"))
	require.NoError(t, s.DeleteRun(ctx, "hub:none"))
	_, err = s.Run(ctx, "hub:x")
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.Run(ctx, "hub:y")
	require.NoError(t, err)
	items, err := s.Items(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, items)
}
