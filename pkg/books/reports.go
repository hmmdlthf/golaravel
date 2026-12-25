package books

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// Row is an account on a report with its amount on its normal side: above
// zero for money you have, owe, earned or spent.
type Row struct {
	Account
	Amount int64 `json:"amount"`
}

// Report is what every report has.
type Report struct {
	// Currency is what the amounts are in.
	Currency string `json:"currency"`
	// Missing are currencies left out because there is no rate for them.
	Missing []string `json:"missing,omitempty"`
}

// converter turns balances into the currency of a report: only "currency"
// itself when one was asked for, else everything into the base currency at
// the rate of the report's last day.
type converter struct {
	only    string
	base    string
	rates   map[string]float64
	rate    func(cur string) (float64, bool)
	missing map[string]bool
}

func (b *Books) converter(ctx context.Context, set Settings, currency string, on time.Time) *converter {
	c := &converter{only: currency, base: set.Base, rates: map[string]float64{}, missing: map[string]bool{}}
	c.rate = func(cur string) (float64, bool) {
		if r, ok := rateOn(set.Rates, cur, on.In(b.opts.Location).Format(day)); ok {
			return r, true
		}
		if b.opts.LiveRate != nil {
			if r, ok := b.opts.LiveRate(ctx, cur, set.Base); ok && r > 0 {
				return r, true
			}
		}
		// better the first rate they entered than none
		return rateOn(set.Rates, cur, "9999-12-31", true)
	}
	return c
}

// rateOn is the latest rate from on or before a day (the earliest when
// first is set).
func rateOn(rates []Rate, cur, on string, first ...bool) (float64, bool) {
	best, found := Rate{}, false
	for _, r := range rates {
		if r.Currency != cur || r.From > on {
			continue
		}
		if !found || (len(first) == 0 && r.From >= best.From) || (len(first) > 0 && r.From < best.From) {
			best, found = r, true
		}
	}
	return best.Rate, found
}

func (c *converter) currency() string {
	if c.only != "" {
		return c.only
	}
	return c.base
}

func (c *converter) amount(n int64, cur string) int64 {
	switch {
	case n == 0:
		return 0
	case c.only != "":
		if cur == c.only {
			return n
		}
		return 0
	case cur == c.base:
		return n
	}
	r, ok := c.rates[cur]
	if !ok {
		if r, ok = c.rate(cur); !ok {
			c.missing[cur] = true
			return 0
		}
		r *= math.Pow10(payment.Exponent(c.base) - payment.Exponent(cur))
		c.rates[cur] = r
	}
	return int64(math.Round(float64(n) * r))
}

func (c *converter) report() Report {
	r := Report{Currency: c.currency()}
	for m := range c.missing {
		r.Missing = append(r.Missing, m)
	}
	sort.Strings(r.Missing)
	return r
}

type sums map[string]map[string]ledger.Balance // code → currency → balance

// balances are every account's balances in entries before at (all when zero).
func (b *Books) balances(ctx context.Context, at time.Time) (sums, error) {
	list, _, err := b.l.BalancesByPrefix(ctx, ledger.AccountQuery{}, at)
	if err != nil {
		return nil, err
	}
	out := sums{}
	for _, ab := range list {
		m := map[string]ledger.Balance{}
		for _, x := range ab.Balances {
			m[x.Currency] = x
		}
		out[ab.Account.Code] = m
	}
	return out, nil
}

// net is an account's balance in the report's currency, debits less credits.
func (s sums) net(c *converter, code string) int64 {
	var out int64
	for cur, x := range s[code] {
		out += c.amount(x.Net, cur)
	}
	return out
}

func sorted(by map[string]Account) []Account {
	out := make([]Account, 0, len(by))
	for _, a := range by {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

func normal(t ledger.AccountType, net int64) int64 {
	if t.DebitNormal() {
		return net
	}
	return -net
}

// Currencies are the currencies with entries.
func (b *Books) Currencies(ctx context.Context) ([]string, error) {
	bal, err := b.balances(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, m := range bal {
		for cur := range m {
			seen[cur] = true
		}
	}
	out := make([]string, 0, len(seen))
	for cur := range seen {
		out = append(out, cur)
	}
	sort.Strings(out)
	return out, nil
}

// ProfitAndLoss is what was earned and spent in a period.
type ProfitAndLoss struct {
	Report
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Income   []Row     `json:"income"`
	Direct   []Row     `json:"direct"`   // costs of what was sold
	Expenses []Row     `json:"expenses"` // running costs

	TotalIncome   int64 `json:"total_income"`
	TotalDirect   int64 `json:"total_direct"`
	GrossProfit   int64 `json:"gross_profit"`
	TotalExpenses int64 `json:"total_expenses"`
	Profit        int64 `json:"profit"`
}

// ProfitAndLoss reports the entries dated in [from, to). currency shows one
// currency only; "" turns everything into the base currency.
func (b *Books) ProfitAndLoss(ctx context.Context, from, to time.Time, currency string) (*ProfitAndLoss, error) {
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	_, byCode, err := b.names(ctx)
	if err != nil {
		return nil, err
	}
	end, err := b.balances(ctx, to)
	if err != nil {
		return nil, err
	}
	start := sums{}
	if !from.IsZero() {
		if start, err = b.balances(ctx, from); err != nil {
			return nil, err
		}
	}
	return profit(sorted(byCode), start, end, b.converter(ctx, set, currency, b.lastDay(to)), from, to), nil
}

func (b *Books) lastDay(to time.Time) time.Time {
	if to.IsZero() || to.After(b.opts.Now()) {
		return b.opts.Now()
	}
	return to.Add(-time.Second)
}

func profit(chart []Account, start, end sums, c *converter, from, to time.Time) *ProfitAndLoss {
	out := &ProfitAndLoss{From: from, To: to}
	for _, a := range chart {
		if a.Type != ledger.Revenue && a.Type != ledger.Expense {
			continue
		}
		var net int64
		for cur, x := range end[a.Code] {
			net += c.amount(x.Net-start[a.Code][cur].Net, cur)
		}
		if net == 0 {
			continue
		}
		row := Row{Account: a, Amount: normal(a.Type, net)}
		switch {
		case a.Type == ledger.Revenue:
			out.Income, out.TotalIncome = append(out.Income, row), out.TotalIncome+row.Amount
		case a.Direct:
			out.Direct, out.TotalDirect = append(out.Direct, row), out.TotalDirect+row.Amount
		default:
			out.Expenses, out.TotalExpenses = append(out.Expenses, row), out.TotalExpenses+row.Amount
		}
	}
	out.GrossProfit = out.TotalIncome - out.TotalDirect
	out.Profit = out.GrossProfit - out.TotalExpenses
	out.Report = c.report()
	return out
}

// BalanceSheet is what the business has and owes on a day.
type BalanceSheet struct {
	Report
	AsOf        time.Time `json:"as_of"` // the day after the last one counted
	Assets      []Row     `json:"assets"`
	Liabilities []Row     `json:"liabilities"`
	Equity      []Row     `json:"equity"`
	// EarlierProfit was made before the financial year AsOf is in,
	// YearProfit in it. They are part of the equity.
	EarlierProfit int64 `json:"earlier_profit"`
	YearProfit    int64 `json:"year_profit"`

	TotalAssets      int64 `json:"total_assets"`
	TotalLiabilities int64 `json:"total_liabilities"`
	TotalEquity      int64 `json:"total_equity"`
}

// BalanceSheet reports everything dated before asOf.
func (b *Books) BalanceSheet(ctx context.Context, asOf time.Time, currency string) (*BalanceSheet, error) {
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	_, byCode, err := b.names(ctx)
	if err != nil {
		return nil, err
	}
	bal, err := b.balances(ctx, asOf)
	if err != nil {
		return nil, err
	}
	last := b.lastDay(asOf)
	before, err := b.balances(ctx, b.YearStart(set, last))
	if err != nil {
		return nil, err
	}
	c := b.converter(ctx, set, currency, last)
	out := &BalanceSheet{AsOf: asOf}
	chart := sorted(byCode)
	for _, a := range chart {
		amount := normal(a.Type, bal.net(c, a.Code))
		if amount == 0 {
			continue
		}
		row := Row{Account: a, Amount: amount}
		switch a.Type {
		case ledger.Asset:
			out.Assets, out.TotalAssets = append(out.Assets, row), out.TotalAssets+amount
		case ledger.Liability:
			out.Liabilities, out.TotalLiabilities = append(out.Liabilities, row), out.TotalLiabilities+amount
		case ledger.Equity:
			out.Equity, out.TotalEquity = append(out.Equity, row), out.TotalEquity+amount
		}
	}
	out.EarlierProfit = profit(chart, sums{}, before, c, time.Time{}, time.Time{}).Profit
	// The rest is this year's profit. Every entry balances, so this is the
	// sum of its income and costs, give or take a cent of rounding between
	// currencies.
	out.YearProfit = out.TotalAssets - out.TotalLiabilities - out.TotalEquity - out.EarlierProfit
	out.TotalEquity += out.EarlierProfit + out.YearProfit
	out.Report = c.report()
	return out, nil
}

// YearStart is the first day of the financial year t is in.
func (b *Books) YearStart(set Settings, t time.Time) time.Time {
	t = t.In(b.opts.Location)
	y := t.Year()
	if int(t.Month()) < set.YearStart {
		y--
	}
	return time.Date(y, time.Month(set.YearStart), 1, 0, 0, 0, 0, b.opts.Location)
}

// TrialRow is an account on the trial balance. Opening and Closing are
// debits less credits.
type TrialRow struct {
	Account
	Opening int64 `json:"opening"`
	Debits  int64 `json:"debits"`
	Credits int64 `json:"credits"`
	Closing int64 `json:"closing"`
}

// TrialBalance lists every account with its movements in a period.
type TrialBalance struct {
	Report
	Rows []TrialRow `json:"rows"`
}

// TrialBalance reports the entries dated in [from, to).
func (b *Books) TrialBalance(ctx context.Context, from, to time.Time, currency string) (*TrialBalance, error) {
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	_, byCode, err := b.names(ctx)
	if err != nil {
		return nil, err
	}
	end, err := b.balances(ctx, to)
	if err != nil {
		return nil, err
	}
	start := sums{}
	if !from.IsZero() {
		if start, err = b.balances(ctx, from); err != nil {
			return nil, err
		}
	}
	c := b.converter(ctx, set, currency, b.lastDay(to))
	out := &TrialBalance{}
	for _, a := range sorted(byCode) {
		row := TrialRow{Account: a}
		for cur, x := range end[a.Code] {
			s := start[a.Code][cur]
			row.Opening += c.amount(s.Net, cur)
			row.Debits += c.amount(x.Debits-s.Debits, cur)
			row.Credits += c.amount(x.Credits-s.Credits, cur)
		}
		row.Closing = row.Opening + row.Debits - row.Credits
		if row.Opening != 0 || row.Debits != 0 || row.Credits != 0 {
			out.Rows = append(out.Rows, row)
		}
	}
	out.Report = c.report()
	return out, nil
}

// Period is one month of Months.
type Period struct {
	Start  time.Time `json:"start"`
	Income int64     `json:"income"`
	Costs  int64     `json:"costs"`
	Profit int64     `json:"profit"`
}

// Months are the income and costs of the last n months, this one last, in
// the base currency at today's rates.
func (b *Books) Months(ctx context.Context, n int) ([]Period, Report, error) {
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, Report{}, err
	}
	_, byCode, err := b.names(ctx)
	if err != nil {
		return nil, Report{}, err
	}
	chart, c := sorted(byCode), b.converter(ctx, set, "", b.opts.Now())
	today := b.Today()
	at := time.Date(today.Year(), today.Month()-time.Month(n-1), 1, 0, 0, 0, 0, b.opts.Location)
	start, err := b.balances(ctx, at)
	if err != nil {
		return nil, Report{}, err
	}
	out := make([]Period, n)
	for i := range out {
		next := at.AddDate(0, 1, 0)
		end, err := b.balances(ctx, next)
		if err != nil {
			return nil, Report{}, err
		}
		p := profit(chart, start, end, c, at, next)
		out[i] = Period{Start: at, Income: p.TotalIncome, Costs: p.TotalDirect + p.TotalExpenses, Profit: p.Profit}
		at, start = next, end
	}
	return out, c.report(), nil
}

// AccountBalance is one account's balance per currency, on its normal side.
type AccountBalance struct {
	Account
	Balances map[string]int64 `json:"balances"`
	// Total is all of them in the base currency.
	Total int64 `json:"total"`
}

// Balances are the balances of every account on the chart, now.
func (b *Books) Balances(ctx context.Context) ([]AccountBalance, Report, error) {
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, Report{}, err
	}
	_, byCode, err := b.names(ctx)
	if err != nil {
		return nil, Report{}, err
	}
	bal, err := b.balances(ctx, time.Time{})
	if err != nil {
		return nil, Report{}, err
	}
	c := b.converter(ctx, set, "", b.opts.Now())
	var out []AccountBalance
	for _, a := range sorted(byCode) {
		x := AccountBalance{Account: a, Balances: map[string]int64{}, Total: normal(a.Type, bal.net(c, a.Code))}
		for cur, v := range bal[a.Code] {
			if v.Net != 0 {
				x.Balances[cur] = normal(a.Type, v.Net)
			}
		}
		out = append(out, x)
	}
	return out, c.report(), nil
}

// AccountLines is the activity of an account in one currency in [from, to),
// oldest first, with a running balance.
func (b *Books) AccountLines(ctx context.Context, code, currency string, from, to time.Time) (*ledger.Statement, error) {
	a, err := b.l.AccountByCode(ctx, code)
	if errors.Is(err, ledger.ErrNotFound) { // nothing recorded on it yet
		return &ledger.Statement{Account: &ledger.Account{Code: code}, Currency: currency, From: from, To: to}, nil
	}
	if err != nil {
		return nil, err
	}
	return b.l.Statement(ctx, a.ID, currency, from, to)
}
