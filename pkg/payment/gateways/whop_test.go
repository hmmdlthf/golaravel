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

	"github.com/hmmdlthf/golaravel"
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
	id, app, account, variant, status, substatus, failure string
	total, refunded                                       int64
	currency                                              string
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
		w = &fakeWhopPayment{id: next("pay_whop"), app: p.ID, account: payment.Pick(p.Data["whop_seller"], "biz_1"), variant: p.Data["whop_variant"], status: status,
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
		"GET /accounts/me": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"id": "biz_1"}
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
				if v := r.URL.Query().Get("variant_id"); (v == "" || p.variant == v) && p.account == r.URL.Query().Get("account_id") {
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

// fakeWhopStore adds saved cards and memberships to fakeWhop: enough of Whop
// to run a subscription's whole life.
type fakeWhopStore struct {
	mu       sync.Mutex
	setup    map[string]any
	member   map[string]any // the one membership
	pays     []map[string]any
	charges  []map[string]any // bodies of POST /payments
	keys     []string         // their idempotency keys
	variants []map[string]any
	configs  []map[string]any
	actions  []string
	outcome  []string // what a new charge says, each time it is read
	products int
	down     bool // POST /payments answers 502
}

func whopMoney(amount string) map[string]any {
	return map[string]any{"amount": amount, "currency": "usd"}
}

func (f *fakeWhopStore) pay(id, amount, state, reason string, meta map[string]any) map[string]any {
	st := strings.Split(state, "/")
	p := map[string]any{"id": id, "status": st[0], "substatus": st[1], "total": whopMoney(amount), "refunded_amount": whopMoney("0.00"),
		"metadata": meta, "billing_reason": reason, "failure_message": nil}
	if st[1] == "failed" {
		p["failure_message"] = "Card declined"
	}
	if reason != "one_time" {
		p["membership_id"] = "mem_1"
	}
	f.pays = append([]map[string]any{p}, f.pays...)
	return p
}

func (f *fakeWhopStore) api(t testing.TB) http.Handler {
	in := func(body []byte) (m map[string]any) { _ = json.Unmarshal(body, &m); return }
	locked := func(h answer) answer {
		return func(r *http.Request, b []byte) (int, any) { f.mu.Lock(); defer f.mu.Unlock(); return h(r, b) }
	}
	find := func(r *http.Request) map[string]any {
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/payments/"), "/")[0]
		for _, p := range f.pays {
			if p["id"] == id {
				return p
			}
		}
		t.Errorf("no payment for %s", r.URL.Path)
		return nil
	}
	return paymenttest.API(t, map[string]answer{
		"GET /accounts/me": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"id": "biz_1"}
		},
		"GET /products": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"data": []any{}} },
		"POST /products": locked(func(*http.Request, []byte) (int, any) {
			f.products++
			return 200, map[string]any{"id": "prod_1"}
		}),
		"POST /variants": locked(func(_ *http.Request, b []byte) (int, any) {
			f.variants = append(f.variants, in(b))
			return 200, map[string]any{"id": "plan_new"}
		}),
		"POST /checkout_configurations": locked(func(_ *http.Request, b []byte) (int, any) {
			m := in(b)
			f.configs = append(f.configs, m)
			out := map[string]any{"id": "ch_1", "purchase_url": "https://sandbox.whop.com/checkout/ch_1/", "variant": nil}
			if m["variant"] != nil {
				out["variant"] = map[string]any{"id": "plan_1"}
			}
			return 200, out
		}),
		"GET /setup_intents/*": locked(func(*http.Request, []byte) (int, any) { return 200, f.setup }),
		"DELETE /payment_methods/*": locked(func(r *http.Request, _ []byte) (int, any) {
			f.actions = append(f.actions, "delete "+r.URL.Path+"?"+r.URL.RawQuery)
			return 200, true
		}),
		"POST /payments": locked(func(r *http.Request, b []byte) (int, any) {
			if f.down {
				return 502, nil
			}
			m := in(b)
			f.charges, f.keys = append(f.charges, m), append(f.keys, r.Header.Get("Idempotency-Key"))
			amount, _ := m["variant"].(map[string]any)["initial_price"].(float64)
			if amount == 404 {
				return 404, map[string]any{"error": map[string]any{"message": "This PaymentToken was not found"}}
			}
			return 201, f.pay(next("pay_c"), payment.Decimal(int64(amount*100+.5), "USD"), "open/incomplete", "one_time", m["metadata"].(map[string]any))
		}),
		"GET /payments/*": locked(func(r *http.Request, _ []byte) (int, any) {
			p := find(r)
			if len(f.outcome) > 0 {
				st := strings.Split(f.outcome[0], "/")
				p["status"], p["substatus"], f.outcome = st[0], st[1], f.outcome[1:]
				if st[1] == "failed" {
					p["failure_message"] = "Card declined"
				}
			}
			return 200, p
		}),
		"POST /payments/*": locked(func(r *http.Request, b []byte) (int, any) {
			p, verb := find(r), r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			f.actions = append(f.actions, verb)
			switch verb {
			case "capture", "retry":
				p["status"], p["substatus"] = "paid", "succeeded"
				return 200, map[string]any{"id": p["id"], "status": "succeeded"}
			case "void":
				p["status"], p["substatus"] = "void", "canceled"
			case "refund":
				p["refunded_amount"] = p["total"]
				p["substatus"] = "refunded"
			}
			return 200, p
		}),
		"GET /payments": locked(func(*http.Request, []byte) (int, any) { return 200, map[string]any{"data": f.pays} }),
		"GET /memberships": locked(func(*http.Request, []byte) (int, any) {
			if f.member == nil {
				return 200, map[string]any{"data": []any{}}
			}
			return 200, map[string]any{"data": []any{f.member}}
		}),
		"GET /memberships/*": locked(func(*http.Request, []byte) (int, any) { return 200, f.member }),
		"POST /memberships/*": locked(func(r *http.Request, b []byte) (int, any) {
			verb := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			f.actions = append(f.actions, verb+" "+string(b))
			switch verb {
			case "pause":
				f.member["most_recent_action"] = "paused_at"
			case "resume":
				f.member["most_recent_action"] = "renewing_on"
			case "cancel":
				f.member["status"] = "canceled"
			case "change_variant":
				f.member["variant_id"] = in(b)["variant_id"]
			}
			return 200, f.member
		}),
	})
}

func whopStoreManager(t *testing.T) (*payment.Manager, *fakeWhopStore) {
	t.Helper()
	f := &fakeWhopStore{}
	srv := httptest.NewServer(f.api(t))
	t.Cleanup(srv.Close)
	reg := payment.NewRegistry()
	reg.Register(whop.Driver())
	m := payment.NewManager(payment.Options{BaseURL: "https://shop.test", Registry: reg})
	if err := m.SaveGateway(context.Background(), &payment.GatewayConfig{ID: "whop", Driver: "whop", Enabled: true,
		Settings: map[string]string{"api_key": "apik_test", "webhook_secret": "ws_1", "api_base": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	return m, f
}

func (f *fakeWhopStore) saveCard(t *testing.T, m *payment.Manager) *payment.PaymentMethod {
	t.Helper()
	ctx := context.Background()
	pm, err := m.SavePaymentMethod(ctx, "whop", payment.PreapprovalRequest{CustomerRef: "c1", Currency: "USD",
		Customer: payment.Customer{Email: "sam@example.com"}, SuccessURL: "https://shop.test/account", CancelURL: "https://shop.test/account?err=1"})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.configs[len(f.configs)-1]; c["mode"] != "setup" || c["variant"] != nil || !strings.Contains(pm.Action.URL, "email=sam%40example.com") {
		t.Fatalf("the card is not saved in setup mode: %v %s", c, pm.Action.URL)
	}
	f.setup = map[string]any{"id": "sint_1", "status": "succeeded", "member_id": "mber_1", "payment_method_id": "payt_1", "payment_method_type": "card",
		"payment_instrument": map[string]any{"card": map[string]any{"brand": "visa", "last4": "4242", "exp_month": 12, "exp_year": 2035}},
		"metadata":           map[string]any{"method_id": pm.ID}}
	r, body := whopEvent("setup_intent.succeeded", f.setup, "ws_1", "msg_setup")
	if _, err := m.HandleWebhook(ctx, "whop", r, body); err != nil {
		t.Fatal(err)
	}
	if pm, err = m.PaymentMethod(ctx, pm.ID); err != nil || pm.Status != payment.MethodActive || pm.Display() != "Visa •••• 4242 (12/35)" {
		t.Fatalf("saved card: %+v %v", pm, err)
	}
	return pm
}

func TestWhopSavedCard(t *testing.T) {
	ctx := context.Background()
	m, f := whopStoreManager(t)
	pm := f.saveCard(t, m)
	charge := func(amount int64, later bool, outcome ...string) *payment.Payment {
		t.Helper()
		f.outcome = outcome
		p, err := m.Charge(ctx, pm.ID, payment.ChargeRequest{Reference: "INV", Amount: amount, CaptureLater: later})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := charge(1250, false, "open/incomplete", "paid/succeeded")
	c := f.charges[0]
	if p.Status != payment.StatusPaid || c["member_id"] != "mber_1" || c["payment_method_id"] != "payt_1" || f.keys[0] != p.ID ||
		c["variant"].(map[string]any)["initial_price"] != 12.5 || c["capture"] != nil {
		t.Fatalf("charge: %+v from %v", p, c)
	}
	if p, err := m.Refund(ctx, p.ID, 0, ""); err != nil || p.Status != payment.StatusRefunded {
		t.Fatalf("refund of a charge: %+v %v", p, err)
	}
	if p := charge(1300, false, "open/failed"); p.Status != payment.StatusFailed || p.FailureReason != "Card declined" {
		t.Fatalf("declined charge: %+v", p)
	}
	if p := charge(40400, false); p.Status != payment.StatusFailed || !strings.Contains(p.FailureReason, "not found") {
		t.Fatalf("a card Whop doesn't have any more: %+v", p)
	}

	p = charge(1400, true, "authorized/requires_capture")
	if p.Status != payment.StatusAuthorized || f.charges[len(f.charges)-1]["capture"] != false {
		t.Fatalf("hold: %+v", p)
	}
	if _, err := m.Capture(ctx, p.ID, 700); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("a partial capture gave %v", err)
	}
	if p, err := m.Capture(ctx, p.ID, 0); err != nil || p.Status != payment.StatusPaid {
		t.Fatalf("capture: %+v %v", p, err)
	}
	p = charge(1500, true, "authorized/requires_capture")
	if p, err := m.Cancel(ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
		t.Fatalf("release: %+v %v", p, err)
	}

	// Whop breaks down: nobody knows whether the card was charged
	f.down = true
	p, err := m.Charge(ctx, pm.ID, payment.ChargeRequest{Reference: "INV", Amount: 1600})
	if err == nil || p == nil || p.Status != payment.StatusPending {
		t.Fatalf("charge without an answer: %+v %v", p, err)
	}
	f.pay("pay_lost", "16.00", "paid/succeeded", "one_time", map[string]any{"payment_id": p.ID})
	if p, err := m.Sync(ctx, p.ID); err != nil || p.Status != payment.StatusPaid {
		t.Fatalf("the charge isn't found again: %+v %v", p, err)
	}

	if _, err := m.RevokePaymentMethod(ctx, pm.ID); err != nil || f.actions[len(f.actions)-1] != "delete /payment_methods/payt_1?member_id=mber_1" {
		t.Fatalf("revoke: %v %v", err, f.actions)
	}
}

func TestWhopSubscription(t *testing.T) {
	ctx := context.Background()
	m, f := whopStoreManager(t)
	sub, err := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "GYM", Amount: 900, Currency: "USD", TrialDays: 14,
		SuccessURL: "https://shop.test/welcome", CancelURL: "https://shop.test/plans"})
	if err != nil {
		t.Fatal(err)
	}
	v := f.configs[0]["variant"].(map[string]any)
	if v["product_id"] != "prod_1" || v["billing_period"] != 30.0 || v["renewal_price"] != 9.0 || v["trial_period_days"] != 14.0 || f.products != 1 {
		t.Fatalf("Whop was asked for %v", v)
	}
	meta := map[string]any{"subscription_id": sub.ID}
	renews := time.Now().AddDate(0, 0, 14).UTC().Truncate(time.Second)
	f.member = map[string]any{"id": "mem_1", "status": "trialing", "variant_id": "plan_1", "product_id": "prod_1",
		"current_period_end": renews, "most_recent_action": "trialing", "metadata": meta}
	first := f.pay("pay_0", "0.00", "paid/succeeded", "subscription_create", meta)

	// the customer comes back; the address alone proves nothing
	other, _ := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "OTHER", Amount: 900, Currency: "USD"})
	app := golaravel.New()
	m.Routes(app.Router)
	back := func(id string) *payment.Subscription {
		app.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/payments/"+id+"/return?result=success&payment_id=pay_0", nil))
		s, err := m.Subscription(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := back(other.ID); s.Status != payment.SubPending {
		t.Fatalf("someone else's payment started a subscription: %+v", s)
	}
	if sub = back(sub.ID); sub.Status != payment.SubActive || sub.CyclesPaid != 0 || !sub.Trialing() || !sub.TrialEndsAt.Equal(renews) {
		t.Fatalf("after the sign-up: %+v", sub)
	}

	event := func(typ string, data map[string]any) *payment.Subscription {
		t.Helper()
		r, body := whopEvent(typ, data, "ws_1", next("msg_"))
		if _, err := m.HandleWebhook(ctx, "whop", r, body); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		s, _ := m.Subscription(ctx, sub.ID)
		return s
	}
	if s := event("payment.succeeded", first); s.CyclesPaid != 0 {
		t.Fatal("the free trial counts as a paid period")
	}
	f.member["status"] = "active"
	paid := f.pay("pay_1", "9.00", "paid/succeeded", "subscription_cycle", meta)
	event("payment.succeeded", paid)
	if s := event("payment.succeeded", paid); s.CyclesPaid != 1 || s.Status != payment.SubActive {
		t.Fatalf("after a renewal (told twice): %+v", s)
	}

	if sub, err = m.PauseSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubPaused {
		t.Fatalf("pause: %+v %v", sub, err)
	}
	stale := map[string]any{"id": "mem_1", "status": "active", "most_recent_action": "renewing_on", "metadata": meta}
	if s := event("membership.updated", stale); s.Status != payment.SubPaused {
		t.Fatalf("an old notification resumed it: %+v", s)
	}
	if sub, err = m.ResumeSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubActive {
		t.Fatalf("resume: %+v %v", sub, err)
	}
	if _, err := m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Interval: payment.Year}); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("another billing period gave %v", err)
	}
	if sub, err = m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Reference: "PRO", Amount: 1900}); err != nil || sub.Amount != 1900 {
		t.Fatalf("change: %+v %v", sub, err)
	}
	if v := f.variants[0]; v["renewal_price"] != 19.0 || v["billing_period"] != 30.0 || f.member["variant_id"] != "plan_new" {
		t.Fatalf("the new price: %v", v)
	}

	f.member["status"] = "past_due"
	declined := f.pay("pay_2", "19.00", "open/failed", "subscription_cycle", meta)
	if s := event("payment.failed", declined); s.Status != payment.SubPastDue || s.FailureReason != "Card declined" {
		t.Fatalf("declined renewal: %+v", s)
	}
	f.member["status"] = "active"
	if sub, err = m.RetrySubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubActive || sub.CyclesPaid != 2 {
		t.Fatalf("retry: %+v %v", sub, err)
	}
	// a renewal nobody told us about
	f.pay("pay_3", "19.00", "paid/succeeded", "subscription_cycle", meta)
	if sub, err = m.SyncSubscription(ctx, sub.ID); err != nil || sub.CyclesPaid != 3 {
		t.Fatalf("sync: %+v %v", sub, err)
	}
	pays, n, _ := m.SubscriptionPayments(ctx, sub.ID, 1, 10)
	if n != 3 {
		t.Fatalf("%d payments", n)
	}
	for _, p := range pays { // a period is refunded like any payment
		if p.GatewayRef != "pay_1" {
			continue
		}
		if p, err := m.Refund(ctx, p.ID, 0, ""); err != nil || p.Status != payment.StatusRefunded {
			t.Fatalf("refund of a period: %+v %v", p, err)
		}
	}
	if sub, err = m.CancelSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubCanceled ||
		f.actions[len(f.actions)-1] != `cancel {"cancel_at_period_end":false}` {
		t.Fatalf("cancel: %+v %v %v", sub, err, f.actions)
	}

	for _, r := range []payment.SubscriptionRequest{{Interval: payment.Day}, {Interval: payment.Year, IntervalCount: 2}} {
		r.Reference, r.Amount, r.Currency = "X", 100, "USD"
		if _, err := m.Subscribe(ctx, "whop", r); err == nil {
			t.Errorf("a period of %d %s was accepted", r.IntervalCount, r.Interval)
		}
	}
}

// whopSellerEvent is an event from the webhook for sellers' accounts.
func whopSellerEvent(account, typ string, data map[string]any, secret string) (*http.Request, []byte) {
	id := next("msg_s")
	body, _ := json.Marshal(map[string]any{"id": id, "type": typ, "account_id": account, "data": data})
	r := post(nil)
	whop.SignRequest(r, body, secret, id, time.Now())
	return r, body
}
