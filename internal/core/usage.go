package core

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devXpro/family-hub/pkg/contract"
)

// UsageTTL is how long the answer of Usage is kept: the hub asks at most every 10 minutes, and one scan reads every
// record.
const UsageTTL = 5 * time.Minute

// usageCache keeps the last answer of Usage. Its lock is held through a scan, so one scan runs at a time.
type usageCache struct {
	mu  sync.Mutex
	at  time.Time
	val *contract.Usage
}

// Usage is the bytes the module keeps for each account and for no one (GET /hub/v1/usage): sizes only, kept for
// UsageTTL. A failed scan is not kept.
func (s *Service) Usage(ctx context.Context) (contract.Usage, error) {
	c := &s.usage
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.now()
	if c.val != nil && now.Sub(c.at) < UsageTTL {
		return *c.val, nil
	}
	u, err := s.st.Usage(ctx)
	if err != nil {
		return contract.Usage{}, err
	}
	out := contract.Usage{Accounts: make([]contract.AccountUsage, 0, len(u.Accounts)), Shared: u.Shared}
	for acc, n := range u.Accounts {
		out.Accounts = append(out.Accounts, contract.AccountUsage{Account: acc, Bytes: n})
	}
	slices.SortFunc(out.Accounts, func(a, b contract.AccountUsage) int { return strings.Compare(a.Account, b.Account) })
	c.val, c.at = &out, now
	return out, nil
}
