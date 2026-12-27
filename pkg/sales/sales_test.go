package sales_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/sales"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

const org = "org1"

var ctx = context.Background()

type world struct {
	*sales.Sales
	t     *testing.T
	b     *books.Books
	store sales.Store
	now   time.Time
	// broken books can't be written
	broken bool
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// field asserts a FieldError on a field.
func (w *world) field(err error, field string) {
	w.t.Helper()
	var f *sales.FieldError
	if !errors.As(err, &f) || f.Field != field {
		w.t.Fatalf("got %v, want a mistake on %s", err, field)
	}
}

// has checks the balances of the owner's books.
func (w *world) has(want map[string]int64) {
	w.t.Helper()
	list, _, err := w.b.Balances(books.ForTenant(ctx, org))
	w.must(err)
	for _, a := range list {
		if got := a.Balances["LKR"]; got != want[a.Code] {
			w.t.Errorf("%s %s: %d, want %d", a.Code, a.Name, got, want[a.Code])
		}
	}
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, now: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)}
	now := func() time.Time { return w.now }
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "s.db")+"?_busy_timeout=5000&_txlock=immediate")
	w.must(err)
	t.Cleanup(func() { _ = db.Close() })
	store, err := sales.NewSQLStore(db, database.SQLite, "own_")
	w.must(err)
	w.must(store.Migrate(ctx))
	invoices, err := invoice.NewSQLStore(db, database.SQLite, "own_")
	w.must(err)
	w.must(invoices.Migrate(ctx))
	w.store = store
	w.b = books.New(books.Options{Chart: func(string) []books.Account { return books.WithAccounts(books.DefaultChart(), taxes.Accounts()...) },
		Ledger:   ledger.New(ledger.Options{Store: ledger.NewMemoryStore(), Tenancy: true}),
		Defaults: func(context.Context, string) books.Settings { return books.Settings{Base: "LKR"} }, Now: now})
	w.Sales, err = sales.New(sales.Options{Store: store, Invoices: invoice.New(invoice.Options{Store: invoices, Tenancy: true, Now: now}), Books: w.b, Now: now,
		Scope: func(ctx context.Context, owner string) context.Context {
			if w.broken {
				return ctx
			}
			return books.ForTenant(ctx, owner)
		},
		Business: func(_ context.Context, owner string) (brandkit.Business, error) {
			return brandkit.Business{Name: "Nimal Systems", Address: "12 Main Street\nKandy", Phone: "077 111 2222", TaxNo: "123456789", Color: "#0F766E"}, nil
		},
		Currency: func(context.Context, string) (string, error) { return "LKR", nil }})
	w.must(err)
	return w
}

func paper() sales.Paper {
	return sales.Paper{Customer: sales.Customer{Name: "Lanka <Hardware>", Phone: "077 123 4567", Email: "shop@lanka.test"},
		Lines: []sales.Line{{Name: "Setup and training", Quantity: 1, Price: 15_000_00}, {Name: "Receipt printer", Quantity: 2, Price: 17_500_00}}, By: "Kamal"}
}

func TestQuoteToInvoice(t *testing.T) {
	w := newWorld(t)
	_, err := w.SaveQuote(ctx, org, sales.Quote{})
	w.field(err, "name")
	p := paper()
	p.Lines[1].Quantity = -1
	_, err = w.SaveQuote(ctx, org, sales.Quote{Paper: p})
	w.field(err, "lines")
	p = paper()
	p.Discount = 50_001_00
	_, err = w.SaveQuote(ctx, org, sales.Quote{Paper: p})
	w.field(err, "discount")

	q, err := w.SaveQuote(ctx, org, sales.Quote{Paper: paper()})
	w.must(err)
	if q.Number != "Q-00001" || q.Sums.Total != 50_000_00 || q.Until != "2027-01-10" || q.Status != sales.Draft {
		t.Fatalf("quote: %+v", q)
	}
	q.Discount = 1_000_01
	q, err = w.SaveQuote(ctx, org, *q)
	w.must(err)
	if q.Sums.Total != 48_999_99 {
		t.Fatalf("total %d", q.Sums.Total)
	}
	if _, err := w.Quote(ctx, "someone else", q.ID); !errors.Is(err, sales.ErrNotFound) {
		t.Fatalf("someone else read it: %v", err)
	}
	_, err = w.QuoteSent(ctx, org, q.ID)
	w.must(err)
	_, err = w.Answer(ctx, org, q.ID, true, "Sunil", "")
	w.must(err)
	if _, err = w.Answer(ctx, org, q.ID, false, "Sunil", ""); !errors.Is(err, sales.ErrAnswered) {
		t.Fatalf("a second answer: %v", err)
	}
	_, err = w.SaveQuote(ctx, org, *q)
	w.field(err, "name")

	inv, err := w.Bill(ctx, org, q.ID, "Kamal")
	w.must(err)
	if inv.Status != invoice.Draft || inv.Total != 48_999_99 || sales.QuoteNumber(inv) != "Q-00001" || sales.Who(inv).Phone != "077 123 4567" {
		t.Fatalf("invoice: %+v", inv)
	}
	if _, err = w.Bill(ctx, org, q.ID, "Kamal"); err == nil {
		t.Fatal("billed twice")
	}
	w.field(w.DeleteQuote(ctx, org, q.ID), "name")
	w.has(nil) // a draft isn't owed

	// a deleted draft leaves the quote to bill again
	w.must(w.DeleteInvoice(ctx, org, inv.ID))
	inv, err = w.Bill(ctx, org, q.ID, "Kamal")
	w.must(err)
	inv, err = w.Issue(ctx, org, inv.ID)
	w.must(err)
	again, err := w.Issue(ctx, org, inv.ID)
	w.must(err)
	if inv.Number != "INV-00001" || again.Number != inv.Number || w.Day(inv.DueAt) != "2027-01-03" {
		t.Fatalf("issued: %s %s %s", inv.Number, again.Number, inv.DueAt)
	}
	w.has(map[string]int64{books.Receivable: 48_999_99, books.Sales: 48_999_99})
	w.field(w.DeleteInvoice(ctx, org, inv.ID), "name")
	_, err = w.SaveInvoice(ctx, org, inv.ID, paper())
	w.field(err, "name")
}

func TestPayments(t *testing.T) {
	w := newWorld(t)
	set, err := w.Settings(ctx, org)
	w.must(err)
	set.TaxName, set.TaxRate, set.PayTo = "VAT", 18_00, "Bank of Ceylon 123"
	w.must(w.SaveSettings(ctx, org, set))
	p := paper()
	p.Taxed = true
	inv, err := w.SaveInvoice(ctx, org, "", p)
	w.must(err)
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 1, Money: books.Bank})
	w.field(err, "amount")
	inv, err = w.Issue(ctx, org, inv.ID)
	w.must(err)
	if inv.Total != 59_000_00 {
		t.Fatalf("total %d", inv.Total)
	}
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 59_000_01, Money: books.Bank})
	w.field(err, "amount")
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 1, Money: books.Sales})
	w.field(err, "money")
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 1, Money: books.Cash, Date: "2027-01-01"})
	w.field(err, "date")
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 20_000_00, Money: books.Cash, Reference: "R1"})
	w.must(err)
	w.has(map[string]int64{books.Cash: 20_000_00, books.Receivable: 39_000_00, books.Sales: 50_000_00, books.TaxDue: 9_000_00})
	inv, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 39_000_00, Money: books.Bank})
	w.must(err)
	if inv.Status != invoice.Paid {
		t.Fatal("not paid")
	}
	// the last one was a mistake
	inv, err = w.UndoPayment(ctx, org, inv.ID)
	w.must(err)
	if inv.Status != invoice.Open || inv.AmountDue != 39_000_00 {
		t.Fatalf("after undo: %s %d", inv.Status, inv.AmountDue)
	}
	w.has(map[string]int64{books.Cash: 20_000_00, books.Receivable: 39_000_00, books.Sales: 50_000_00, books.TaxDue: 9_000_00})
	_, err = w.Cancel(ctx, org, inv.ID, "")
	w.field(err, "reason")
	inv, err = w.Credit(ctx, org, inv.ID, 5_900_00, "Late")
	w.must(err)
	w.has(map[string]int64{books.Cash: 20_000_00, books.Receivable: 33_100_00, books.Sales: 45_000_00, books.TaxDue: 8_100_00})
	notes, err := w.CreditNotes(ctx, org, inv)
	w.must(err)
	if len(notes) != 1 || notes[0].Number != "CN-00001" {
		t.Fatalf("credit notes: %+v", notes)
	}
	if list, err := w.Invoices(ctx, org); err != nil || len(list) != 1 {
		t.Fatalf("a credit note among the invoices: %d %v", len(list), err)
	}
	_, err = w.UndoPayment(ctx, org, inv.ID)
	w.must(err)
	w.now = w.now.AddDate(0, 0, 8)
	inv, err = w.Invoice(ctx, org, inv.ID)
	w.must(err)
	if !w.Overdue(inv) {
		t.Fatal("not overdue")
	}
	_, err = w.Cancel(ctx, org, inv.ID, "Wrong shop")
	w.must(err)
	w.has(nil)
}

// A customer keeps back 5% for the tax office: the invoice is paid all the same.
func TestTaxKeptBack(t *testing.T) {
	w := newWorld(t)
	inv, err := w.SaveInvoice(ctx, org, "", paper())
	w.must(err)
	inv, err = w.Issue(ctx, org, inv.ID)
	w.must(err)
	for _, n := range []int64{-1, 50_000_00} {
		_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 50_000_00, Money: books.Bank, Held: n})
		w.field(err, "held")
	}
	inv, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 50_000_00, Money: books.Bank, Held: 2_500_00, Reference: "T1"})
	w.must(err)
	if inv.Status != invoice.Paid {
		t.Fatal(inv.Status)
	}
	w.has(map[string]int64{books.Bank: 47_500_00, taxes.HeldAccount: 2_500_00, books.Sales: 50_000_00})
	inv, err = w.UndoPayment(ctx, org, inv.ID)
	w.must(err)
	if inv.AmountDue != 50_000_00 {
		t.Fatal(inv.AmountDue)
	}
	w.has(map[string]int64{books.Receivable: 50_000_00, books.Sales: 50_000_00})
	// again, without tax
	_, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 50_000_00, Money: books.Cash})
	w.must(err)
	w.has(map[string]int64{books.Cash: 50_000_00, books.Sales: 50_000_00})
}

func TestBooksCatchUp(t *testing.T) {
	w := newWorld(t)
	inv, err := w.SaveInvoice(ctx, org, "", paper())
	w.must(err)
	w.broken = true
	_, err = w.Issue(ctx, org, inv.ID)
	w.must(err) // the customer gets the invoice all the same
	w.broken = false
	w.has(nil)
	_, err = w.Run(ctx, org)
	w.must(err)
	w.has(map[string]int64{books.Receivable: 50_000_00, books.Sales: 50_000_00})
	if left, err := w.store.List(ctx, org, "unbooked"); err != nil || len(left) != 0 {
		t.Fatalf("left on the list: %v %v", left, err)
	}
}

func TestRepeat(t *testing.T) {
	w := newWorld(t)
	_, err := w.SaveRepeat(ctx, org, sales.Repeat{Paper: paper(), Months: 5, Next: "2027-01-31"})
	w.field(err, "months")
	_, err = w.SaveRepeat(ctx, org, sales.Repeat{Paper: paper(), Months: 1, Next: "2026-12-01"})
	w.field(err, "next")
	r, err := w.SaveRepeat(ctx, org, sales.Repeat{Paper: paper(), Months: 1, Next: "2027-01-31", Last: "2027-03-31"})
	w.must(err)
	if made, err := w.Run(ctx, org); err != nil || len(made) != 0 {
		t.Fatalf("too early: %d %v", len(made), err)
	}
	for _, day := range []string{"2027-01-31", "2027-02-28", "2027-03-31"} {
		w.now, _ = time.Parse(time.DateOnly, day)
		made, err := w.Run(ctx, org)
		w.must(err)
		if len(made) != 1 || made[0].Total != 50_000_00 || made[0].Status != invoice.Draft {
			t.Fatalf("%s: %d", day, len(made))
		}
		if made, err = w.Run(ctx, org); err != nil || len(made) != 0 {
			t.Fatalf("%s twice: %d %v", day, len(made), err)
		}
	}
	w.now = w.now.AddDate(1, 0, 0)
	if made, err := w.Run(ctx, org); err != nil || len(made) != 0 {
		t.Fatalf("after its last day: %d %v", len(made), err)
	}
	r, err = w.Repeat(ctx, org, r.ID)
	w.must(err)
	if !r.Over() || r.Made != 3 {
		t.Fatalf("%+v", r)
	}
}

func TestItems(t *testing.T) {
	w := newWorld(t)
	_, err := w.SaveItem(ctx, org, sales.Item{})
	w.field(err, "name")
	it, err := w.SaveItem(ctx, org, sales.Item{Name: "Visit", Price: 2_500_00})
	w.must(err)
	it.Price = 3_000_00
	_, err = w.SaveItem(ctx, org, *it)
	w.must(err)
	list, err := w.Items(ctx, org)
	w.must(err)
	if len(list) != 1 || list[0].Price != 3_000_00 {
		t.Fatalf("%+v", list)
	}
	w.must(w.DeleteItem(ctx, org, it.ID))
}

func TestSite(t *testing.T) {
	w := newWorld(t)
	var told []string
	site, err := sales.NewSite(sales.SiteOptions{Sales: w.Sales, Key: []byte("k"), Path: "/papers",
		OnAnswer: func(_ context.Context, owner string, q *sales.Quote) { told = append(told, owner+" "+string(q.Status)) }})
	w.must(err)
	open := func(method, link string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, link, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		out := httptest.NewRecorder()
		site.ServeHTTP(out, r)
		return out
	}
	page := func(method, link string, form url.Values, code int, want ...string) {
		t.Helper()
		got := open(method, link, form)
		if got.Code != code {
			t.Fatalf("%d, want %d: %s", got.Code, code, got.Body)
		}
		for _, x := range want {
			if !strings.Contains(got.Body.String(), x) {
				t.Errorf("no %q in\n%s", x, got.Body)
			}
		}
	}
	q, err := w.SaveQuote(ctx, org, sales.Quote{Paper: paper(), Plus: "Pro plan"})
	w.must(err)
	link := site.Link("https://p.test/", org, sales.QuotePaper, q.ID)
	page("GET", link, nil, 200, "Quotation Q-00001", "Lanka &lt;Hardware&gt;", "2 × Receipt printer", "LKR 50,000.00", "Yes, I accept", "--brand:#0F766E")
	page("GET", strings.Replace(link, "o="+org, "o=other", 1), nil, 403)
	page("GET", strings.Replace(link, q.ID, "x", 1), nil, 403)
	page("POST", link, url.Values{"answer": {"yes"}}, 422, "Please type your name")
	page("POST", link, url.Values{"answer": {"yes"}, "name": {"Sunil"}}, http.StatusSeeOther)
	page("GET", link, nil, 200, "Accepted. Thank you!")
	page("POST", link, url.Values{"answer": {"no"}}, 200, "Accepted. Thank you!") // too late
	if len(told) != 1 || told[0] != org+" accepted" {
		t.Fatalf("told %v", told)
	}
	inv, err := w.Bill(ctx, org, q.ID, "")
	w.must(err)
	link = site.Link("https://p.test", org, sales.InvoicePaper, inv.ID)
	page("GET", link, nil, 404)
	if got := open("GET", site.PDF("", org, sales.InvoicePaper, inv.ID), nil); got.Code != 200 || !strings.HasPrefix(got.Body.String(), "%PDF") {
		t.Fatalf("pdf of a draft: %d", got.Code)
	}
	_, err = w.Issue(ctx, org, inv.ID)
	w.must(err)
	page("GET", link, nil, 200, "Invoice INV-00001", "Please pay by 3 January 2027")
	inv, err = w.Credit(ctx, org, inv.ID, 100_00, "Late")
	w.must(err)
	if got := open("GET", site.CreditPDF("", org, inv.ID, inv.CreditNotes[0]), nil); got.Code != 200 || got.Header().Get("Content-Disposition") != `inline; filename="credit-note-cn-00001.pdf"` {
		t.Fatalf("credit note: %d %v", got.Code, got.Header())
	}

	// an old quote can't be accepted any more
	q, err = w.SaveQuote(ctx, org, sales.Quote{Paper: paper()})
	w.must(err)
	w.now = w.now.AddDate(0, 0, 15)
	link = site.Link("", org, sales.QuotePaper, q.ID)
	page("GET", link, nil, 200, "was valid until 10 January 2027")
	page("POST", link, url.Values{"answer": {"yes"}, "name": {"Sunil"}}, 200, "was valid until")
}

// TestPages draws the longest papers. SALES_PICTURES=dir keeps them.
func TestPages(t *testing.T) {
	w := newWorld(t)
	set, err := w.Settings(ctx, org)
	w.must(err)
	set.TaxName, set.TaxRate, set.PayTo, set.Terms = "VAT", 18_00, "Bank of Ceylon, Kandy\nNimal Systems\n0012345678", "Half is paid before we start."
	w.must(w.SaveSettings(ctx, org, set))
	p := paper()
	p.Taxed, p.Discount, p.Note = true, 2_000_00, "The printer has one year of warranty."
	q, err := w.SaveQuote(ctx, org, sales.Quote{Paper: p, Plus: "Pro plan, LKR 4,900.00 a month"})
	w.must(err)
	b := brandkit.Business{Name: "Nimal Systems", Address: "12 Main Street\nKandy", Phone: "077 111 2222", TaxNo: "123456789", CompanyNo: "PV 1234", Color: "#0F766E"}
	keep := func(name string, pages []*artwork.Page, want int) {
		t.Helper()
		if len(pages) != want {
			t.Errorf("%s: %d pages, want %d", name, len(pages), want)
		}
		for i, pg := range pages {
			w.must(pg.Err())
			if dir := os.Getenv("SALES_PICTURES"); dir != "" {
				data, err := pg.PNG(80)
				w.must(err)
				w.must(os.WriteFile(filepath.Join(dir, name+string(rune('1'+i))+".png"), data, 0o600))
			}
		}
	}
	keep("quote", w.QuotePages(q, b, set), 1)
	inv, err := w.SaveInvoice(ctx, org, "", p)
	w.must(err)
	inv, err = w.Issue(ctx, org, inv.ID)
	w.must(err)
	inv, err = w.Pay(ctx, org, inv.ID, sales.Payment{Amount: 10_000_00, Money: books.Bank})
	w.must(err)
	keep("invoice", w.InvoicePages(inv, b), 1)
	for len(p.Lines) < 40 {
		p.Lines = append(p.Lines, sales.Line{Name: strings.Repeat("A long description of the work ", 5), Quantity: 100, Price: 1_234_567_89})
	}
	inv, err = w.SaveInvoice(ctx, org, "", p)
	w.must(err)
	keep("long", w.InvoicePages(inv, b), 5)
}
