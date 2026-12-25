package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// failingUsage is a memory store whose Usage fails while fail is set, and counts its scans.
type failingUsage struct {
	*store.Memory
	fail  bool
	scans int
}

func (f *failingUsage) Usage(ctx context.Context) (store.Usage, error) {
	f.scans++
	if f.fail {
		return store.Usage{}, errors.New("the database does not answer")
	}
	return f.Memory.Usage(ctx)
}

func TestUsageByAccountCachedFiveMinutes(t *testing.T) {
	ctx := context.Background()
	c := &fakeClock{now: time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)}
	st := &failingUsage{Memory: store.NewMemory()}
	s, err := New(Config{Store: st, KEK: vault.NewDataKey(), Now: c.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)

	u, err := s.Usage(ctx)
	require.NoError(t, err)
	assert.Equal(t, contract.Usage{Accounts: []contract.AccountUsage{}}, u, "nothing stored: no accounts, never null")

	st.fail = true
	_, err = s.Usage(ctx)
	require.NoError(t, err, "within 5 minutes the answer comes from the cache")
	assert.Equal(t, 1, st.scans)

	c.Advance(UsageTTL)
	_, err = s.Usage(ctx)
	require.Error(t, err, "after 5 minutes it scans again")
	st.fail = false
	require.NoError(t, st.CreateAccount(ctx, store.Account{ID: "acc_b", Wrapped: make([]byte, 40)}))
	require.NoError(t, st.CreateAccount(ctx, store.Account{ID: "acc_a", Wrapped: make([]byte, 80)}))
	ok, err := st.Lease(ctx, "worker", "h", 1, 2)
	require.NoError(t, err)
	require.True(t, ok)
	u, err = s.Usage(ctx)
	require.NoError(t, err, "a failed scan is not kept")
	assert.Equal(t, 3, st.scans)
	require.Len(t, u.Accounts, 2)
	assert.Equal(t, "acc_a", u.Accounts[0].Account, "sorted by account")
	assert.Equal(t, "acc_b", u.Accounts[1].Account)
	assert.Equal(t, int64(40), u.Accounts[0].Bytes-u.Accounts[1].Bytes, "each account's own bytes")
	assert.Positive(t, u.Shared)
}
