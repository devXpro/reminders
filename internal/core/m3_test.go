package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

var (
	m3Sam   = Caller{Acc: "acc_family", Sub: "per_sam"}
	m3Bella = Caller{Acc: "acc_family", Sub: "per_bella"}
	m3Alice = Caller{Acc: "acc_family", Sub: "per_alice"}
)

func (r *rig) seeM3(t *testing.T) {
	t.Helper()
	for c, name := range map[Caller]string{m3Sam: "Sam", m3Bella: "Bella", m3Alice: "Alice"} {
		require.NoError(t, r.s.See(context.Background(), c, name))
	}
}

func daily(at string) *schedule.Schedule {
	return &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: at}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, code, e.Code)
	assert.Equal(t, http.StatusConflict, e.Status)
}

// The security review's M3: Sam makes reminders that ring Bella, and the owner removes Sam from the family. Sam's
// reminders go with him and never ring Bella again; Bella's own reminder that included Sam stays, for her alone.
func TestARemovedPersonsRemindersNoLongerRing(t *testing.T) {
	r := newRig(t, "2026-12-01 06:00")
	ctx := context.Background()
	r.seeM3(t)
	var sams []string
	for i := range MaxCallsForOthers {
		v, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("Wake up %d", i)), Recipients: &[]string{m3Bella.Sub},
			Schedule: daily(fmt.Sprintf("07:%02d", i))})
		require.NoError(t, err)
		sams = append(sams, v.ID)
	}
	bellas, err := r.s.Create(ctx, m3Bella, Input{Title: ptr("Gym"), Recipients: &[]string{m3Bella.Sub, m3Sam.Sub},
		Schedule: daily("07:30")})
	require.NoError(t, err)

	r.clock.Set(local(t, "2026-12-01 07:05"))
	r.tick(t)
	require.NotEmpty(t, r.pending(t), "Sam's reminders ring Bella")

	require.NoError(t, r.s.DeletePerson(ctx, m3Sam.Acc, m3Sam.Sub))
	assert.Empty(t, r.pending(t), "their waiting rings are taken back")
	for _, id := range sams {
		_, err := r.st.Reminder(ctx, m3Bella.Acc, m3Bella.Sub, id)
		require.ErrorIs(t, err, store.ErrNotFound, "never handed on to Bella")
	}
	got, err := r.s.Get(ctx, m3Bella, bellas.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{m3Bella.Sub}, got.Recipients, "Bella's own reminder stays, without Sam")

	// A reminder Sam was making while the hub removed him is swept.
	b, err := r.s.box(ctx, m3Sam.Acc, false)
	require.NoError(t, err)
	late := store.Reminder{ID: newID(), Acc: m3Sam.Acc, Owner: m3Sam.Sub, Recipients: []string{m3Bella.Sub},
		Status: store.StatusScheduled, Schedule: *daily("07:40"), Alert: AlertCall, Cursor: r.clock.Now().UnixMilli(),
		Version: 1}
	late.Title = b.SealString("late", where("title", late.ID))
	r.s.arm(&late)
	require.NoError(t, r.st.InsertReminder(ctx, late))
	require.NoError(t, r.s.Sweep(ctx))
	_, err = r.st.Reminder(ctx, m3Bella.Acc, m3Bella.Sub, late.ID)
	require.ErrorIs(t, err, store.ErrNotFound)

	// The next day only Bella's own reminder rings her.
	for at := local(t, "2026-12-02 06:59"); at.Before(local(t, "2026-12-02 08:00")); at = at.Add(time.Minute) {
		r.clock.Set(at)
		r.tick(t)
		for _, it := range r.take(t) {
			id, _, ok := parseRingItem(it.ID)
			require.True(t, ok)
			run, err := r.st.Run(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, bellas.ID, run.Reminder, "nothing of Sam's rings")
			r.result(t, it, contract.ResultAnswered)
		}
	}
}

// One person may have at most MaxCallsForOthers reminders that call other people at once, whichever way they are made
// or changed; their reminders for themselves alone, paused and list-only ones do not count.
func TestTheCapOnCallsForOthers(t *testing.T) {
	r := newRig(t, "2026-12-01 06:00")
	ctx := context.Background()
	r.seeM3(t)
	forBella := &[]string{m3Bella.Sub}
	for i := range MaxCallsForOthers - 1 {
		_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("x%d", i)), Recipients: forBella, Schedule: daily("09:00")})
		require.NoError(t, err)
	}
	// The 20th, through the form, with Sam among the people: it still calls Bella.
	_, err := post(r, m3Sam, "en", FormNewReminder, addOpener, map[string]string{FieldTitle: "Twentieth",
		FieldWhen: "2026-12-02T09:00+01:00", FieldFor: m3Sam.Sub + "," + m3Bella.Sub, FieldAlert: AlertCall})
	require.NoError(t, err)

	// The 21st: refused by the tools and by the form, in the person's language.
	_, err = r.s.Create(ctx, m3Sam, Input{Title: ptr("one more"), Recipients: forBella, Schedule: daily("10:00")})
	wantCode(t, err, "too_many_calls")
	assert.Contains(t, err.Error(), "Pause or delete one of them first")
	_, err = post(r, m3Sam, "en", FormNewReminder, addOpener, map[string]string{FieldTitle: "one more",
		FieldWhen: "2026-12-02T09:00+01:00", FieldFor: m3Bella.Sub})
	msg := wantRefusal(t, err, http.StatusConflict, "too_many_calls", "")
	assert.Equal(t, fmt.Sprintf(english.tooManyCalls, MaxCallsForOthers), msg)

	// Not capped: for himself alone, list only, paused; and another person's own count.
	for range 3 {
		_, err = r.s.Create(ctx, m3Sam, Input{Title: ptr("mine"), Schedule: daily("10:00")})
		require.NoError(t, err)
	}
	quiet, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("quiet"), Recipients: forBella, Alert: ptr(AlertNone), Schedule: daily("10:00")})
	require.NoError(t, err)
	paused, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("paused"), Recipients: forBella, Status: ptr(store.StatusPaused), Schedule: daily("10:00")})
	require.NoError(t, err)
	mine, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("mine too"), Schedule: daily("11:00")})
	require.NoError(t, err)
	_, err = r.s.Create(ctx, m3Alice, Input{Title: ptr("Alice's"), Recipients: forBella, Schedule: daily("10:00")})
	require.NoError(t, err, "counted by maker")

	// Changes that would make one more call others are refused: a call, people, a resume (tool and tab).
	_, err = r.s.Update(ctx, m3Sam, quiet.ID, Input{Alert: ptr(AlertCall)})
	wantCode(t, err, "too_many_calls")
	_, err = r.s.Update(ctx, m3Sam, mine.ID, Input{Recipients: &[]string{m3Sam.Sub, m3Alice.Sub}})
	wantCode(t, err, "too_many_calls")
	_, err = r.s.Action(ctx, m3Sam, paused.ID, "resume", 0)
	wantCode(t, err, "too_many_calls")
	_, err = r.s.TabAction(ctx, m3Sam, "pl", contract.TabActionRequest{Section: SectionPaused, Row: paused.ID, Action: ActionResume})
	var tr *TabRefusal
	require.ErrorAs(t, err, &tr)
	assert.Equal(t, "too_many_calls", tr.Code)
	assert.Equal(t, fmt.Sprintf(polish.tooManyCalls, MaxCallsForOthers), tr.Message)
	// Bella, a recipient, cannot give Sam's quiet reminder a call either: the count is its maker's.
	_, err = r.s.Update(ctx, m3Bella, quiet.ID, Input{Alert: ptr(AlertCall)})
	wantCode(t, err, "maker_too_many_calls")

	// A change that does not add a call is fine at the cap.
	l, err := r.s.List(ctx, m3Sam)
	require.NoError(t, err)
	var counted string
	for _, v := range l.Items {
		if v.Alert == AlertCall && v.Status == store.StatusScheduled && len(v.Recipients) > 0 && v.Recipients[len(v.Recipients)-1] == m3Bella.Sub {
			counted = v.ID
			break
		}
	}
	require.NotEmpty(t, counted)
	_, err = r.s.Update(ctx, m3Sam, counted, Input{Title: ptr("renamed"), Recipients: &[]string{m3Bella.Sub, m3Alice.Sub}})
	require.NoError(t, err, "it counted already")

	// Pausing one makes room.
	_, err = r.s.Action(ctx, m3Sam, counted, "pause", 0)
	require.NoError(t, err)
	_, err = r.s.Action(ctx, m3Sam, paused.ID, "resume", 0)
	require.NoError(t, err)
	n, err := r.st.CountCallsForOthers(ctx, m3Sam.Acc, m3Sam.Sub)
	require.NoError(t, err)
	assert.Equal(t, MaxCallsForOthers, n)
}

// The cap holds under parallel requests: they are counted and written one at a time per family.
func TestTheCapOnCallsForOthersUnderConcurrency(t *testing.T) {
	r := newRig(t, "2026-12-01 06:00")
	ctx := context.Background()
	r.seeM3(t)
	forBella := &[]string{m3Bella.Sub}
	for range MaxCallsForOthers - 2 {
		_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("x"), Recipients: forBella, Schedule: daily("09:00")})
		require.NoError(t, err)
	}
	paused, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("p"), Recipients: forBella, Status: ptr(store.StatusPaused), Schedule: daily("09:00")})
	require.NoError(t, err)
	var wg sync.WaitGroup
	errs := make(chan error, 17)
	for range 16 {
		wg.Go(func() {
			_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr("y"), Recipients: forBella, Schedule: daily("09:00")})
			errs <- err
		})
	}
	wg.Go(func() {
		_, err := r.s.Action(ctx, m3Sam, paused.ID, "resume", 0)
		errs <- err
	})
	wg.Wait()
	close(errs)
	refused := 0
	for err := range errs {
		var e *Error
		if errors.As(err, &e) && e.Code == "too_many_calls" {
			refused++
			continue
		}
		require.NoError(t, err)
	}
	assert.Equal(t, 15, refused)
	n, err := r.st.CountCallsForOthers(ctx, m3Sam.Acc, m3Sam.Sub)
	require.NoError(t, err)
	assert.Equal(t, MaxCallsForOthers, n)
}
