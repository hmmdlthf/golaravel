package taxes

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// Sheet is a table to write to a spreadsheet. Amounts are plain numbers
// ("1234.50").
type Sheet struct {
	Name   string
	Header []string
	Rows   [][]string
}

// Amount is money the way a Sheet has it: "1234.50".
func Amount(n int64, currency string) string {
	digits := payment.Exponent(currency)
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	s := strconv.FormatInt(n, 10)
	if digits == 0 {
		return sign + s
	}
	if len(s) <= digits {
		s = strings.Repeat("0", digits+1-len(s)) + s
	}
	return sign + s[:len(s)-digits] + "." + s[len(s)-digits:]
}

func (p *Period) lines(claim bool) Sheet {
	name, on := "Tax on sales", "Sale without tax"
	switch {
	case claim:
		name, on = "Tax to claim back", "Cost without tax"
	case p.Kind == Kept:
		name, on = "Tax you kept back", "Paid for"
	case p.Kind == Held:
		name = "Tax customers kept back"
	}
	s := Sheet{Name: name, Header: []string{"No.", "Date", "Name", "Invoice or bill", "What", on, "Tax"}}
	if p.Kind == Held {
		s.Header = []string{"No.", "Date", "Name", "Invoice", "What", "Tax"}
	}
	var sumOn, sum int64
	for _, x := range p.Lines {
		if x.Claim != claim {
			continue
		}
		row := []string{strconv.Itoa(len(s.Rows) + 1), x.Date, x.Party, x.Reference, x.Description, Amount(x.On, p.Currency), Amount(x.Tax, p.Currency)}
		if p.Kind == Held {
			row = slices.Delete(row, 5, 6)
		}
		s.Rows = append(s.Rows, row)
		sumOn, sum = sumOn+x.On, sum+x.Tax
	}
	total := []string{"", "", "Total", "", "", Amount(sumOn, p.Currency), Amount(sum, p.Currency)}
	if p.Kind == Held {
		total = slices.Delete(total, 5, 6)
	}
	s.Rows = append(s.Rows, total)
	return s
}

// Sheets are what somebody needs to fill in the return of a period: what it
// comes to, and every invoice and bill behind it.
func (t *Taxes) Sheets(ctx context.Context, owner, id string) ([]Sheet, error) {
	p, err := t.Period(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if p.Kind != VAT {
		return []Sheet{p.lines(false)}, nil
	}
	sum := Sheet{Name: "What it comes to", Header: []string{p.Name(), "Without tax", "Tax"}, Rows: [][]string{
		{"On sales", Amount(p.ChargedOn, p.Currency), Amount(p.Charged, p.Currency)},
		{"To claim back, on costs", Amount(p.ClaimedOn, p.Currency), Amount(p.Claimed, p.Currency)},
		{"Left to claim from before", "", Amount(p.Before, p.Currency)},
		{"To pay (below zero: left for the next one)", "", Amount(p.Amount, p.Currency)},
		{"Paid", "", Amount(p.Paid, p.Currency)},
	}}
	return []Sheet{sum, p.lines(false), p.lines(true)}, nil
}

// Span is some days with a name, for ForAccountant.
type Span struct {
	ID, Name string // "2026-04:12" is a year from April, "2026-12:1" a month
	From, To time.Time
}

// SpanOf is the one with an ID.
func SpanOf(id string) (Span, bool) {
	first, n, _ := strings.Cut(id, ":")
	from, err := time.Parse(monthForm, first)
	months, err2 := strconv.Atoi(n)
	if err != nil || err2 != nil || (months != 1 && months != 12) {
		return Span{}, false
	}
	s := Span{ID: id, From: from, To: from.AddDate(0, months, -1), Name: from.Format("January 2006")}
	if months == 12 {
		s.Name = "Year " + from.Format("2006")
		if from.Month() != time.January {
			s.Name += "/" + s.To.Format("06")
		}
	}
	return s, true
}

// Spans are the tax years the owner's books have, then the last twelve
// months, each the newest first.
func (t *Taxes) Spans(ctx context.Context, owner string) ([]Span, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	gc, b := t.o.Scope(ctx, owner), t.o.Books
	_, n, err := b.Entries(gc, books.JournalQuery{Limit: 1})
	if err != nil || n == 0 {
		return nil, err
	}
	last, _, err := b.Entries(gc, books.JournalQuery{Limit: 1, Offset: n - 1})
	if err != nil || len(last) == 0 {
		return nil, err
	}
	oldest := last[0].Date.In(b.Location()).Format(dayForm)
	today, rules := b.Today(), t.Rules(ctx, owner)
	year := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	month := year
	year = year.AddDate(0, -(int(year.Month()-rules.YearStart)+12)%12, 0)
	var out []Span
	add := func(from time.Time, months int) bool {
		s, _ := SpanOf(from.Format(monthForm) + ":" + strconv.Itoa(months))
		if s.To.Format(dayForm) < oldest {
			return false
		}
		out = append(out, s)
		return true
	}
	for i := 0; i < 10 && add(year.AddDate(-i, 0, 0), 12); i++ {
	}
	for i := 0; i < 12 && add(month.AddDate(0, -i, 0), 1); i++ {
	}
	return out, nil
}

// ForAccountant is everything an accountant asks for about the days from and
// to: every entry, the accounts, profit and loss, the balance sheet and the
// taxes.
func (t *Taxes) ForAccountant(ctx context.Context, owner string, from, to time.Time) ([]Sheet, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	gc, b := t.o.Scope(ctx, owner), t.o.Books
	from = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, b.Location())
	last := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, b.Location())
	end := last.AddDate(0, 0, 1)

	tb, err := b.TrialBalance(gc, from, end, "")
	if err != nil {
		return nil, err
	}
	pl, err := b.ProfitAndLoss(gc, from, end, "")
	if err != nil {
		return nil, err
	}
	bs, err := b.BalanceSheet(gc, end, "")
	if err != nil {
		return nil, err
	}
	cur := tb.Currency
	about := Sheet{Name: "Read first", Header: []string{"About this file", ""}, Rows: [][]string{
		{"From", from.Format(dayForm)}, {"To", last.Format(dayForm)}, {"Currency of the reports", cur},
		{"Profit", Amount(pl.Profit, cur)},
	}}
	if len(tb.Missing) > 0 {
		about.Rows = append(about.Rows, []string{"Not in the reports, there is no exchange rate", strings.Join(tb.Missing, ", ")})
	}

	journal := Sheet{Name: "Journal", Header: []string{"Date", "Entry", "Name", "Reference", "Account", "Account name", "Debit", "Credit", "Currency", "Note", "Recorded by"}}
	const page = 200
	var all []*books.JournalEntry
	for at := 0; ; at += page {
		list, _, err := b.Entries(gc, books.JournalQuery{From: from, To: end, Limit: page, Offset: at})
		if err != nil {
			return nil, err
		}
		all = append(all, list...)
		if len(list) < page {
			break
		}
	}
	slices.SortStableFunc(all, func(a, b *books.JournalEntry) int { return a.Date.Compare(b.Date) })
	for _, e := range all {
		for _, l := range e.Lines {
			dr, cr := "", ""
			if l.Debit != 0 {
				dr = Amount(l.Debit, l.Currency)
			}
			if l.Credit != 0 {
				cr = Amount(l.Credit, l.Currency)
			}
			journal.Rows = append(journal.Rows, []string{e.Date.In(b.Location()).Format(dayForm), e.Description, e.Party, e.Reference, l.Account, l.Name, dr, cr, l.Currency, e.Note, e.By})
		}
	}

	trial := Sheet{Name: "Trial balance", Header: []string{"Account", "Name", "Before", "Debit", "Credit", "After"}}
	for _, r := range tb.Rows {
		trial.Rows = append(trial.Rows, []string{r.Code, r.Name, Amount(r.Opening, cur), Amount(r.Debits, cur), Amount(r.Credits, cur), Amount(r.Closing, cur)})
	}
	profit := Sheet{Name: "Profit and loss", Header: []string{"", "Account", "Name", "Amount"}}
	balance := Sheet{Name: "Balance sheet", Header: []string{"", "Account", "Name", "Amount"}}
	add := func(s *Sheet, part string, rows []books.Row, total string, sum int64) {
		for _, r := range rows {
			s.Rows = append(s.Rows, []string{part, r.Code, r.Name, Amount(r.Amount, cur)})
		}
		if total != "" {
			s.Rows = append(s.Rows, []string{part, "", total, Amount(sum, cur)})
		}
	}
	add(&profit, "Income", pl.Income, "Total income", pl.TotalIncome)
	add(&profit, "Costs of what was sold", pl.Direct, "Gross profit", pl.GrossProfit)
	add(&profit, "Running costs", pl.Expenses, "Total running costs", pl.TotalExpenses)
	add(&profit, "Result", nil, "Profit", pl.Profit)
	add(&balance, "Assets", bs.Assets, "Total assets", bs.TotalAssets)
	add(&balance, "Liabilities", bs.Liabilities, "Total liabilities", bs.TotalLiabilities)
	add(&balance, "Equity", bs.Equity, "Profit of earlier years", bs.EarlierProfit)
	add(&balance, "Equity", nil, "Profit of this year", bs.YearProfit)
	add(&balance, "Equity", nil, "Total equity", bs.TotalEquity)
	out := []Sheet{about, journal, trial, profit, balance}

	// the taxes of the days asked for
	first, final := from.Format(dayForm), last.Format(dayForm)
	for _, k := range []Kind{VAT, Kept, Held} {
		list, err := t.periods(ctx, owner, k)
		if err != nil {
			return nil, err
		}
		sum := &Period{Kind: k, Currency: cur}
		for i := len(list) - 1; i >= 0; i-- {
			for _, x := range list[i].Lines {
				if x.Date >= first && x.Date <= final {
					sum.Lines = append(sum.Lines, x)
				}
			}
		}
		if len(sum.Lines) == 0 {
			continue
		}
		out = append(out, sum.lines(false))
		if k == VAT {
			out = append(out, sum.lines(true))
		}
	}
	return out, nil
}
