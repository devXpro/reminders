package core

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"
)

// One family's backlog never starves another's calls: a ring of another family, queued after 480 links of the first,
// is in the hub's first read; and its reminder starts in the worker's first round, past 300 of the first family's
// reminders due at the same moment.
func TestOneFamilyCannotStarveAnother(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	sam := Caller{Acc: "acc_flood", Sub: "per_sam"}
	riley := Caller{Acc: "acc_other", Sub: "per_riley"}

	// The outbox: links for 16 people, 30 times, written before the other family's ring.
	b, err := r.s.box(ctx, sam.Acc, true)
	require.NoError(t, err)
	now := r.clock.Now()
	for i := range 30 {
		for p := range 16 {
			it := contract.OutboxItem{ID: fmt.Sprintf("link:%02d:%02d", i, p), Account: sam.Acc,
				Person: fmt.Sprintf("per_p%02d", p), Kind: contract.NotifyAlert, Title: "example.com",
				URL: "https://example.com/", CreatedAt: rfc3339(now)}
			require.NoError(t, r.s.addItem(ctx, b, it, now, "", ""))
		}
	}
	// The worker: 300 of the flooding family's reminders, and one of the other's, all due at 07:30.
	for i := range 300 {
		_, err := r.s.Create(ctx, Caller{Acc: sam.Acc, Sub: fmt.Sprintf("per_p%02d", i%16)},
			Input{Title: ptr(fmt.Sprintf("x%d", i)), Schedule: onceAt(t, "2026-12-01 07:30")})
		require.NoError(t, err)
	}
	v, err := r.s.Create(ctx, riley, Input{Title: ptr("Medicine"), Schedule: onceAt(t, "2026-12-01 07:30")})
	require.NoError(t, err)

	r.clock.Set(local(t, "2026-12-01 07:30"))
	r.tick(t)
	runs, err := r.st.Runs(ctx, riley.Acc, []string{v.ID}, 10)
	require.NoError(t, err)
	require.Len(t, runs, 1, "the other family's reminder started in the first round")

	items := r.pending(t)
	require.Len(t, items, contract.OutboxMaxItems)
	at := -1
	for i, it := range items {
		if it.Account == riley.Acc {
			at = i
			break
		}
	}
	require.GreaterOrEqual(t, at, 0, "the other family's call is in the hub's first read")
	assert.LessOrEqual(t, at, 1, "in the first turn of the calls")
	assert.Equal(t, contract.NotifyCall, items[at].Kind)
	assert.Equal(t, contract.NotifyCall, items[0].Kind, "the calls before the links")
}
