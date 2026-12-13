package worker

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/core"
	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestOneWorkerRings(t *testing.T) {
	ctx := context.Background()
	c := &clock{now: time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)}
	st := store.NewMemory()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	kek := vault.NewDataKey()
	// Two worker processes: one store, a service (and a flood guard) each.
	svc1, err := core.New(core.Config{Store: st, KEK: kek, Now: c.Now, Log: log})
	require.NoError(t, err)
	svc2, err := core.New(core.Config{Store: st, KEK: kek, Now: c.Now, Log: log})
	require.NoError(t, err)
	who := core.Caller{Acc: "acc_a", Sub: "per_a"}
	title := "Pills"
	_, err = svc1.Create(ctx, who, core.Input{Title: &title,
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", Once: c.Now().Add(time.Minute).UnixMilli()}})
	require.NoError(t, err)
	take := func() []contract.OutboxItem {
		t.Helper()
		items, err := svc1.Outbox().Pending(ctx, contract.OutboxMaxItems)
		require.NoError(t, err)
		for _, it := range items {
			require.NoError(t, svc1.Outbox().Ack(ctx, []string{it.ID}))
		}
		return items
	}

	w1 := New(Config{Service: svc1, Store: st, Log: log})
	w2 := New(Config{Service: svc2, Store: st, Log: log})
	w1.Step(ctx) // w1 takes the lease
	c.Advance(10 * time.Second)
	w1.Step(ctx) // renews
	c.Advance(50 * time.Second)
	w1.Step(ctx) // renews and rings
	w2.Step(ctx) // the lease is w1's
	items := take()
	require.Len(t, items, 1, "one ring, from the leader")
	assert.True(t, w1.leading)
	assert.False(t, w2.leading)

	// w1 stops; the hub reports the ring missed; once w1's lease is over, w2 takes over the escalation.
	c.Advance(core.RingFor)
	require.NoError(t, svc2.Result(ctx, who, contract.NotifyResult{ID: items[0].ID, State: contract.ResultMissed}))
	c.Advance(2 * time.Minute)
	w2.Step(ctx)
	assert.True(t, w2.leading)
	items2 := take()
	require.Len(t, items2, 1)
	assert.True(t, strings.HasSuffix(items2[0].ID, ":2"), items2[0].ID)
}
