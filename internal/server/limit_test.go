package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"
)

// A person asks at most 60 times a minute (the tab, its pages and forms, the tools); another person is not held, and
// the budget comes back with time. The hub's own calls are not counted.
func TestAPersonsRequestBudget(t *testing.T) {
	r := start(t)
	for range personBurst {
		code, _ := r.do(t, aliceTab, http.MethodGet, contract.PathTab, nil)
		require.Equal(t, http.StatusOK, code)
	}
	code, body := r.do(t, aliceTab, http.MethodGet, contract.PathTab, nil)
	assert.Equal(t, http.StatusTooManyRequests, code)
	assert.Contains(t, string(body), "rate_limited")
	code, _ = r.do(t, aliceForm, http.MethodGet, contract.FormPath("new_reminder")+"?action=add", nil)
	assert.Equal(t, http.StatusTooManyRequests, code, "one budget for every door of the person")
	code, _ = r.do(t, bobTab, http.MethodGet, contract.PathTab, nil)
	assert.Equal(t, http.StatusOK, code, "another person")
	code, _ = r.do(t, outboxHub, http.MethodGet, contract.PathOutbox, nil)
	assert.Equal(t, http.StatusOK, code, "the hub's outbox is not a person's request")

	r.clock.Set(r.clock.Now().Add(2 * time.Second))
	code, _ = r.do(t, aliceTab, http.MethodGet, contract.PathTab, nil)
	assert.Equal(t, http.StatusOK, code, "one a second comes back")
}

// A family runs at most accountInFlight requests at the same time; the next one waits for a place, or for its end.
func TestAFamilysPlaces(t *testing.T) {
	l := newLimiter(time.Now)
	ctx := context.Background()
	var releases []func()
	for range accountInFlight {
		release, err := l.enter(ctx, "acc_a")
		require.NoError(t, err)
		releases = append(releases, release)
	}
	other, err := l.enter(ctx, "acc_b")
	require.NoError(t, err, "another family has its own places")
	other()

	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, err = l.enter(short, "acc_a")
	require.ErrorIs(t, err, context.DeadlineExceeded, "no place: it waits until its end")

	got := make(chan func(), 1)
	go func() {
		release, err := l.enter(ctx, "acc_a")
		if err == nil {
			got <- release
		}
	}()
	releases[0]()
	select {
	case release := <-got:
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("a freed place was not taken")
	}
	for _, release := range releases[1:] {
		release()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	assert.Empty(t, l.running, "nothing is kept of a family with nothing running")
}
