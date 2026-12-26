package gateways_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
)

func promoSub(t *testing.T, m *payment.Manager, gateway string, c payment.PromoCode, i payment.Interval) (*payment.Subscription, error) {
	t.Helper()
	if err := m.SavePromoCode(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return m.Subscribe(context.Background(), gateway, payment.SubscriptionRequest{Reference: "PRO", Amount: 1000, Currency: "USD", Interval: i,
		PromoCode: c.Code, Customer: payment.Customer{Email: "a@example.com"}})
}

func TestStripeSubscriptionPromoCode(t *testing.T) {
	var coupon, checkout url.Values
	m := disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x"}, paymenttest.API(t, map[string]answer{
		"POST /v1/coupons": func(_ *http.Request, body []byte) (int, any) {
			coupon, _ = url.ParseQuery(string(body))
			return 200, map[string]any{"id": "co_1"}
		},
		"POST /v1/checkout/sessions": func(_ *http.Request, body []byte) (int, any) {
			checkout, _ = url.ParseQuery(string(body))
			return 200, map[string]any{"id": "cs_1", "url": "https://checkout.stripe.com/c/cs_1"}
		},
	}))
	for _, x := range []struct {
		code     payment.PromoCode
		interval payment.Interval
		want     string
	}{
		{payment.PromoCode{Code: "A1", Percent: 20}, payment.Month, "forever  20 "},
		{payment.PromoCode{Code: "A2", Percent: 20, Periods: 1}, payment.Week, "once  20 "},
		{payment.PromoCode{Code: "A3", AmountOff: 300, Currency: "USD", Periods: 3}, payment.Month, "repeating 3  300"},
		{payment.PromoCode{Code: "A4", Percent: 20, Periods: 2}, payment.Year, "repeating 24 20 "},
	} {
		if _, err := promoSub(t, m, "stripe", x.code, x.interval); err != nil {
			t.Fatal(err)
		}
		got := strings.Join([]string{coupon.Get("duration"), coupon.Get("duration_in_months"), coupon.Get("percent_off"), coupon.Get("amount_off")}, " ")
		if got != x.want || checkout.Get("discounts[0][coupon]") != "co_1" || checkout.Get("line_items[0][price_data][unit_amount]") != "1000" {
			t.Errorf("%s: coupon %q, want %q; checkout %v", x.code.Code, got, x.want, checkout)
		}
	}
	if _, err := promoSub(t, m, "stripe", payment.PromoCode{Code: "A5", Percent: 20, Periods: 2}, payment.Week); !errors.Is(err, payment.ErrNotSupported) {
		t.Errorf("two weeks at a discount gave %v", err)
	}
}

func TestWhopSubscriptionPromoCode(t *testing.T) {
	var promo map[string]any
	f := &fakeWhopStore{}
	store := f.api(t)
	m := disputeManager(t, "whop", map[string]string{"api_key": "k", "webhook_secret": "ws_1"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/promo_codes" {
			store.ServeHTTP(w, r)
			return
		}
		promo = nil
		_ = json.NewDecoder(r.Body).Decode(&promo)
		_, _ = w.Write([]byte(`{"id":"promo_1"}`))
	}))
	sub, err := promoSub(t, m, "whop", payment.PromoCode{Code: "LAUNCH", AmountOff: 250, Currency: "USD", Periods: 3}, payment.Month)
	if err != nil {
		t.Fatal(err)
	}
	code := "launch-" + sub.ID[len(sub.ID)-8:]
	if promo["code"] != code || promo["promo_type"] != "flat_amount" || promo["amount_off"] != 2.5 || promo["promo_duration_months"] != 3.0 ||
		promo["stock"] != 1.0 || promo["variant_ids"].([]any)[0] == "" {
		t.Errorf("Whop's promo code: %v", promo)
	}
	if u, _ := url.Parse(sub.Action.URL); u.Query().Get("promoCode") != code || u.Query().Get("email") != "a@example.com" {
		t.Errorf("the page is %s", sub.Action.URL)
	}
	if _, err := promoSub(t, m, "whop", payment.PromoCode{Code: "TWENTY", Percent: 20}, payment.Month); err != nil ||
		promo["promo_type"] != "percentage" || promo["amount_off"] != 20.0 || promo["promo_duration_months"] != 0.0 {
		t.Errorf("a percentage for good: %v %v", promo, err)
	}
}
