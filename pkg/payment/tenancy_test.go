package payment_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/privacy"
	"github.com/golaravel/golaravel/pkg/session"
)

// newTenantHarness is a harness whose manager keeps payments per tenant.
// Tenant "b" has its own domain; everyone else uses the server's URL.
func newTenantHarness(t *testing.T, store payment.Store) *harness {
	h := &harness{t: t}
	app := golaravel.New()
	h.srv = httptest.NewServer(app)
	t.Cleanup(h.srv.Close)
	h.m = payment.NewManager(payment.Options{BaseURL: h.srv.URL, Store: store, Tenancy: true,
		Encrypter: session.NewEncrypter("test-app-key"),
		BaseURLFor: func(_ context.Context, tenant string) string {
			if tenant == "b" {
				return "https://b.shop.test"
			}
			return ""
		}})
	h.m.RegisterDriver(payment.TestDriver())
	h.m.Routes(app.Router)
	h.client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return h
}

func tenantGateway(t *testing.T, m *payment.Manager, ctx context.Context, secret string) *payment.GatewayConfig {
	t.Helper()
	g := &payment.GatewayConfig{ID: "test", Driver: "test", Enabled: true,
		Settings: map[string]string{"signing_secret": secret}}
	if err := m.SaveGateway(ctx, g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestTenancyIsolation(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			h := newTenantHarness(t, mk())
			bg := context.Background()
			ctxA := privacy.WithTenantID(bg, "a")
			ctxB := privacy.WithTenantID(bg, "b")
			all := privacy.WithBypassTenancy(bg)

			if err := h.m.SaveGateway(bg, &payment.GatewayConfig{ID: "x", Driver: "test",
				Settings: map[string]string{"signing_secret": "s"}}); !errors.Is(err, privacy.ErrTenantMissing) {
				t.Fatalf("no tenant: %v", err)
			}
			if err := h.m.SaveGateway(all, &payment.GatewayConfig{ID: "x", Driver: "test",
				Settings: map[string]string{"signing_secret": "s"}}); !errors.Is(err, privacy.ErrTenantMissing) {
				t.Fatalf("bypass must not create gateways: %v", err)
			}

			ga := tenantGateway(t, h.m, ctxA, "secret-a")
			gb := tenantGateway(t, h.m, ctxB, "secret-b")
			platform := payment.ForPlatform(bg)
			gp := tenantGateway(t, h.m, platform, "secret-p")
			if ga.ID == "test" || gb.ID == "test" || ga.ID == gb.ID || ga.TenantID != "a" || gb.TenantID != "b" {
				t.Fatalf("tenant gateways need their own generated ids: %q %q", ga.ID, gb.ID)
			}
			if gp.ID != "test" || gp.TenantID != "" {
				t.Fatalf("platform gateway %+v", gp)
			}

			// each scope sees its own gateways
			for _, c := range []struct {
				ctx  context.Context
				want int
			}{{ctxA, 1}, {ctxB, 1}, {platform, 1}, {all, 3}} {
				gs, err := h.m.GatewayConfigs(c.ctx)
				if err != nil || len(gs) != c.want {
					t.Fatalf("gateways: %v %d, want %d", err, len(gs), c.want)
				}
			}
			if _, err := h.m.GatewayConfig(ctxB, ga.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B read A's gateway: %v", err)
			}
			if opts, _ := h.m.Options(ctxB, "USD"); len(opts) != 1 || opts[0].ID != gb.ID {
				t.Fatalf("B's checkout options %+v", opts)
			}
			// B saving under A's id makes a new gateway of its own, never touches A's
			hijack := &payment.GatewayConfig{ID: ga.ID, Driver: "test", Enabled: true,
				Settings: map[string]string{"signing_secret": "evil"}}
			if err := h.m.SaveGateway(ctxB, hijack); err != nil || hijack.ID == ga.ID {
				t.Fatalf("hijack: %v id %s", err, hijack.ID)
			}
			if err := h.m.DeleteGateway(ctxB, ga.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B deleted A's gateway: %v", err)
			}
			if err := h.m.SaveGateway(platform, &payment.GatewayConfig{ID: ga.ID, Driver: "test",
				Settings: map[string]string{"signing_secret": "x"}}); err == nil {
				t.Fatal("platform overwrote a tenant's gateway")
			}

			if _, err := h.m.Checkout(ctxB, ga.ID, payment.CheckoutRequest{Reference: "X", Amount: 100, Currency: "USD"}); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B checked out on A's gateway: %v", err)
			}
			pa, err := h.m.Checkout(ctxA, ga.ID, payment.CheckoutRequest{Reference: "A-1", Amount: 1000, Currency: "USD"})
			if err != nil || pa.TenantID != "a" {
				t.Fatalf("A checkout: %v %+v", err, pa)
			}
			pb, err := h.m.Checkout(ctxB, gb.ID, payment.CheckoutRequest{Reference: "B-1", Amount: 1000, Currency: "USD"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(h.m.PayURL(pb), "https://b.shop.test/payments/") ||
				!strings.Contains(pb.Action.URL, "b.shop.test") {
				t.Fatalf("B's URLs must use its own domain: %s / %s", h.m.PayURL(pb), pb.Action.URL)
			}

			if _, err := h.m.Payment(ctxB, pa.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B read A's payment: %v", err)
			}
			if _, err := h.m.Logs(ctxB, pa.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B read A's history: %v", err)
			}
			if _, err := h.m.Cancel(ctxB, pa.ID); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B canceled A's payment: %v", err)
			}
			if _, err := h.m.Payment(bg, pa.ID); !errors.Is(err, privacy.ErrTenantMissing) {
				t.Fatalf("no tenant read: %v", err)
			}
			if list, n, _ := h.m.Payments(ctxA, payment.PaymentQuery{}); n != 1 || list[0].ID != pa.ID {
				t.Fatalf("A's list: %d", n)
			}
			if _, n, _ := h.m.Payments(all, payment.PaymentQuery{}); n != 2 {
				t.Fatalf("bypass list: %d", n)
			}
			if _, n, _ := h.m.Payments(platform, payment.PaymentQuery{}); n != 0 {
				t.Fatalf("platform list: %d", n)
			}

			// the customer's visit carries no tenant: the record names it
			r := h.get(h.m.PayURL(pa))
			page := h.get(r.Header.Get("Location"))
			back := h.get(linkFor(t, body(page), "pay"))
			if back.StatusCode != http.StatusSeeOther {
				t.Fatalf("return: %d", back.StatusCode)
			}
			if got, _ := h.m.Payment(ctxA, pa.ID); got.Status != payment.StatusPaid {
				t.Fatalf("A's payment is %s", got.Status)
			}
			if _, err := h.m.Refund(ctxB, pa.ID, 0, ""); !errors.Is(err, payment.ErrNotFound) {
				t.Fatalf("B refunded A's payment: %v", err)
			}
		})
	}
}

func TestTenancyWebhooks(t *testing.T) {
	h := newTenantHarness(t, payment.NewMemoryStore())
	bg := context.Background()
	ctxA, ctxB := privacy.WithTenantID(bg, "a"), privacy.WithTenantID(bg, "b")
	ga := tenantGateway(t, h.m, ctxA, "secret-a")
	gb := tenantGateway(t, h.m, ctxB, "secret-b")
	pa, _ := h.m.Checkout(ctxA, ga.ID, payment.CheckoutRequest{Reference: "A", Amount: 500, Currency: "USD"})
	post := func(gateway string, b []byte) int {
		resp, err := http.Post(h.m.URL("webhooks/"+gateway), "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(ga.ID, payment.TestWebhookBody("secret-b", pa.GatewayRef, "pay")); code != http.StatusUnauthorized {
		t.Fatalf("A's gateway accepted B's signature: %d", code)
	}
	if code := post(gb.ID, payment.TestWebhookBody("secret-b", pa.GatewayRef, "pay")); code != http.StatusNotFound {
		t.Fatalf("B's gateway reached A's payment: %d", code)
	}
	if p, _ := h.m.Payment(ctxA, pa.ID); p.Status != payment.StatusPending {
		t.Fatalf("A's payment moved to %s", p.Status)
	}
	if code := post(ga.ID, payment.TestWebhookBody("secret-a", pa.GatewayRef, "pay")); code != http.StatusOK {
		t.Fatalf("A's own webhook: %d", code)
	}
	if p, _ := h.m.Payment(ctxA, pa.ID); p.Status != payment.StatusPaid {
		t.Fatalf("A's payment is %s", p.Status)
	}
	// a visit from B's domain (tenant b in the request) does not see A's payment
	if _, _, err := h.m.HandleReturn(ctxB, pa.ID, "success", httptest.NewRequest("GET", "/", nil)); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("B's domain resolved A's payment: %v", err)
	}
}

func TestTenancyBillingRun(t *testing.T) {
	h := newTenantHarness(t, payment.NewMemoryStore())
	bg := context.Background()
	ctxA := privacy.WithTenantID(bg, "a")
	ga := tenantGateway(t, h.m, ctxA, "secret-a")
	pm, err := h.m.SavePaymentMethod(ctxA, ga.ID, payment.PreapprovalRequest{CustomerRef: "c1", Currency: "USD",
		Customer: payment.Customer{Email: "c@example.com"}})
	if err != nil || pm.TenantID != "a" {
		t.Fatalf("method: %v %+v", err, pm)
	}
	r := h.get(h.m.PayURL(&payment.Payment{ID: pm.ID}))
	page := h.get(r.Header.Get("Location"))
	h.get(linkFor(t, body(page), "pay"))
	start := time.Now().Add(time.Hour)
	sub, err := h.m.Subscribe(ctxA, ga.ID, payment.SubscriptionRequest{Reference: "plan", Amount: 900, Currency: "USD",
		Interval: payment.Month, IntervalCount: 1, PaymentMethodID: pm.ID, StartAt: start})
	if err != nil || sub.TenantID != "a" {
		t.Fatalf("subscribe: %v %+v", err, sub)
	}
	// make it due, then run billing as a system job (no tenant in the context)
	raw, _ := h.m.Store().Subscription(ctxA, sub.ID)
	past := time.Now().Add(-time.Minute)
	raw.NextBillingAt = &past
	if err := h.m.Store().UpdateSubscription(ctxA, raw); err != nil {
		t.Fatal(err)
	}
	if n, err := h.m.RunDueSubscriptions(bg); err != nil || n != 1 {
		t.Fatalf("billing run: %d %v", n, err)
	}
	list, _, _ := h.m.SubscriptionPayments(ctxA, sub.ID, 1, 10)
	if len(list) != 1 || list[0].TenantID != "a" || list[0].Status != payment.StatusPaid {
		t.Fatalf("renewal payments %+v", list)
	}
}

// TestTenancyMigratesOldTables: tables from before tenancy get the column,
// and their rows become the platform's.
func TestTenancyMigratesOldTables(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	old := []string{
		`CREATE TABLE payment_gateways (id TEXT PRIMARY KEY, driver TEXT NOT NULL, name TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0,
			mode TEXT NOT NULL, auto_capture INTEGER NOT NULL DEFAULT 0, settings TEXT, sort INTEGER NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`,
		`CREATE TABLE payments (id TEXT PRIMARY KEY, reference TEXT NOT NULL, gateway_id TEXT NOT NULL, driver TEXT NOT NULL,
			status TEXT NOT NULL, amount BIGINT NOT NULL, currency TEXT NOT NULL, refunded BIGINT NOT NULL DEFAULT 0,
			gateway_ref TEXT, customer_name TEXT, customer_email TEXT, mode TEXT NOT NULL,
			version INTEGER NOT NULL DEFAULT 0, paid_at BIGINT, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
			extra TEXT, subscription_id TEXT)`,
		`CREATE TABLE payment_methods (id TEXT PRIMARY KEY, gateway_id TEXT NOT NULL, status TEXT NOT NULL, customer_ref TEXT, customer_email TEXT,
			gateway_ref TEXT, version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body TEXT NOT NULL)`,
		`CREATE TABLE payment_subscriptions (id TEXT PRIMARY KEY, gateway_id TEXT NOT NULL, status TEXT NOT NULL, billing TEXT NOT NULL, reference TEXT NOT NULL,
			customer_ref TEXT, customer_email TEXT, gateway_ref TEXT, next_billing_at BIGINT,
			version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body TEXT NOT NULL)`,
		`INSERT INTO payment_gateways (id, driver, name, enabled, mode, settings, created_at, updated_at)
			VALUES ('legacy', 'test', 'Legacy', 1, 'test', '{"signing_secret":"s"}', 1, 1)`,
	}
	for _, q := range old {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := payment.NewSQLStore(db, database.SQLite)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	m := payment.NewManager(payment.Options{Store: s, Tenancy: true})
	m.RegisterDriver(payment.TestDriver())
	if g, err := m.GatewayConfig(payment.ForPlatform(context.Background()), "legacy"); err != nil || g.TenantID != "" {
		t.Fatalf("legacy gateway: %v %+v", err, g)
	}
	if _, err := m.GatewayConfig(privacy.WithTenantID(context.Background(), "a"), "legacy"); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("a tenant saw the platform's gateway: %v", err)
	}
}

// TestNoTenancyIgnoresContext: without Tenancy, a tenant in the context
// changes nothing (single-tenant apps keep working).
func TestNoTenancyIgnoresContext(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	ctx := privacy.WithTenantID(context.Background(), "a")
	p, err := h.m.Checkout(ctx, "test", payment.CheckoutRequest{Reference: "N", Amount: 100, Currency: "USD"})
	if err != nil || p.TenantID != "" {
		t.Fatalf("%v %+v", err, p)
	}
	if _, err := h.m.Payment(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
}
