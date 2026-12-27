package payment_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func TestSplit(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			ctx := context.Background()
			open := func(data map[string]string) *payment.PayoutAccount {
				a, err := h.m.CreatePayoutAccount(ctx, "test", payment.PayoutAccountRequest{Data: data,
					Recipient: payment.Recipient{Name: "Ann's shop", Email: "ann@example.com"}})
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			seller := open(nil)
			req := func(id string, fee int64) payment.CheckoutRequest {
				return payment.CheckoutRequest{Reference: "ORD-1", Amount: 1000, Currency: "USD", Split: &payment.Split{AccountID: id, Fee: fee}}
			}
			p, err := h.m.Checkout(ctx, "test", req(seller.ID, 150))
			if err != nil {
				t.Fatal(err)
			}
			if p, _ = h.m.Payment(ctx, p.ID); p.PayoutAccountID != seller.ID || p.PlatformFee != 150 {
				t.Errorf("stored for %q with a fee of %d", p.PayoutAccountID, p.PlatformFee)
			}
			if _, err := h.m.Checkout(ctx, "test", req(open(map[string]string{payment.TestScenarioKey: payment.TestScenarioOnboarding}).ID, 0)); !errors.Is(err, payment.ErrPayoutAccountNotReady) {
				t.Errorf("a seller who isn't ready gave %v", err)
			}
			for _, fee := range []int64{-1, 1000, 1001} {
				if _, err := h.m.Checkout(ctx, "test", req(seller.ID, fee)); err == nil {
					t.Errorf("a fee of %d of 1000 was fine", fee)
				}
			}
			if _, err := h.m.Checkout(ctx, "test", req("pa_none", 0)); !errors.Is(err, payment.ErrNotFound) {
				t.Errorf("an unknown seller gave %v", err)
			}
			inv := req(seller.ID, 0)
			inv.Customer.Email = "a@example.com"
			if _, err := h.m.SendInvoice(ctx, "test", payment.InvoiceRequest{CheckoutRequest: inv}); !errors.Is(err, payment.ErrNotSupported) {
				t.Errorf("a split invoice gave %v", err)
			}

			// a promo code that leaves less than the fee isn't used up
			if err := h.m.SavePromoCode(ctx, &payment.PromoCode{Code: "HALF", Percent: 50, MaxUses: 1}); err != nil {
				t.Fatal(err)
			}
			half := req(seller.ID, 600)
			half.PromoCode = "HALF"
			if _, err := h.m.Checkout(ctx, "test", half); err == nil {
				t.Error("the fee was more than the discounted price")
			}
			half.Split.Fee = 100
			if p, err := h.m.Checkout(ctx, "test", half); err != nil || p.Amount != 500 {
				t.Errorf("with the code %+v %v", p, err)
			}
		})
	}
}
