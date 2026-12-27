package payment_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func promoCheckout(m *payment.Manager, code, email string, amount int64) (*payment.Payment, error) {
	return m.Checkout(context.Background(), "test", payment.CheckoutRequest{Reference: "ORD-1", Amount: amount, Currency: "USD",
		PromoCode: code, Customer: payment.Customer{Email: email}})
}

func savePromo(t *testing.T, m *payment.Manager, c payment.PromoCode) *payment.PromoCode {
	t.Helper()
	if err := m.SavePromoCode(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, payment.ErrPromoCode) || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want a promo code error with %q", err, want)
	}
}

func TestPromoCodes(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			ctx := context.Background()
			c := savePromo(t, h.m, payment.PromoCode{Code: " save20 ", Percent: 20, MaxUses: 2, OncePerCustomer: true})
			if err := h.m.SavePromoCode(ctx, &payment.PromoCode{Code: "SAVE20", Percent: 5}); err == nil {
				t.Fatal("the same code twice")
			}
			q, err := h.m.CheckPromoCode(ctx, payment.PromoCheck{GatewayID: "test", Code: "Save20", Reference: "ORD-1", Amount: 9999, Currency: "usd"})
			if err != nil || q.Discount != 1999 || q.Total != 8000 || q.Code.Label() != "20% off" {
				t.Fatalf("quote %+v %v", q, err)
			}

			p, err := promoCheckout(h.m, "save20", "A@example.com", 10000)
			if err != nil || p.Amount != 8000 || p.Discount != 2000 || p.PromoCodeID != c.ID {
				t.Fatalf("checkout %+v %v", p, err)
			}
			_, err = promoCheckout(h.m, "save20", "a@example.com ", 10000)
			refused(t, err, "already used")
			_, err = promoCheckout(h.m, "save20", "", 10000)
			refused(t, err, "email")
			testHook(t, h.m, p.GatewayRef, "decline") // gives the use back
			p2, err := promoCheckout(h.m, "save20", "a@example.com", 10000)
			if err != nil {
				t.Fatal("after a decline", err)
			}
			testHook(t, h.m, p2.GatewayRef, "pay")
			if p2, _ = h.m.Payment(ctx, p2.ID); p2.Discount != 2000 || p2.PromoCodeID != c.ID {
				t.Fatalf("stored %+v", p2)
			}
			time.Sleep(2 * time.Millisecond) // the list below is by time, kept in milliseconds
			if _, err := promoCheckout(h.m, "save20", "b@example.com", 10000); err != nil {
				t.Fatal(err)
			}
			_, err = promoCheckout(h.m, "save20", "c@example.com", 10000)
			refused(t, err, "used up")
			uses, n, err := h.m.PromoUses(ctx, c.ID, 1, 2)
			if err != nil || n != 3 || len(uses) != 2 || uses[0].Status != payment.PromoHeld || uses[0].Customer != "b@example.com" {
				t.Fatalf("uses %+v %d %v", uses, n, err)
			}

			c.MaxUses, c.Disabled = 0, true // the version moved on since c was read
			if err := h.m.SavePromoCode(ctx, c); err != nil {
				t.Fatal(err)
			}
			_, err = promoCheckout(h.m, "save20", "c@example.com", 10000)
			refused(t, err, "expired")
			if list, n, err := h.m.PromoCodes(ctx, payment.PromoCodeQuery{Search: "save"}); err != nil || n != 1 || !list[0].Disabled {
				t.Fatalf("list %v %v", list, err)
			}

			savePromo(t, h.m, payment.PromoCode{Code: "FIVE", AmountOff: 500, Currency: "usd", MinAmount: 2000, References: []string{"ORD-1", "PRO"}, NewCustomersOnly: true})
			_, err = promoCheckout(h.m, "five", "d@example.com", 1999)
			refused(t, err, "at least USD 20.00")
			_, err = promoCheckout(h.m, "five", "A@example.com", 3000)
			refused(t, err, "new customers")
			if p, err := promoCheckout(h.m, "five", "d@example.com", 3000); err != nil || p.Amount != 2500 {
				t.Fatalf("five off %+v %v", p, err)
			}
			_, err = h.m.CheckPromoCode(ctx, payment.PromoCheck{GatewayID: "test", Code: "five", Reference: "ORD-1", Amount: 3000, Currency: "EUR"})
			refused(t, err, "prices in USD")
			_, err = h.m.CheckPromoCode(ctx, payment.PromoCheck{GatewayID: "test", Code: "five", Reference: "OTHER", Amount: 3000, Currency: "USD"})
			refused(t, err, "isn't for this purchase")
			_, err = promoCheckout(h.m, "nope", "d@example.com", 3000)
			refused(t, err, "doesn't exist")
			soon, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
			savePromo(t, h.m, payment.PromoCode{Code: "SOON", Percent: 5, StartsAt: &soon})
			_, err = promoCheckout(h.m, "soon", "", 3000)
			refused(t, err, "yet")
			savePromo(t, h.m, payment.PromoCode{Code: "PAST", Percent: 5, ExpiresAt: &past})
			_, err = promoCheckout(h.m, "past", "", 3000)
			refused(t, err, "expired")
			savePromo(t, h.m, payment.PromoCode{Code: "BIG", AmountOff: 3000, Currency: "USD"})
			_, err = promoCheckout(h.m, "big", "", 3000)
			refused(t, err, "worth more")
			for _, bad := range []payment.PromoCode{{Code: "X", Percent: 5}, {Code: "A B", Percent: 5}, {Code: "NONE"}, {Code: "BOTH", Percent: 5, AmountOff: 5, Currency: "USD"},
				{Code: "ALL", Percent: 100}, {Code: "NOCUR", AmountOff: 5}} {
				if err := h.m.SavePromoCode(ctx, &bad); err == nil {
					t.Errorf("saved %+v", bad)
				}
			}

			if _, err := h.m.ClearTestData(ctx); err != nil {
				t.Fatal(err)
			}
			if _, n, _ := h.m.PromoUses(ctx, c.ID, 1, 10); n != 0 {
				t.Fatal("test uses are still there")
			}
		})
	}
}

// Many customers go for the last uses at once, on two servers.
func TestPromoCodeRace(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			store := mk()
			h, h2 := newHarness(t, store), newHarness(t, store)
			h.saveTestGateway("capture", false)
			savePromo(t, h.m, payment.PromoCode{Code: "RUSH", Percent: 10, MaxUses: 3})
			var got atomic.Int32
			var wg sync.WaitGroup
			for i := range 12 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					m := []*payment.Manager{h.m, h2.m}[i%2]
					_, err := promoCheckout(m, "rush", fmt.Sprintf("%d@example.com", i), 1000)
					if err == nil {
						got.Add(1)
					} else if !errors.Is(err, payment.ErrPromoCode) {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			if got.Load() != 3 {
				t.Fatalf("%d customers got the discount, want 3", got.Load())
			}
		})
	}
}

func TestPromoCodeOnSubscriptions(t *testing.T) {
	h := newHarness(t, nil)
	h.saveTestGateway("capture", false)
	ctx := context.Background()
	c := savePromo(t, h.m, payment.PromoCode{Code: "HALF", Percent: 50, Periods: 2, OncePerCustomer: true})

	// billed by the app: two periods at half price
	pm := h.saveCard("pay")
	sub, err := h.m.Subscribe(ctx, "", payment.SubscriptionRequest{Reference: "PRO", Amount: 1000, PaymentMethodID: pm.ID, PromoCode: "half"})
	if err != nil || sub.Amount != 1000 || sub.Discount == nil || sub.Discount.Code != "HALF" {
		t.Fatalf("subscribed %+v %v", sub, err)
	}
	for range 2 {
		due := time.Now().Add(-time.Minute)
		sub.NextBillingAt = &due
		if err := h.m.Store().UpdateSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if _, err := h.m.RunDueSubscriptions(ctx); err != nil {
			t.Fatal(err)
		}
		sub, _ = h.m.Subscription(ctx, sub.ID)
	}
	pays, _, _ := h.m.SubscriptionPayments(ctx, sub.ID, 1, 10)
	sum := map[string]int64{}
	for _, p := range pays {
		sum[p.Reference] = p.Amount
	}
	if len(pays) != 3 || sum["PRO-1"] != 500 || sum["PRO-2"] != 500 || sum["PRO-3"] != 1000 {
		t.Fatalf("charged %v", sum)
	}
	if uses, _, _ := h.m.PromoUses(ctx, c.ID, 1, 10); len(uses) != 1 || uses[0].Status != payment.PromoUsed || uses[0].SubjectID != sub.ID {
		t.Fatalf("uses %+v", uses)
	}
	_, err = h.m.Subscribe(ctx, "", payment.SubscriptionRequest{Reference: "PRO", Amount: 1000, PaymentMethodID: pm.ID, PromoCode: "half"})
	refused(t, err, "already used")

	// billed by the gateway
	sub, err = h.m.Subscribe(ctx, "test", payment.SubscriptionRequest{Reference: "PRO", Amount: 1000, Currency: "USD", PromoCode: "half",
		Customer: payment.Customer{Email: "b@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	testHook(t, h.m, "test_"+sub.ID, "pay")
	if pays, _, _ := h.m.SubscriptionPayments(ctx, sub.ID, 1, 10); len(pays) != 1 || pays[0].Amount != 500 {
		t.Fatalf("the gateway's first period: %+v", pays)
	}

	savePromo(t, h.m, payment.PromoCode{Code: "NINE", AmountOff: 900, Currency: "LKR"})
	sub, err = h.m.Subscribe(ctx, "", payment.SubscriptionRequest{Reference: "PRO", Amount: 1000, PaymentMethodID: pm.ID, PromoCode: "nine"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Amount: 800}); err == nil {
		t.Fatal("changed to a price below the discount")
	}
}
