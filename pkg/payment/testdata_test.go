package payment_test

import (
	"context"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/privacy"
)

func TestClearTestData(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			store := mk()
			h := newTenantHarness(t, store)
			bg := context.Background()
			ctxA, ctxB := privacy.WithTenantID(bg, "a"), privacy.WithTenantID(bg, "b")
			ga := tenantGateway(t, h.m, ctxA, "secret-a")
			gb := tenantGateway(t, h.m, ctxB, "secret-b")
			pa, _ := h.m.Checkout(ctxA, ga.ID, payment.CheckoutRequest{Reference: "A", Amount: 100, Currency: "USD"})
			pb, _ := h.m.Checkout(ctxB, gb.ID, payment.CheckoutRequest{Reference: "B", Amount: 100, Currency: "USD"})
			pm, _ := h.m.SavePaymentMethod(ctxA, ga.ID, payment.PreapprovalRequest{CustomerRef: "c", Currency: "USD"})
			// a live payment of A (as if made through a live gateway)
			now := time.Now()
			live := &payment.Payment{ID: payment.NewID("pay"), TenantID: "a", Reference: "L", GatewayID: ga.ID, Driver: "test",
				Status: payment.StatusPaid, Amount: 500, Currency: "USD", Mode: payment.ModeLive, CreatedAt: now, UpdatedAt: now}
			if err := store.CreatePayment(bg, live); err != nil {
				t.Fatal(err)
			}
			if _, err := h.m.ClearTestData(privacy.WithBypassTenancy(bg)); err == nil {
				t.Fatal("cleared every tenant at once")
			}
			got, err := h.m.ClearTestData(ctxA)
			if err != nil || got.Payments != 1 || got.Methods != 1 || got.TenantID != "a" {
				t.Fatalf("cleared %+v %v", got, err)
			}
			if _, err := h.m.Payment(ctxA, pa.ID); err == nil {
				t.Fatal("A's test payment survived")
			}
			if _, err := h.m.PaymentMethod(ctxA, pm.ID); err == nil {
				t.Fatal("A's test card survived")
			}
			if logs, _ := store.Logs(bg, pa.ID); len(logs) != 0 {
				t.Fatalf("history of a cleared payment: %d entries", len(logs))
			}
			if _, err := h.m.Payment(ctxA, live.ID); err != nil {
				t.Fatalf("A's live payment was cleared: %v", err)
			}
			if _, err := h.m.Payment(ctxB, pb.ID); err != nil {
				t.Fatalf("B's test payment was cleared: %v", err)
			}
			if _, n, _ := h.m.Payments(ctxA, payment.PaymentQuery{Mode: payment.ModeLive}); n != 1 {
				t.Fatalf("A's live payments: %d", n)
			}
		})
	}
}

func TestTestModeFlags(t *testing.T) {
	m, _ := keyManager(t, payment.NewMemoryStore(), payment.Options{})
	ctx := context.Background()
	_ = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Name: "Cards",
		Settings: map[string]string{"api_key": "tk_1", "account": "a"}})
	if on, _ := m.InTestMode(ctx); !on {
		t.Fatal("test mode not reported")
	}
	if opts, _ := m.Options(ctx, "USD"); len(opts) != 1 || !opts[0].Test {
		t.Fatalf("checkout options %+v", opts)
	}
	if w, _ := m.Warnings(ctx); len(w) != 1 || w[0] != "Cards is in test mode in production: no real money is taken." {
		t.Fatalf("warnings %q", w)
	}
	_ = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive,
		Settings: map[string]string{"api_key": "lk_1", "account": "a"}})
	if on, _ := m.InTestMode(ctx); on {
		t.Fatal("live gateway reported as test mode")
	}
	if w, _ := m.Warnings(ctx); len(w) != 0 {
		t.Fatalf("warnings %q", w)
	}
	staging, _ := keyManager(t, m.Store(), payment.Options{Environment: "staging"})
	if w, _ := staging.Warnings(ctx); len(w) != 1 {
		t.Fatalf("a live gateway in staging: %q", w)
	}
}
