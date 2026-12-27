package gateways_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
	"github.com/hmmdlthf/golaravel/pkg/payment/stripe"
)

var invoiceDue = time.Now().AddDate(0, 1, 0).Truncate(time.Second)

func sendInvoice(m *payment.Manager, gateway string) (*payment.Payment, error) {
	return m.SendInvoice(context.Background(), gateway, payment.InvoiceRequest{DueAt: invoiceDue, Memo: "Thank you",
		CheckoutRequest: payment.CheckoutRequest{Reference: "INV-7", Amount: 2500, Currency: "USD", ShippingAmount: 500,
			Items: []payment.Item{{Name: "Mug", Quantity: 2, UnitAmount: 1000}},
			Customer: payment.Customer{FirstName: "Ann", Email: "a@example.com",
				Address: &payment.Address{Line1: "1 Main St", City: "Austin", Region: "TX", PostalCode: "78701", Country: "US"}}}})
}

func TestStripeInvoices(t *testing.T) {
	ctx := context.Background()
	var made url.Values
	var items, calls []string
	status, fail := "open", false
	step := func(r *http.Request, _ []byte) (int, any) {
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v1/invoices/"))
		if fail && strings.HasSuffix(r.URL.Path, "/send") || r.Method == http.MethodDelete {
			return 400, map[string]any{"error": map[string]any{"message": "no"}}
		}
		return 200, map[string]any{"id": "in_1", "status": status, "hosted_invoice_url": "https://invoice.stripe.com/i/1",
			"metadata": map[string]any{"payment_id": made.Get("metadata[payment_id]")}}
	}
	var refund url.Values
	m := disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x"}, paymenttest.API(t, map[string]answer{
		"POST /v1/customers": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"id": "cus_1"} },
		"POST /v1/invoices": func(_ *http.Request, b []byte) (int, any) {
			made, _ = url.ParseQuery(string(b))
			return 200, map[string]any{"id": "in_1", "status": "draft"}
		},
		"POST /v1/invoiceitems": func(_ *http.Request, b []byte) (int, any) {
			v, _ := url.ParseQuery(string(b))
			items = append(items, v.Get("invoice")+" "+v.Get("description")+" "+v.Get("amount"))
			return 200, map[string]any{"id": "ii_1"}
		},
		"POST /v1/invoices/in_1/finalize": step, "POST /v1/invoices/in_1/send": step, "POST /v1/invoices/in_1/void": step,
		"DELETE /v1/invoices/in_1": step, "GET /v1/invoices/in_1": step,
		"GET /v1/payment_intents/pi_1": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"id": "pi_1"} },
		"GET /v1/invoice_payments": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("invoice") == "in_1" {
				return 200, map[string]any{"data": []any{map[string]any{"payment": map[string]any{"payment_intent": "pi_1"}}}}
			}
			return 200, map[string]any{"data": []any{map[string]any{"invoice": "in_1"}}}
		},
		"POST /v1/refunds": func(_ *http.Request, b []byte) (int, any) {
			refund, _ = url.ParseQuery(string(b))
			return 200, map[string]any{"id": "re_1", "status": "succeeded"}
		},
	}))
	event := func(id, typ string, obj map[string]any) *payment.Payment {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"id": id, "type": typ, "data": map[string]any{"object": obj}})
		r := post(body)
		r.Header.Set("Stripe-Signature", stripe.SignatureHeader(body, "whsec_x", time.Now()))
		p, err := m.HandleWebhook(ctx, "stripe", r, body)
		if err != nil || p == nil {
			t.Fatalf("%s: %v %v", typ, p, err)
		}
		return p
	}

	p, err := sendInvoice(m, "stripe")
	if err != nil || p.Action.URL != "https://invoice.stripe.com/i/1" || p.GatewayRef != "in_1" {
		t.Fatalf("sent %+v %v", p, err)
	}
	if strings.Join(items, ",") != "in_1 2 × Mug 2000,in_1 Shipping 500" || strings.Join(calls, ",") != "POST in_1/finalize,POST in_1/send" ||
		made.Get("collection_method") != "send_invoice" || made.Get("due_date") == "" || made.Get("description") != "Thank you" {
		t.Errorf("items %v, calls %v, invoice %v", items, calls, made)
	}
	in := map[string]any{"id": "in_1", "status": "open", "metadata": map[string]any{"payment_id": p.ID}}
	if p := event("e1", "invoice.payment_failed", in); p.Status != payment.StatusPending {
		t.Errorf("a decline made it %s", p.Status)
	}
	in["status"] = "paid"
	if p := event("e2", "invoice.paid", in); p.Status != payment.StatusPaid {
		t.Errorf("paid gave %s", p.Status)
	}
	status = "paid"
	if _, err := m.Refund(ctx, p.ID, 1000, ""); err != nil || refund.Get("payment_intent") != "pi_1" {
		t.Errorf("refund %v %v", refund, err)
	}
	if p := event("e3", "charge.refunded", map[string]any{"amount": 2500, "amount_refunded": 2500, "payment_intent": "pi_1"}); p.Status != payment.StatusRefunded {
		t.Errorf("refunded in the dashboard gave %s", p.Status)
	}

	status, fail, calls = "open", true, nil
	if p, err := sendInvoice(m, "stripe"); err == nil || p.Status != payment.StatusFailed ||
		strings.Join(calls, ",") != "POST in_1/finalize,POST in_1/send,DELETE in_1,POST in_1/void" {
		t.Errorf("failed to send: %+v %v %v", p, err, calls)
	}
	fail = false
	if p, err = sendInvoice(m, "stripe"); err != nil {
		t.Fatal(err)
	}
	status = "void"
	if p, err := m.Sync(ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
		t.Errorf("voided in the dashboard: %+v %v", p, err)
	}
}

func TestWhopInvoices(t *testing.T) {
	ctx := context.Background()
	var made map[string]any
	var calls []string
	refuse, stuck := false, false
	m := disputeManager(t, "whop", map[string]string{"api_key": "k", "webhook_secret": "ws_1", "account_id": "biz_1"}, paymenttest.API(t, map[string]answer{
		"POST /invoices": func(_ *http.Request, b []byte) (int, any) {
			made = nil
			_ = json.Unmarshal(b, &made)
			return 201, map[string]any{"id": "pay_1", "status": "draft", "checkout_link": nil}
		},
		"POST /invoices/pay_1/send": func(*http.Request, []byte) (int, any) {
			calls = append(calls, "send")
			if refuse {
				return 400, map[string]any{"error": map[string]any{"message": "verify first"}}
			}
			return 200, map[string]any{"id": "pay_1", "status": "open", "checkout_link": "pay_1.a+b"}
		},
		"POST /invoices/pay_1/void": func(*http.Request, []byte) (int, any) {
			calls = append(calls, "void")
			if stuck {
				return 200, map[string]any{"id": "pay_1", "status": "paid"}
			}
			return 200, map[string]any{"id": "pay_1", "status": "void"}
		},
	}))
	p, err := sendInvoice(m, "whop")
	if err != nil || p.GatewayRef != "pay_1" || p.Action.URL != "https://sandbox.whop.com/checkout/pay_1/?email=a%40example.com&token=a%2Bb" {
		t.Fatalf("sent %+v %v", p, err)
	}
	items, _ := json.Marshal(made["items"])
	if string(items) != `[{"quantity":2,"variant":{"allow_multiple_quantity":true,"billing_type":"one_time","currency":"usd","initial_price":10,"override_tax_type":"inclusive","title":"Mug"}},`+
		`{"quantity":1,"variant":{"allow_multiple_quantity":true,"billing_type":"one_time","currency":"usd","initial_price":5,"override_tax_type":"inclusive","title":"Shipping"}}]` {
		t.Errorf("items %s", items)
	}
	if a, _ := json.Marshal(made["billing_address"]); string(a) != `{"city":"Austin","country":"US","line1":"1 Main St","postal_code":"78701","state":"TX"}` {
		t.Errorf("billing address %s", a)
	}
	if made["due_at"] != invoiceDue.UTC().Format(time.RFC3339) || made["memo"] != "Thank you" || made["customer_name"] != "Ann" ||
		made["metadata"].(map[string]any)["payment_id"] != p.ID {
		t.Errorf("invoice %v", made)
	}
	stuck = true
	if q, err := m.Cancel(ctx, p.ID); err == nil {
		t.Errorf("voided a paid invoice: %+v", q)
	}
	stuck = false
	if p, err = m.Cancel(ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
		t.Errorf("voided %+v %v", p, err)
	}
	refuse, calls = true, nil
	if p, err := sendInvoice(m, "whop"); err == nil || p.Status != payment.StatusFailed || strings.Join(calls, ",") != "send,void" {
		t.Errorf("refused: %+v %v %v", p, err, calls)
	}
}
