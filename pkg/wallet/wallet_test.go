package wallet_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/session"
	"github.com/hmmdlthf/golaravel/pkg/wallet"
)

const shop = "shop-1"

var bg = context.Background()

type rig struct {
	t   *testing.T
	pay *payment.Manager
	l   *ledger.Ledger
	w   *wallet.Wallets
	now time.Time
	srv *httptest.Server
	n   atomic.Int64
}

// clock moves on a little with every look, so things have an order.
func (r *rig) clock() time.Time { return r.now.Add(time.Duration(r.n.Add(1)) * time.Microsecond) }

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// newRig has a card gateway and bank transfers by hand, both in test mode,
// and a wallet for shop.
func newRig(t *testing.T, store wallet.Store, ls ledger.Store) *rig {
	r := &rig{t: t, now: time.Now()}
	app := golaravel.New()
	r.srv = httptest.NewServer(app)
	t.Cleanup(r.srv.Close)
	r.pay = payment.NewManager(payment.Options{BaseURL: r.srv.URL, Tenancy: true, Encrypter: session.NewEncrypter("k")})
	r.pay.RegisterDriver(payment.TestDriver())
	r.pay.RegisterDriver(payment.ManualPayoutDriver())
	r.pay.Routes(app.Router)
	r.l = ledger.New(ledger.Options{Store: ls, Now: r.clock})
	var err error
	r.w, err = wallet.New(wallet.Options{Payments: r.pay, Ledger: r.l, Store: store, Now: r.clock})
	r.must(err)
	p := payment.ForPlatform(bg)
	r.must(r.pay.SaveGateway(p, &payment.GatewayConfig{ID: "cards", Driver: "test", Enabled: true, Settings: map[string]string{"signing_secret": "s"}}))
	r.must(r.pay.SaveGateway(p, &payment.GatewayConfig{ID: "bank", Driver: "manual_payout", Enabled: true}))
	r.must(r.w.UpdateOwner(bg, shop, func(o *wallet.OwnerSettings) error { o.Access = wallet.AccessOn; return nil }))
	return r
}

func (r *rig) sell(ref string, amount int64) *payment.Payment {
	r.t.Helper()
	p, err := r.w.Checkout(bg, shop, payment.CheckoutRequest{Reference: ref, Amount: amount, Currency: "LKR"})
	r.must(err)
	res, err := http.Post(r.pay.URL("webhooks/cards"), "application/json", bytes.NewReader(payment.TestWebhookBody("s", p.GatewayRef, "pay")))
	r.must(err)
	res.Body.Close()
	p, err = r.w.Payment(bg, shop, p.ID)
	r.must(err)
	if p.Status != payment.StatusPaid {
		r.t.Fatalf("payment is %s", p.Status)
	}
	return p
}

func (r *rig) want(total, held, available, way int64) {
	r.t.Helper()
	b, err := r.w.BalanceIn(bg, shop, payment.ModeTest, "LKR")
	r.must(err)
	if b.Total != total || b.Held != held || b.Available != available || b.OnTheWay != way {
		r.t.Fatalf("total %d held %d available %d on the way %d; want %d %d %d %d", b.Total, b.Held, b.Available, b.OnTheWay, total, held, available, way)
	}
	all, err := r.w.All(bg, payment.ModeTest)
	r.must(err)
	for _, x := range all {
		if x.Owner == shop && x.In("LKR") != b {
			r.t.Fatalf("All says %+v, Balance %+v", x.In("LKR"), b)
		}
	}
}

func (r *rig) bank() {
	r.t.Helper()
	_, err := r.w.SetPayoutAccount(bg, shop, "Shop One", "", map[string]string{"account_holder": "Shop One", "bank_name": "HNB", "account_number": "0012345678"})
	r.must(err)
}

func (r *rig) withdraw(amount int64, key string) (*payment.Payout, error) {
	return r.w.Withdraw(bg, wallet.Withdrawal{Owner: shop, Mode: payment.ModeTest, Currency: "LKR", Amount: amount, Key: key, By: "nimal"})
}

func stores(t *testing.T) map[string]func() (wallet.Store, ledger.Store) {
	return map[string]func() (wallet.Store, ledger.Store){
		"memory": func() (wallet.Store, ledger.Store) { return wallet.NewMemoryStore(), ledger.NewMemoryStore() },
		"sqlite": func() (wallet.Store, ledger.Store) {
			db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "w.db")+"?_busy_timeout=5000&_txlock=immediate")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			s, err := wallet.NewSQLStore(db, database.SQLite, "platform_")
			if err != nil {
				t.Fatal(err)
			}
			l, err := ledger.NewSQLStore(db, database.SQLite, "platform_wallet_")
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := errors.Join(s.Migrate(bg), l.Migrate(bg)); err != nil {
					t.Fatal(err)
				}
			}
			return s, l
		},
	}
}

func TestSaleToPayout(t *testing.T) {
	for name, mk := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ws, ls := mk()
			r := newRig(t, ws, ls)
			r.must(r.w.UpdateSettings(bg, func(s *wallet.Settings) error { s.FeePercent, s.FeeFixed = 2, 5; return nil }))
			p := r.sell("A-1", 100000)
			r.want(97500, 97500, 0, 0) // 2% + Rs 5
			r.must(r.w.SyncPayment(bg, p))
			r.want(97500, 97500, 0, 0)

			if _, err := r.withdraw(0, ""); !errors.Is(err, wallet.ErrNoAccount) {
				t.Fatalf("without bank details: %v", err)
			}
			r.bank()
			if _, err := r.withdraw(0, ""); !errors.Is(err, wallet.ErrInsufficient) {
				t.Fatalf("money on hold: %v", err)
			}
			r.now = r.now.AddDate(0, 0, 4)
			r.want(97500, 0, 97500, 0)

			po, err := r.withdraw(50000, "k1")
			r.must(err)
			if again, err := r.withdraw(50000, "k1"); err != nil || again.ID != po.ID {
				t.Fatalf("the same key again: %+v %v", again, err)
			}
			if _, err := r.withdraw(40000, "k1"); !errors.Is(err, wallet.ErrInvalid) {
				t.Fatalf("the key for another amount: %v", err)
			}
			r.want(47500, 0, 47500, 50000)
			_, err = r.pay.MarkPayoutPaid(payment.ForPlatform(bg), po.ID, "SLIPS-1", "staff")
			r.must(err)
			r.want(47500, 0, 47500, 0)

			// it bounces: the money is the shop's again
			_, err = r.pay.MarkPayoutReturned(payment.ForPlatform(bg), po.ID, "Closed account", "staff")
			r.must(err)
			r.want(97500, 0, 97500, 0)
			if _, err := r.withdraw(97501, ""); !errors.Is(err, wallet.ErrInsufficient) {
				t.Fatalf("more than there is: %v", err)
			}

			// failed, then tried again
			po, err = r.withdraw(0, "")
			r.must(err)
			_, err = r.pay.MarkPayoutFailed(payment.ForPlatform(bg), po.ID, "Wrong number", "staff")
			r.must(err)
			r.want(97500, 0, 97500, 0)
			_, err = r.pay.RetryPayout(payment.ForPlatform(bg), po.ID, "staff")
			r.must(err)
			r.want(0, 0, 0, 97500)
			_, err = r.pay.CancelPayout(payment.ForPlatform(bg), po.ID, "staff")
			r.must(err)
			r.want(97500, 0, 97500, 0)

			list, n, err := r.w.Movements(bg, shop, payment.ModeTest, 3, 0)
			if err != nil || n != 7 || len(list) != 3 || list[0].Kind != wallet.KindPayoutBack {
				t.Fatalf("movements %d %+v %v", n, list, err)
			}
			if list, _, _ = r.w.Movements(bg, shop, payment.ModeTest, 0, 0); list[6].Kind != wallet.KindSale || list[6].Fee != 2500 || list[6].Amount != 97500 {
				t.Fatalf("the sale: %+v", list[6])
			}
			if m, err := r.w.Movement(bg, shop, payment.ModeTest, list[6].ID); err != nil || *m != list[6] {
				t.Fatalf("one movement: %+v %v", m, err)
			}
			if _, err := r.w.Movement(bg, "shop-2", payment.ModeTest, list[6].ID); !errors.Is(err, wallet.ErrNotFound) {
				t.Fatalf("another shop's movement: %v", err)
			}
		})
	}
}

func first(a wallet.Store, _ ledger.Store) wallet.Store  { return a }
func second(_ wallet.Store, b ledger.Store) ledger.Store { return b }

func TestRefunds(t *testing.T) {
	r := newRig(t, nil, nil)
	r.bank()
	p := r.sell("A-1", 10000)
	for range 2 {
		_, err := r.w.Refund(bg, shop, p.ID, 2000, "Broken", "nimal")
		r.must(err)
	}
	r.want(6000, 6000, 0, 0)
	r.now = r.now.AddDate(0, 0, 4)
	_, err := r.withdraw(5000, "")
	r.must(err)
	if _, err := r.w.Refund(bg, shop, p.ID, 0, "", "nimal"); !errors.Is(err, wallet.ErrInsufficient) {
		t.Fatalf("a refund the wallet can't pay: %v", err)
	}
	if _, err := r.w.Refund(bg, "shop-2", p.ID, 100, "", ""); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("another shop's payment: %v", err)
	}
	// staff refund it anyway: the shop owes the difference
	_, err = r.pay.Refund(payment.ForPlatform(bg), p.ID, 0, "Chargeback")
	r.must(err)
	r.want(-5000, 0, -5000, 5000)
	if _, err := r.withdraw(0, ""); !errors.Is(err, wallet.ErrInsufficient) {
		t.Fatalf("nothing to send: %v", err)
	}
	r.must(r.w.Adjust(bg, shop, payment.ModeTest, 6000, "LKR", "Our mistake", "staff", "a1"))
	r.must(r.w.Adjust(bg, shop, payment.ModeTest, 6000, "LKR", "Our mistake", "staff", "a1"))
	r.want(1000, 0, 1000, 5000)
}

func TestTwoWithdrawalsAtOnce(t *testing.T) {
	r := newRig(t, nil, second(stores(t)["sqlite"]()))
	r.bank()
	r.sell("A-1", 10000)
	r.now = r.now.AddDate(0, 0, 4)
	r.sell("A-2", 9000)
	bal, _ := r.w.BalanceIn(bg, shop, payment.ModeTest, "LKR")
	var wg sync.WaitGroup
	ok := make(chan bool, 8)
	for range 8 {
		wg.Go(func() {
			_, err := r.withdraw(bal.Available, "")
			if err != nil && !errors.Is(err, wallet.ErrInsufficient) {
				t.Error(err)
			}
			ok <- err == nil
		})
	}
	wg.Wait()
	close(ok)
	n := 0
	for sent := range ok {
		if sent {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("sent %d times", n)
	}
	r.want(bal.Held, bal.Held, 0, bal.Available)
}

func TestWhoHasAWallet(t *testing.T) {
	r := newRig(t, nil, nil)
	if _, err := r.w.Gateway(bg, shop, "LKR"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.Gateway(bg, "shop-2", "LKR"); !errors.Is(err, wallet.ErrOff) {
		t.Fatalf("not switched on: %v", err)
	}
	r.must(r.w.UpdateSettings(bg, func(s *wallet.Settings) error { s.Everyone = true; return nil }))
	if _, err := r.w.Gateway(bg, "shop-2", "LKR"); !errors.Is(err, wallet.ErrNoGateway) {
		t.Fatalf("a test gateway must not serve everyone: %v", err)
	}
	for _, bad := range []string{"", "a:b", "a b", "a#1"} {
		if _, err := r.w.Checkout(bg, bad, payment.CheckoutRequest{Reference: "x", Amount: 1, Currency: "LKR"}); !errors.Is(err, wallet.ErrInvalid) {
			t.Fatalf("owner %q: %v", bad, err)
		}
	}
	// a tenant's own payment can't pass for a wallet's
	if wallet.OwnerOf(&payment.Payment{TenantID: "t", Metadata: map[string]string{wallet.MetaOwner: shop}}) != "" {
		t.Fatal("a tenant's payment counted as a wallet's")
	}
}

// live is a gateway that takes "real" money without calling anyone.
func live() *payment.Driver {
	d := payment.TestDriver()
	d.Name, d.Label = "live", "Live"
	d.New = func(cfg payment.Config) (payment.Gateway, error) {
		cfg.Mode = payment.ModeTest
		return payment.TestDriver().New(cfg)
	}
	return d
}

func TestRealMoneyNeedsApproval(t *testing.T) {
	r := newRig(t, nil, nil)
	r.pay.RegisterDriver(live())
	r.must(r.pay.IssueGateway(payment.ForPlatform(bg), &payment.GatewayConfig{ID: "real", Driver: "live", Enabled: true, Settings: map[string]string{"signing_secret": "x"}}, "t", "t"))
	r.must(r.w.UpdateSettings(bg, func(s *wallet.Settings) error {
		s.GatewayID = "real"
		s.LiveApproval = &wallet.Approval{By: "me", Note: "trust me"}
		return nil
	}))
	set, _ := r.w.Settings(bg)
	if set.LiveApproval != nil {
		t.Fatal("UpdateSettings approved real money")
	}
	cfg, _ := r.pay.GatewayConfig(payment.ForPlatform(bg), "real")
	cfg.Mode, cfg.Settings, cfg.ModeSettings = payment.ModeLive, map[string]string{"signing_secret": "y"}, nil
	if err := r.pay.IssueGateway(payment.ForPlatform(bg), cfg, "t", "t"); err == nil || !errors.Is(err, payment.ErrNotReadyForLive) {
		t.Fatalf("live without https: %v", err)
	}
	r.must(r.pay.OverrideCheck(payment.ForPlatform(bg), "real", payment.CheckHTTPS, "t", "test"))
	r.must(r.pay.IssueGateway(payment.ForPlatform(bg), cfg, "t", "t"))
	if _, err := r.w.Gateway(bg, shop, "LKR"); !errors.Is(err, wallet.ErrLiveNotApproved) {
		t.Fatalf("real money without approval: %v", err)
	}
	if err := r.w.ApproveLive(bg, "Althea", " "); !errors.Is(err, wallet.ErrInvalid) {
		t.Fatalf("approval without a ground: %v", err)
	}
	r.must(r.w.ApproveLive(bg, "Althea", "Written agreement with the gateway"))
	if g, err := r.w.Gateway(bg, shop, "LKR"); err != nil || g.Test {
		t.Fatalf("approved: %+v %v", g, err)
	}
	r.must(r.w.RevokeLive(bg))
	if _, err := r.w.Gateway(bg, shop, "LKR"); !errors.Is(err, wallet.ErrLiveNotApproved) {
		t.Fatalf("revoked: %v", err)
	}
}

func TestSchedule(t *testing.T) {
	r := newRig(t, nil, nil)
	r.sell("A-1", 10000)
	r.now = r.now.AddDate(0, 0, 4)
	for r.now.UTC().Weekday() != time.Friday {
		r.now = r.now.AddDate(0, 0, 1)
	}
	r.must(r.w.UpdateSettings(bg, func(s *wallet.Settings) error { s.Weekday, s.Minimum = time.Friday, 101; return nil }))
	run := func(sent, homeless int) {
		t.Helper()
		rep, err := r.w.Run(bg)
		if err != nil || len(rep.Sent) != sent || len(rep.NoAccount) != homeless {
			t.Fatalf("sent %d, without account %d, %v; want %d, %d", len(rep.Sent), len(rep.NoAccount), err, sent, homeless)
		}
	}
	run(0, 0) // below the minimum
	r.must(r.w.UpdateSettings(bg, func(s *wallet.Settings) error { s.Minimum = 100; return nil }))
	run(0, 1)
	r.bank()
	r.now = r.now.AddDate(0, 0, 1)
	run(0, 0) // Saturday
	r.must(r.w.UpdateOwner(bg, shop, func(o *wallet.OwnerSettings) error { o.Schedule = wallet.Manual; return nil }))
	r.now = r.now.AddDate(0, 0, 6)
	run(0, 0) // the shop asks for it itself
	r.must(r.w.UpdateOwner(bg, shop, func(o *wallet.OwnerSettings) error { o.Schedule = ""; return nil }))
	run(1, 0)
	run(0, 0)
	r.want(0, 0, 0, 10000)
}

// TestRunCatchesUp: events were lost, and a withdrawal stopped halfway.
func TestRunCatchesUp(t *testing.T) {
	r := newRig(t, nil, nil)
	r.bank()
	r.sell("A-1", 10000)
	r.must(r.w.UpdateOwner(bg, shop, func(o *wallet.OwnerSettings) error { o.Schedule = wallet.Manual; return nil }))
	settings, _ := r.w.OwnerSettings(bg, shop)

	fresh := ledger.New(ledger.Options{Now: r.clock})
	w, err := wallet.New(wallet.Options{Payments: r.pay, Ledger: fresh, Now: r.clock})
	r.must(err)
	r.must(w.UpdateOwner(bg, shop, func(o *wallet.OwnerSettings) error { *o = settings; return nil }))
	r.w = w
	r.want(0, 0, 0, 0)
	for range 2 {
		_, err = w.Run(bg)
		r.must(err)
	}
	r.want(10000, 10000, 0, 0)

	r.now = r.now.AddDate(0, 0, 4)
	own, _ := fresh.AccountByCode(ledger.ForPlatform(bg), wallet.AccountCode(payment.ModeTest, wallet.Owner, shop))
	way, _ := fresh.AccountByCode(ledger.ForPlatform(bg), wallet.AccountCode(payment.ModeTest, wallet.Paying, shop))
	_, err = fresh.Post(ledger.ForPlatform(bg), ledger.Transaction{Key: "payout:lost#0", Ref: "payout:lost",
		Entries: []ledger.Entry{ledger.Debit(own.ID, 4000, "LKR"), ledger.Credit(way.ID, 4000, "LKR")}})
	r.must(err)
	_, err = w.Run(bg)
	r.must(err)
	r.want(6000, 0, 6000, 4000) // it may still be on its way out
	r.now = r.now.Add(time.Hour)
	_, err = w.Run(bg)
	r.must(err)
	r.want(10000, 0, 10000, 0)
	if _, err := r.withdraw(4000, "lost"); !errors.Is(err, wallet.ErrWithdrawalClosed) {
		t.Fatalf("a withdrawal given up: %v", err)
	}
}
