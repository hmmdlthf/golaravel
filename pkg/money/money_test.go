package money

import (
	"math"
	"testing"
	"time"
)

func TestConvert(t *testing.T) {
	r := Rates{PerUSD: map[string]float64{"LKR": 300, "EUR": 0.9}}
	if v, ok := r.Convert(3000, "LKR", "USD"); !ok || v != 10 {
		t.Fatal(v, ok)
	}
	if v, ok := r.Convert(3000, "LKR", "EUR"); !ok || math.Abs(v-9) > 1e-9 {
		t.Fatal(v, ok)
	}
	if v, ok := r.Convert(5, "lkr", "LKR"); !ok || v != 5 {
		t.Fatal("same currency must be identity", v, ok)
	}
}

func TestConvertMissing(t *testing.T) {
	r := Rates{PerUSD: map[string]float64{"EUR": 0.9}}
	if _, ok := r.Convert(1, "LKR", "EUR"); ok {
		t.Fatal("missing base must fail")
	}
	r.PerUSD["LKR"] = 0
	if _, ok := r.Convert(1, "LKR", "EUR"); ok {
		t.Fatal("zero rate must fail")
	}
}

func TestFresh(t *testing.T) {
	now := time.Now()
	r := Rates{PerUSD: map[string]float64{"EUR": 0.9}, FetchedAt: now.Add(-73 * time.Hour)}
	if r.Fresh(now, 72*time.Hour) {
		t.Fatal("73h old must be stale")
	}
	r.FetchedAt = now.Add(-time.Hour)
	if !r.Fresh(now, 72*time.Hour) {
		t.Fatal("1h old must be fresh")
	}
	if (Rates{FetchedAt: now}).Fresh(now, time.Hour) {
		t.Fatal("empty rates are never fresh")
	}
}

func TestLookup(t *testing.T) {
	for _, c := range []string{"LKR", "usd", "EUR", "GBP", "INR", "AED", "SAR", "JPY", "KWD", "BHD", "OMR"} {
		if _, ok := Lookup(c); !ok {
			t.Errorf("%s missing", c)
		}
	}
	if _, ok := Lookup("XYZ"); ok {
		t.Fatal("XYZ is not a currency")
	}
	if c, _ := Lookup("jpy"); c.Code != "JPY" || c.Decimals != 0 {
		t.Fatal(c)
	}
}

func TestRound(t *testing.T) {
	cases := []struct {
		v    float64
		code string
		m    Rounding
		want float64
	}{
		{12.345, "USD", RoundNone, 12.35}, {12.01, "USD", RoundWhole, 13}, {12.00, "USD", RoundWhole, 12},
		{12.20, "USD", Round99, 12.99}, {12.995, "USD", Round99, 13.99}, {1234.4, "JPY", RoundNone, 1234},
		{1234.4, "JPY", Round99, 1235}, {1.23456, "KWD", RoundNone, 1.235},
		{12.99, "USD", Round99, 12.99}, {0, "USD", Round99, 0},
	}
	for _, c := range cases {
		if got := Round(c.v, c.code, c.m); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[[2]any]string{
		{1234.5, "USD"}: "USD 1,234.50", {1234.4, "JPY"}: "JPY 1,234", {-5.0, "LKR"}: "LKR -5.00",
		{1.2345, "KWD"}: "KWD 1.235", {1234567.0, "LKR"}: "LKR 1,234,567.00", {-1234.5, "USD"}: "USD -1,234.50",
	} {
		if got := Format(in[0].(float64), in[1].(string)); got != want {
			t.Errorf("%v: %q", in, got)
		}
	}
}
