package taxes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

const org = "org1"

var ctx = context.Background()

func setup(t *testing.T) (*taxes.Taxes, func(date, party string, lines ...books.Line)) {
	t.Helper()
	now := func() time.Time { return time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC) }
	b := books.New(books.Options{Ledger: ledger.New(ledger.Options{Tenancy: true, Now: now}), Now: now,
		Chart:    func(string) []books.Account { return books.WithAccounts(books.DefaultChart(), taxes.Accounts()...) },
		Defaults: func(context.Context, string) books.Settings { return books.Settings{Base: "LKR"} }})
	x, err := taxes.New(taxes.Options{Books: b, Rules: func(context.Context, string) taxes.Rules { return taxes.SriLanka() }})
	if err != nil {
		t.Fatal(err)
	}
	return x, func(date, party string, lines ...books.Line) {
		t.Helper()
		at, _ := time.Parse(time.DateOnly, date)
		if _, err := b.Post(books.ForTenant(ctx, org), books.Entry{Date: at, Description: "Entry", Party: party, Lines: lines}); err != nil {
			t.Fatal(err)
		}
	}
}

func dr(code string, n int64) books.Line { return books.Line{Account: code, Debit: n, Currency: "LKR"} }
func cr(code string, n int64) books.Line {
	return books.Line{Account: code, Credit: n, Currency: "LKR"}
}

func TestVAT(t *testing.T) {
	x, post := setup(t)
	// a quarter with more to claim than was charged, then two with tax to pay
	post("2026-05-02", "Printer House", dr("6800", 100000), dr(books.TaxPaid, 18000), cr(books.Payable, 118000))
	post("2026-08-03", "Galle Bakery", dr(books.Receivable, 59000), cr(books.Sales, 50000), cr(books.TaxDue, 9000))
	post("2026-10-01", "Galle Bakery", dr(books.Receivable, 236000), cr(books.Sales, 200000), cr(books.TaxDue, 36000))
	post("2026-12-31", "Fuel", dr("6500", 10000), dr(books.TaxPaid, 1800), cr(books.Cash, 11800))
	post("2026-12-31", "Galle Bakery", dr(books.Sales, 10000), dr(books.TaxDue, 1800), cr(books.Receivable, 11800)) // a credit note

	list, err := x.Periods(ctx, org)
	if err != nil || len(list) != 3 {
		t.Fatal(err, len(list))
	}
	q4, q3, q2 := list[0], list[1], list[2]
	if q2.Amount != -18000 || q3.Before != 18000 || q3.Amount != -9000 || q3.Left() != 0 {
		t.Fatalf("%+v\n%+v", q2, q3)
	}
	if q4.ID != "vat:2026-10" || q4.Name() != "Oct to Dec 2026" || q4.Charged != 34200 || q4.ChargedOn != 190000 ||
		q4.Claimed != 1800 || q4.ClaimedOn != 10000 || q4.Before != 9000 || q4.Amount != 23400 || q4.By != "2027-01-31" {
		t.Fatalf("%+v", q4)
	}

	var bad *taxes.FieldError
	if err := x.Pay(ctx, org, q4.ID, taxes.Payment{Amount: 23401, Money: books.Bank}); !errors.As(err, &bad) || bad.Field != "amount" {
		t.Fatal(err)
	}
	if err := x.Pay(ctx, org, q4.ID, taxes.Payment{Money: "6800"}); !errors.As(err, &bad) || bad.Field != "money" {
		t.Fatal(err)
	}
	if err := x.Pay(ctx, "org2", q4.ID, taxes.Payment{Money: books.Bank}); !errors.Is(err, taxes.ErrNotFound) {
		t.Fatal(err)
	}
	left := func(want int64) {
		t.Helper()
		if p, err := x.Period(ctx, org, q4.ID); err != nil || p.Left() != want || (p.Paid > 0) != (p.PaidOn != "") {
			t.Fatalf("want %d left: %+v %v", want, p, err)
		}
	}
	for _, n := range []int64{20000, 0} {
		if err := x.Pay(ctx, org, q4.ID, taxes.Payment{Amount: n, Money: books.Bank, Date: "2027-01-05"}); err != nil {
			t.Fatal(err)
		}
	}
	left(0)
	for _, want := range []int64{3400, 23400} {
		if err := x.Undo(ctx, org, q4.ID, "Kamal"); err != nil {
			t.Fatal(err)
		}
		left(want)
	}
	if err := x.Undo(ctx, org, q4.ID, "Kamal"); !errors.As(err, &bad) {
		t.Fatal(err)
	}
	if err := x.Pay(ctx, org, q4.ID, taxes.Payment{Amount: 3400, Money: books.Bank}); err != nil {
		t.Fatal(err)
	}
	// one typed in the journal pays what is left
	post("2027-01-09", "Tax office", dr(books.TaxDue, 20000), cr(books.Bank, 20000))
	left(0)
	if list, _ := x.Periods(ctx, org); len(list) != 3 {
		t.Fatalf("a payment made a period: %d", len(list))
	}

	sheets, err := x.Sheets(ctx, org, q4.ID)
	if err != nil || len(sheets) != 3 || sheets[0].Rows[3][2] != "234.00" || len(sheets[1].Rows) != 3 || sheets[1].Rows[1][6] != "-18.00" || sheets[2].Rows[0][5] != "100.00" {
		t.Fatalf("%v %+v", err, sheets)
	}
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	all, err := x.ForAccountant(ctx, org, day("2026-10-01"), day("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range all {
		names = append(names, s.Name)
		for _, r := range s.Rows {
			if len(r) != len(s.Header) {
				t.Errorf("%s: %v", s.Name, r)
			}
		}
	}
	if got := strings.Join(names, ", "); got != "Read first, Journal, Trial balance, Profit and loss, Balance sheet, Tax on sales, Tax to claim back" {
		t.Errorf("sheets: %s", got)
	}
	if len(all[1].Rows) != 9 { // three entries of three lines
		t.Errorf("journal: %v", all[1].Rows)
	}
	spans, err := x.Spans(ctx, org)
	if err != nil || len(spans) != 10 || spans[0].Name != "Year 2026/27" || spans[0].ID != "2026-04:12" || spans[1].Name != "January 2027" || spans[9].Name != "May 2026" {
		t.Errorf("%v %+v", err, spans)
	}
	if _, ok := taxes.SpanOf("2026-04:7"); ok {
		t.Error("seven months")
	}
	if s, err := x.Spans(ctx, "org2"); err != nil || s != nil {
		t.Error(err, s)
	}
}

func TestKeptBack(t *testing.T) {
	x, post := setup(t)
	post("2026-12-05", "Photographer", dr(books.Payable, 200000), cr(books.Bank, 190000), cr(taxes.KeptAccount, 10000))
	post("2026-12-06", "Photographer", cr(books.Payable, 200000), dr(books.Bank, 190000), dr(taxes.KeptAccount, 10000)) // a mistake
	post("2026-12-07", "Photographer", dr(books.Payable, 160000), cr(books.Bank, 152000), cr(taxes.KeptAccount, 8000))
	post("2026-03-31", "Hotel", dr(taxes.HeldAccount, 5000), cr(books.Receivable, 5000))
	post("2026-04-01", "Hotel", dr(taxes.HeldAccount, 6000), cr(books.Receivable, 6000))
	list, err := x.Periods(ctx, org)
	if err != nil || len(list) != 3 {
		t.Fatal(err, len(list))
	}
	this, kept, last := list[0], list[1], list[2]
	if kept.ID != "kept:2026-12" || kept.Amount != 8000 || kept.ChargedOn != 160000 || kept.By != "2027-01-15" {
		t.Fatalf("%+v", kept)
	}
	if this.ID != "held:2026-04" || this.Charged != 6000 || this.Left() != 0 || last.To != "2026-03-31" || last.Charged != 5000 {
		t.Fatalf("%+v\n%+v", this, last)
	}
	if err := x.Pay(ctx, org, this.ID, taxes.Payment{Money: books.Bank}); err == nil {
		t.Fatal("paid what customers paid")
	}
	if err := x.Pay(ctx, org, kept.ID, taxes.Payment{Money: books.Bank}); err != nil {
		t.Fatal(err)
	}
	if p, _ := x.Period(ctx, org, kept.ID); p.Left() != 0 {
		t.Fatalf("%+v", p)
	}
	if s, err := x.Sheets(ctx, org, this.ID); err != nil || len(s) != 1 || len(s[0].Rows[0]) != 6 || s[0].Rows[1][5] != "60.00" {
		t.Fatalf("%v %+v", err, s)
	}
}
