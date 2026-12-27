package gateways_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
)

func TestStripeOnPage(t *testing.T) {
	ctx := context.Background()
	var sent []url.Values
	var versions []string
	api := paymenttest.API(t, map[string]answer{
		"POST /v1/checkout/sessions": func(r *http.Request, body []byte) (int, any) {
			f, _ := url.ParseQuery(string(body))
			sent, versions = append(sent, f), append(versions, r.Header.Get("Stripe-Version"))
			return 200, map[string]any{"id": "cs_1", "client_secret": "cs_1_secret"}
		},
		"POST /v1/customers": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"id": "cus_1"} },
	})
	m := disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x", "publishable_key": "pk_test_1"}, api)
	req := order
	req.OnPage = true
	p, err := m.Checkout(ctx, "stripe", req)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"client_secret": "cs_1_secret", "publishable_key": "pk_test_1"}
	if p.Action.Type != payment.ActionOnPage || !reflect.DeepEqual(p.Action.Fields, want) {
		t.Fatalf("action %+v", p.Action)
	}
	if _, err := m.SavePaymentMethod(ctx, "stripe", payment.PreapprovalRequest{CustomerRef: "c", OnPage: true, Customer: order.Customer}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Subscribe(ctx, "stripe", payment.SubscriptionRequest{Reference: "S", Amount: 500, Currency: "USD", Interval: payment.Month, OnPage: true}); err != nil {
		t.Fatal(err)
	}
	for i, f := range sent {
		if f.Get("ui_mode") != "embedded_page" || !strings.HasPrefix(f.Get("return_url"), "https://shop.test/payments/") ||
			f.Has("success_url") || f.Has("cancel_url") || f.Has("payment_method_types[0]") || versions[i] == "" {
			t.Errorf("session %d (%s): %v", i, versions[i], f)
		}
	}
	if len(sent) != 3 || sent[1].Get("allowed_payment_method_types[0]") != "card" {
		t.Errorf("sent %v", sent)
	}
	form, err := m.OnPageHTML(ctx, p.ID, "n1")
	if err != nil || !strings.Contains(form, `<script src="https://js.stripe.com/`) || strings.Count(form, ` nonce="n1"`) != 2 {
		t.Errorf("%s %v", form, err)
	}

	m = disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x"}, api)
	if _, err := m.Checkout(ctx, "stripe", req); err == nil || !strings.Contains(err.Error(), "publishable key") {
		t.Errorf("without the publishable key: %v", err)
	}
}

func TestWhopOnPage(t *testing.T) {
	ctx := context.Background()
	m, _ := whopStoreManager(t)
	check := func(id string, a *payment.Action) {
		t.Helper()
		if a.Type != payment.ActionOnPage || !strings.HasPrefix(a.Fields["checkout_configuration"], "ch_") ||
			a.Fields["environment"] != "sandbox" || a.Fields["email"] != "a+b@example.com" || a.URL == "" {
			t.Errorf("action %+v", a)
		}
		form, err := m.OnPageHTML(ctx, id, "")
		if err != nil || !strings.Contains(form, "elements.js\" data-whop-elements></script>") {
			t.Errorf("%s %v", form, err)
		}
	}
	who := payment.Customer{Email: "a+b@example.com"}
	p, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "R", Amount: 100, Currency: "USD", OnPage: true, Customer: who})
	if err != nil {
		t.Fatal(err)
	}
	check(p.ID, p.Action)
	pm, err := m.SavePaymentMethod(ctx, "whop", payment.PreapprovalRequest{CustomerRef: "c", Currency: "USD", OnPage: true, Customer: who})
	if err != nil {
		t.Fatal(err)
	}
	check(pm.ID, pm.Action)
	sub, err := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "S", Amount: 900, Currency: "USD", Interval: payment.Month, OnPage: true, Customer: who})
	if err != nil {
		t.Fatal(err)
	}
	check(sub.ID, sub.Action)
}

func TestWhopResolutionCenter(t *testing.T) {
	ctx := context.Background()
	f := &fakeWhop{}
	pay := f.api(t)
	c := map[string]any{"id": "reso_1", "status": "awaiting_merchant", "outcome": nil, "available_actions": []string{"accept", "deny", "request_info"},
		"amount": 12.34, "currency": "usd", "reason": "product_not_received", "response_due_at": "2030-01-02T03:04:05Z",
		"created_at": "2026-12-01T00:00:00Z", "payment": map[string]any{"id": ""}}
	calls := map[string]string{}
	m := disputeManager(t, "whop", map[string]string{"api_key": "k", "webhook_secret": "ws_1"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/resolution") && !strings.HasPrefix(r.URL.Path, "/disputes") {
			pay.ServeHTTP(w, r)
			return
		}
		post := func(status string, actions ...string) answer {
			return func(r *http.Request, b []byte) (int, any) {
				calls[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]] = string(b)
				c["status"], c["available_actions"] = status, actions
				return 200, c
			}
		}
		paymenttest.API(t, map[string]answer{
			"GET /disputes": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"data": []any{}} },
			"GET /resolution_center_cases": func(r *http.Request, _ []byte) (int, any) {
				if r.URL.Query().Get("account_id") != "biz_1" {
					t.Errorf("listed %s", r.URL)
				}
				return 200, map[string]any{"data": []any{c}, "page_info": map[string]any{"has_next_page": false}}
			},
			"GET /resolution_center_cases/reso_1":               func(*http.Request, []byte) (int, any) { return 200, c },
			"POST /resolution_center_cases/reso_1/request_info": post("awaiting_customer"),
			"POST /resolution_center_cases/reso_1/deny":         post("under_review"),
			"POST /resolution_center_cases/reso_1/reply":        post("under_review"),
			"POST /resolution_center_cases/reso_1/accept": func(r *http.Request, b []byte) (int, any) {
				c["outcome"] = "customer_won"
				return post("closed")(r, b)
			},
		}).ServeHTTP(w, r)
	}))
	p := whopCheckout(t, m, 1234, "USD")
	w := f.try(p, "paid", "succeeded")
	if _, err := m.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	c["payment"] = map[string]any{"id": w.id}
	hook := func(typ string) {
		t.Helper()
		r, body := whopEvent("resolution_center_case."+typ, map[string]any{"id": "reso_1"}, "ws_1", next("msg_"))
		if _, err := m.HandleWebhook(ctx, "whop", r, body); err != nil {
			t.Fatal(err)
		}
	}

	hook("created")
	d := onlyDispute(t, m)
	if !d.AtGateway || !d.Inquiry || d.PaymentID != p.ID || d.Amount != 1234 || d.Status != payment.DisputeNeedsResponse || d.DueAt.Year() != 2030 {
		t.Fatalf("recorded %+v", d)
	}
	if d, err := m.AskCustomer(ctx, d.ID, "Which address?"); err != nil || d.Status != payment.DisputeUnderReview || calls["request_info"] != `{"message":"Which address?"}` {
		t.Fatalf("asked %+v %v %v", d, err, calls)
	}

	c["status"], c["available_actions"] = "awaiting_merchant", []string{"deny"}
	hook("updated")
	if _, err := m.AcceptDispute(ctx, d.ID); err == nil || !strings.Contains(err.Error(), "deny") {
		t.Fatalf("an action Whop doesn't offer gave %v", err)
	}
	d, err := m.RespondDispute(ctx, d.ID, payment.DisputeEvidence{Notes: "It arrived.", TrackingNumber: "T1"})
	if err != nil || d.Status != payment.DisputeUnderReview || calls["deny"] != `{"message":"It arrived.\nTracking number: T1"}` {
		t.Fatalf("answered %+v %v %v", d, err, calls)
	}

	// more questions, then the seller gives in
	c["status"], c["available_actions"] = "awaiting_merchant", []string{"reply", "accept"}
	if n, err := m.SyncDisputes(ctx, "whop", d.OpenedAt); err != nil || n != 1 {
		t.Fatalf("synced %d %v", n, err)
	}
	if d, err = m.AcceptDispute(ctx, d.ID); err != nil || d.Status != payment.DisputeLost || !d.AtGateway {
		t.Fatalf("accepted %+v %v", d, err)
	}
}

func TestWhopPaymentRules(t *testing.T) {
	ctx := context.Background()
	var log []string
	rule := map[string]any{}
	set := func(kv map[string]any) answer {
		return func(r *http.Request, b []byte) (int, any) {
			log = append(log, r.Method+" "+r.URL.Path)
			_ = json.Unmarshal(b, &rule)
			for k, v := range kv {
				rule[k] = v
			}
			return 200, rule
		}
	}
	m := disputeManager(t, "whop", map[string]string{"api_key": "k", "webhook_secret": "ws_1", "account_id": "biz_1"}, paymenttest.API(t, map[string]answer{
		"GET /payment_rules/fields": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"data": []any{map[string]any{"field": "card_brand", "type": "string", "operators": []string{"eq"},
				"options": []any{map[string]any{"label": "Visa", "value": "visa"}}}}}
		},
		"GET /payment_rules": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("after") == "" {
				return 200, map[string]any{"data": []any{map[string]any{"id": "gone", "status": "deleted"}}, "page_info": map[string]any{"has_next_page": true, "end_cursor": "x"}}
			}
			return 200, map[string]any{"data": []any{rule}}
		},
		"POST /payment_rules":                    set(map[string]any{"id": "prule_1", "status": "active"}),
		"POST /payment_rules/prule_1/replace":    set(map[string]any{"id": "prule_2", "status": "active"}),
		"PATCH /payment_rules/prule_2":           set(nil),
		"POST /payment_rules/prule_2/deactivate": set(map[string]any{"status": "inactive"}),
		"DELETE /payment_rules/prule_2":          set(nil),
	}))
	fields, err := m.RuleFields(ctx, "whop")
	if err != nil || len(fields) != 1 || fields[0].Options["visa"] != "Visa" {
		t.Errorf("fields %v %v", fields, err)
	}
	r, err := m.SavePaymentRule(ctx, "whop", payment.PaymentRule{Name: "Big", Action: payment.RuleReview,
		Conditions: []payment.RuleCondition{{Field: "amount_in_usd", Operator: "gt", Value: 500}}})
	if err != nil || r.ID != "prule_1" || r.Disabled || rule["account_id"] != "biz_1" || len(r.Conditions) != 1 {
		t.Fatalf("made %+v %v", r, err)
	}
	r.Name, r.Action, r.Disabled = "Very big", payment.RuleBlock, true
	if r, err = m.SavePaymentRule(ctx, "whop", *r); err != nil || r.ID != "prule_2" || !r.Disabled || r.Name != "Very big" || r.Action != payment.RuleBlock {
		t.Fatalf("changed %+v %v", r, err)
	}
	if list, err := m.PaymentRules(ctx, "whop"); err != nil || len(list) != 1 || list[0].ID != "prule_2" {
		t.Errorf("listed %v %v", list, err)
	}
	if err := m.DeletePaymentRule(ctx, "whop", r.ID); err != nil {
		t.Error(err)
	}
	want := "POST /payment_rules,POST /payment_rules/prule_1/replace,PATCH /payment_rules/prule_2,POST /payment_rules/prule_2/deactivate,DELETE /payment_rules/prule_2"
	if got := strings.Join(log, ","); got != want {
		t.Errorf("calls %s", got)
	}
}
