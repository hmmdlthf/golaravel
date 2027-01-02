package whatsapp_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/notification/center"
	"github.com/hmmdlthf/golaravel/pkg/session"
	"github.com/hmmdlthf/golaravel/pkg/whatsapp"
	"github.com/hmmdlthf/golaravel/pkg/whatsapp/whatsapptest"
)

func field(err error) string {
	var p *whatsapp.Problem
	if errors.As(err, &p) {
		return p.Field
	}
	return "no problem"
}

func details() map[string]string {
	return map[string]string{"phone_number_id": whatsapptest.PhoneID, "account_id": whatsapptest.AccountID, "token": whatsapptest.Token}
}

func TestAccounts(t *testing.T) {
	meta := whatsapptest.New()
	defer meta.Close()
	db, err := sql.Open("sqlite3", "file:"+t.TempDir()+"/x.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	store, err := whatsapp.NewSQLStore(db, database.SQLite, "x_")
	if err == nil {
		err = store.Migrate(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	a, err := whatsapp.New(whatsapp.Options{Store: store, Encrypter: session.NewEncrypter("k"), Providers: []whatsapp.Provider{whatsapp.MetaAt(meta.URL)}})
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{"phone_number_id": "phone_number_id", "account_id": "account_id", "token": "token"} {
		for _, bad := range []string{"", "9"} {
			v := details()
			v[name] = bad
			if _, err := a.Save(ctx, "s1", "meta", v); field(err) != want {
				t.Errorf("%s %q: %v at %s", name, bad, err, field(err))
			}
		}
	}
	v := details()
	v["phone_number_id"] = "1/../2"
	if _, err := a.Save(ctx, "s1", "meta", v); field(err) != "phone_number_id" {
		t.Errorf("a path as a number: %v", err)
	}
	if _, err := a.Get(ctx, "s1"); !errors.Is(err, whatsapp.ErrNone) {
		t.Errorf("something wrong was saved: %v", err)
	}

	x, err := a.Save(ctx, "s1", "meta", details())
	if err != nil {
		t.Fatal(err)
	}
	if x.Number.Phone != "+94 77 123 4567" || x.Template() != whatsapp.Waiting || x.Ready() || len(x.Templates) != 2 {
		t.Errorf("connected: %+v", x)
	}
	var body string
	if err := db.QueryRow(`SELECT body FROM x_whatsapp_accounts`).Scan(&body); err != nil || strings.Contains(body, whatsapptest.Token) {
		t.Errorf("the token is readable in the database: %v", err)
	}
	if err := a.Test(ctx, "s1", "+94770000000", "en"); err == nil {
		t.Error("a message went out before approval")
	}
	meta.Approve()
	if x, err = a.Refresh(ctx, "s1"); err != nil || !x.Ready() {
		t.Fatalf("after approval: %+v, %v", x, err)
	}
	if err := a.Test(ctx, "s1", "+94770000000", "ar"); err != nil {
		t.Fatal(err)
	}
	if s := meta.Sent(); len(s) != 1 || s[0].To != "94770000000" || s[0].Language != "ar" || len(s[0].Params) != 3 {
		t.Errorf("test message: %+v", s)
	}
	// an empty token keeps the saved one
	v = details()
	delete(v, "token")
	if _, err := a.Save(ctx, "s1", "meta", v); err != nil {
		t.Errorf("without typing the token again: %v", err)
	}

	// as a channel of the notification center
	c, err := center.New(center.Options{DB: db, Prefix: "x_",
		Types: []center.Type{{Key: "order", Name: "Order", Title: "Order {n}", Routes: []center.Route{{Audience: "shop", On: []string{center.WhatsAppKey}}}}},
		Audiences: []center.Audience{{Key: "shop", Label: "Shop", People: func(context.Context, center.To) ([]center.Person, error) {
			return []center.Person{{ID: "1", Phone: "94771", Locale: "si"}}, nil
		}}},
		Channels: []center.Channel{a.Channel(func(_, owner string) string { return owner }, func(_ context.Context, _ center.To, p center.Person) string { return p.Phone })}})
	if err == nil {
		err = errors.Join(c.Migrate(ctx), c.Sync(ctx))
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, shop := range []string{"s1", "s2"} { // s2 has no number: nobody else's is used
		if err := c.Notify(ctx, center.Notice{Type: "order", Values: map[string]string{"n": "7"}}, center.To{Audience: "shop", Owner: shop}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := c.Deliver(ctx); n != 1 || err != nil {
		t.Errorf("delivered %d, %v", n, err)
	}
	// Sinhala isn't there, so it is English
	if s := meta.Sent(); len(s) != 2 || s[1].Language != "en" || s[1].Params[0] != "Order 7" {
		t.Errorf("notification: %+v", s)
	}

	// a dead token is noted, and gone when it works again
	meta.Revoke("new")
	if err := a.Test(ctx, "s1", "94770000000", "en"); field(err) != "token" {
		t.Errorf("dead token: %v", err)
	}
	if x, _ = a.Get(ctx, "s1"); x.Problem == "" || x.FailedAt.IsZero() {
		t.Errorf("the problem isn't noted: %+v", x)
	}
	v = details()
	v["token"] = "new"
	if x, err = a.Save(ctx, "s1", "meta", v); err != nil || x.Problem != "" {
		t.Errorf("new token: %+v, %v", x, err)
	}
	if err := a.Turn(ctx, "s1", false); err != nil || a.Ready(ctx, "s1") {
		t.Errorf("off: %v", err)
	}
	if err := errors.Join(a.Turn(ctx, "s1", true), a.Delete(ctx, "s1")); err != nil || a.Ready(ctx, "s1") {
		t.Errorf("deleted: %v", err)
	}
}

// Messages that wait are looked after in the background.
func TestStart(t *testing.T) {
	meta := whatsapptest.New()
	defer meta.Close()
	db, err := sql.Open("sqlite3", "file:"+t.TempDir()+"/x.db?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	store, _ := whatsapp.NewSQLStore(db, database.SQLite)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := whatsapp.New(whatsapp.Options{Store: store, Encrypter: session.NewEncrypter("k"), Providers: []whatsapp.Provider{whatsapp.MetaAt(meta.URL)}})
	if _, err := a.Save(ctx, "s1", "meta", details()); err != nil {
		t.Fatal(err)
	}
	a.Start(ctx, 10*time.Millisecond)
	meta.Approve()
	for range 200 {
		if a.Ready(ctx, "s1") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the approval wasn't noticed")
}
