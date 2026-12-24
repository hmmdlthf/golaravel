package integration

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/credits"
)

func TestAICredits(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itc" + suffix() + "_"
			t.Cleanup(func() {
				for _, n := range []string{"accounts", "months", "entries", "uses", "settings"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + "credit_" + n)
				}
			})
			store, err := credits.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := store.Migrate(ctx); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			m, err := credits.New(credits.Config{
				Store:  store,
				Prices: credits.Prices{"m": {Input: 1000, Output: 5000}}, // $1 and $5 per million
				Free:   func(context.Context, string) (credits.Amount, error) { return credits.Credits(10), nil },
			})
			if err != nil {
				t.Fatal(err)
			}

			// settings survive a round trip
			if err := m.UpdateSettings(ctx, func(s *credits.Settings) error {
				s.Profit = credits.Profit{Percent: 40}
				s.Packs = []credits.Pack{{Key: "small", Name: "Small", Credits: 100, Prices: map[string]int64{"LKR": 3500}}}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if s, err := m.Settings(ctx); err != nil || s.Profit.Percent != 40 || s.Pack("small") == nil {
				t.Fatalf("settings: %+v, %v", s, err)
			}

			// one invoice reported many times at once adds its credits once
			var wg sync.WaitGroup
			var mu sync.Mutex
			added := 0
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ok, err := m.Add(ctx, credits.Entry{ID: "invoice:7", Account: "a", Kind: credits.Bought, Amount: credits.Credits(100), Note: "Small"})
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						t.Errorf("add: %v", err)
					}
					if ok {
						added++
					}
				}()
			}
			wg.Wait()
			if added != 1 {
				t.Fatalf("the invoice was added %d times", added)
			}

			// 20 calls at once, each 1,000 input tokens: $0.001 cost, 1.4 credits
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, err := m.Charge(ctx, "a", "chat", "m", ai.Usage{InputTokens: 1000}); err != nil {
						t.Errorf("charge: %v", err)
					}
				}()
			}
			wg.Wait()
			bal, err := m.Balance(ctx, "a")
			if err != nil {
				t.Fatal(err)
			}
			if bal.FreeLeft() != 0 || bal.Left() != credits.Credits(82) { // 10 free + 100 - 28
				t.Fatalf("after 20 calls: %+v", bal)
			}

			// another account is not touched, and an empty one is refused
			if bal, err = m.Balance(ctx, "b"); err != nil || bal.Left() != credits.Credits(10) {
				t.Fatalf("other account: %+v, %v", bal, err)
			}
			if _, err := m.Charge(ctx, "b", "sorting", "m", ai.Usage{InputTokens: 10_000}); err != nil {
				t.Fatal(err)
			}
			if err := m.Allow(ctx, "b"); !errors.Is(err, ai.ErrOverBudget) {
				t.Fatalf("empty account: want ErrOverBudget, got %v", err)
			}

			totals, err := m.Totals(ctx, credits.ByAccount, credits.Query{From: time.Now().Add(-time.Hour), Limit: 10})
			if err != nil || len(totals) != 2 {
				t.Fatalf("totals: %+v, %v", totals, err)
			}
			for _, tot := range totals {
				if tot.Key == "a" && (tot.Calls != 20 || tot.Cost != 20_000_000 || tot.Charged != credits.Credits(28) || tot.FromFree != credits.Credits(10)) {
					t.Fatalf("totals of a: %+v", tot)
				}
			}
			if uses, n, err := m.Uses(ctx, credits.Query{Account: "a", Limit: 5}); err != nil || n != 20 || len(uses) != 5 {
				t.Fatalf("uses: %d of %d, %v", len(uses), n, err)
			}
			if es, n, err := m.Entries(ctx, "a", 10, 0); err != nil || n != 1 || es[0].Amount != credits.Credits(100) {
				t.Fatalf("entries: %+v, %v", es, err)
			}
		})
	}
}
