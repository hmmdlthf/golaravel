package books_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func date(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }

// each runs the test on memory and on SQLite.
func each(t *testing.T, fn func(t *testing.T, b *books.Books, ctx context.Context)) {
	t.Run("memory", func(t *testing.T) { fn(t, newBooks(nil, nil), books.ForPlatform(context.Background())) })
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "b.db")+"?_busy_timeout=5000&_txlock=immediate")
		must(t, err)
		t.Cleanup(func() { db.Close() })
		ls, err := ledger.NewSQLStore(db, database.SQLite, "books_")
		must(t, err)
		ss, err := books.NewSQLSettings(db, database.SQLite)
		must(t, err)
		for range 2 {
			must(t, ls.Migrate(context.Background()))
			must(t, ss.Migrate(context.Background()))
		}
		fn(t, newBooks(ls, ss), books.ForPlatform(context.Background()))
	})
}

func newBooks(ls ledger.Store, ss books.SettingsStore) *books.Books {
	clock := func() time.Time { return now }
	return books.New(books.Options{Ledger: ledger.New(ledger.Options{Store: ls, Tenancy: true, Now: clock}), Settings: ss, Now: clock,
		Defaults: func(context.Context, string) books.Settings { return books.Settings{Base: "LKR"} }})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// has checks the balances of accounts, on their normal side.
func has(t *testing.T, b *books.Books, ctx context.Context, cur string, want map[string]int64) {
	t.Helper()
	list, _, err := b.Balances(ctx)
	must(t, err)
	for _, a := range list {
		if got := a.Balances[cur]; got != want[a.Code] {
			t.Errorf("%s %s: %s %d, want %d", a.Code, a.Name, cur, got, want[a.Code])
		}
	}
}

func TestMoney(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		_, err := b.MoneyIn(ctx, books.Movement{For: books.OwnerIn, Money: books.Bank, Amount: 100_000_00, Currency: "lkr", Date: date(11, 1)})
		must(t, err)
		_, err = b.MoneyOut(ctx, books.Movement{For: "6000", Money: books.Bank, Amount: 20_00, Currency: "USD",
			MoneyAmount: 6_200_00, MoneyCurrency: "LKR", Party: "Hetzner", Date: date(12, 1)})
		must(t, err)
		_, err = b.Bill(ctx, books.Movement{For: "6600", Amount: 5_000_00, Currency: "LKR", Party: "Lawyer", Date: date(12, 2)})
		must(t, err)
		_, err = b.MoneyOut(ctx, books.Movement{For: books.Payable, Money: books.Bank, Amount: 2_000_00, Currency: "LKR", Date: date(12, 3)})
		must(t, err)
		_, err = b.Transfer(ctx, books.Transfer{From: books.Bank, To: books.Cash, Amount: 1_000_00, Currency: "LKR", Fee: 25_00, Date: date(12, 4)})
		must(t, err)
		has(t, b, ctx, "LKR", map[string]int64{books.OwnerIn: 100_000_00, books.Bank: 90_775_00, books.Cash: 1_000_00,
			books.Payable: 3_000_00, "6600": 5_000_00, books.BankFees: 25_00, books.Exchange: 6_200_00})
		has(t, b, ctx, "USD", map[string]int64{"6000": 20_00, books.Exchange: -20_00})

		// without a rate the dollars are named, not guessed
		pl, err := b.ProfitAndLoss(ctx, date(12, 1), date(12, 31), "")
		must(t, err)
		if len(pl.Missing) != 1 || pl.Missing[0] != "USD" {
			t.Fatalf("missing %v", pl.Missing)
		}
		must(t, b.UpdateSettings(ctx, func(s *books.Settings) error {
			s.Rates = []books.Rate{{Currency: "usd", From: "2026-12-01", Rate: 300}, {Currency: "USD", From: "2027-01-01", Rate: 400}}
			return nil
		}))
		pl, err = b.ProfitAndLoss(ctx, date(12, 1), date(12, 31), "")
		must(t, err)
		// 6,000 hosting + 5,000 lawyer + 25 fee + 200 lost on the exchange
		if pl.Profit != -11_225_00 || len(pl.Missing) != 0 || pl.Currency != "LKR" {
			t.Fatalf("profit %+v", pl)
		}
		bs, err := b.BalanceSheet(ctx, time.Time{}, "")
		must(t, err)
		if bs.TotalAssets != 91_775_00 || bs.TotalLiabilities != 3_000_00 || bs.YearProfit != -11_225_00 || bs.EarlierProfit != 0 ||
			bs.TotalAssets != bs.TotalLiabilities+bs.TotalEquity {
			t.Fatalf("balance sheet %+v", bs)
		}
		only, err := b.ProfitAndLoss(ctx, date(12, 1), date(12, 31), "USD")
		must(t, err)
		if only.Currency != "USD" || only.Profit != 0 || len(only.Expenses) != 2 {
			t.Fatalf("dollars only %+v", only)
		}
		tb, err := b.TrialBalance(ctx, date(12, 1), date(12, 31), "LKR")
		must(t, err)
		var dr, cr, closing int64
		for _, r := range tb.Rows {
			dr, cr, closing = dr+r.Debits, cr+r.Credits, closing+r.Closing
			if r.Code == books.Bank && (r.Opening != 100_000_00 || r.Closing != 90_775_00) {
				t.Fatalf("bank %+v", r)
			}
		}
		if dr != cr || closing != 0 {
			t.Fatalf("trial balance is off: %d %d %d", dr, cr, closing)
		}
		months, _, err := b.Months(ctx, 3)
		must(t, err)
		if len(months) != 3 || months[1].Profit != 0 || months[2].Profit != -11_225_00 || !months[2].Start.Equal(date(12, 1)) {
			t.Fatalf("months %+v", months)
		}
		st, err := b.AccountLines(ctx, books.Payable, "LKR", time.Time{}, time.Time{})
		must(t, err)
		if len(st.Lines) != 2 || st.Closing != 3_000_00 {
			t.Fatalf("lines %+v", st)
		}
		if st, err := b.AccountLines(ctx, books.TaxPaid, "LKR", time.Time{}, time.Time{}); err != nil || len(st.Lines) != 0 {
			t.Fatalf("unused account: %+v %v", st, err)
		}
	})
}

func TestRefusesWhatCannotBeRecorded(t *testing.T) {
	b, ctx := newBooks(nil, nil), books.ForPlatform(context.Background())
	for name, m := range map[string]books.Movement{
		"no amount":        {For: "6000", Money: books.Bank, Currency: "LKR"},
		"not money":        {For: "6000", Money: "6100", Amount: 1, Currency: "LKR"},
		"no account":       {For: "nope", Money: books.Bank, Amount: 1, Currency: "LKR"},
		"bad currency":     {For: "6000", Money: books.Bank, Amount: 1, Currency: "rupees"},
		"amounts differ":   {For: "6000", Money: books.Bank, Amount: 1, Currency: "LKR", MoneyAmount: 2, MoneyCurrency: "LKR"},
		"no other amount":  {For: "6000", Money: books.Bank, Amount: 1, Currency: "USD", MoneyCurrency: "LKR"},
		"money to itself":  {For: books.Bank, Money: books.Bank, Amount: 1, Currency: "LKR"},
		"negative amounts": {For: "6000", Money: books.Bank, Amount: -5, Currency: "LKR"},
	} {
		_, err := b.MoneyOut(ctx, m)
		if !errors.Is(err, books.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if msg, ok := books.Message(err); !ok || msg == "" {
			t.Errorf("%s: no message", name)
		}
	}
	_, err := b.Journal(ctx, books.Entry{Description: "x", Lines: []books.Line{
		{Account: books.Bank, Debit: 5, Currency: "LKR"}, {Account: books.Sales, Credit: 4, Currency: "LKR"}}})
	if !errors.Is(err, books.ErrInvalid) {
		t.Errorf("unbalanced: %v", err)
	}
	if _, n, _ := b.Entries(ctx, books.JournalQuery{}); n != 0 {
		t.Errorf("%d entries recorded", n)
	}
}

func TestReverseAndClosing(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		out := books.Movement{For: "6100", Money: books.Bank, Amount: 500, Currency: "LKR", Date: date(11, 20), Party: "Ads"}
		tx, err := b.MoneyOut(ctx, out)
		must(t, err)
		rev, err := b.Reverse(ctx, tx.ID, "typed twice", "Al")
		must(t, err)
		again, err := b.Reverse(ctx, tx.ID, "typed twice", "Al")
		must(t, err)
		if again.ID != rev.ID || !rev.PostedAt.Equal(date(11, 20)) {
			t.Fatalf("reversal %+v", rev)
		}
		if _, err := b.Reverse(ctx, rev.ID, "", ""); !errors.Is(err, books.ErrInvalid) {
			t.Fatalf("undoing an undo: %v", err)
		}
		has(t, b, ctx, "LKR", nil)
		e, err := b.Entry(ctx, tx.ID)
		must(t, err)
		if e.ReversedBy != rev.ID || e.Party != "Ads" || len(e.Lines) != 2 || e.Lines[0].Name != "Marketing" {
			t.Fatalf("entry %+v", e)
		}

		late, err := b.MoneyOut(ctx, out)
		must(t, err)
		must(t, b.UpdateSettings(ctx, func(s *books.Settings) error { s.LockedThrough = "2026-11-30"; return nil }))
		if _, err := b.MoneyOut(ctx, out); !errors.Is(err, books.ErrLocked) {
			t.Fatalf("closed month: %v", err)
		}
		undo, err := b.Reverse(ctx, late.ID, "", "")
		must(t, err)
		if !undo.PostedAt.Equal(now) {
			t.Fatalf("an entry of a closed month is undone today, not on %s", undo.PostedAt)
		}
		auto, err := b.Post(ctx, books.Entry{Key: "k", Auto: true, Date: date(11, 5), Description: "late", Lines: []books.Line{
			{Account: books.Bank, Debit: 7, Currency: "LKR"}, {Account: books.Sales, Credit: 7, Currency: "LKR"}}})
		must(t, err)
		if e, _ := b.Entry(ctx, auto.ID); !e.Date.Equal(date(12, 1)) || e.Moved != "2026-11-05" {
			t.Fatalf("moved entry %+v", e)
		}
		if _, err := b.Reverse(ctx, auto.ID, "", ""); !errors.Is(err, books.ErrInvalid) {
			t.Fatalf("an automatic entry was undone by hand: %v", err)
		}
	})
}

func TestOwnersAndAccounts(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		shop := books.ForTenant(context.Background(), "t1")
		must(t, b.UpdateSettings(shop, func(s *books.Settings) error {
			s.Names = map[string]string{books.Bank: "Commercial Bank"}
			s.Accounts = []books.Account{{Code: "1001", Name: "Sampath", Type: ledger.Asset, Money: true}}
			s.Hidden = []string{books.Cash}
			return nil
		}))
		_, err := b.MoneyIn(shop, books.Movement{For: books.OwnerIn, Money: "1001", Amount: 9, Currency: "LKR"})
		must(t, err)
		has(t, b, shop, "LKR", map[string]int64{"1001": 9, books.OwnerIn: 9})
		has(t, b, ctx, "LKR", nil) // the platform's books are its own
		if _, err := b.MoneyIn(ctx, books.Movement{For: books.OwnerIn, Money: "1001", Amount: 9, Currency: "LKR"}); !errors.Is(err, books.ErrInvalid) {
			t.Fatalf("another owner's account: %v", err)
		}
		list, err := b.Accounts(shop)
		must(t, err)
		if list[0].Name != "Commercial Bank" || list[1].Code != "1001" || !list[1].Custom || !list[2].Hidden {
			t.Fatalf("accounts %+v", list[:3])
		}
		for name, fn := range map[string]func(*books.Settings){
			"taken code": func(s *books.Settings) {
				s.Accounts = append(s.Accounts, books.Account{Code: "1000", Name: "x", Type: ledger.Asset})
			},
			"changed type":   func(s *books.Settings) { s.Accounts[0].Type = ledger.Expense },
			"removed":        func(s *books.Settings) { s.Accounts = nil },
			"bad base":       func(s *books.Settings) { s.Base = "x" },
			"rate of itself": func(s *books.Settings) { s.Rates = []books.Rate{{Currency: "LKR", From: "2026-01-01", Rate: 1}} },
		} {
			if err := b.UpdateSettings(shop, func(s *books.Settings) error { fn(s); return nil }); !errors.Is(err, books.ErrInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// shop is an invoice manager with the books following it.
type shop struct {
	t   *testing.T
	b   *books.Books
	ctx context.Context
	m   *invoice.Manager
	r   books.InvoiceRules
}

func newShop(t *testing.T, b *books.Books, ctx context.Context) *shop {
	m := invoice.New(invoice.Options{Now: func() time.Time { return now }})
	_, err := m.SaveIssuer(ctx, &invoice.Issuer{ID: "me", Party: invoice.Party{Name: "Platform"}})
	must(t, err)
	return &shop{t: t, b: b, ctx: ctx, m: m, r: books.InvoiceRules{CreditNote: m.Invoice}}
}

func (s *shop) bill(lines ...invoice.Line) *invoice.Invoice {
	s.t.Helper()
	d, err := s.m.CreateDraft(s.ctx, invoice.Invoice{IssuerID: "me", Currency: "LKR", Customer: invoice.Party{Name: "Kade"}, Lines: lines})
	must(s.t, err)
	inv, err := s.m.Finalize(s.ctx, d.ID)
	must(s.t, err)
	return inv
}

// sync records twice: the second time must add nothing.
func (s *shop) sync(id string, want int) {
	s.t.Helper()
	inv, err := s.m.Invoice(s.ctx, id)
	must(s.t, err)
	for i, want := range []int{want, 0} {
		n, err := s.b.SyncInvoice(s.ctx, inv, s.r)
		must(s.t, err)
		if n != want {
			s.t.Fatalf("sync %d made %d entries, want %d", i+1, n, want)
		}
	}
}

func (s *shop) pay(id, ref string, n int64) {
	s.t.Helper()
	_, err := s.m.RecordPayment(s.ctx, id, invoice.PaymentRecord{Ref: ref, Amount: n})
	must(s.t, err)
}

var vat = &invoice.Tax{Name: "VAT", Rate: 1000}

func TestInvoicePaidInParts(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		s := newShop(t, b, ctx)
		inv := s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000, Tax: vat})
		s.sync(inv.ID, 1)
		has(t, b, ctx, "LKR", map[string]int64{books.Receivable: 1100, books.Sales: 1000, books.TaxDue: 100})
		s.pay(inv.ID, "a", 600)
		s.sync(inv.ID, 1)
		s.pay(inv.ID, "b", 500)
		s.sync(inv.ID, 1)
		has(t, b, ctx, "LKR", map[string]int64{books.Bank: 1100, books.Sales: 1000, books.TaxDue: 100})
	})
}

func TestInvoiceVoided(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		s := newShop(t, b, ctx)
		inv := s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000, Tax: vat})
		s.sync(inv.ID, 1)
		_, err := s.m.Void(ctx, inv.ID, "")
		must(t, err)
		s.sync(inv.ID, 1)
		has(t, b, ctx, "LKR", nil)
		// voided before the books saw it: nothing to record
		inv = s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000})
		_, err = s.m.Void(ctx, inv.ID, "")
		must(t, err)
		s.sync(inv.ID, 0)
	})
}

func TestCreditNotes(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		s := newShop(t, b, ctx)
		inv := s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000, Tax: vat})
		_, _, err := s.m.CreditNote(ctx, inv.ID, []invoice.Line{{Description: "Part", Amount: 200, Tax: vat}}, "")
		must(t, err)
		s.sync(inv.ID, 2)
		has(t, b, ctx, "LKR", map[string]int64{books.Receivable: 880, books.Sales: 800, books.TaxDue: 80})
		_, _, err = s.m.CreditNote(ctx, inv.ID, nil, "") // the rest, as one line with the tax inside
		must(t, err)
		s.sync(inv.ID, 1)
		has(t, b, ctx, "LKR", nil)
	})
}

func TestNeverPaidThenPaid(t *testing.T) {
	each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
		s := newShop(t, b, ctx)
		inv := s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000})
		_, err := s.m.MarkUncollectible(ctx, inv.ID, "")
		must(t, err)
		s.sync(inv.ID, 2)
		has(t, b, ctx, "LKR", map[string]int64{books.Sales: 1000, books.BadDebts: 1000})
		s.pay(inv.ID, "late", 400)
		s.sync(inv.ID, 2)
		has(t, b, ctx, "LKR", map[string]int64{books.Sales: 1000, books.BadDebts: 600, books.Bank: 400})
		s.pay(inv.ID, "later", 600)
		s.sync(inv.ID, 2)
		has(t, b, ctx, "LKR", map[string]int64{books.Sales: 1000, books.Bank: 1000})
	})
}

func TestRefunds(t *testing.T) {
	for _, creditFirst := range []bool{true, false} {
		each(t, func(t *testing.T, b *books.Books, ctx context.Context) {
			s := newShop(t, b, ctx)
			var back int64
			s.r.Refunded = func(context.Context, invoice.PaymentRecord) (int64, time.Time, error) { return back, now, nil }
			inv := s.bill(invoice.Line{Description: "Plan", UnitAmount: 1000})
			s.pay(inv.ID, "p", 1000)
			s.sync(inv.ID, 2)
			credit := func() {
				_, _, err := s.m.CreditNote(ctx, inv.ID, nil, "")
				must(t, err)
				s.sync(inv.ID, 1)
			}
			if creditFirst {
				credit()
				has(t, b, ctx, "LKR", map[string]int64{books.Bank: 1000, books.Receivable: -1000})
			}
			back = 300
			s.sync(inv.ID, 1)
			back = 1000
			s.sync(inv.ID, 1)
			if !creditFirst {
				has(t, b, ctx, "LKR", map[string]int64{books.Sales: 1000, books.Refunds: -1000})
				credit()
			}
			has(t, b, ctx, "LKR", nil)
		})
	}
}

func TestBoughtInvoice(t *testing.T) {
	b := newBooks(nil, nil)
	ctx := books.ForTenant(context.Background(), "buyer")
	s := newShop(t, b, ctx)
	s.r = books.InvoiceRules{Bought: true, CreditNote: s.m.Invoice}
	inv := s.bill(invoice.Line{Description: "Wholesale", UnitAmount: 1000, Tax: vat})
	s.sync(inv.ID, 1)
	has(t, b, ctx, "LKR", map[string]int64{books.Payable: 1100, "6800": 1100})
	s.pay(inv.ID, "x", 1100)
	s.sync(inv.ID, 1)
	has(t, b, ctx, "LKR", map[string]int64{books.Bank: -1100, "6800": 1100})

	s.r.Tax = books.TaxPaid
	inv = s.bill(invoice.Line{Description: "Wholesale", UnitAmount: 1000, Tax: vat})
	s.sync(inv.ID, 1)
	has(t, b, ctx, "LKR", map[string]int64{books.Bank: -1100, "6800": 2100, books.Payable: 1100, books.TaxPaid: 100})
}
