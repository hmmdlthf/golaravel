package packs

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/ai/credits"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// flaky fails Add while down.
type flaky struct {
	credits.Store
	down bool
}

func (f *flaky) Add(ctx context.Context, e credits.Entry) (bool, error) {
	if f.down {
		return false, errors.New("down")
	}
	return f.Store.Add(ctx, e)
}

type env struct {
	*Sales
	m     *credits.Meter
	pay   *payment.Manager
	store *flaky
}

func setup(t *testing.T, environment string) *env {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "p.db")+"?_busy_timeout=5000")
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	st, err := credits.NewSQLStore(db, database.SQLite)
	must(t, err)
	must(t, st.Migrate(ctx))
	e := &env{store: &flaky{Store: st}}
	e.m, err = credits.New(credits.Config{Store: e.store, Prices: credits.Claude()})
	must(t, err)
	must(t, e.m.UpdateSettings(ctx, func(s *credits.Settings) error {
		s.Packs = []credits.Pack{
			{Key: "small", Name: "1,000 credits", Credits: 1000, Prices: map[string]int64{"USD": 500}},
			{Key: "old", Name: "Old", Credits: 10, Prices: map[string]int64{"USD": 5}, Hidden: true},
			{Key: "lkr", Name: "Rupees", Credits: 10, Prices: map[string]int64{"LKR": 5}},
		}
		return nil
	}))
	reg := payment.NewRegistry()
	reg.Register(payment.TestDriver())
	pst, err := payment.NewSQLStore(db, database.SQLite)
	must(t, err)
	must(t, pst.Migrate(ctx))
	e.pay = payment.NewManager(payment.Options{Store: pst, BaseURL: "https://app.test", Registry: reg, Tenancy: true,
		Environment: environment})
	must(t, e.pay.SaveGateway(payment.ForPlatform(ctx), &payment.GatewayConfig{ID: "gw", Driver: "test", Enabled: true,
		Settings: map[string]string{"signing_secret": "s3cret"}}))
	e.Sales, err = New(e.m, e.pay, Config{})
	must(t, err)
	return e
}

func (e *env) report(t *testing.T, p *payment.Payment, outcome string) {
	t.Helper()
	body := payment.TestWebhookBody("s3cret", p.GatewayRef, outcome)
	_, err := e.pay.HandleWebhook(ctx, "gw", httptest.NewRequest("POST", "/", bytes.NewReader(body)), body)
	must(t, err)
}

func (e *env) bought(t *testing.T, account string) credits.Amount {
	t.Helper()
	b, err := e.m.Balance(ctx, account)
	must(t, err)
	return b.Bought
}

func TestBuy(t *testing.T) {
	e := setup(t, "staging")
	offers, err := e.Offers(ctx, "usd")
	must(t, err)
	if len(offers) != 1 || offers[0].Key != "small" || offers[0].Price != 500 {
		t.Fatalf("%+v", offers)
	}
	p, err := e.Buy(ctx, Order{Account: "a", Pack: "small", Currency: "USD"})
	must(t, err)
	if p.Amount != 500 || p.Currency != "USD" || e.bought(t, "a") != 0 {
		t.Fatalf("%+v", p)
	}
	open, err := e.Open(ctx, "a")
	must(t, err)
	if len(open) != 1 || open[0].ID != p.ID || PackOf(open[0]) != "small" {
		t.Fatalf("%+v", open)
	}
	if other, err := e.Open(ctx, "b"); err != nil || len(other) != 0 {
		t.Fatal(other, err)
	}
	e.report(t, p, "pay")
	e.report(t, p, "pay")
	if open, err = e.Open(ctx, "a"); err != nil || len(open) != 0 {
		t.Fatal(open, err)
	}
	must(t, e.Settle(ctx, "a"))
	if got := e.bought(t, "a"); got != credits.Credits(1000) {
		t.Fatalf("paid once, got %v", got.Float())
	}

	again, err := e.Buy(ctx, Order{Account: "a", Pack: "small", Currency: "USD", Gateway: "gw"})
	must(t, err)
	if again.Reference == p.Reference {
		t.Fatal("PayPal refuses a reference it has seen")
	}
	e.report(t, again, "decline")
	if got := e.bought(t, "a"); got != credits.Credits(1000) {
		t.Fatalf("a failed payment adds nothing, got %v", got.Float())
	}

	for _, o := range []Order{{Account: "a", Pack: "old", Currency: "USD"}, {Account: "a", Pack: "lkr", Currency: "USD"},
		{Account: "a", Pack: "nope", Currency: "USD"}, {Account: "a", Pack: "small"}} {
		if _, err := e.Buy(ctx, o); !errors.Is(err, ErrNotForSale) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	if _, err := e.Buy(ctx, Order{Pack: "small", Currency: "USD"}); !errors.Is(err, credits.ErrNoAccount) {
		t.Fatal(err)
	}
}

func TestSettle(t *testing.T) {
	e := setup(t, "staging")
	p, err := e.Buy(ctx, Order{Account: "a", Pack: "small", Currency: "USD"})
	must(t, err)
	e.store.down = true
	e.report(t, p, "pay")
	if e.Settle(ctx, "a") == nil {
		t.Fatal("still down")
	}
	e.store.down = false
	must(t, e.Settle(ctx, "b"))
	if e.bought(t, "a") != 0 || e.bought(t, "b") != 0 {
		t.Fatal("another account's Settle adds nothing")
	}
	must(t, e.Settle(ctx, "a"))
	if e.bought(t, "a") != credits.Credits(1000) {
		t.Fatal("the credits are added later")
	}
}

// In production a test card must not buy real AI.
func TestProductionNeedsLiveMode(t *testing.T) {
	e := setup(t, "production")
	if ways, err := e.Gateways(ctx, "USD"); err != nil || len(ways) != 0 {
		t.Fatal(ways, err)
	}
	if _, err := e.Buy(ctx, Order{Account: "a", Pack: "small", Currency: "USD", Gateway: "gw"}); !errors.Is(err, ErrTestMode) {
		t.Fatal(err)
	}
}

// A tenant with its own gateway must not make credits of the platform.
func TestTenantPaymentAddsNothing(t *testing.T) {
	e := setup(t, "staging")
	must(t, e.settle(ctx, &payment.Payment{ID: "pay_1", TenantID: "t", Status: payment.StatusPaid,
		Metadata: map[string]string{metaAccount: "t", metaCredits: "1000"}}))
	if e.bought(t, "t") != 0 {
		t.Fatal("credits from the tenant's own gateway")
	}
}
