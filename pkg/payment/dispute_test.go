package payment_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

func testHook(t *testing.T, m *payment.Manager, ref, outcome string) {
	t.Helper()
	if _, err := m.HandleWebhook(context.Background(), "test", httptest.NewRequest("POST", "/", nil),
		payment.TestWebhookBody("s3cret", ref, outcome)); err != nil {
		t.Fatal(outcome, err)
	}
}

func paid(t *testing.T, m *payment.Manager) *payment.Payment {
	t.Helper()
	p, err := m.Checkout(context.Background(), "test", payment.CheckoutRequest{Reference: "ORD-1", Amount: 10000, Currency: "USD",
		Customer: payment.Customer{FirstName: "Sam", Email: "sam@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	testHook(t, m, p.GatewayRef, "pay")
	return p
}

func theDispute(t *testing.T, m *payment.Manager, p *payment.Payment) *payment.Dispute {
	t.Helper()
	list, n, err := m.Disputes(context.Background(), payment.DisputeQuery{PaymentID: p.ID})
	if err != nil || n != 1 {
		t.Fatalf("%d disputes, %v", n, err)
	}
	return list[0]
}

func TestDisputes(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			ctx := context.Background()
			var seen []string
			for _, ev := range []string{payment.EventDisputeCreated, payment.EventDisputeUpdated, "dispute.won", "dispute.lost"} {
				h.m.Events().Listen(ev, func(any) error { seen = append(seen, ev); return nil })
			}

			// disputed, answered and won
			p := paid(t, h.m)
			testHook(t, h.m, p.GatewayRef, "dispute")
			testHook(t, h.m, p.GatewayRef, "dispute") // delivered twice
			d := theDispute(t, h.m, p)
			if d.Status != payment.DisputeNeedsResponse || d.Amount != 10000 || d.Reference != "ORD-1" || d.DueAt == nil || d.Overdue(time.Now()) {
				t.Fatalf("new dispute: %+v", d)
			}
			if _, err := h.m.Refund(ctx, p.ID, 0, ""); !errors.Is(err, payment.ErrDisputed) {
				t.Fatalf("refund of a disputed payment gave %v", err)
			}
			if _, err := h.m.RespondDispute(ctx, d.ID, payment.DisputeEvidence{CustomerName: "Sam"}); err == nil {
				t.Fatal("empty evidence was accepted")
			}
			d, err := h.m.RespondDispute(ctx, d.ID, payment.DisputeEvidence{Notes: "They got it",
				Files: []payment.DisputeFile{{Kind: payment.DisputeFileReceipt, Name: "r.pdf", Data: []byte("%PDF")}}})
			if err != nil || d.Status != payment.DisputeUnderReview || d.SubmittedAt == nil {
				t.Fatalf("answered: %+v %v", d, err)
			}
			if d, _ = h.m.Dispute(ctx, d.ID); d.Evidence.CustomerEmail != "sam@example.com" || d.Evidence.Files[0].Name != "r.pdf" {
				t.Fatalf("evidence on record: %+v", d.Evidence)
			}
			if _, err := h.m.RespondDispute(ctx, d.ID, payment.DisputeEvidence{Notes: "again"}); err == nil {
				t.Fatal("answered twice")
			}
			if _, err := h.m.AcceptDispute(ctx, d.ID); err == nil {
				t.Fatal("accepted after answering")
			}
			testHook(t, h.m, p.GatewayRef, "dispute_won")
			if d = theDispute(t, h.m, p); d.Status != payment.DisputeWon || d.ClosedAt == nil {
				t.Fatalf("won: %+v", d)
			}
			if want := "dispute.created,dispute.updated,dispute.updated,dispute.updated,dispute.won"; strings.Join(seen, ",") != want {
				t.Fatalf("events %v", seen)
			}
			if _, err := h.m.Refund(ctx, p.ID, 100, ""); err != nil {
				t.Fatalf("refund after winning: %v", err)
			}
			logs, _ := h.m.Logs(ctx, p.ID)
			n := 0
			for _, l := range logs {
				if l.Event == "dispute" {
					n++
				}
			}
			if n != 3 {
				t.Fatalf("%d dispute lines in the payment's history", n)
			}

			// given in: the money is gone, and can't be refunded on top
			p = paid(t, h.m)
			testHook(t, h.m, p.GatewayRef, "dispute")
			if d, err = h.m.AcceptDispute(ctx, theDispute(t, h.m, p).ID); err != nil || d.Status != payment.DisputeLost {
				t.Fatalf("accepted: %+v %v", d, err)
			}
			if _, err := h.m.Refund(ctx, p.ID, 100, ""); !errors.Is(err, payment.ErrDisputed) {
				t.Fatalf("refund after losing gave %v", err)
			}
			if p, _ = h.m.Payment(ctx, p.ID); p.Status != payment.StatusPaid {
				t.Fatalf("the payment became %s", p.Status)
			}

			// an inquiry can be answered with a refund
			p = paid(t, h.m)
			testHook(t, h.m, p.GatewayRef, "inquiry")
			if _, err := h.m.Refund(ctx, p.ID, 0, ""); err != nil {
				t.Fatalf("refund during an inquiry: %v", err)
			}

			if _, n, _ := h.m.Disputes(ctx, payment.DisputeQuery{Open: true, Search: "ORD"}); n != 1 {
				t.Fatalf("%d open disputes", n)
			}
			if out, err := h.m.ClearTestData(ctx); err != nil || out.Disputes != 3 {
				t.Fatalf("cleared %+v %v", out, err)
			}
		})
	}
}

func TestDisputeAlert(t *testing.T) {
	h := newHarness(t, nil)
	h.saveTestGateway("capture", false)
	var got []payment.DisputeAlert
	h.m.Events().Listen(payment.EventDisputeAlert, func(v any) error { got = append(got, v.(payment.DisputeAlert)); return nil })
	p := paid(t, h.m)
	for range 2 { // the same delivery twice
		if _, err := h.m.HandleWebhook(context.Background(), "test", httptest.NewRequest("POST", "/", nil),
			payment.TestWebhookEvent("s3cret", p.GatewayRef, "fraud_warning", "ev1")); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 1 || got[0].Payment.ID != p.ID || got[0].Kind != payment.DisputeAlertFraud || got[0].Refunded {
		t.Fatalf("alerts %+v", got)
	}
}

func TestDisputesPerTenant(t *testing.T) {
	m := payment.NewManager(payment.Options{BaseURL: "https://shop.test", Tenancy: true})
	m.RegisterDriver(payment.TestDriver())
	a, b := payment.ForTenant(context.Background(), "a"), payment.ForTenant(context.Background(), "b")
	g := &payment.GatewayConfig{ID: "test", Driver: "test", Enabled: true, Settings: map[string]string{"signing_secret": "s3cret"}}
	if err := m.SaveGateway(a, g); err != nil {
		t.Fatal(err)
	}
	p, err := m.Checkout(a, g.ID, payment.CheckoutRequest{Reference: "R", Amount: 500, Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []string{"pay", "dispute"} { // webhooks carry no tenant
		if _, err := m.HandleWebhook(context.Background(), g.ID, httptest.NewRequest("POST", "/", nil),
			payment.TestWebhookBody("s3cret", p.GatewayRef, outcome)); err != nil {
			t.Fatal(outcome, err)
		}
	}
	list, _, err := m.Disputes(a, payment.DisputeQuery{})
	if err != nil || len(list) != 1 || list[0].TenantID != "a" {
		t.Fatalf("tenant a sees %v, %v", list, err)
	}
	if _, n, _ := m.Disputes(b, payment.DisputeQuery{}); n != 0 {
		t.Fatal("tenant b sees tenant a's dispute")
	}
	if _, err := m.AcceptDispute(b, list[0].ID); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("tenant b answering gave %v", err)
	}
	if _, n, _ := m.Disputes(privacy.WithBypassTenancy(context.Background()), payment.DisputeQuery{}); n != 1 {
		t.Fatal("the platform doesn't see it")
	}
}
