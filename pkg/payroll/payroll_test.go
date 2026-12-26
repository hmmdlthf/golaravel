package payroll

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/database"
)

func rs(n int64) int64 { return n * 100 }

func field(err error) string {
	var f *FieldError
	if errors.As(err, &f) {
		return f.Field
	}
	return ""
}

func TestSriLankaTax(t *testing.T) {
	r := SriLanka()
	for earn, want := range map[int64]int64{0: 0, 150_000: 0, 200_000: 3_000, 233_333: 5_000, 250_000: 8_000, 300_000: 18_500, 350_000: 32_500, 500_000: 86_000} {
		if got := r.Tax.Of("2026-12", rs(earn)); got < rs(want)-100 || got > rs(want)+100 {
			t.Errorf("tax on %d: %d, want %d", earn, got, rs(want))
		}
	}
	if r.Tax.Of("2025-03", rs(500_000)) != 0 {
		t.Error("a month without a table is taxed")
	}
	// October 2026 ends on a Saturday
	if a, b := due("2026-09", 0), due("2026-12", 15); a != "2026-10-30" || b != "2027-01-15" {
		t.Error("due:", a, b)
	}
}

func TestCalculate(t *testing.T) {
	p := Person{ID: "p", Name: "Nimal", Currency: "LKR", Per: PerMonth, Pay: rs(180_000), HourRate: rs(1_000), Contributions: true, Taxed: true,
		Items: []Item{{"Travel allowance", Allowance, rs(20_000)}, {"Welfare", Deduction, rs(500)}}}
	in := Input{Hours: 10, Items: []Item{{"Bus fares", Refund, rs(1_500)}, {"Commission", Allowance, rs(10_000)}}}
	adv := []Advance{{ID: "a", PersonID: "p", Date: "2026-12-10", Left: rs(30_000), Monthly: rs(10_000)}, {ID: "later", PersonID: "p", Date: "2027-01-02", Left: rs(5_000)},
		{ID: "other", PersonID: "q", Date: "2026-12-01", Left: rs(5_000)}}
	s, err := Calculate(p, "2026-12", in, SriLanka(), adv)
	if err != nil {
		t.Fatal(err)
	}
	// 180,000 + 10,000 overtime + 20,000 + 10,000 commission + 1,500 back
	if s.Gross != rs(221_500) || s.Counted != rs(210_000) || s.Taxable != rs(220_000) {
		t.Errorf("gross %d counted %d taxable %d", s.Gross, s.Counted, s.Taxable)
	}
	if e := s.Shares[0]; e.Employee != rs(16_800) || e.Employer != rs(25_200) {
		t.Errorf("EPF: %+v", e)
	}
	if e := s.Shares[1]; e.Employee != 0 || e.Employer != rs(6_300) {
		t.Errorf("ETF: %+v", e)
	}
	if s.Tax != rs(4_200) || s.Advances != rs(10_000) || s.Net != rs(221_500-16_800-4_200-500-10_000) || s.Cost != rs(221_500+31_500-500) {
		t.Errorf("tax %d advances %d net %d cost %d", s.Tax, s.Advances, s.Net, s.Cost)
	}
	typed := int64(0)
	if s, err = Calculate(p, "2026-12", Input{Tax: &typed, KeepAdvances: true}, SriLanka(), adv); err != nil || s.Tax != 0 || s.Advances != 0 {
		t.Errorf("a typed tax: %+v %v", s, err)
	}
	// from the 17th of a month with 31 days, and three days without pay
	p = Person{ID: "p", Name: "N", Currency: "USD", Per: PerMonth, Pay: 3100_00, Start: "2026-12-17", Contributions: true, Taxed: true}
	if s, err = Calculate(p, "2026-12", Input{UnpaidDays: 3}, SriLanka(), nil); err != nil || s.Net != 1200_00 || len(s.Shares) != 0 || s.Tax != 0 {
		t.Errorf("part of a month: %+v %v", s, err)
	}
	p.Per = PerDay
	if s, err = Calculate(p, "2026-12", Input{Days: 2.5}, SriLanka(), nil); err != nil || s.Net != 7750_00 {
		t.Errorf("by the day: %+v %v", s, err)
	}
	for want, in := range map[string]Input{"days": {Days: 32}, "hours": {Hours: 1}, "items": {Items: []Item{{"Loan", Deduction, 1}}}} {
		if _, err := Calculate(p, "2026-12", in, Rules{}, nil); field(err) != want {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func stores(t *testing.T) map[string]Store {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	s, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.Migrate(context.Background()), s.Migrate(context.Background())); err != nil {
		t.Fatal(err)
	}
	return map[string]Store{"memory": &MemoryStore{}, "sqlite": s}
}

type world struct {
	*Payroll
	t   *testing.T
	b   *books.Books
	ctx context.Context
}

func newWorld(t *testing.T, s Store) *world {
	now := func() time.Time { return time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC) }
	b := books.New(books.Options{Now: now, Chart: func(string) []books.Account { return books.WithAccounts(books.DefaultChart(), Accounts()...) }})
	p, err := New(Options{Store: s, Books: b, Now: now, Rules: func(context.Context, string) Rules { return SriLanka() }})
	if err != nil {
		t.Fatal(err)
	}
	return &world{p, t, b, context.Background()}
}

// balance is an account's debits less its credits in the owner's books.
func (w *world) balance(account string) int64 {
	w.t.Helper()
	list, _, err := w.b.Entries(books.ForTenant(w.ctx, "org"), books.JournalQuery{Limit: 1000})
	if err != nil {
		w.t.Fatal(err)
	}
	var n int64
	for _, e := range list {
		for _, l := range e.Lines {
			if l.Account == account {
				n += l.Debit - l.Credit
			}
		}
	}
	return n
}

func (w *world) balances(want map[string]int64) {
	w.t.Helper()
	for a, n := range want {
		if got := w.balance(a); got != n {
			w.t.Errorf("account %s: %d, want %d", a, got, n)
		}
	}
}

func TestMonth(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) { month(newWorld(t, s)) })
	}
}

func month(w *world) {
	t, ctx, bank := w.t, w.ctx, Payment{Money: books.Bank, By: "Olive"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	nimal, err := w.SavePerson(ctx, "org", Person{Name: " Nimal ", UserID: "7", Currency: "lkr", Pay: rs(200_000), Contributions: true, Taxed: true})
	must(err)
	ed, err := w.SavePerson(ctx, "org", Person{Name: "Ed", Currency: "LKR", Pay: rs(3_000), Per: PerDay})
	must(err)
	if _, err := w.SavePerson(ctx, "org", Person{Name: "Twice", UserID: "7", Currency: "LKR"}); field(err) != "user_id" {
		t.Error("one user, two people:", err)
	}
	if _, err := w.SavePerson(ctx, "other", *nimal); !errors.Is(err, ErrNotFound) {
		t.Error("another owner changed someone:", err)
	}
	if _, err := w.GiveAdvance(ctx, "org", Advance{PersonID: nimal.ID, Amount: rs(30_000)}, Payment{Money: "6200"}); field(err) != "money" {
		t.Error("an advance from an expense account:", err)
	}
	adv, err := w.GiveAdvance(ctx, "org", Advance{PersonID: nimal.ID, Amount: rs(30_000), Monthly: rs(20_000)}, Payment{Money: books.Cash, Date: "2026-12-10"})
	must(err)
	w.balances(map[string]int64{AdvancesAccount: rs(30_000), books.Cash: -rs(30_000)})

	n, err := w.MakePayslips(ctx, "org", "2026-12")
	must(err)
	if again, err := w.MakePayslips(ctx, "org", "2026-12"); n != 2 || again != 0 || err != nil {
		t.Fatalf("made %d, then %d: %v", n, again, err)
	}
	if _, err := w.MakePayslips(ctx, "org", "2027-03"); field(err) != "month" {
		t.Error("a month to come:", err)
	}
	id := slipID("2026-12", nimal.ID)
	// a draft follows the salary
	nimal.Pay = rs(210_000)
	nimal, err = w.SavePerson(ctx, "org", *nimal)
	must(err)
	slip, err := w.Payslip(ctx, "org", id)
	must(err)
	if slip.Sheet.Gross != rs(210_000) || slip.Sheet.Advances != rs(20_000) {
		t.Fatalf("draft: %+v", slip.Sheet)
	}
	_, err = w.FillPayslip(ctx, "org", id, Input{Items: []Item{{"Bonus", Extra, rs(10_000)}, {"Phone", Deduction, rs(1_000)}}})
	must(err)
	if _, err := w.Pay(ctx, "org", slipID("2026-12", ed.ID), bank); field(err) != "id" {
		t.Error("paid without days:", err)
	}
	if _, err := w.Pay(ctx, "other", id, bank); !errors.Is(err, ErrNotFound) {
		t.Error("another owner paid:", err)
	}
	paid, err := w.Pay(ctx, "org", id, bank)
	must(err)
	// 220,000 − 8% of 210,000 − (6% of 220,000 − 9,000) − 1,000 − 20,000
	net := rs(220_000 - 16_800 - 4_200 - 1_000 - 20_000)
	if paid.Sheet.Net != net {
		t.Fatalf("net %d, want %d", paid.Sheet.Net, net)
	}
	w.balances(map[string]int64{SalariesAccount: rs(219_000), ContributionsAccount: rs(31_500), OwedAccount: -rs(16_800 + 31_500 + 4_200),
		AdvancesAccount: rs(10_000), books.Bank: -net})
	if _, err := w.Pay(ctx, "org", id, bank); field(err) != "id" {
		t.Error("paid twice:", err)
	}
	if _, err := w.FillPayslip(ctx, "org", id, Input{}); field(err) != "id" {
		t.Error("changed after paying:", err)
	}
	if err := w.UndoAdvance(ctx, "org", adv.ID, "Olive"); field(err) != "id" {
		t.Error("undid an advance that is partly paid back:", err)
	}
	if err := w.DeletePerson(ctx, "org", nimal.ID); field(err) != "end" {
		t.Error("deleted someone who was paid:", err)
	}
	// a paid payslip stays as it was
	nimal.Pay, nimal.Name = rs(1), "N"
	_, err = w.SavePerson(ctx, "org", *nimal)
	must(err)
	if s, _ := w.Payslip(ctx, "org", id); s.Sheet.Net != net || s.Person.Name != "Nimal" {
		t.Errorf("a paid payslip changed: %+v", s)
	}

	dues, err := w.Dues(ctx, "org")
	must(err)
	got := map[string]Due{}
	for _, d := range dues {
		got[d.ID()] = d
	}
	if d := got["2026-12:EPF"]; d.Left != rs(42_000) || d.Employees != rs(16_800) || d.By != "2027-01-29" {
		t.Errorf("EPF: %+v", d)
	}
	// paid in January, so the tax is January's
	if d := got["2027-01:APIT"]; d.Left != rs(4_200) || d.By != "2027-02-15" || len(got) != 3 {
		t.Errorf("APIT: %+v of %v", d, got)
	}
	must(w.PayDue(ctx, "org", "2026-12:EPF", bank))
	if err := w.PayDue(ctx, "org", "2026-12:EPF", bank); field(err) != "id" {
		t.Error("EPF paid twice:", err)
	}
	w.balances(map[string]int64{OwedAccount: -rs(6_300 + 4_200)})
	must(w.UndoDue(ctx, "org", "2026-12:EPF", "Olive"))
	must(w.PayDue(ctx, "org", "2026-12:EPF", bank))
	must(w.UndoDue(ctx, "org", "2026-12:EPF", "Olive"))

	// undone, everything is as before, and it can be paid again
	must(w.UndoPay(ctx, "org", id, "Olive"))
	w.balances(map[string]int64{SalariesAccount: 0, ContributionsAccount: 0, OwedAccount: 0, AdvancesAccount: rs(30_000), books.Bank: 0})
	if s, _ := w.Payslip(ctx, "org", id); s.Paid || s.Person.Name != "N" || len(s.Input.Items) != 2 {
		t.Errorf("after undoing: %+v", s)
	}
	nimal.Pay = rs(210_000)
	_, err = w.SavePerson(ctx, "org", *nimal)
	must(err)
	_, err = w.Pay(ctx, "org", id, bank)
	must(err)
	w.balances(map[string]int64{books.Bank: -net})

	// the rest of the advance next month
	_, err = w.MakePayslips(ctx, "org", "2027-01")
	must(err)
	if s, _ := w.Payslip(ctx, "org", slipID("2027-01", nimal.ID)); s.Sheet.Advances != rs(10_000) {
		t.Errorf("January takes back %d", s.Sheet.Advances)
	}
	must(w.DeletePayslip(ctx, "org", slipID("2027-01", nimal.ID)))
	must(w.DeletePerson(ctx, "org", ed.ID))
	if list, _ := w.Payslips(ctx, "org"); len(list) != 1 {
		t.Errorf("%d payslips left", len(list))
	}
}

// What the payment can't be made with leaves the payslip a draft.
func TestRefusedByBooks(t *testing.T) {
	w := newWorld(t, &MemoryStore{})
	x, _ := w.SavePerson(w.ctx, "org", Person{Name: "A", Currency: "LKR", Pay: rs(100)})
	_, _ = w.MakePayslips(w.ctx, "org", "2026-12")
	id := slipID("2026-12", x.ID)
	if _, err := w.Pay(w.ctx, "org", id, Payment{Money: "nope"}); field(err) != "money" {
		t.Error(err)
	}
	if _, err := w.Pay(w.ctx, "org", id, Payment{Money: books.Bank, Date: "2027-02-01"}); field(err) != "date" {
		t.Error(err)
	}
	if s, _ := w.Payslip(w.ctx, "org", id); s.Paid {
		t.Error("it counts as paid")
	}
}

// What stopped between paying and the books is put right later.
func TestBookedLater(t *testing.T) {
	w := newWorld(t, &MemoryStore{})
	x, _ := w.SavePerson(w.ctx, "org", Person{Name: "A", Currency: "LKR", Pay: rs(100)})
	_, _ = w.MakePayslips(w.ctx, "org", "2026-12")
	s, _ := w.Payslip(w.ctx, "org", slipID("2026-12", x.ID))
	s.Paid, s.PaidOn, s.Money, s.Key, s.At = true, "2027-01-04", books.Bank, "k", w.o.Now().Add(-time.Hour)
	if err := w.put(w.ctx, "org", kindPayslip, s.ID, &s.version, s); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := w.Payslips(w.ctx, "org"); err != nil {
			t.Fatal(err)
		}
	}
	w.balances(map[string]int64{books.Bank: -rs(100)})
}

func TestPDF(t *testing.T) {
	p := Person{ID: "p", Name: "Nimal Perera", Title: "Sales", IDNo: "199012345678", MemberNo: "1234", Bank: "Bank of Ceylon, Kandy\n0012345678", Currency: "LKR",
		Per: PerMonth, Pay: rs(180_000), Contributions: true, Taxed: true}
	sheet, err := Calculate(p, "2026-12", Input{Items: []Item{{"කොමිස්", Allowance, rs(12_000)}, {"Welfare", Deduction, rs(500)}}}, SriLanka(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &Payslip{ID: "x", Month: "2026-12", Person: p, Sheet: sheet, Paid: true, PaidOn: "2026-12-31", Reference: "TX 991", Input: Input{Note: "Thank you for a good year."}}
	b := brandkit.Business{Name: "Lanka POS Partners", LegalName: "Lanka POS Partners (Pvt) Ltd", Address: "12 Temple Road\nKandy", Phone: "+94 77 123 4567", Email: "hello@lankapos.test"}
	data, err := s.PDF(b)
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("%v", err)
	}
	if dir := os.Getenv("PAYSLIP_DIR"); dir != "" {
		png, _ := s.Page(b).PNG(110)
		_ = os.WriteFile(dir+"/payslip.png", png, 0o600)
	}
}
