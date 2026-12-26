package gateways_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
	"github.com/hmmdlthf/golaravel/pkg/payment/whop"
)

// fakeWhop is a small Whop: checkouts, and the payments made at them.
type fakeWhop struct {
	mu        sync.Mutex
	checkouts []map[string]any // request bodies
	payments  map[string]*fakeWhopPayment
}

type fakeWhopPayment struct {
	id, app, variant, status, substatus, failure string
	total, refunded                              int64
	currency                                     string
}

func (p *fakeWhopPayment) json() map[string]any {
	m := func(n int64) map[string]any {
		return map[string]any{"amount": payment.Decimal(n, p.currency), "currency": p.currency, "decimals": 2}
	}
	return map[string]any{"id": p.id, "status": p.status, "substatus": p.substatus, "failure_message": p.failure,
		"total": m(p.total), "refunded_amount": m(p.refunded), "variant_id": p.variant,
		"metadata": map[string]any{"payment_id": p.app, "reference": "ORD-1"}}
}

// try records an attempt to pay p.
func (f *fakeWhop) try(p *payment.Payment, status, substatus string) *fakeWhopPayment {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.payments == nil {
		f.payments = map[string]*fakeWhopPayment{}
	}
	w := f.payments[p.ID+status]
	if w == nil {
		w = &fakeWhopPayment{id: next("pay_whop"), app: p.ID, variant: p.Data["whop_variant"], status: status,
			substatus: substatus, total: p.Amount, currency: strings.ToLower(p.Currency)}
		f.payments[p.ID+status] = w
	}
	return w
}

func (f *fakeWhop) api(t testing.TB) http.Handler {
	byID := func(path string) *fakeWhopPayment {
		id := strings.Split(strings.TrimPrefix(path, "/payments/"), "/")[0]
		for _, p := range f.payments {
			if p.id == id {
				return p
			}
		}
		t.Errorf("no Whop payment for %s", path)
		return &fakeWhopPayment{}
	}
	return paymenttest.API(t, map[string]answer{
		"GET /accounts": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"data": []any{map[string]any{"id": "biz_1"}}}
		},
		"POST /checkout_configurations": func(r *http.Request, body []byte) (int, any) {
			var in map[string]any
			_ = json.Unmarshal(body, &in)
			f.mu.Lock()
			f.checkouts = append(f.checkouts, in)
			f.mu.Unlock()
			id := next("ch_")
			return 200, map[string]any{"id": id, "purchase_url": "https://sandbox.whop.com/checkout/" + id + "/",
				"variant": map[string]any{"id": next("plan_")}}
		},
		"GET /payments": func(r *http.Request, _ []byte) (int, any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			data := []any{}
			for _, p := range f.payments {
				if v := r.URL.Query().Get("variant_id"); v == "" || p.variant == v {
					data = append(data, p.json())
				}
			}
			return 200, map[string]any{"data": data}
		},
		"GET /payments/*": func(r *http.Request, _ []byte) (int, any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return 200, byID(r.URL.Path).json()
		},
		"POST /payments/*": func(r *http.Request, body []byte) (int, any) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if !strings.HasSuffix(r.URL.Path, "/refund") {
				t.Errorf("unexpected call to %s", r.URL.Path)
			}
			p := byID(r.URL.Path)
			var in struct {
				Partial json.Number `json:"partial_amount"`
			}
			_ = json.Unmarshal(body, &in)
			n := p.total - p.refunded
			if in.Partial != "" {
				n, _ = payment.ParseDecimal(in.Partial.String(), p.currency)
			}
			p.refunded += n
			p.substatus = "partially_refunded"
			if p.refunded == p.total {
				p.substatus = "refunded"
			}
			return 200, p.json()
		},
	})
}

func whopEvent(typ string, data map[string]any, secret, id string) (*http.Request, []byte) {
	body, _ := json.Marshal(map[string]any{"id": id, "type": typ, "api_version": "v1", "account_id": "biz_1", "data": data})
	r := post(nil)
	whop.SignRequest(r, body, secret, id, time.Now())
	return r, body
}

func TestConformanceWhop(t *testing.T) {
	f := &fakeWhop{}
	paymenttest.Run(t, paymenttest.Provider{
		Driver: whop.Driver(),
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"api_key": "apik_test", "webhook_secret": secret, "api_base": api}
		},
		API: f.api,
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			w := f.try(p, "paid", "succeeded")
			return whopEvent("payment.succeeded", w.json(), secret, "msg_paid"+p.ID)
		},
		Failed: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			w := f.try(p, "open", "failed")
			return whopEvent("payment.failed", w.json(), secret, "msg_failed"+p.ID)
		},
		Refunds: true,
	})
}

func whopManager(t *testing.T, baseURL string) (*payment.Manager, *fakeWhop) {
	t.Helper()
	f := &fakeWhop{}
	srv := httptest.NewServer(f.api(t))
	t.Cleanup(srv.Close)
	reg := payment.NewRegistry()
	reg.Register(whop.Driver())
	m := payment.NewManager(payment.Options{BaseURL: baseURL, Registry: reg})
	if err := m.SaveGateway(context.Background(), &payment.GatewayConfig{ID: "whop", Driver: "whop", Enabled: true,
		Settings: map[string]string{"api_key": "apik_test", "webhook_secret": "ws_1", "api_base": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	return m, f
}

func whopCheckout(t *testing.T, m *payment.Manager, amount int64, currency string) *payment.Payment {
	t.Helper()
	p, err := m.Checkout(context.Background(), "whop", payment.CheckoutRequest{Reference: "ORD-1", Amount: amount, Currency: currency,
		Customer: payment.Customer{Email: "a+b@example.com"}, Items: []payment.Item{{Name: "Tea", Quantity: 2, UnitAmount: amount / 2}},
		SuccessURL: "https://shop.test/done", CancelURL: "https://shop.test/cart"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWhopCheckout(t *testing.T) {
	m, f := whopManager(t, "https://shop.test")
	p := whopCheckout(t, m, 1234, "USD")
	if !strings.HasSuffix(p.Action.URL, "?email=a%2Bb%40example.com") {
		t.Errorf("the page doesn't get the customer's email: %s", p.Action.URL)
	}
	whopCheckout(t, m, 1500, "JPY")
	for i, want := range []struct {
		price    float64
		currency string
	}{{12.34, "usd"}, {1500, "jpy"}} {
		v := f.checkouts[i]["variant"].(map[string]any)
		if v["initial_price"] != want.price || v["currency"] != want.currency {
			t.Errorf("Whop was asked for %v %v, want %v", v["initial_price"], v["currency"], want)
		}
		if v["force_create_new_plan"] != true || v["stock"] != 1.0 || v["unlimited_stock"] != false {
			t.Errorf("the checkout can be paid more than once: %v", v)
		}
	}
	if f.checkouts[0]["account_id"] != "biz_1" {
		t.Errorf("account: %v", f.checkouts[0]["account_id"])
	}

	m, _ = whopManager(t, "http://localhost:8080")
	if _, err := m.Checkout(context.Background(), "whop", payment.CheckoutRequest{Reference: "R", Amount: 100, Currency: "USD"}); err == nil ||
		!strings.Contains(err.Error(), "https://") {
		t.Errorf("a return address without https gave %v", err)
	}
}

// A customer whose card is declined tries again on the same page.
func TestWhopDeclinedThenPaid(t *testing.T) {
	ctx := context.Background()
	m, f := whopManager(t, "https://shop.test")
	p := whopCheckout(t, m, 1234, "USD")
	if got, err := m.Sync(ctx, p.ID); err != nil || got.Status != payment.StatusPending {
		t.Fatalf("before the customer paid: %v %v", got, err)
	}
	f.try(p, "open", "failed").failure = "Card declined"
	got, err := m.Sync(ctx, p.ID)
	if err != nil || got.Status != payment.StatusFailed || got.FailureReason != "Card declined" {
		t.Fatalf("after a decline: %+v %v", got, err)
	}
	f.try(p, "paid", "succeeded")
	if got, err = m.Sync(ctx, p.ID); err != nil || got.Status != payment.StatusPaid {
		t.Fatalf("after paying: %+v %v", got, err)
	}
}

func TestWhopRefunds(t *testing.T) {
	ctx := context.Background()
	m, f := whopManager(t, "https://shop.test")
	p := whopCheckout(t, m, 1234, "USD")
	w := f.try(p, "paid", "succeeded")
	if _, err := m.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.Refund(ctx, p.ID, 234, "damaged")
	if err != nil || got.Status != payment.StatusPartiallyRefunded || got.Refunded != 234 {
		t.Fatalf("partial refund: %+v %v", got, err)
	}

	// refunded in Whop's dashboard, and the app doesn't know yet
	f.mu.Lock()
	w.refunded += 500
	f.mu.Unlock()
	if _, err := m.Refund(ctx, p.ID, 100, ""); err == nil || !strings.Contains(err.Error(), "sync") {
		t.Fatalf("a refund on top of an unknown one gave %v", err)
	}
	refund := map[string]any{"id": "rf_1", "amount": 5, "status": "succeeded",
		"payment": map[string]any{"id": w.id, "total": 12.34, "metadata": map[string]any{"payment_id": p.ID}}}
	r, body := whopEvent("refund.created", refund, "ws_1", "msg_refund")
	if got, err = m.HandleWebhook(ctx, "whop", r, body); err != nil || got.Refunded != 734 || got.Status != payment.StatusPartiallyRefunded {
		t.Fatalf("refund webhook: %+v %v", got, err)
	}
	if got, err = m.Refund(ctx, p.ID, 0, ""); err != nil || got.Status != payment.StatusRefunded || got.Refunded != 1234 {
		t.Fatalf("refund of the rest: %+v %v", got, err)
	}
}

func TestWhopWebhooks(t *testing.T) {
	// the test vector in Whop's webhook guide
	body := []byte(`{"id":"msg_bQPHmO2eBnHYtWWuxAN9K3Xd","type":"payment.succeeded","api_version":"v1"}`)
	secret := "ws_" + strings.Repeat("0123456789abcdef", 4)
	if got := whop.Sign(body, secret, "msg_bQPHmO2eBnHYtWWuxAN9K3Xd", 1786381404); got != "v1,046B11XXOpx7zrQSTM+XYW8FwYZ+NqHCuvMDAF5Wr/A=" {
		t.Errorf("signature %s", got)
	}

	ctx := context.Background()
	m, _ := whopManager(t, "https://shop.test")
	r := post(nil)
	whop.SignRequest(r, body, "ws_1", "msg_old", time.Now().Add(-time.Hour))
	if _, err := m.HandleWebhook(ctx, "whop", r, body); !errors.Is(err, payment.ErrInvalidSignature) {
		t.Errorf("an old notification gave %v", err)
	}
	// other sales on the same Whop account, and events the driver doesn't use
	for typ, data := range map[string]map[string]any{
		"payment.succeeded":    {"id": "pay_x", "status": "paid", "metadata": nil},
		"refund.created":       {"id": "rf_x", "payment": map[string]any{"id": "pay_x", "metadata": map[string]any{}}},
		"membership.activated": {"id": "mem_x", "metadata": map[string]any{"payment_id": "x"}},
	} {
		r, b := whopEvent(typ, data, "ws_1", "msg_"+typ)
		if p, err := m.HandleWebhook(ctx, "whop", r, b); p != nil || err != nil {
			t.Errorf("%s for someone else gave %v %v", typ, p, err)
		}
	}
}
