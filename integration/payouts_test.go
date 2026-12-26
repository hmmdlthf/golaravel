package integration

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// TestPayoutStore runs payouts on the SQL store: accounts, idempotent
// sends (also concurrent), webhooks, batches, tenancy and clearing test
// data.
func TestPayoutStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itpo" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"payment_gateways", "payments", "payment_logs", "payment_methods", "payment_subscriptions", "payment_disputes", "payment_promo_codes", "payment_promo_uses",
					"payout_accounts", "payouts", "payout_batches", "payout_events"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			store, err := payment.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := store.Migrate(ctx); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			reg := payment.NewRegistry()
			reg.Register(payment.TestDriver())
			reg.Register(payment.ManualPayoutDriver())
			m := payment.NewManager(payment.Options{Store: store, Registry: reg, Tenancy: true, BaseURL: "https://shop.test"})
			acme := privacy.WithTenantID(ctx, "acme")
			if err := m.SaveGateway(acme, &payment.GatewayConfig{Driver: "test", Enabled: true,
				Settings: map[string]string{"signing_secret": "s"}}); err != nil {
				t.Fatal(err)
			}
			gs, _ := m.GatewayConfigs(acme)
			gw := gs[0].ID
			a, err := m.CreatePayoutAccount(acme, gw, payment.PayoutAccountRequest{
				Recipient: payment.Recipient{OwnerType: "partner", OwnerID: "7", Email: "p@x.test"}})
			if err != nil || a.Status != payment.AccountActive {
				t.Fatalf("account %+v %v", a, err)
			}
			if list, n, err := m.PayoutAccounts(acme, payment.PayoutAccountQuery{OwnerType: "partner", OwnerID: "7"}); err != nil || n != 1 || len(list) != 1 {
				t.Fatalf("accounts by owner: %d %v", n, err)
			}

			// concurrent sends with one key make one payout
			var wg sync.WaitGroup
			ids := make([]string, 6)
			for i := range ids {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					p, err := m.SendPayout(acme, payment.PayoutRequest{AccountID: a.ID, Amount: 1000, Currency: "USD", Key: "k-1"})
					if err != nil {
						t.Errorf("send %d: %v", i, err)
						return
					}
					ids[i] = p.ID
				}(i)
			}
			wg.Wait()
			for _, id := range ids {
				if id != ids[0] {
					t.Fatalf("one key made several payouts: %v", ids)
				}
			}
			if _, n, _ := m.Payouts(acme, payment.PayoutQuery{}); n != 1 {
				t.Fatalf("%d payouts", n)
			}
			p, _ := m.Payout(acme, ids[0])
			body := payment.TestWebhookEvent("s", p.GatewayRef, "paid", "evt-1")
			for i := 0; i < 2; i++ {
				if _, err := m.HandleWebhook(ctx, gw, httptest.NewRequest("POST", "/", nil), body); err != nil {
					t.Fatal(err)
				}
			}
			if p, _ = m.Payout(acme, p.ID); p.Status != payment.PayoutPaid {
				t.Fatalf("after webhook %s", p.Status)
			}
			evs, _ := m.PayoutEvents(acme, p.ID)
			n := 0
			for _, e := range evs {
				if e.EventID == "evt-1" {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("event recorded %d times", n)
			}

			// unsettled payouts are found by the sync
			_, _ = m.SendPayout(acme, payment.PayoutRequest{AccountID: a.ID, Amount: 500, Currency: "USD"})
			if n, err := m.SyncPayouts(ctx, 0); err != nil || n != 1 {
				t.Fatalf("sync %d %v", n, err)
			}

			// batches
			batch, err := m.CreatePayoutBatch(acme, gw, []payment.PayoutRequest{
				{AccountID: a.ID, Amount: 100, Currency: "USD", Key: "b-1"}, {AccountID: a.ID, Amount: 200, Currency: "USD", Key: "b-2"}}, "March", "ops")
			if err != nil {
				t.Fatal(err)
			}
			if batch, err = m.SendPayoutBatch(acme, batch.ID, "cfo"); err != nil || batch.Status != payment.BatchSubmitted {
				t.Fatalf("batch %+v %v", batch, err)
			}
			sum, _, _ := m.PayoutBatchSummary(acme, batch.ID)
			if sum.Count != 2 || sum.ByStatus[payment.PayoutProcessing] != 2 {
				t.Fatalf("summary %+v", sum)
			}

			// tenants
			globex := privacy.WithTenantID(ctx, "globex")
			if _, err := m.Payout(globex, p.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("globex read acme's payout: %v", err)
			}
			if list, _, _ := m.Payouts(globex, payment.PayoutQuery{}); len(list) != 0 {
				t.Fatalf("globex lists %d", len(list))
			}

			cleared, err := m.ClearTestData(acme)
			if err != nil || cleared.Payouts != 4 {
				t.Fatalf("clear %+v %v", cleared, err)
			}
			if _, n, _ := m.PayoutAccounts(acme, payment.PayoutAccountQuery{}); n != 0 {
				t.Fatalf("%d accounts left", n)
			}
		})
	}
}
