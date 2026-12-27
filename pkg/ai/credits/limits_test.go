package credits

import (
	"context"
	"errors"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func limited(t *testing.T) (*Meter, *ai.MemoryBudget) {
	daily := ai.NewMemoryBudget(ai.FixedLimit(1000))
	return meter(t, func(c *Config) {
		c.Unpaid = daily
		c.Pays = func(_ context.Context, a string) (bool, error) { return a == "shop", nil }
	}), daily
}

func used(t *testing.T, b *ai.MemoryBudget, key string) int {
	t.Helper()
	n, err := b.Used(ctx, key)
	must(t, err)
	return n
}

func TestUnpaidLimit(t *testing.T) {
	m, daily := limited(t)
	b, err := m.Budget("chat", haiku)
	must(t, err)
	call := ai.Usage{InputTokens: 1000}
	for _, a := range []string{"shop", "partner"} {
		must(t, b.Allow(ctx, a))
		must(t, b.Spend(ctx, a, call))
	}
	if used(t, daily, "shop") != 0 || used(t, daily, "partner") != 1000 {
		t.Fatal("only accounts that don't pay use the daily limit")
	}
	must(t, b.Allow(ctx, "shop"))
	if err := b.Allow(ctx, "partner"); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatalf("partner: %v", err)
	}
	if _, n, err := m.Uses(ctx, Query{Account: "partner"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestPaidBy(t *testing.T) {
	m, daily := limited(t)
	b, err := m.PaidBy("platform", "requests", haiku)
	must(t, err)
	must(t, b.Allow(ctx, "shop"))
	must(t, b.Spend(ctx, "shop", ai.Usage{InputTokens: 1000}))
	if err := b.Allow(ctx, "shop"); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatalf("shop: %v", err)
	}
	must(t, b.Allow(ctx, "other"))
	must(t, m.Allow(ctx, "shop")) // its credits are untouched
	if balance(t, m, "shop").FreeUsed != 0 || used(t, daily, "platform") != 0 {
		t.Fatal("the work is the platform's")
	}
	if _, n, err := m.Uses(ctx, Query{Account: "platform"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := m.PaidBy("", "requests", haiku); !errors.Is(err, ErrNoAccount) {
		t.Fatal(err)
	}
	if _, err := m.PaidBy("platform", "requests", "nope"); !errors.Is(err, ErrNoPrice) {
		t.Fatal(err)
	}
}

func TestProviderFor(t *testing.T) {
	m, _ := limited(t)
	fake := ai.NewFake(&ai.Response{Text: "ok", Usage: ai.Usage{InputTokens: 1000}})
	p, err := m.ProviderFor(fake, "sort", haiku, "partner")
	must(t, err)
	_, err = p.Complete(For(ctx, "shop"), ai.Request{})
	must(t, err)
	if _, n, _ := m.Uses(ctx, Query{Account: "partner"}); n != 1 {
		t.Fatal("the call belongs to the provider's account")
	}
	if _, err := p.Complete(ctx, ai.Request{}); !errors.Is(err, ai.ErrOverBudget) {
		t.Fatal(err)
	}
	if _, err := m.ProviderFor(fake, "sort", haiku, ""); !errors.Is(err, ErrNoAccount) {
		t.Fatal(err)
	}
}
