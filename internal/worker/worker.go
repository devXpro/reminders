// Package worker is the module's worker process: once a second it takes or renews one Mongo lease, so that only
// one worker rings, and then starts the runs that came due and asks the hub for the rings that are due (core.Tick,
// through the outbox). Once a minute it sweeps what was written for families and people deleted meanwhile
// (core.Sweep); once an hour it purges.
package worker

import (
	"context"
	"crypto/rand"
	"log/slog"
	"time"

	"github.com/devXpro/reminders/internal/core"
	"github.com/devXpro/reminders/internal/store"
)

// Timing of the loop.
const (
	Every      = time.Second
	LeaseFor   = 15 * time.Second
	PurgeEvery = time.Hour
	SweepEvery = time.Minute
	leaseName  = "worker"
)

// Config is what the worker needs.
type Config struct {
	Service *core.Service
	Store   store.Store
	Log     *slog.Logger
}

// Worker is one worker process.
type Worker struct {
	cfg     Config
	holder  string
	leading bool
	purged  time.Time
	swept   time.Time
}

// New returns a worker with a random lease holder id.
func New(cfg Config) *Worker {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Worker{cfg: cfg, holder: rand.Text()}
}

// Run loops until ctx ends.
func (w *Worker) Run(ctx context.Context) error {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		w.Step(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Step is one round: the lease, then the work if this worker holds it.
func (w *Worker) Step(ctx context.Context) {
	now := w.cfg.Service.Now()
	ok, err := w.cfg.Store.Lease(ctx, leaseName, w.holder, now.UnixMilli(), now.Add(LeaseFor).UnixMilli())
	if err != nil {
		w.cfg.Log.Error("the worker lease cannot be read", "err", err)
		return
	}
	if ok != w.leading {
		w.leading = ok
		w.cfg.Log.Info("worker lease", "held", ok)
	}
	if !ok {
		return
	}
	if err := w.cfg.Service.Tick(ctx); err != nil {
		w.cfg.Log.Error("a worker round failed", "err", err)
	}
	if now.Sub(w.swept) >= SweepEvery {
		if err := w.cfg.Service.Sweep(ctx); err != nil {
			w.cfg.Log.Error("sweep failed", "err", err)
		} else {
			w.swept = now
		}
	}
	if now.Sub(w.purged) >= PurgeEvery {
		if err := w.cfg.Service.Purge(ctx); err != nil {
			w.cfg.Log.Error("purge failed", "err", err)
		} else {
			w.purged = now
		}
	}
}
