package payment_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func about(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || got.Sub(want).Abs() > time.Minute {
		t.Fatalf("%s is %v, want about %v", what, got, want)
	}
}

func TestManagerBilledTrialPauseAndChange(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			ctx := context.Background()
			pm := h.saveCard("pay")
			sub, err := h.m.Subscribe(ctx, "", payment.SubscriptionRequest{Reference: "BASIC", Amount: 1000,
				PaymentMethodID: pm.ID, TrialDays: 14})
			if err != nil {
				t.Fatal(err)
			}
			if sub.Status != payment.SubActive || sub.CyclesPaid != 0 || !sub.Trialing() {
				t.Fatalf("a trial was charged: %+v", sub)
			}
			about(t, "the first charge", sub.NextBillingAt, time.Now().AddDate(0, 0, 14))

			// a change counts from the next charge
			changed := 0
			h.m.Events().Listen(payment.EventSubscriptionChanged, func(any) error { changed++; return nil })
			if sub, err = h.m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Reference: "PRO", Amount: 2500}); err != nil {
				t.Fatal(err)
			}
			if sub.CyclesPaid != 0 || sub.Amount != 2500 || sub.Reference != "PRO" || sub.Interval != payment.Month || changed != 1 {
				t.Fatalf("after the change %+v (%d events)", sub, changed)
			}
			due(t, h.m, sub.ID)
			_, _ = h.m.RunDueSubscriptions(ctx)
			pays, n, _ := h.m.SubscriptionPayments(ctx, sub.ID, 1, 10)
			if n != 1 || pays[0].Amount != 2500 {
				t.Fatalf("the first period: %d payments, %+v", n, pays)
			}

			// three months paused are not charged later
			if sub, err = h.m.PauseSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubPaused {
				t.Fatalf("pause: %v %+v", err, sub)
			}
			long := time.Now().AddDate(0, -3, 0)
			sub.NextBillingAt = &long
			if err := h.m.Store().UpdateSubscription(ctx, sub); err != nil {
				t.Fatal(err)
			}
			if n, _ := h.m.RunDueSubscriptions(ctx); n != 0 {
				t.Fatal("billed a paused subscription")
			}
			if sub, err = h.m.ResumeSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubActive {
				t.Fatalf("resume: %v %+v", err, sub)
			}
			for i := 0; i < 3; i++ {
				_, _ = h.m.RunDueSubscriptions(ctx)
			}
			sub, _ = h.m.Subscription(ctx, sub.ID)
			if sub.CyclesPaid != 2 {
				t.Fatalf("resuming charged %d periods, want 1", sub.CyclesPaid-1)
			}
			about(t, "the next charge", sub.NextBillingAt, time.Now().AddDate(0, 1, 0))

			// resuming early keeps the date that was paid for
			_, _ = h.m.PauseSubscription(ctx, sub.ID)
			sub, _ = h.m.ResumeSubscription(ctx, sub.ID)
			about(t, "the next charge after a short pause", sub.NextBillingAt, time.Now().AddDate(0, 1, 0))
		})
	}
}

func TestGatewayRunTrialPauseAndChange(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	sub, err := h.m.Subscribe(ctx, "test", payment.SubscriptionRequest{Reference: "GYM", Amount: 5000, Currency: "LKR", TrialDays: 7,
		SuccessURL: "https://shop.test/welcome", CancelURL: "https://shop.test/plans"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Amount: 1}); err == nil {
		t.Fatal("changed a subscription nobody signed up for yet")
	}
	r := h.get(h.m.PayURL(&payment.Payment{ID: sub.ID}))
	h.get(linkFor(t, body(h.get(r.Header.Get("Location"))), "trial"))
	sub, _ = h.m.Subscription(ctx, sub.ID)
	if sub.Status != payment.SubActive || sub.CyclesPaid != 0 {
		t.Fatalf("after starting the trial %+v", sub)
	}
	about(t, "the end of the trial", sub.TrialEndsAt, time.Now().AddDate(0, 0, 7))

	if sub, err = h.m.PauseSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubPaused {
		t.Fatalf("pause: %v %+v", err, sub)
	}
	if _, err = h.m.PauseSubscription(ctx, sub.ID); err == nil {
		t.Fatal("paused twice")
	}
	if sub, err = h.m.ResumeSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubActive {
		t.Fatalf("resume: %v %+v", err, sub)
	}
	if sub, err = h.m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Amount: 50000, Interval: payment.Year}); err != nil ||
		sub.Amount != 50000 || sub.Schedule() != "every year" {
		t.Fatalf("change: %v %+v", err, sub)
	}
	if _, err := h.m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Interval: "fortnight"}); err == nil {
		t.Fatal("bad interval accepted")
	}
	// a paused subscription can be canceled, and a late renewal changes nothing
	_, _ = h.m.PauseSubscription(ctx, sub.ID)
	if sub, err = h.m.CancelSubscription(ctx, sub.ID); err != nil || sub.Status != payment.SubCanceled {
		t.Fatalf("cancel while paused: %v %+v", err, sub)
	}
	if _, err := h.m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil),
		payment.TestWebhookBody("s3cret", sub.GatewayRef, "renew")); err != nil {
		t.Fatal(err)
	}
}

// Drivers that can't do it say so, before the customer is sent anywhere.
func TestTrialNeedsSupport(t *testing.T) {
	ctx := context.Background()
	d := payment.TestDriver()
	d.Features.Trials = false
	reg := payment.NewRegistry()
	reg.Register(d)
	m := payment.NewManager(payment.Options{Registry: reg})
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "test", Driver: "test", Enabled: true,
		Settings: map[string]string{"signing_secret": "x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Subscribe(ctx, "test", payment.SubscriptionRequest{Reference: "x", Amount: 1, Currency: "USD", TrialDays: 3}); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("trial without support: %v", err)
	}
}

// A charge whose outcome comes later is counted once and never repeated.
func TestSlowRenewalIsChargedOnce(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := newHarness(t, mk())
			h.saveTestGateway("capture", false)
			pm := h.saveCard("pay")
			sub, err := h.m.Subscribe(ctx, "", payment.SubscriptionRequest{Reference: "SLOW", Amount: 1077, PaymentMethodID: pm.ID})
			if err != nil {
				t.Fatal(err)
			}
			settle := func(outcome string) {
				t.Helper()
				pays, _, _ := h.m.SubscriptionPayments(ctx, sub.ID, 1, 10)
				for _, p := range pays {
					if p.Status == payment.StatusPending {
						if _, err := h.m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil),
							payment.TestWebhookBody("s3cret", p.GatewayRef, outcome)); err != nil {
							t.Fatal(err)
						}
						return
					}
				}
				t.Fatal("no pending charge")
			}
			run := func(payments, cycles, failed int) {
				t.Helper()
				due(t, h.m, sub.ID)
				_, _ = h.m.RunDueSubscriptions(ctx)
				got, _ := h.m.Subscription(ctx, sub.ID)
				_, n, _ := h.m.SubscriptionPayments(ctx, sub.ID, 1, 10)
				if n != payments || got.CyclesPaid != cycles || got.FailedAttempts != failed {
					t.Fatalf("%d charges, %d periods paid, %d failed attempts; want %d, %d, %d", n, got.CyclesPaid, got.FailedAttempts, payments, cycles, failed)
				}
			}
			run(1, 0, 0) // still waiting
			settle("pay")
			run(1, 1, 0)
			sub, _ = h.m.Subscription(ctx, sub.ID)
			about(t, "the next charge", sub.NextBillingAt, time.Now().AddDate(0, 1, 0))
			run(2, 1, 0)
			settle("decline")
			run(2, 1, 1)
			run(3, 1, 1) // the retry
			settle("pay")
			run(3, 2, 0)
		})
	}
}

func TestChargeAndCaptureLater(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", true) // auto-capture must leave it alone
	pm := h.saveCard("pay")
	p, err := h.m.Charge(ctx, pm.ID, payment.ChargeRequest{Reference: "DEPOSIT", Amount: 5000, CaptureLater: true})
	if err != nil || p.Status != payment.StatusAuthorized {
		t.Fatalf("hold: %+v %v", p, err)
	}
	time.Sleep(50 * time.Millisecond)
	if p, err = h.m.Capture(ctx, p.ID, 0); err != nil || p.Status != payment.StatusPaid {
		t.Fatalf("capture: %+v %v", p, err)
	}
}
