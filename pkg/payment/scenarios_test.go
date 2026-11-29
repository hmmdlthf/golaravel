package payment_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/payment"
)

// checkoutWith starts a test-gateway payment with a scenario and returns
// it with its checkout page.
func (h *harness) checkoutWith(scenario string) (*payment.Payment, string) {
	h.t.Helper()
	p, err := h.m.Checkout(context.Background(), "test", payment.CheckoutRequest{Reference: "SC", Amount: 2000, Currency: "USD",
		Metadata:   map[string]string{payment.TestScenarioKey: scenario},
		SuccessURL: "https://shop.test/thanks", CancelURL: "https://shop.test/cart"})
	if err != nil {
		h.t.Fatal(err)
	}
	r := h.get(h.m.PayURL(p))
	return p, body(h.get(r.Header.Get("Location")))
}

func (h *harness) status(id string) *payment.Payment {
	h.t.Helper()
	p, err := h.m.Payment(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func TestScenario3DS(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	p, page := h.checkoutWith(payment.TestScenario3DS)
	// Pay leads to the challenge, not straight back
	pay := h.srv.URL + strings.ReplaceAll(strings.Split(strings.Split(page, `class="btn pay" href="`)[1], `"`)[0], "&amp;", "&")
	if !strings.Contains(pay, "step=challenge") {
		t.Fatalf("pay should open the challenge: %s", pay)
	}
	challenge := body(h.get(pay))
	if !strings.Contains(challenge, "3-D Secure") {
		t.Fatalf("challenge page: %s", challenge)
	}
	h.get(linkFor(t, challenge, "3ds_failed"))
	if got := h.status(p.ID); got.Status != payment.StatusFailed || !strings.Contains(got.FailureReason, "3-D Secure") {
		t.Fatalf("failed authentication left %s %q", got.Status, got.FailureReason)
	}
	p, page = h.checkoutWith(payment.TestScenario3DS)
	pay = h.srv.URL + strings.ReplaceAll(strings.Split(strings.Split(page, `class="btn pay" href="`)[1], `"`)[0], "&amp;", "&")
	h.get(linkFor(t, body(h.get(pay)), "pay"))
	if got := h.status(p.ID); got.Status != payment.StatusPaid {
		t.Fatalf("authenticated payment is %s", got.Status)
	}
}

func TestScenarioInsufficientFunds(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	p, page := h.checkoutWith("")
	h.get(linkFor(t, page, "insufficient"))
	if got := h.status(p.ID); got.Status != payment.StatusFailed || !strings.Contains(got.FailureReason, "Insufficient") {
		t.Fatalf("%s %q", got.Status, got.FailureReason)
	}
}

func TestScenarioDelayedAndDuplicateWebhooks(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	p, page := h.checkoutWith(payment.TestScenarioDelayedWebhook)
	back := h.get(linkFor(t, page, "pay"))
	if loc := back.Header.Get("Location"); !strings.HasPrefix(loc, "https://shop.test/thanks") {
		t.Fatalf("the customer should land on the thanks page (processing): %s", loc)
	}
	if got := h.status(p.ID); got.Status != payment.StatusPending {
		t.Fatalf("the return settled a delayed-webhook payment: %s", got.Status)
	}
	before := len(h.events)
	for i := 0; i < 2; i++ {
		resp, err := http.Post(h.m.URL("webhooks/test"), "application/json",
			bytes.NewReader(payment.TestWebhookEvent("s3cret", p.GatewayRef, "pay", "evt_dup")))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("delivery %d: %v %v", i, err, resp)
		}
		resp.Body.Close()
	}
	if got := h.status(p.ID); got.Status != payment.StatusPaid {
		t.Fatalf("after the webhook: %s", got.Status)
	}
	if n := len(h.events) - before; n != 1 {
		t.Fatalf("one event delivered twice changed the status %d times", n)
	}
	logs, _ := h.m.Logs(context.Background(), p.ID)
	dups := 0
	for _, l := range logs {
		if l.EventID == "evt_dup" {
			dups++
		}
	}
	if dups != 1 {
		t.Fatalf("the duplicate was logged %d times", dups)
	}
}

func TestScenarioRefundFails(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	p, page := h.checkoutWith(payment.TestScenarioRefundFails)
	h.get(linkFor(t, page, "pay"))
	if _, err := h.m.Refund(context.Background(), p.ID, 0, ""); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("refund: %v", err)
	}
	if got := h.status(p.ID); got.Status != payment.StatusPaid || got.Refunded != 0 {
		t.Fatalf("a failed refund changed the payment: %+v", got)
	}
}

func TestScenarioCharges(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	ctx := context.Background()
	pm := h.saveCard("pay")
	if p, _ := h.m.Charge(ctx, pm.ID, payment.ChargeRequest{Reference: "C1", Amount: 1051}); p.Status != payment.StatusFailed ||
		!strings.Contains(p.FailureReason, "Insufficient") {
		t.Fatalf(".51 charge %+v", p)
	}
	// a method that declines every charge: renewals fail
	m2, err := h.m.SavePaymentMethod(ctx, "test", payment.PreapprovalRequest{CustomerRef: "c2", Currency: "USD",
		Metadata: map[string]string{payment.TestScenarioKey: payment.TestScenarioDeclineCharges}})
	if err != nil {
		t.Fatal(err)
	}
	r := h.get(h.m.PayURL(&payment.Payment{ID: m2.ID}))
	h.get(linkFor(t, body(h.get(r.Header.Get("Location"))), "pay"))
	if p, _ := h.m.Charge(ctx, m2.ID, payment.ChargeRequest{Reference: "C2", Amount: 1000}); p.Status != payment.StatusFailed {
		t.Fatalf("decline_charges method was charged: %+v", p)
	}
}
