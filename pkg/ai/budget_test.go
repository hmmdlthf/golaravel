package ai

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

type testBudget interface {
	Budget
	Used(ctx context.Context, key string) (int, error)
	setNow(func() time.Time)
}

func (b *MemoryBudget) setNow(f func() time.Time) { b.now = f }
func (b *SQLBudget) setNow(f func() time.Time)    { b.now = f }

func newSQLBudgetForTest(t *testing.T, limit LimitFunc) *SQLBudget {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "ai.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	b, err := NewSQLBudget(db, database.SQLite, limit, "x_")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := b.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate %d: %v", i, err)
		}
	}
	return b
}

func TestBudget(t *testing.T) {
	impls := map[string]func(t *testing.T, limit LimitFunc) testBudget{
		"memory": func(t *testing.T, limit LimitFunc) testBudget { return NewMemoryBudget(limit) },
		"sql":    func(t *testing.T, limit LimitFunc) testBudget { return newSQLBudgetForTest(t, limit) },
	}
	for name, mk := range impls {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			overBudget := func(b Budget, key string) bool {
				return errors.Is(b.Allow(ctx, key), ErrOverBudget)
			}

			t.Run("limit and days", func(t *testing.T) {
				b := mk(t, FixedLimit(100))
				clock := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
				b.setNow(func() time.Time { return clock })

				must(b.Allow(ctx, "t1"))
				must(b.Spend(ctx, "t1", Usage{InputTokens: 60, OutputTokens: 30}))
				if n, err := b.Used(ctx, "t1"); err != nil || n != 90 {
					t.Fatalf("Used = %d, %v; want 90", n, err)
				}
				must(b.Allow(ctx, "t1"))
				must(b.Spend(ctx, "t1", Usage{InputTokens: 10, OutputTokens: 0}))
				if !overBudget(b, "t1") {
					t.Fatal("want ErrOverBudget at the limit")
				}
				must(b.Allow(ctx, "t2"))

				clock = clock.Add(24 * time.Hour)
				must(b.Allow(ctx, "t1"))
				if n, err := b.Used(ctx, "t1"); err != nil || n != 0 {
					t.Fatalf("Used on new day = %d, %v; want 0", n, err)
				}
			})

			t.Run("day is UTC", func(t *testing.T) {
				b := mk(t, FixedLimit(10))
				loc := time.FixedZone("x", 12*3600)
				// 2026-12-14 02:00 in UTC+12 is still 2026-12-13 14:00 UTC.
				b.setNow(func() time.Time { return time.Date(2026, 12, 14, 2, 0, 0, 0, loc) })
				must(b.Spend(ctx, "k", Usage{InputTokens: 10, OutputTokens: 0}))
				b.setNow(func() time.Time { return time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC) })
				if !overBudget(b, "k") {
					t.Fatal("same UTC day should share the total")
				}
			})

			t.Run("zero limit is unlimited", func(t *testing.T) {
				b := mk(t, FixedLimit(0))
				must(b.Spend(ctx, "t1", Usage{InputTokens: 1_000_000, OutputTokens: 0}))
				must(b.Allow(ctx, "t1"))
			})

			t.Run("nil limit defaults", func(t *testing.T) {
				b := mk(t, nil)
				must(b.Spend(ctx, "t1", Usage{InputTokens: 199_999, OutputTokens: 0}))
				must(b.Allow(ctx, "t1"))
				must(b.Spend(ctx, "t1", Usage{InputTokens: 1, OutputTokens: 0}))
				if !overBudget(b, "t1") {
					t.Fatal("want ErrOverBudget at DefaultDailyTokens")
				}
			})
		})
	}

	if _, err := NewSQLBudget(nil, database.SQLite, nil, "bad name;"); err == nil {
		t.Fatal("bad prefix accepted")
	}
}
