package integration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// TestPromoStore lets customers on two servers go for the last uses of a
// promo code at once, on every database.
func TestPromoStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itpr" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"payment_gateways", "payments", "payment_logs", "payment_methods", "payment_subscriptions",
					"payment_disputes", "payment_promo_codes", "payment_promo_uses", "payout_accounts", "payouts", "payout_batches", "payout_events"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			s, err := payment.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var servers [2]*payment.Manager
			for i := range servers {
				reg := payment.NewRegistry()
				reg.Register(payment.TestDriver())
				servers[i] = payment.NewManager(payment.Options{Store: s, Registry: reg, BaseURL: "https://shop.test"})
			}
			m := servers[0]
			if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "test", Driver: "test", Enabled: true, Settings: map[string]string{"signing_secret": "s"}}); err != nil {
				t.Fatal(err)
			}
			c := &payment.PromoCode{Code: "RUSH", Percent: 10, MaxUses: 3}
			if err := m.SavePromoCode(ctx, c); err != nil {
				t.Fatal(err)
			}
			if s.CreatePromoCode(ctx, &payment.PromoCode{ID: "other", Code: "RUSH"}) == nil {
				t.Fatal("the same code was stored twice")
			}
			var got atomic.Int32
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					p, err := servers[i%2].Checkout(ctx, "test", payment.CheckoutRequest{Reference: "R", Amount: 1000, Currency: "USD",
						PromoCode: "rush", Customer: payment.Customer{Email: fmt.Sprintf("%d@example.com", i)}})
					if err == nil && p.Amount == 900 {
						got.Add(1)
					} else if !errors.Is(err, payment.ErrPromoCode) {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			if got.Load() != 3 {
				t.Errorf("%d customers got the discount, want 3", got.Load())
			}
			if list, n, err := m.PromoUses(ctx, c.ID, 1, 2); err != nil || n < 3 || len(list) != 2 {
				t.Errorf("uses: %d of %d, %v", len(list), n, err)
			}
		})
	}
}
