package payment_test

import (
	"context"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func TestInvoices(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			ctx, due := context.Background(), time.Now().AddDate(0, 0, 14).Truncate(time.Second)
			req := payment.InvoiceRequest{CheckoutRequest: payment.CheckoutRequest{Reference: "INV-1", Amount: 5000, Currency: "USD"}, DueAt: due}
			if _, err := h.m.SendInvoice(ctx, "test", req); err == nil {
				t.Fatal("an invoice without an email")
			}
			req.Customer.Email = "a@example.com"
			p, err := h.m.SendInvoice(ctx, "test", req)
			if err != nil || p.Status != payment.StatusPending || p.Action == nil || p.Action.URL == "" {
				t.Fatalf("sent %+v %v", p, err)
			}
			testHook(t, h.m, p.GatewayRef, "decline")
			p, _ = h.m.Payment(ctx, p.ID)
			if p.Status != payment.StatusPending || !p.IsInvoice() || !p.DueAt.Equal(due) || p.Overdue(due) || !p.Overdue(due.Add(time.Hour)) {
				t.Fatalf("after a decline %+v", p)
			}
			testHook(t, h.m, p.GatewayRef, "pay")
			if p, _ = h.m.Payment(ctx, p.ID); p.Status != payment.StatusPaid || p.Overdue(due.Add(time.Hour)) {
				t.Fatalf("paid %+v", p)
			}
			req.DueAt = time.Time{}
			if p, err = h.m.SendInvoice(ctx, "test", req); err != nil || !p.IsInvoice() {
				t.Fatalf("due straight away %+v %v", p, err)
			}
			if p, err = h.m.Cancel(ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
				t.Fatalf("voided %+v %v", p, err)
			}
		})
	}
}

func TestLines(t *testing.T) {
	r := payment.CheckoutRequest{Amount: 2700, ShippingAmount: 500, TaxAmount: 200, Items: []payment.Item{{Name: "Mug", Quantity: 2, UnitAmount: 1000}}}
	if l := r.Lines(); len(l) != 3 || l[1].Name != "Shipping" || l[2].UnitAmount != 200 {
		t.Errorf("lines %v", l)
	}
	r.Amount = 2600
	if l := r.Lines(); l != nil {
		t.Errorf("lines that don't add up: %v", l)
	}
}
