package merchants_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/merchants"
	"github.com/hmmdlthf/golaravel/pkg/payment/payhere"
	"github.com/hmmdlthf/golaravel/pkg/session"
)

var bg = context.Background()

func details(name string) map[string]string {
	return map[string]string{"business_name": name, "business_type": "sole", "registration_number": "PV 1", "what_you_sell": "Sweets",
		"website": "https://a.test", "address": "Colombo", "owner_name": "N", "owner_id_number": "199012345678", "email": "a@a.test",
		"phone": "0770000000", "bank_name": "HNB", "bank_account_name": "N", "bank_account_number": "001234567890"}
}

func setup(t *testing.T, base string, sqlStore bool, pr map[string]merchants.Provider) (*merchants.Merchants, *payment.Manager, *sql.DB) {
	t.Helper()
	enc := session.NewEncrypter("k")
	pay := payment.NewManager(payment.Options{BaseURL: base, Tenancy: true, Encrypter: enc})
	pay.RegisterDriver(payment.TestDriver())
	pay.RegisterDriver(payhere.Driver())
	pay.RegisterDriver(payment.ManualPayoutDriver())
	var store merchants.Store
	var db *sql.DB
	if sqlStore {
		var err error
		if db, err = sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "m.db")+"?_busy_timeout=5000"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		s, err := merchants.NewSQLStore(db, database.SQLite, "platform_")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.Migrate(bg), s.Migrate(bg)); err != nil {
			t.Fatal(err)
		}
		store = s
	}
	m, err := merchants.New(merchants.Options{Payments: pay, Store: store, Encrypter: enc, Providers: pr})
	if err != nil {
		t.Fatal(err)
	}
	return m, pay, db
}

// TestByHand: staff open a PayHere account and enter its keys.
func TestByHand(t *testing.T) {
	for _, sqlStore := range []bool{false, true} {
		m, pay, db := setup(t, "https://pos.test", sqlStore, nil)
		for _, d := range m.Drivers() {
			if d.Name == "manual_payout" {
				t.Fatal("a payouts-only gateway is offered")
			}
		}
		bad := details("Sweets")
		delete(bad, "phone")
		if _, err := m.Submit(bg, merchants.Request{TenantID: "a", Driver: "payhere", Details: bad}); !errors.Is(err, merchants.ErrInvalid) || !strings.Contains(err.Error(), "Phone") {
			t.Fatalf("without a phone: %v", err)
		}
		a, err := m.Submit(bg, merchants.Request{TenantID: "a", Driver: "payhere", Details: details("Sweets"), By: "nimal"})
		if err != nil || a.Status != merchants.Submitted || a.Details["bank_account_number"] != payment.MaskedValue+"7890" {
			t.Fatalf("%+v %v", a, err)
		}
		if _, err := m.Submit(bg, merchants.Request{TenantID: "a", Driver: "payhere", Details: details("Sweets")}); !errors.Is(err, merchants.ErrOpen) {
			t.Fatalf("a second one: %v", err)
		}
		if db != nil {
			var body string
			if err := db.QueryRow("SELECT body FROM platform_merchant_applications").Scan(&body); err != nil || strings.Contains(body, "001234567890") || strings.Contains(body, "199012345678") {
				t.Fatalf("details in the clear: %s %v", body, err)
			}
		}
		if _, err := m.Get(bg, "b", a.ID); !errors.Is(err, merchants.ErrNotFound) {
			t.Fatalf("another shop's: %v", err)
		}
		if plain, err := m.Reveal(bg, a.ID); err != nil || plain.Details["owner_id_number"] != "199012345678" {
			t.Fatalf("reveal: %+v %v", plain, err)
		}
		if _, err := m.SetStatus(bg, a.ID, merchants.NeedsInfo, "", "", "staff"); !errors.Is(err, merchants.ErrInvalid) {
			t.Fatalf("no reason: %v", err)
		}
		if _, err := m.SetStatus(bg, a.ID, merchants.NeedsInfo, "", "The phone is wrong", "staff"); err != nil {
			t.Fatal(err)
		}
		fix := details("Sweets Lanka")
		fix["owner_id_number"], fix["bank_account_number"] = "", payment.MaskedValue+"7890"
		if a, err = m.Resubmit(bg, "a", a.ID, fix, "nimal"); err != nil || a.Status != merchants.Submitted || a.Message != "" {
			t.Fatalf("resubmitted: %+v %v", a, err)
		}
		if plain, _ := m.Reveal(bg, a.ID); plain.Details["owner_id_number"] != "199012345678" || plain.Details["bank_account_number"] != "001234567890" || plain.Details["business_name"] != "Sweets Lanka" {
			t.Fatalf("kept secrets: %+v", plain.Details)
		}

		if _, err := m.Approve(bg, a.ID, merchants.Approval{Mode: payment.ModeLive, Settings: map[string]string{"merchant_id": "123"}, By: "staff"}); err == nil {
			t.Fatal("approved without the merchant secret")
		}
		if a, _ = m.Get(bg, "a", a.ID); a.Status != merchants.Submitted {
			t.Fatalf("a failed approval left it %s", a.Status)
		}
		a, err = m.Approve(bg, a.ID, merchants.Approval{Mode: payment.ModeLive, Settings: map[string]string{"merchant_id": "123", "merchant_secret": "s3"}, By: "staff"})
		if err != nil || a.Status != merchants.Approved {
			t.Fatalf("%+v %v", a, err)
		}
		g, err := pay.GatewayConfig(payment.ForTenant(bg, "a"), a.GatewayID)
		if err != nil || !g.Enabled || g.Mode != payment.ModeLive || g.TenantID != "a" || g.Settings["merchant_secret"] != payment.MaskedValue {
			t.Fatalf("the shop's gateway: %+v %v", g, err)
		}
		if opts, _ := pay.Options(payment.ForTenant(bg, "b"), "LKR"); len(opts) != 0 {
			t.Fatalf("another shop got it: %+v", opts)
		}
		if _, err := m.Approve(bg, a.ID, merchants.Approval{Settings: map[string]string{}, By: "staff"}); !errors.Is(err, merchants.ErrStatus) {
			t.Fatalf("approved twice: %v", err)
		}
		// finished: it can apply again, e.g. for a new bank account
		if _, err := m.Submit(bg, merchants.Request{TenantID: "a", Driver: "payhere", Details: details("Sweets")}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestByAPI(t *testing.T) {
	m, pay, _ := setup(t, "https://pos.test", true, map[string]merchants.Provider{"test": merchants.TestProvider()})
	submit := func(tenant, name string) *merchants.Application {
		t.Helper()
		a, err := m.Submit(bg, merchants.Request{TenantID: tenant, Driver: "test", Details: details(name)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b, c := submit("a", "Sweets"), submit("b", "Reject me"), submit("c", "One more")
	if a.Status != merchants.InReview || a.ProviderRef == "" || c.Status != merchants.NeedsInfo {
		t.Fatalf("%+v %+v", a, c)
	}
	if err := m.Sync(bg); err != nil {
		t.Fatal(err)
	}
	a, _ = m.Get(bg, "a", a.ID)
	b, _ = m.Get(bg, "b", b.ID)
	if a.Status != merchants.Approved || b.Status != merchants.Rejected || b.GatewayID != "" {
		t.Fatalf("%+v %+v", a, b)
	}
	if opts, err := pay.Options(payment.ForTenant(bg, "a"), "LKR"); err != nil || len(opts) != 1 || !opts[0].Test {
		t.Fatalf("%+v %v", opts, err)
	}
	if list, n, err := m.List(bg, merchants.Query{Unfinished: true}); err != nil || n != 1 || list[0].ID != c.ID {
		t.Fatalf("%d %v", n, err)
	}
}
