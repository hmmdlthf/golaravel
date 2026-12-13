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
}

// NewSyncer wires a provider to a store. A nil logger uses slog.Default.
func NewSyncer(p Provider, s Store, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	return &Syncer{p: p, s: s, log: log, now: time.Now}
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

// Sync fetches fresh rates and, only if they are valid, saves them and
// swaps them in. On any error the current snapshot is left as it was.
func (y *Syncer) Sync(ctx context.Context) error {
	r, err := y.p.Fetch(ctx)
	if err != nil {
		y.log.Warn("money: rates sync failed; keeping current rates", "error", err)
		return err
	}
	if err := y.s.Save(ctx, r, "open.er-api.com"); err != nil {
		y.log.Warn("money: saving rates failed; keeping current rates", "error", err)
		return err
	}
	y.snap.Store(&r)
	y.log.Info("money: rates synced", "currencies", len(r.PerUSD), "published", r.FetchedAt)
	return nil
}

// Start loads the stored snapshot, syncs at once when it is older than
// staleAfter (or missing), then syncs every interval in the background
// until ctx ends. The first load and sync happen before Start returns.
func (y *Syncer) Start(ctx context.Context, every, staleAfter time.Duration) {
	if err := y.Load(ctx); err != nil {
		y.log.Warn("money: loading stored rates failed", "error", err)
	}
	if !y.Current().Fresh(y.now(), staleAfter) {
		_ = y.Sync(ctx)
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = y.Sync(ctx)
			}
		}
	}()
}
