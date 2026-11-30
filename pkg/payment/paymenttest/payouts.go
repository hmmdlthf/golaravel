package paymenttest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/events"
	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/privacy"
)

// PayoutProvider fakes a provider's payout side for one driver.
type PayoutProvider struct {
	Driver *payment.Driver
	// Currency the payouts use; default USD.
	Currency string
	// Settings returns test-mode settings pointing the driver at apiURL,
	// with secret as the webhook secret.
	Settings func(apiURL, secret string) map[string]string
	// API serves the provider's endpoints.
	API func(t testing.TB) http.Handler
	// Recipient and Details open the payout account.
	Recipient payment.Recipient
	Details   map[string]string
	// AccountReady, for drivers whose accounts need onboarding, builds the
	// notification saying the account can receive payouts.
	AccountReady func(t testing.TB, a *payment.PayoutAccount, secret string) (*http.Request, []byte)
	// Paid builds the notification saying the payout was paid. Nil when
	// SendPayout already reports it paid.
	Paid func(t testing.TB, p *payment.Payout, secret string) (*http.Request, []byte)
	// Failed, when set, builds a late failure notification (it must not
	// undo a paid payout).
	Failed func(t testing.TB, p *payment.Payout, secret string) (*http.Request, []byte)
	// Returned, when set, builds the notification that a paid payout came
	// back.
	Returned func(t testing.TB, p *payment.Payout, secret string) (*http.Request, []byte)
}

type payoutEnv struct {
	m        *payment.Manager
	settings func(secret string) map[string]string
	mu       sync.Mutex
	changes  int
}

func (pp PayoutProvider) env(t *testing.T) *payoutEnv {
	t.Helper()
	apiURL := ""
	if pp.API != nil {
		srv := httptest.NewServer(pp.API(t))
		t.Cleanup(srv.Close)
		apiURL = srv.URL
	}
	reg := payment.NewRegistry()
	reg.Register(pp.Driver)
	ev := events.NewDispatcher()
	e := &payoutEnv{settings: func(secret string) map[string]string { return pp.Settings(apiURL, secret) }}
	ev.Listen(payment.EventPayoutUpdated, func(any) error { e.mu.Lock(); e.changes++; e.mu.Unlock(); return nil })
	e.m = payment.NewManager(payment.Options{BaseURL: "https://shop.test", Registry: reg, Tenancy: true,
		Environment: "production", Events: ev})
	return e
}

func (e *payoutEnv) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.changes
}

func (pp PayoutProvider) currency() string {
	if pp.Currency != "" {
		return pp.Currency
	}
	return "USD"
}

// ready opens a payout account and brings it to active.
func (pp PayoutProvider) ready(t *testing.T, e *payoutEnv, ctx context.Context, gw, secret string) *payment.PayoutAccount {
	t.Helper()
	a, err := e.m.CreatePayoutAccount(ctx, gw, payment.PayoutAccountRequest{Recipient: pp.Recipient, Details: pp.Details})
	if err != nil {
		t.Fatalf("open a payout account: %v", err)
	}
	if a.Status != payment.AccountActive {
		if pp.AccountReady == nil {
			t.Fatalf("the account is %s and the provider has no AccountReady", a.Status)
		}
		if _, err := e.m.PayoutOnboardingLink(ctx, a.ID, "https://shop.test/payouts"); err != nil && !errors.Is(err, payment.ErrNotSupported) {
			t.Fatalf("onboarding link: %v", err)
		}
		r, body := pp.AccountReady(t, a, secret)
		if _, err := e.m.HandleWebhook(ctx, gw, r, body); err != nil {
			t.Fatalf("account webhook: %v", err)
		}
		if a, _ = e.m.PayoutAccount(ctx, a.ID); a.Status != payment.AccountActive {
			t.Fatalf("after the account webhook the account is %s", a.Status)
		}
	}
	return a
}

func (e *payoutEnv) gateway(t *testing.T, ctx context.Context, driver, secret string) string {
	t.Helper()
	g := &payment.GatewayConfig{Driver: driver, Name: "Payouts", Enabled: true, Settings: e.settings(secret)}
	if err := e.m.SaveGateway(ctx, g); err != nil {
		t.Fatalf("save gateway: %v", err)
	}
	gs, _ := e.m.GatewayConfigs(ctx)
	return gs[0].ID
}

// paid sends a payout and brings it to paid.
func (pp PayoutProvider) paid(t *testing.T, e *payoutEnv, ctx context.Context, gw, secret string, a *payment.PayoutAccount, key string) *payment.Payout {
	t.Helper()
	p, err := e.m.SendPayout(ctx, payment.PayoutRequest{AccountID: a.ID, Amount: 2500, Currency: pp.currency(), Key: key,
		Reference: "Conformance", ApprovedBy: "suite"})
	if err != nil {
		t.Fatalf("send payout: %v", err)
	}
	if p.Status == payment.PayoutFailed || p.Status == payment.PayoutPending {
		t.Fatalf("payout after send: %s %s %s", p.Status, p.FailureReason, p.LastError)
	}
	if p.Status != payment.PayoutPaid {
		if pp.Paid == nil {
			t.Fatalf("the payout is %s and the provider has no Paid notification", p.Status)
		}
		r, body := pp.Paid(t, p, secret)
		if _, err := e.m.HandleWebhook(ctx, gw, r, body); err != nil {
			t.Fatalf("paid webhook: %v", err)
		}
		if p, _ = e.m.Payout(ctx, p.ID); p.Status != payment.PayoutPaid {
			t.Fatalf("after the paid webhook the payout is %s", p.Status)
		}
	}
	return p
}

// RunPayouts is the conformance suite for drivers that pay out.
func RunPayouts(t *testing.T, pp PayoutProvider) {
	if pp.Driver == nil || pp.Settings == nil {
		t.Fatal("paymenttest: a PayoutProvider needs Driver and Settings")
	}
	if !pp.Driver.Features.Payouts {
		t.Fatalf("%s doesn't declare Features.Payouts", pp.Driver.Name)
	}
	acme := privacy.WithTenantID(context.Background(), "acme")

	t.Run("account opens and payout is paid, once per key", func(t *testing.T) {
		e := pp.env(t)
		gw := e.gateway(t, acme, pp.Driver.Name, "whsec_a")
		a := pp.ready(t, e, acme, gw, "whsec_a")
		p := pp.paid(t, e, acme, gw, "whsec_a", a, "conformance-1")
		again, err := e.m.SendPayout(acme, payment.PayoutRequest{AccountID: a.ID, Amount: 2500, Currency: pp.currency(), Key: "conformance-1"})
		if err != nil || again.ID != p.ID {
			t.Fatalf("the same key paid twice: %v %v", again, err)
		}
	})

	if pp.Paid != nil {
		t.Run("forged and replayed notifications", func(t *testing.T) {
			e := pp.env(t)
			gw := e.gateway(t, acme, pp.Driver.Name, "whsec_a")
			a := pp.ready(t, e, acme, gw, "whsec_a")
			p, err := e.m.SendPayout(acme, payment.PayoutRequest{AccountID: a.ID, Amount: 2500, Currency: pp.currency()})
			if err != nil {
				t.Fatal(err)
			}
			r, body := pp.Paid(t, p, "forged")
			if _, err := e.m.HandleWebhook(acme, gw, r, body); err == nil {
				t.Fatal("a notification signed with the wrong secret was accepted")
			}
			if got, _ := e.m.Payout(acme, p.ID); got.Status == payment.PayoutPaid {
				t.Fatal("a forged notification paid the payout")
			}
			before := e.count()
			for i := 0; i < 3; i++ {
				r, body := pp.Paid(t, p, "whsec_a")
				if _, err := e.m.HandleWebhook(acme, gw, r, body); err != nil {
					t.Fatalf("delivery %d: %v", i+1, err)
				}
			}
			if n := e.count() - before; n != 1 {
				t.Fatalf("one payout settled %d times", n)
			}
		})
	}

	if pp.Failed != nil {
		t.Run("a late failure doesn't undo a paid payout", func(t *testing.T) {
			e := pp.env(t)
			gw := e.gateway(t, acme, pp.Driver.Name, "whsec_a")
			a := pp.ready(t, e, acme, gw, "whsec_a")
			p := pp.paid(t, e, acme, gw, "whsec_a", a, "")
			r, body := pp.Failed(t, p, "whsec_a")
			if _, err := e.m.HandleWebhook(acme, gw, r, body); err != nil {
				t.Fatal(err)
			}
			if got, _ := e.m.Payout(acme, p.ID); got.Status != payment.PayoutPaid {
				t.Fatalf("a late failure turned a paid payout %s", got.Status)
			}
		})
	}

	if pp.Returned != nil {
		t.Run("a returned payout", func(t *testing.T) {
			e := pp.env(t)
			gw := e.gateway(t, acme, pp.Driver.Name, "whsec_a")
			a := pp.ready(t, e, acme, gw, "whsec_a")
			p := pp.paid(t, e, acme, gw, "whsec_a", a, "")
			r, body := pp.Returned(t, p, "forged")
			if _, err := e.m.HandleWebhook(acme, gw, r, body); err == nil {
				t.Fatal("a notification signed with the wrong secret was accepted")
			}
			if got, _ := e.m.Payout(acme, p.ID); got.Status != payment.PayoutPaid {
				t.Fatalf("a forged notification moved the payout to %s", got.Status)
			}
			before := e.count()
			for i := 0; i < 2; i++ {
				r, body = pp.Returned(t, p, "whsec_a")
				if _, err := e.m.HandleWebhook(acme, gw, r, body); err != nil {
					t.Fatal(err)
				}
			}
			if n := e.count() - before; n != 1 {
				t.Fatalf("one return applied %d times", n)
			}
			if got, _ := e.m.Payout(acme, p.ID); got.Status != payment.PayoutReturned {
				t.Fatalf("returned payout is %s", got.Status)
			}
		})
	}

	t.Run("tenants can't reach each other's payouts", func(t *testing.T) {
		e := pp.env(t)
		globex := privacy.WithTenantID(context.Background(), "globex")
		gwA := e.gateway(t, acme, pp.Driver.Name, "whsec_a")
		gwB := e.gateway(t, globex, pp.Driver.Name, "whsec_b")
		a := pp.ready(t, e, acme, gwA, "whsec_a")
		if _, err := e.m.SendPayout(globex, payment.PayoutRequest{AccountID: a.ID, Amount: 100, Currency: pp.currency()}); !errors.Is(err, payment.ErrNotFound) {
			t.Fatalf("globex paid out of acme's account: %v", err)
		}
		p, err := e.m.SendPayout(acme, payment.PayoutRequest{AccountID: a.ID, Amount: 2500, Currency: pp.currency()})
		if err != nil {
			t.Fatal(err)
		}
		if pp.Returned != nil || pp.Paid != nil {
			build := pp.Paid
			if build == nil {
				build = pp.Returned
			}
			before, _ := e.m.Payout(acme, p.ID)
			// globex's own gateway, its own valid signature, about acme's payout
			r, body := build(t, p, "whsec_b")
			_, _ = e.m.HandleWebhook(globex, gwB, r, body)
			if after, _ := e.m.Payout(acme, p.ID); after.Status != before.Status {
				t.Fatalf("globex's notification moved acme's payout from %s to %s", before.Status, after.Status)
			}
		}
	})
}
