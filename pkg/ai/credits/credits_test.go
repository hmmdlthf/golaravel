package credits

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/database"
)

const haiku = "claude-haiku-5-5"

var ctx = context.Background()

func sqliteStore(t *testing.T) Store {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "c.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	s, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func meter(t *testing.T, change func(*Config)) *Meter {
	t.Helper()
	cfg := Config{Store: sqliteStore(t), Prices: Claude(), Profit: Profit{Percent: 40},
		Free: func(context.Context, string) (Amount, error) { return Credits(10), nil }}
	if change != nil {
		change(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func balance(t *testing.T, m *Meter, a string) Balance {
	t.Helper()
	b, err := m.Balance(ctx, a)
	must(t, err)
	return b
}

func TestCost(t *testing.T) {
	ps := Claude()
	for _, c := range []struct {
		model string
		u     ai.Usage
		want  Nano
	}{
		{"claude-opus-5-5", ai.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}, 24_000_000_000},
		{haiku, ai.Usage{InputTokens: 100_000, OutputTokens: 1000}, 10_500_000},
		{haiku + "-20261001", ai.Usage{InputTokens: 10}, 1000},
		{haiku, ai.Usage{InputTokens: 100_001}, 50_000_500},
		// cached tokens count towards the long price
		{haiku, ai.Usage{InputTokens: 1, CacheReadTokens: 100_000}, 500 + 5_000_000},
		{haiku, ai.Usage{CacheReadTokens: 10, CacheWriteTokens: 10}, 1350},
	} {
		p, err := ps.Of(c.model)
		must(t, err)
		if got := p.Cost(c.u); got != c.want {
			t.Errorf("%s %+v = %d, want %d", c.model, c.u, got, c.want)
		}
	}
	for _, m := range []string{"", "claude-haiku-5", "claude-haiku-5-5-fast"} {
		if _, err := ps.Of(m); !errors.Is(err, ErrNoPrice) {
			t.Errorf("%q: %v", m, err)
		}
	}
}

func TestProfit(t *testing.T) {
	for _, c := range []struct {
		p    Profit
		cost Nano
		want Nano
	}{
		{Profit{}, 100, 100},
		{Profit{Percent: 40}, 100, 140},
		{Profit{Percent: 40, Kind: Margin}, 60, 100},
		{Profit{Percent: 12.5}, 100, 113}, // rounds up
		{Profit{Percent: 1000}, 9_000_000_000_000, 99_000_000_000_000},
	} {
		if got := c.p.Sell(c.cost); got != c.want {
			t.Errorf("%+v sells %d at %d, want %d", c.p, c.cost, got, c.want)
		}
	}
	for _, p := range []Profit{{Percent: -1}, {Percent: 1001}, {Percent: 96, Kind: Margin}, {Kind: "other"}} {
		if p.Check() == nil {
			t.Errorf("%+v is allowed", p)
		}
	}
}

func TestFreeThenBought(t *testing.T) {
	now := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	m := meter(t, func(c *Config) { c.Now = func() time.Time { return now } })
	// 50,000 tokens cost $0.005, sold at $0.007: 7 credits
	call := ai.Usage{InputTokens: 50_000}
	u, err := m.Charge(ctx, "a", "chat", haiku, call)
	must(t, err)
	if u.Charged != Credits(7) || u.FromFree != Credits(7) || u.Cost != 5_000_000 {
		t.Fatalf("%+v", u)
	}
	added, err := m.Add(ctx, Entry{ID: "invoice:1", Account: "a", Kind: Bought, Amount: Credits(5)})
	must(t, err)
	again, err := m.Add(ctx, Entry{ID: "invoice:1", Account: "a", Kind: Bought, Amount: Credits(5)})
	must(t, err)
	if !added || again {
		t.Fatal("an invoice's credits are added once", added, again)
	}
	if b := balance(t, m, "a"); b.Left() != Credits(8) || b.FreeLeft() != Credits(3) {
		t.Fatalf("%+v", b)
	}
	u, err = m.Charge(ctx, "a", "chat", haiku, call)
	must(t, err)
	if u.FromFree != Credits(3) {
		t.Fatalf("%+v", u)
	}
	must(t, m.Allow(ctx, "a"))
	// the call that uses the credits up still counts in full
	_, err = m.Charge(ctx, "a", "sort", haiku, call)
	must(t, err)
	b := balance(t, m, "a")
	if b.Bought != -Credits(6) || b.Left() != 0 || !b.Empty() {
		t.Fatalf("%+v", b)
	}
	if err := m.Allow(ctx, "a"); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatal(err)
	}
	must(t, m.Allow(ctx, "b")) // another account is untouched
	// the new month's free credits cover what was used too much
	now = now.Add(5 * time.Hour)
	if b := balance(t, m, "a"); b.Left() != Credits(4) || b.Renews.Month() != time.February {
		t.Fatalf("%+v", b)
	}
	ts, err := m.Totals(ctx, ByFeature, Query{Account: "a"})
	must(t, err)
	if len(ts) != 2 || ts[0].Key != "chat" || ts[0].Calls != 2 || ts[0].Charged != Credits(14) || ts[0].Cost != 10_000_000 || ts[0].Tokens.InputTokens != 100_000 {
		t.Fatalf("%+v", ts)
	}
	from, to := m.Month()
	uses, n, err := m.Uses(ctx, Query{From: from, To: to})
	must(t, err)
	if n != 0 || len(uses) != 0 {
		t.Fatal("nothing was used in the new month", n)
	}
}

func TestMonthStartsWhereTheAppIs(t *testing.T) {
	loc := time.FixedZone("Colombo", 5*3600+1800)
	now := time.Date(2026, 12, 31, 18, 29, 0, 0, time.UTC)
	m := meter(t, func(c *Config) { c.Location = loc; c.Now = func() time.Time { return now } })
	if b := balance(t, m, "a"); !b.Renews.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, loc)) {
		t.Fatal(b.Renews)
	}
	now = now.Add(time.Minute)
	if from, _ := m.Month(); from.Month() != time.January {
		t.Fatal(from)
	}
}

func TestAccountsThatDoNotPayAndUnlimited(t *testing.T) {
	m := meter(t, func(c *Config) {
		c.Pays = func(_ context.Context, a string) (bool, error) { return a != "app", nil }
		c.Free = func(context.Context, string) (Amount, error) { return Unlimited, nil }
	})
	for _, a := range []string{"app", "vip"} {
		u, err := m.Charge(ctx, a, "chat", haiku, ai.Usage{InputTokens: 90_000, OutputTokens: 90_000})
		must(t, err)
		must(t, m.Allow(ctx, a))
		if u.Cost == 0 || (a == "app") != (u.Charged == 0) || u.Charged != u.FromFree {
			t.Fatalf("%s: %+v", a, u)
		}
	}
	if b := balance(t, m, "vip"); !b.Unlimited || b.Bought != 0 {
		t.Fatalf("%+v", b)
	}
}

func TestSettings(t *testing.T) {
	m := meter(t, nil)
	s, err := m.Settings(ctx)
	must(t, err)
	if s.Profit.Percent != 40 {
		t.Fatalf("%+v", s)
	}
	must(t, m.UpdateSettings(ctx, func(s *Settings) error {
		s.Profit = Profit{Percent: 50, Kind: Margin}
		s.Packs = []Pack{{Key: "small", Name: "Small", Credits: 1000, Prices: map[string]int64{"LKR": 35000}}}
		return nil
	}))
	for name, bad := range map[string]func(*Settings) error{
		"profit":    func(s *Settings) error { s.Profit.Percent = -1; return nil },
		"same key":  func(s *Settings) error { s.Packs = append(s.Packs, s.Packs[0]); return nil },
		"no price":  func(s *Settings) error { s.Packs[0].Prices["LKR"] = 0; return nil },
		"no credit": func(s *Settings) error { s.Packs[0].Credits = 0; return nil },
		"colon":     func(s *Settings) error { s.Packs[0].Key = "a:b"; return nil },
	} {
		if err := m.UpdateSettings(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s, err = m.Settings(ctx)
	must(t, err)
	if s.Pack("small") == nil || s.Pack("small").Prices["LKR"] != 35000 || s.Pack("none") != nil {
		t.Fatalf("%+v", s)
	}
	u, err := m.Charge(ctx, "a", "chat", haiku, ai.Usage{InputTokens: 50_000})
	must(t, err)
	if u.Charged != Credits(10) {
		t.Fatal("the saved profit is used", u.Charged)
	}
	sells, costs := m.PackValue(1000, s.Profit)
	if sells != 1_000_000_000 || costs != 500_000_000 {
		t.Fatal(sells, costs)
	}
}

func TestBudgetAndProvider(t *testing.T) {
	var lost []error
	m := meter(t, func(c *Config) { c.OnError = func(_, _ string, err error) { lost = append(lost, err) } })
	if _, err := m.Budget("chat", "gpt"); !errors.Is(err, ErrNoPrice) {
		t.Fatal(err)
	}
	fake := ai.NewFake(&ai.Response{Text: "hi", Usage: ai.Usage{InputTokens: 100_000}}, &ai.Response{Text: "never"})
	if _, err := m.Provider(fake, "x", "gpt"); !errors.Is(err, ErrNoPrice) {
		t.Fatal(err)
	}
	p, err := m.Provider(fake, "sort", haiku)
	must(t, err)
	if _, err := p.Complete(ctx, ai.Request{}); !errors.Is(err, ErrNoAccount) {
		t.Fatal("a call must say who pays", err)
	}
	if _, err := p.Complete(For(ctx, "a"), ai.Request{}); err != nil { // 14 credits of 10
		t.Fatal(err)
	}
	if _, err := p.Complete(For(ctx, "a"), ai.Request{}); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatal(err)
	}
	if len(fake.Requests()) != 1 {
		t.Fatal("a refused call reached the provider")
	}
	b, err := m.Budget("chat", haiku)
	must(t, err)
	// spent also when the person has left
	gone, cancel := context.WithCancel(ctx)
	cancel()
	must(t, b.Spend(gone, "b", ai.Usage{InputTokens: 100_000}))
	if err := b.Allow(ctx, "b"); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatal(err)
	}
	if len(lost) != 0 {
		t.Fatal(lost)
	}
}

func TestConcurrentChargesLoseNothing(t *testing.T) {
	m := meter(t, nil)
	_, err := m.Add(ctx, Entry{Account: "a", Kind: Given, Amount: Credits(100)})
	must(t, err)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := m.Charge(ctx, "a", "chat", haiku, ai.Usage{InputTokens: 50_000}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if b := balance(t, m, "a"); b.FreeUsed != Credits(10) || b.Bought != -Credits(30) { // 110 - 140
		t.Fatalf("%+v", b)
	}
}

func TestAddChecks(t *testing.T) {
	m := meter(t, nil)
	for _, e := range []Entry{{Kind: Given, Amount: 1}, {Account: "a", Kind: Given}, {Account: "a", Kind: Bought, Amount: -1}, {Account: "a", Kind: "x", Amount: 1}} {
		if _, err := m.Add(ctx, e); err == nil {
			t.Errorf("%+v was added", e)
		}
	}
	_, err := m.Add(ctx, Entry{Account: "a", Kind: Adjusted, Amount: -Credits(2), Note: "refund", By: "staff"})
	must(t, err)
	es, n, err := m.Entries(ctx, "a", 10, 0)
	must(t, err)
	if n != 1 || es[0].Note != "refund" || es[0].By != "staff" || es[0].Amount != -Credits(2) {
		t.Fatalf("%+v", es)
	}
}

// Costly work takes bought credits only, and only when there is enough.
func TestBoughtBudget(t *testing.T) {
	unlimited := false
	m := meter(t, func(c *Config) {
		c.Free = func(context.Context, string) (Amount, error) {
			if unlimited {
				return Unlimited, nil
			}
			return Credits(1000), nil
		}
		c.Pays = func(_ context.Context, a string) (bool, error) { return a != "staff", nil }
	})
	one := ai.Usage{OutputTokens: 10_000}
	need, err := m.Estimate(ctx, haiku, one)
	must(t, err)
	b, err := m.BoughtBudget("pictures", haiku, one)
	must(t, err)
	for _, a := range []string{"shop", "staff"} {
		if err := b.Allow(ctx, a); !errors.Is(err, ai.ErrOverBudget) {
			t.Fatalf("%s has only free credits: %v", a, err)
		}
	}
	_, err = m.Add(ctx, Entry{Account: "shop", Kind: Bought, Amount: need - 1})
	must(t, err)
	if err := b.Allow(ctx, "shop"); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatalf("not enough for one call: %v", err)
	}
	_, err = m.Add(ctx, Entry{Account: "shop", Kind: Bought, Amount: need + 1})
	must(t, err)
	for i := range 2 {
		unlimited = i == 1 // also with a plan without a limit
		must(t, b.Allow(ctx, "shop"))
		must(t, b.Spend(ctx, "shop", one))
	}
	if got := balance(t, m, "shop"); got.Bought != 0 || got.FreeUsed != 0 {
		t.Fatalf("after two calls: %+v", got)
	}
	if _, err := m.BoughtBudget("pictures", "unknown", one); err == nil {
		t.Error("a model without a price")
	}
}
