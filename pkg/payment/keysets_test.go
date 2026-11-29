package payment_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/session"
)

// fakeDriver records the settings each gateway was built with. Its keys
// say their mode: tk_ for test, lk_ for live.
type fakeGateway struct{ cfg payment.Config }

func (g *fakeGateway) Checkout(context.Context, *payment.GatewayCheckout) (*payment.Session, error) {
	return &payment.Session{GatewayRef: "fake_" + g.cfg.Settings["api_key"], Action: payment.Action{Type: payment.ActionRedirect, URL: "https://fake.test"}}, nil
}

// ParseWebhook accepts "ok" (a verified event that changes nothing) and
// "paid:<gateway ref>".
func (g *fakeGateway) ParseWebhook(_ context.Context, _ *http.Request, body []byte) (*payment.Update, error) {
	b := string(body)
	switch {
	case b == "ok":
		return &payment.Update{Ignore: true}, nil
	case strings.HasPrefix(b, "paid:"):
		return &payment.Update{GatewayRef: strings.TrimPrefix(b, "paid:"), Status: payment.StatusPaid}, nil
	}
	return nil, payment.ErrInvalidSignature
}

func (g *fakeGateway) Refund(context.Context, *payment.Payment, int64, string) (*payment.RefundResult, error) {
	return &payment.RefundResult{RefundRef: "re_1"}, nil
}

func fakeDriver(built *[]payment.Config) *payment.Driver {
	return &payment.Driver{Name: "fake", Label: "Fake", Features: payment.Features{Refunds: true, PartialRefunds: true},
		Fields: []payment.Field{
			{Name: "api_key", Label: "API key", Type: payment.FieldSecret, Required: true},
			{Name: "account", Label: "Account", Type: payment.FieldText, Required: true},
		},
		CheckKeys: payment.PrefixKeys([]string{"api_key"}, []string{"tk_"}, []string{"lk_"}),
		New: func(cfg payment.Config) (payment.Gateway, error) {
			*built = append(*built, cfg)
			return &fakeGateway{cfg}, nil
		}}
}

func keyManager(t *testing.T, store payment.Store, opts payment.Options) (*payment.Manager, *[]payment.Config) {
	t.Helper()
	var built []payment.Config
	opts.Store = store
	opts.Encrypter = session.NewEncrypter("test-app-key")
	if opts.Environment == "" {
		opts.Environment = "production"
	}
	if opts.BaseURL == "" {
		opts.SkipGoLiveChecklist = true // these tests are about keys; golive_test runs the checklist
	}
	m := payment.NewManager(opts)
	m.RegisterDriver(fakeDriver(&built))
	return m, &built
}

func TestKeySetsPerMode(t *testing.T) {
	for name, mk := range storeCases(t) {
		t.Run(name, func(t *testing.T) {
			m, built := keyManager(t, mk(), payment.Options{})
			ctx := context.Background()
			g := &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true,
				Settings: map[string]string{"api_key": "tk_1", "account": "sandbox-acct"}}
			if err := m.SaveGateway(ctx, g); err != nil {
				t.Fatal(err)
			}
			// a partly filled live set is fine while running in test mode
			err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true,
				ModeSettings: map[payment.Mode]map[string]string{payment.ModeLive: {"api_key": "lk_1"}}})
			if err != nil {
				t.Fatal(err)
			}
			// switching to live needs the live set complete
			err = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive})
			if err == nil || !strings.Contains(err.Error(), "Account") {
				t.Fatalf("incomplete live set: %v", err)
			}
			err = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive,
				ModeSettings: map[payment.Mode]map[string]string{payment.ModeLive: {"api_key": payment.MaskedValue, "account": "live-acct"}}})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := m.GatewayConfig(ctx, "fake")
			if got.Mode != payment.ModeLive || got.Settings["account"] != "live-acct" || got.Settings["api_key"] != payment.MaskedValue ||
				got.ModeSettings[payment.ModeTest]["account"] != "sandbox-acct" || got.ModeSettings[payment.ModeTest]["api_key"] != payment.MaskedValue {
				t.Fatalf("both sets should be kept, masked: %+v", got)
			}
			p, err := m.Checkout(ctx, "fake", payment.CheckoutRequest{Reference: "L", Amount: 100, Currency: "USD"})
			if err != nil || p.GatewayRef != "fake_lk_1" || p.Mode != payment.ModeLive {
				t.Fatalf("live checkout: %v %+v", err, p)
			}
			// back to the sandbox in one step: the test keys are still there
			if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeTest}); err != nil {
				t.Fatal(err)
			}
			p, _ = m.Checkout(ctx, "fake", payment.CheckoutRequest{Reference: "T", Amount: 100, Currency: "USD"})
			if p.GatewayRef != "fake_tk_1" || p.Mode != payment.ModeTest {
				t.Fatalf("test checkout used %s in %s", p.GatewayRef, p.Mode)
			}
			if last := (*built)[len(*built)-1]; last.Settings["api_key"] != "tk_1" {
				t.Fatalf("driver got %v", last.Settings)
			}
			// stored encrypted
			raw, _ := m.Store().Gateway(ctx, "fake")
			for mode, set := range raw.ModeSettings {
				if !strings.HasPrefix(set["api_key"], "enc:") {
					t.Fatalf("%s key stored as %q", mode, set["api_key"])
				}
			}
		})
	}
}

func TestKeyModeMismatch(t *testing.T) {
	m, _ := keyManager(t, payment.NewMemoryStore(), payment.Options{})
	ctx := context.Background()
	err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake",
		Settings: map[string]string{"api_key": "lk_oops", "account": "a"}})
	if err == nil || !strings.Contains(err.Error(), "live key") {
		t.Fatalf("live key in the test set: %v", err)
	}
	err = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Settings: map[string]string{"api_key": "tk_1", "account": "a"},
		ModeSettings: map[payment.Mode]map[string]string{payment.ModeLive: {"api_key": "tk_2"}}})
	if err == nil || !strings.Contains(err.Error(), "test key") {
		t.Fatalf("test key in the live set: %v", err)
	}
	if _, err := m.GatewayConfig(ctx, "fake"); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("nothing should be saved: %v", err)
	}
}

func TestLiveGuard(t *testing.T) {
	store := payment.NewMemoryStore()
	ctx := context.Background()
	live := func() *payment.GatewayConfig {
		return &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive,
			Settings: map[string]string{"api_key": "lk_1", "account": "a"}}
	}
	staging, _ := keyManager(t, store, payment.Options{Environment: "staging"})
	if staging.LiveAllowed() {
		t.Fatal("staging allows live")
	}
	if err := staging.SaveGateway(ctx, live()); !errors.Is(err, payment.ErrLiveNotAllowed) {
		t.Fatalf("staging saved a live gateway: %v", err)
	}
	prod, _ := keyManager(t, store, payment.Options{})
	if err := prod.SaveGateway(ctx, live()); err != nil {
		t.Fatal(err)
	}
	// the same database opened from staging (a copy) cannot charge for real
	if _, err := staging.Checkout(ctx, "fake", payment.CheckoutRequest{Reference: "X", Amount: 100, Currency: "USD"}); !errors.Is(err, payment.ErrLiveNotAllowed) {
		t.Fatalf("staging used a live gateway: %v", err)
	}
	allowed, _ := keyManager(t, store, payment.Options{Environment: "staging", AllowLive: true})
	if _, err := allowed.Checkout(ctx, "fake", payment.CheckoutRequest{Reference: "Y", Amount: 100, Currency: "USD"}); err != nil {
		t.Fatalf("AllowLive: %v", err)
	}
	t.Setenv("PAYMENT_ALLOW_LIVE", "true")
	if m, _ := keyManager(t, store, payment.Options{Environment: "local"}); !m.LiveAllowed() {
		t.Fatal("PAYMENT_ALLOW_LIVE ignored")
	}
}

// TestLegacyFlatSettings: a gateway row from before key sets keeps working,
// its settings becoming the set of its mode.
func TestLegacyFlatSettings(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	s, _ := payment.NewSQLStore(db, database.SQLite)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO payment_gateways (id, driver, name, enabled, mode, settings, created_at, updated_at)
		VALUES ('old', 'fake', 'Old', 1, 'live', '{"api_key":"lk_9","account":"acct"}', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	m, _ := keyManager(t, s, payment.Options{})
	ctx := context.Background()
	g, err := m.GatewayConfig(ctx, "old")
	if err != nil || g.Settings["account"] != "acct" || g.ModeSettings[payment.ModeLive]["account"] != "acct" || len(g.ModeSettings[payment.ModeTest]) != 0 {
		t.Fatalf("legacy gateway %v %+v", err, g)
	}
	p, err := m.Checkout(ctx, "old", payment.CheckoutRequest{Reference: "O", Amount: 100, Currency: "USD"})
	if err != nil || p.GatewayRef != "fake_lk_9" {
		t.Fatalf("legacy checkout %v %+v", err, p)
	}
	// adding a sandbox set keeps the live one
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "old", Driver: "fake", Enabled: true, Mode: payment.ModeLive,
		ModeSettings: map[payment.Mode]map[string]string{payment.ModeTest: {"api_key": "tk_9", "account": "sb"}}}); err != nil {
		t.Fatal(err)
	}
	g, _ = m.GatewayConfig(ctx, "old")
	if g.ModeSettings[payment.ModeLive]["account"] != "acct" || g.ModeSettings[payment.ModeTest]["account"] != "sb" {
		t.Fatalf("sets after adding the sandbox: %+v", g.ModeSettings)
	}
}
