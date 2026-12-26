package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// TestDisputeStore keeps disputes in the SQL store of every database.
func TestDisputeStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itdp" + suffix() + "_"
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
			now := time.Now()
			d := &payment.Dispute{ID: "dp_1", TenantID: "a", PaymentID: "pay_1", GatewayID: "g", GatewayRef: "ref_1", Reference: "ORD-1",
				Status: payment.DisputeNeedsResponse, Mode: payment.ModeTest, OpenedAt: now, CreatedAt: now}
			if err := s.CreateDispute(ctx, d); err != nil {
				t.Fatal(err)
			}
			twin := *d
			twin.ID = "dp_2"
			if s.CreateDispute(ctx, &twin) == nil {
				t.Fatal("the gateway's dispute was stored twice")
			}
			stale := *d
			d.Status, d.Evidence = payment.DisputeWon, &payment.DisputeEvidence{Notes: "وصل الطلب"}
			if err := s.UpdateDispute(ctx, d); err != nil {
				t.Fatal(err)
			}
			if err := s.UpdateDispute(ctx, &stale); !errors.Is(err, payment.ErrVersionConflict) {
				t.Fatalf("stale update gave %v", err)
			}
			got, err := s.DisputeByGatewayRef(ctx, "g", "ref_1")
			if err != nil || got.Status != payment.DisputeWon || got.Evidence.Notes != "وصل الطلب" || got.Version != 1 {
				t.Fatalf("read %+v %v", got, err)
			}
			for q, want := range map[payment.DisputeQuery]int{
				{TenantID: "a", Search: "ord-1"}: 1, {TenantID: "a", Open: true}: 0, {TenantID: "b"}: 0, {AllTenants: true, PaymentID: "pay_1", PerPage: 10}: 1,
			} {
				if list, n, err := s.Disputes(ctx, q); err != nil || n != want || len(list) != want {
					t.Errorf("%+v found %d, %v", q, n, err)
				}
			}
			// a search works on every database, also for the characters LIKE knows
			if err := s.CreatePayment(ctx, &payment.Payment{ID: "pay_1", Reference: "50%_a!b", Status: payment.StatusPaid, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			for q, want := range map[string]int{"50%_A!B": 1, "5%b": 0, "50_": 0} {
				if _, n, err := s.Payments(ctx, payment.PaymentQuery{Search: q}); err != nil || n != want {
					t.Errorf("searching payments for %q found %d, %v", q, n, err)
				}
			}
			if n, err := s.ClearDisputeTestData(ctx, "a"); err != nil || n != 1 {
				t.Fatalf("cleared %d %v", n, err)
			}
		})
	}
}
