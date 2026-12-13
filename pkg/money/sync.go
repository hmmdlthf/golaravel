package money

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// Syncer fetches rates from a Provider into a Store and serves the latest
// snapshot from memory, so reading rates never touches the network.
type Syncer struct {
	p    Provider
	s    Store
	log  *slog.Logger
	snap atomic.Pointer[Rates]
	now  func() time.Time
	// retry is how soon a failed sync is tried again.
	retry time.Duration
}

// NewSyncer wires a provider to a store. A nil logger uses slog.Default.
func NewSyncer(p Provider, s Store, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	return &Syncer{p: p, s: s, log: log, now: time.Now, retry: time.Hour}
}

// Current returns the latest snapshot (empty before Load or Sync).
func (y *Syncer) Current() Rates {
	if r := y.snap.Load(); r != nil {
		return *r
	}
	return Rates{}
}

// Load reads the stored snapshot into memory.
func (y *Syncer) Load(ctx context.Context) error {
	r, err := y.s.Load(ctx)
	if err != nil {
		return err
	}
	y.snap.Store(&r)
	return nil
}

// Sync fetches fresh rates and, only if they are valid, swaps them in and
// saves them. A failed fetch leaves the current snapshot as it was; a
// failed save is reported but the fetched rates are still served.
func (y *Syncer) Sync(ctx context.Context) error {
	r, err := y.p.Fetch(ctx)
	if err != nil {
		y.log.Warn("money: rates sync failed; keeping current rates", "error", err)
		return err
	}
	y.snap.Store(&r)
	if err := y.s.Save(ctx, r, "open.er-api.com"); err != nil {
		y.log.Warn("money: saving rates failed; serving them from memory", "error", err)
		return err
	}
	y.log.Info("money: rates synced", "currencies", len(r.PerUSD), "published", r.FetchedAt)
	return nil
}

// Start loads the stored snapshot and keeps it fresh until ctx ends: it
// syncs at once when the snapshot is older than staleAfter, then every
// interval, and an hour after a failed sync. Only when nothing is stored
// does Start wait for the first sync (up to the provider's timeout);
// otherwise it returns at once and syncs in the background.
func (y *Syncer) Start(ctx context.Context, every, staleAfter time.Duration) {
	if every <= 0 {
		every = 24 * time.Hour
	}
	if err := y.Load(ctx); err != nil {
		y.log.Warn("money: loading stored rates failed", "error", err)
	}
	next := time.Duration(0)
	switch {
	case len(y.Current().PerUSD) == 0:
		next = y.after(y.Sync(ctx), every)
	case y.Current().Fresh(y.now(), staleAfter):
		next = every
	}
	go func() {
		t := time.NewTimer(next)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				t.Reset(y.after(y.Sync(ctx), every))
			}
		}
	}()
}

// after is how long to wait before the next sync.
func (y *Syncer) after(err error, every time.Duration) time.Duration {
	if err != nil && y.retry < every {
		return y.retry
	}
	return every
}
