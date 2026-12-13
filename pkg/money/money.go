// Package money converts, rounds and formats amounts between currencies,
// using exchange rates quoted per US dollar and kept fresh by a Syncer.
package money

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Rates is a snapshot of exchange rates: how many units of each currency
// one US dollar buys, and when the source published them.
type Rates struct {
	PerUSD    map[string]float64
	FetchedAt time.Time
}

func (r Rates) perUSD(code string) (float64, bool) {
	code = strings.ToUpper(code)
	if code == "USD" {
		return 1, true
	}
	v, ok := r.PerUSD[code]
	return v, ok && v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}

// Convert turns amount in currency from into currency to via the US dollar
// cross rate. It reports false when either rate is missing or not positive.
func (r Rates) Convert(amount float64, from, to string) (float64, bool) {
	if strings.EqualFold(from, to) {
		return amount, true
	}
	f, ok1 := r.perUSD(from)
	t, ok2 := r.perUSD(to)
	if !ok1 || !ok2 {
		return 0, false
	}
	return amount / f * t, true
}

// Has reports whether the snapshot holds a usable rate for code.
func (r Rates) Has(code string) bool { _, ok := r.perUSD(code); return ok }

// Fresh reports whether the snapshot has rates published within maxAge of now.
func (r Rates) Fresh(now time.Time, maxAge time.Duration) bool {
	return len(r.PerUSD) > 0 && !r.FetchedAt.IsZero() && now.Sub(r.FetchedAt) <= maxAge
}

// Rounding is how converted item prices are rounded.
type Rounding string

const (
	RoundNone  Rounding = "none"  // the currency's own decimals
	RoundWhole Rounding = "whole" // up to the next whole unit
	Round99    Rounding = "99"    // up to the next price ending in .99
)

// eps absorbs binary float error (12.345 is stored as 12.34499…).
const eps = 1e-9

func roundTo(v float64, dec int) float64 {
	p := math.Pow10(dec)
	return math.Round(v*p+math.Copysign(eps*p, v)) / p
}

// Round rounds amount for currency code. whole and 99 round up; 99 on a
// currency without minor units behaves as whole. Zero and negative amounts
// are only rounded to the currency's decimals.
func Round(amount float64, code string, mode Rounding) float64 {
	dec := decimals(code)
	if amount <= 0 || (mode != RoundWhole && mode != Round99) {
		return roundTo(amount, dec)
	}
	n := math.Ceil(amount - eps)
	if mode == RoundWhole || dec == 0 {
		return n
	}
	if c := n - 0.01; c >= amount-eps {
		return roundTo(c, 2)
	}
	return roundTo(n+0.99, 2)
}

// Format writes amount as "USD 1,234.50": the code, thousands grouped by
// commas, and the currency's own decimals.
func Format(amount float64, code string) string {
	dec := decimals(code)
	neg := amount < 0
	v := roundTo(math.Abs(amount), dec)
	s := strconv.FormatFloat(v, 'f', dec, 64)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	if code != "" {
		b.WriteString(code)
		b.WriteByte(' ')
	}
	if neg && v != 0 {
		b.WriteByte('-')
	}
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if dec > 0 {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	return b.String()
}
