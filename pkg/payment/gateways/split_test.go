package gateways_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
)

func addSeller(t *testing.T, m *payment.Manager, gateway, id, ref string) {
	t.Helper()
	if err := m.PayoutStore().CreatePayoutAccount(context.Background(), &payment.PayoutAccount{ID: id, GatewayID: gateway, Driver: gateway,
		Mode: payment.ModeTest, GatewayRef: ref, Status: payment.AccountActive}); err != nil {
		t.Fatal(err)
	}
}

func splitCheckout(t *testing.T, m *payment.Manager, gateway, seller string, fee int64) *payment.Payment {
	t.Helper()
	p, err := m.Checkout(context.Background(), gateway, payment.CheckoutRequest{Reference: "ORD-1", Amount: 2000, Currency: "USD",
		Split: &payment.Split{AccountID: seller, Fee: fee}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStripeSplit(t *testing.T) {
	var session, refund url.Values
	m := disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x"}, paymenttest.API(t, map[string]answer{
		"POST /v1/checkout/sessions": func(_ *http.Request, b []byte) (int, any) {
			session, _ = url.ParseQuery(string(b))
			return 200, map[string]any{"id": "cs_1", "url": "https://checkout.stripe.com/c/1"}
		},
		"GET /v1/checkout/sessions/*": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"id": "cs_1", "status": "complete", "payment_status": "paid", "payment_intent": map[string]any{"id": "pi_1"}}
		},
		"POST /v1/refunds": func(_ *http.Request, b []byte) (int, any) {
			refund, _ = url.ParseQuery(string(b))
			return 200, map[string]any{"id": "re_1", "status": "succeeded"}
		},
	}))
	ctx := context.Background()
	addSeller(t, m, "stripe", "pa_1", "acct_1")
	p := splitCheckout(t, m, "stripe", "pa_1", 300)
	if session.Get("payment_intent_data[transfer_data][destination]") != "acct_1" || session.Get("payment_intent_data[application_fee_amount]") != "300" {
		t.Errorf("session %v", session)
	}
	if p, err := m.Sync(ctx, p.ID); err != nil || p.Status != payment.StatusPaid {
		t.Fatalf("paid: %+v %v", p, err)
	}
	if _, err := m.Refund(ctx, p.ID, 500, ""); err != nil || refund.Get("reverse_transfer") != "true" {
		t.Errorf("refund %v %v", refund, err)
	}
	splitCheckout(t, m, "stripe", "pa_1", 0)
	if session.Has("payment_intent_data[application_fee_amount]") {
		t.Error("Stripe was asked for a fee of nothing")
	}
}

func TestWhopSplit(t *testing.T) {
	ctx := context.Background()
	m, f := whopManager(t, "https://shop.test")
	cfg, err := m.Store().Gateway(ctx, "whop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Settings["connect_webhook_secret"] = "ws_sellers"
	if err := m.SaveGateway(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	addSeller(t, m, "whop", "pa_1", "biz_s1")
	addSeller(t, m, "whop", "pa_2", "biz_s2")
	event := func(account, typ string, w *fakeWhopPayment) (*payment.Payment, error) {
		r, body := whopSellerEvent(account, typ, w.json(), "ws_sellers")
		return m.HandleWebhook(ctx, "whop", r, body)
	}
	status := func(p *payment.Payment) payment.Status {
		t.Helper()
		got, err := m.Payment(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Status
	}

	p := splitCheckout(t, m, "whop", "pa_1", 300)
	in := f.checkouts[0]
	if in["account_id"] != "biz_s1" || in["variant"].(map[string]any)["application_fee_amount"] != 3.0 {
		t.Fatalf("checkout %v", in)
	}

	// what a seller could send about payments that aren't theirs, or unpaid
	own := whopCheckout(t, m, 5000, "USD")
	forged := &fakeWhopPayment{id: "pay_forged", app: own.ID, status: "paid", substatus: "succeeded", total: 5000, currency: "usd"}
	for _, x := range []struct {
		account string
		of      *payment.Payment
	}{{"biz_s1", own}, {"biz_s2", p}, {"biz_s1", p}, {"", p}} {
		forged.app = x.of.ID
		if _, err := event(x.account, "payment.succeeded", forged); err != nil {
			t.Fatal(err)
		}
		if s := status(x.of); s != payment.StatusPending {
			t.Fatalf("%s marked a payment %s", x.account, s)
		}
	}
	cheap := f.try(p, "paid", "succeeded")
	cheap.total = 100 // the seller lowered the price
	if _, err := event("biz_s1", "payment.succeeded", cheap); err != nil || status(p) != payment.StatusPending {
		t.Fatalf("one dollar paid for it: %s %v", status(p), err)
	}
	cheap.total = 2000
	if _, err := event("biz_s1", "payment.succeeded", cheap); err != nil || status(p) != payment.StatusPaid {
		t.Fatalf("paid: %s %v", status(p), err)
	}
	if got, err := m.Refund(ctx, p.ID, 500, ""); err != nil || got.Refunded != 500 {
		t.Fatalf("refund %+v %v", got, err)
	}
}

// A seller can't report on a payout: they choose the notes of their own
// transfers.
func TestWhopSellerTransfers(t *testing.T) {
	m, _ := whopManager(t, "https://shop.test")
	ctx := context.Background()
	cfg, _ := m.Store().Gateway(ctx, "whop")
	cfg.Settings["connect_webhook_secret"] = "ws_sellers"
	if err := m.SaveGateway(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	po := &payment.Payout{ID: "po_1", GatewayID: "whop", Key: "k", Status: payment.PayoutProcessing, Amount: 100, Currency: "USD"}
	if err := m.PayoutStore().CreatePayout(ctx, po); err != nil {
		t.Fatal(err)
	}
	r, body := whopSellerEvent("biz_s1", "transfer.failed", map[string]any{"id": "ctt_x", "status": "failed", "metadata": map[string]any{"payout_id": "po_1"}}, "ws_sellers")
	if _, err := m.HandleWebhook(ctx, "whop", r, body); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Payout(ctx, "po_1"); got.Status != payment.PayoutProcessing {
		t.Errorf("a seller made the payout %s", got.Status)
	}
}
