package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/devXpro/family-hub/pkg/contract"
)

// The module's own bounds on what people ask of it (the MCP tools, the tab, its pages, actions and forms): the hub
// bounds the requests in flight per family, not their pace, and one process serves every family.
const (
	// personBurst requests of one person at once, then personRate a second: 60 a minute.
	personBurst = 60
	personRate  = 1.0
	// accountInFlight requests of one family run at the same time; the others wait for their turn.
	accountInFlight = 4
	// maxBuckets: past this many people remembered, the ones with a full budget are forgotten.
	maxBuckets = 4096
)

// limiter keeps the budgets of the people and the requests in flight of the families.
type limiter struct {
	now     func() time.Time
	mu      sync.Mutex
	buckets map[string]*bucket // account|person
	running map[string]*slots  // account
}

type bucket struct {
	tokens float64
	at     time.Time
}

type slots struct {
	ch    chan struct{}
	users int
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, buckets: map[string]*bucket{}, running: map[string]*slots{}}
}

// allow takes one request from the budget of key, when there is one left.
func (l *limiter) allow(key string) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= maxBuckets {
		for k, b := range l.buckets {
			if b.tokens+now.Sub(b.at).Seconds()*personRate >= personBurst {
				delete(l.buckets, k)
			}
		}
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: personBurst, at: now}
		l.buckets[key] = b
	}
	if now.After(b.at) {
		b.tokens = min(personBurst, b.tokens+now.Sub(b.at).Seconds()*personRate)
		b.at = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// enter waits for one of the account's places, until ctx ends, and returns its release.
func (l *limiter) enter(ctx context.Context, acc string) (func(), error) {
	l.mu.Lock()
	s := l.running[acc]
	if s == nil {
		s = &slots{ch: make(chan struct{}, accountInFlight)}
		l.running[acc] = s
	}
	s.users++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if s.users--; s.users == 0 {
			delete(l.running, acc)
		}
	}
	select {
	case s.ch <- struct{}{}:
		return func() { <-s.ch; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// limited serves a person's request within their budget and their family's places: 429 when the person has asked
// too much lately.
func (s *server) limited(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := contract.ClaimsFromContext(r.Context())
		if !ok || c.Account == "" || c.Subject == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !s.limit.allow(c.Account + "|" + c.Subject) {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusTooManyRequests, hubError{Error: "rate_limited",
				Message: "Too many requests in a short time. Try again in a minute."})
			return
		}
		release, err := s.limit.enter(r.Context(), c.Account)
		if err != nil {
			return // the request is gone
		}
		defer release()
		next.ServeHTTP(w, r)
	})
}
