package ai

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrOverBudget is returned by Budget.Allow once a key has spent its tokens
// for the current UTC day.
var ErrOverBudget = errors.New("ai: budget exceeded")

// DefaultDailyTokens is the daily limit used when no LimitFunc is given.
const DefaultDailyTokens = 200_000

// Budget caps how many tokens a key (usually a tenant) may spend per UTC
// day. Check Allow before a provider call and record the cost with Spend.
type Budget interface {
	// Allow returns ErrOverBudget when the key's spend today has reached its limit.
	Allow(ctx context.Context, key string) error
	// Spend adds u.Total() to the key's spend today.
	Spend(ctx context.Context, key string, u Usage) error
}

// Budgets is several budgets as one: a call needs all of them to allow it,
// and each records it.
func Budgets(list ...Budget) Budget { return budgets(list) }

type budgets []Budget

func (bs budgets) Allow(ctx context.Context, key string) error {
	for _, b := range bs {
		if err := b.Allow(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func (bs budgets) Spend(ctx context.Context, key string, u Usage) error {
	var errs []error
	for _, b := range bs {
		errs = append(errs, b.Spend(ctx, key, u))
	}
	return errors.Join(errs...)
}

// LimitFunc returns the tokens a key may spend per UTC day; 0 means unlimited.
type LimitFunc func(key string) int

// FixedLimit gives every key the same daily limit.
func FixedLimit(n int) LimitFunc { return func(string) int { return n } }

func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

type memKey struct{ key, day string }

// MemoryBudget is an in-process Budget. Counts are lost on restart and are
// not shared between processes.
type MemoryBudget struct {
	limit LimitFunc
	now   func() time.Time

	mu   sync.Mutex
	used map[memKey]int
}

// NewMemoryBudget returns a MemoryBudget; a nil limit means FixedLimit(DefaultDailyTokens).
func NewMemoryBudget(limit LimitFunc) *MemoryBudget {
	if limit == nil {
		limit = FixedLimit(DefaultDailyTokens)
	}
	return &MemoryBudget{limit: limit, now: time.Now, used: map[memKey]int{}}
}

// Allow implements Budget.
func (b *MemoryBudget) Allow(ctx context.Context, key string) error {
	n, _ := b.Used(ctx, key)
	if l := b.limit(key); l > 0 && n >= l {
		return ErrOverBudget
	}
	return nil
}

// Spend implements Budget.
func (b *MemoryBudget) Spend(_ context.Context, key string, u Usage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used[memKey{key, day(b.now())}] += u.Total()
	return nil
}

// Used returns the tokens the key has spent today (UTC).
func (b *MemoryBudget) Used(_ context.Context, key string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used[memKey{key, day(b.now())}], nil
}
