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

// The re-review's N1: the cap of reminders that call others is not bypassed by reviving a finished one-off with a
// snooze (the maker's own, or a recipient's declined call) and then giving it a new time.
func TestTheCapIsNotBypassedThroughASnooze(t *testing.T) {
	for _, how := range []string{"maker's snooze", "recipient's decline"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t, "2026-12-01 07:00")
			ctx := context.Background()
			r.seeM3(t)
			both := &[]string{m3Sam.Sub, m3Bella.Sub}
			var first []string
			for i := range MaxCallsForOthers {
				v, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("x%d", i)), Recipients: both,
					Schedule: onceAt(t, "2026-12-01 07:30")})
				require.NoError(t, err)
				first = append(first, v.ID)
			}
			r.clock.Set(local(t, "2026-12-01 07:30"))
			r.tick(t)
			items := r.take(t)
			for i := range MaxCallsForOthers {
				_, err := r.s.Create(ctx, m3Sam, Input{Title: ptr(fmt.Sprintf("y%d", i)), Recipients: both,
					Schedule: onceAt(t, "2026-12-02 07:30")})
				require.NoError(t, err, "the first ones finished: they no longer count")
			}

			target := first[0]
			switch how {
			case "maker's snooze":
				_, err := r.s.Action(ctx, m3Sam, target, "snooze", 5)
				require.NoError(t, err, "a snooze rings only Sam")
			default:
				declined := false
				for _, it := range items {
					if it.Person == m3Bella.Sub && !declined {
						target, declined = r.run(t, it).Reminder, true
						r.result(t, it, contract.ResultDeclined)
					}
				}
				require.True(t, declined)
				got, err := r.s.Get(ctx, m3Sam, target)
				require.NoError(t, err)
				require.Equal(t, store.StatusScheduled, got.Status, "the decline revived it for Bella's snooze")
			}
			_, err := r.s.Update(ctx, m3Sam, target, Input{Schedule: daily("09:00")})
			wantCode(t, err, "too_many_calls")
			n, err := r.st.CountCallsForOthers(ctx, m3Sam.Acc, m3Sam.Sub)
			require.NoError(t, err)
			assert.Equal(t, MaxCallsForOthers, n)
		})
	}
}

// The re-review's N2: one member's noise for others never silences another member's own reminder. Sam's 10
// reminders at 08:00 for 15 others and himself; Bella's own at 08:01 reaches the hub.
func TestOthersNoiseNeverSilencesYourOwnReminder(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	sam := Caller{Acc: "acc_big", Sub: "per_sam"}
	bella := Caller{Acc: "acc_big", Sub: "per_bella"}
	var others []string
	for i := range 15 {
		p := Caller{Acc: sam.Acc, Sub: fmt.Sprintf("per_m%02d", i)}
		require.NoError(t, r.s.See(ctx, p, fmt.Sprintf("Member %d", i)))
		others = append(others, p.Sub)
	}
	require.NoError(t, r.s.See(ctx, sam, "Sam"))
	require.NoError(t, r.s.See(ctx, bella, "Bella"))
	people := append([]string{sam.Sub}, others...)
	for i := range 10 {
		_, err := r.s.Create(ctx, sam, Input{Title: ptr(fmt.Sprintf("noise %d", i)), Recipients: &people,
			Schedule: onceAt(t, "2026-12-01 08:00")})
		require.NoError(t, err)
	}
	mine, err := r.s.Create(ctx, bella, Input{Title: ptr("Medicine"), Schedule: onceAt(t, "2026-12-01 08:01")})
	require.NoError(t, err)

	rang := false
	for at := local(t, "2026-12-01 08:00"); !at.After(local(t, "2026-12-01 08:10")); at = at.Add(time.Second) {
		r.clock.Set(at)
		r.tick(t)
		for _, it := range r.take(t) {
			if run := r.run(t, it); run.Reminder == mine.ID {
				rang = true
			}
			r.result(t, it, contract.ResultMissed)
		}
		if rang {
			break
		}
	}
	assert.True(t, rang, "Bella's own reminder reached the hub")
}

// The re-review's N3: a person let back in shortly after a person delete keeps what they make.
func TestAPersonLetBackInKeepsWhatTheyMake(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeM3(t)
	require.NoError(t, r.s.DeletePerson(ctx, m3Bella.Acc, m3Bella.Sub))
	r.clock.Advance(2 * time.Minute)
	require.NoError(t, r.s.See(ctx, m3Bella, "Bella"))
	v, err := r.s.Create(ctx, m3Bella, Input{Title: ptr("Pills"), Recipients: &[]string{m3Bella.Sub, m3Alice.Sub},
		Schedule: onceAt(t, "2026-12-01 09:00")})
	require.NoError(t, err)
	r.clock.Advance(time.Minute)
	require.NoError(t, r.s.Sweep(ctx))
	_, err = r.s.Get(ctx, m3Alice, v.ID)
	require.NoError(t, err, "the reminder stays, for Alice too")
	people, err := r.s.People(ctx, m3Alice)
	require.NoError(t, err)
	var ids []string
	for _, p := range people {
		ids = append(ids, p.ID)
	}
	assert.Contains(t, ids, m3Bella.Sub, "Bella is a known person again")
}
