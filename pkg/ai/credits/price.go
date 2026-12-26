package credits

import (
	"fmt"
	"maps"
	"math/big"
	"regexp"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

// Nano is money in billionths of a US dollar: the price of one token is a
// whole number of them.
type Nano int64

// Dollars is n in US dollars.
func (n Nano) Dollars() float64 { return float64(n) / 1e9 }

// Price is what one token of a model costs. A price of $4 per million tokens
// is 4000.
type Price struct {
	Input, Output         Nano
	CacheRead, CacheWrite Nano

	// Long replaces the price of a call whose prompt, cached tokens
	// included, is over LongOver tokens (nil: one price for all).
	LongOver int
	Long     *Price
}

// Cost is what the call cost at this price.
func (p Price) Cost(u ai.Usage) Nano {
	if p.Long != nil && u.Prompt() > p.LongOver {
		return p.Long.Cost(u)
	}
	return Nano(u.InputTokens)*p.Input + Nano(u.OutputTokens)*p.Output +
		Nano(u.CacheReadTokens)*p.CacheRead + Nano(u.CacheWriteTokens)*p.CacheWrite
}

// Prices are the prices of models by their ID.
type Prices map[string]Price

// With is ps and the prices of more, which win: Claude().With(gemini.Prices()).
func (ps Prices) With(more Prices) Prices {
	out := maps.Clone(ps)
	maps.Copy(out, more)
	return out
}

// dated is the release date some model IDs end with.
var dated = regexp.MustCompile(`[-@]\d{8}$`)

// Of is the price of a model, whose ID may end with a release date.
func (ps Prices) Of(model string) (Price, error) {
	if p, ok := ps[model]; ok {
		return p, nil
	}
	if p, ok := ps[dated.ReplaceAllString(model, "")]; ok {
		return p, nil
	}
	return Price{}, fmt.Errorf("%w: %q", ErrNoPrice, model)
}

// Claude are Anthropic's list prices, as published in December 2026
// (platform.claude.com/docs/en/about-claude/pricing). CacheWrite is the
// five-minute cache's. Check them when you start using another model.
func Claude() Prices {
	opus5 := Price{Input: 5000, Output: 25000, CacheRead: 500, CacheWrite: 6250}
	opus55 := Price{Input: 4000, Output: 20000, CacheRead: 200, CacheWrite: 5000}
	sonnet55 := Price{Input: 2000, Output: 10000, CacheRead: 100, CacheWrite: 2500}
	return Prices{
		"claude-opus-5-6":   opus55,
		"claude-opus-5-5":   opus55,
		"claude-opus-5":     opus5,
		"claude-opus-4-8":   opus5,
		"claude-sonnet-5-6": sonnet55,
		"claude-sonnet-5-5": sonnet55,
		"claude-haiku-5-5": {
			Input: 100, Output: 500, CacheRead: 10, CacheWrite: 125,
			LongOver: 100_000,
			Long:     &Price{Input: 500, Output: 2500, CacheRead: 50, CacheWrite: 625},
		},
	}
}

// Ways to read a profit percentage.
const (
	// Markup adds the percentage to the cost: 40 sells a cost of 100 at 140.
	Markup = "markup"
	// Margin is the share of the selling price that is profit: 40 sells a
	// cost of 60 at 100.
	Margin = "margin"
)

// Profit is what is earned on top of the cost of AI.
type Profit struct {
	Percent float64 `json:"percent"`
	Kind    string  `json:"kind"` // Markup (also when empty) or Margin
}

// Check reports a profit that cannot be used.
func (p Profit) Check() error {
	switch {
	case p.Kind != "" && p.Kind != Markup && p.Kind != Margin:
		return fmt.Errorf("%w: profit kind %q", ErrInvalid, p.Kind)
	case !(p.Percent >= 0): // NaN too
		return fmt.Errorf("%w: the profit can't be below 0%%", ErrInvalid)
	case p.Kind == Margin && p.Percent > 95:
		return fmt.Errorf("%w: a profit of the selling price can't be over 95%%", ErrInvalid)
	case p.Percent > 1000:
		return fmt.Errorf("%w: the profit can't be over 1000%%", ErrInvalid)
	}
	return nil
}

// Sell is the selling price of a cost, rounded up.
func (p Profit) Sell(cost Nano) Nano {
	const whole = 10_000 // hundredths of a percent
	pts := int64(p.Percent*100 + 0.5)
	num, den := whole+pts, int64(whole)
	if p.Kind == Margin {
		num, den = whole, whole-pts
	}
	n := new(big.Int).Mul(big.NewInt(int64(cost)), big.NewInt(num))
	n.Add(n, big.NewInt(den-1))
	return Nano(n.Div(n, big.NewInt(den)).Int64())
}
