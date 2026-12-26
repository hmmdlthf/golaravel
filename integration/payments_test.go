package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// TestPaymentStoreUpgradeAndTenancy creates the payment tables as versions
// before v1.23 did, migrates them (tenant_id, mode, key sets) and runs a
// tenant-scoped manager on them.
func TestPaymentStoreUpgradeAndTenancy(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itpay" + suffix() + "_"
			k, text := b.dialect.KeyType(), "TEXT"
			if b.dialect == database.MySQL {
				text = "LONGTEXT"
			}
			tables := []string{"payment_gateways", "payments", "payment_logs", "payment_methods", "payment_subscriptions", "payment_disputes", "payment_promo_codes", "payment_promo_uses"}
			t.Cleanup(func() {
				for _, tb := range tables {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			old := []string{
				fmt.Sprintf(`CREATE TABLE %spayment_gateways (id %s PRIMARY KEY, driver %s NOT NULL, name %s NOT NULL, enabled INTEGER NOT NULL DEFAULT 0,
					mode %s NOT NULL, auto_capture INTEGER NOT NULL DEFAULT 0, settings %s, sort INTEGER NOT NULL DEFAULT 0,
					created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`, prefix, k, k, k, k, text),
				fmt.Sprintf(`CREATE TABLE %spayments (id %s PRIMARY KEY, reference %s NOT NULL, gateway_id %s NOT NULL, driver %s NOT NULL,
					status %s NOT NULL, amount BIGINT NOT NULL, currency %s NOT NULL, refunded BIGINT NOT NULL DEFAULT 0,
					gateway_ref %s, customer_name %s, customer_email %s, mode %s NOT NULL,
					version INTEGER NOT NULL DEFAULT 0, paid_at BIGINT, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
					extra %s, subscription_id %s)`, prefix, k, k, k, k, k, k, k, k, k, k, text, k),
				fmt.Sprintf(`CREATE TABLE %spayment_methods (id %s PRIMARY KEY, gateway_id %s NOT NULL, status %s NOT NULL, customer_ref %s,
					customer_email %s, gateway_ref %s, version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body %s NOT NULL)`,
					prefix, k, k, k, k, k, k, text),
				fmt.Sprintf(`CREATE TABLE %spayment_subscriptions (id %s PRIMARY KEY, gateway_id %s NOT NULL, status %s NOT NULL, billing %s NOT NULL,
					reference %s NOT NULL, customer_ref %s, customer_email %s, gateway_ref %s, next_billing_at BIGINT,
					version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body %s NOT NULL)`, prefix, k, k, k, k, k, k, k, k, text),
				fmt.Sprintf(`CREATE TABLE %spayment_logs (id %s PRIMARY KEY, payment_id %s NOT NULL, event %s NOT NULL, from_status %s,
					to_status %s, message %s, event_id %s, created_at BIGINT NOT NULL)`, prefix, k, k, k, k, k, text, k),
			}
			for _, q := range old {
				if _, err := b.db.Exec(q); err != nil {
					t.Fatalf("old schema: %v", err)
				}
			}
			body, _ := json.Marshal(payment.PaymentMethod{ID: "pm_legacy", GatewayID: "legacy", Driver: "test",
				Status: payment.MethodActive, Mode: payment.ModeTest, Token: "tok"})
			for _, q := range []string{
				`INSERT INTO ` + prefix + `payment_gateways (id, driver, name, enabled, mode, settings, created_at, updated_at)
					VALUES ('legacy', 'test', 'Legacy', 1, 'test', '{"signing_secret":"s"}', 1, 1)`,
			} {
				if _, err := b.db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := b.db.Exec(b.dialect.Rebind(`INSERT INTO `+prefix+`payment_methods (id, gateway_id, status, version, created_at, body)
				VALUES (?, 'legacy', 'active', 0, 1, ?)`), "pm_legacy", string(body)); err != nil {
				t.Fatal(err)
			}

			store, err := payment.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ { // migrating twice is harmless
				if err := store.Migrate(ctx); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			m := payment.NewManager(payment.Options{Store: store, Tenancy: true, BaseURL: "https://shop.test"})
			m.RegisterDriver(payment.TestDriver())
			platform := payment.ForPlatform(ctx)
			if g, err := m.GatewayConfig(platform, "legacy"); err != nil || g.TenantID != "" || g.ModeSettings[payment.ModeTest]["signing_secret"] == "" {
				t.Fatalf("legacy gateway: %v %+v", err, g)
			}
			if _, n, err := m.PaymentMethods(platform, payment.MethodQuery{Mode: payment.ModeTest}); err != nil || n != 1 {
				t.Fatalf("legacy method by mode: %d %v", n, err)
			}

			ctxA, ctxB := privacy.WithTenantID(ctx, "a"), privacy.WithTenantID(ctx, "b")
			for _, c := range []context.Context{ctxA, ctxB} {
				if err := m.SaveGateway(c, &payment.GatewayConfig{Driver: "test", Enabled: true,
					Settings: map[string]string{"signing_secret": "s"}}); err != nil {
					t.Fatal(err)
				}
			}
			gs, _ := m.GatewayConfigs(ctxA)
			if len(gs) != 1 {
				t.Fatalf("A's gateways: %d", len(gs))
			}
			p, err := m.Checkout(ctxA, gs[0].ID, payment.CheckoutRequest{Reference: "A", Amount: 1000, Currency: "USD"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.Payment(ctxB, p.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B read A's payment: %v", err)
			}
			if _, n, _ := m.Payments(privacy.WithBypassTenancy(ctx), payment.PaymentQuery{}); n != 1 {
				t.Fatalf("all tenants: %d", n)
			}
			now := time.Now()
			live := &payment.Payment{ID: payment.NewID("pay"), TenantID: "a", Reference: "L", GatewayID: gs[0].ID, Driver: "test",
				Status: payment.StatusPaid, Amount: 5, Currency: "USD", Mode: payment.ModeLive, CreatedAt: now, UpdatedAt: now}
			if err := store.CreatePayment(ctx, live); err != nil {
				t.Fatal(err)
			}
			cleared, err := m.ClearTestData(ctxA)
			if err != nil || cleared.Payments != 1 {
				t.Fatalf("clear: %+v %v", cleared, err)
			}
			if _, err := m.Payment(ctxA, live.ID); err != nil {
				t.Fatalf("live payment cleared: %v", err)
			}
		})
	}
}
