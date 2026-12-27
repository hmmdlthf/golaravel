// Package taxes works out the taxes of a small business from its books
// (pkg/books): the sales tax or VAT it charged and can claim back, the tax it
// kept back from people it paid, the tax its own customers kept back, and a
// file with everything for its accountant.
//
//	t, err := taxes.New(taxes.Options{Books: b, Rules: func(ctx context.Context, owner string) taxes.Rules { return taxes.SriLanka() }})
//	list, err := t.Periods(ctx, owner)                                 // each quarter's VAT, each month's tax kept back
//	err = t.Pay(ctx, owner, list[0].ID, taxes.Payment{Money: books.Bank}) // recorded in the books
//	sheets, err := t.ForAccountant(ctx, owner, from, to)
//
// Nothing is stored here: it all follows from the entries on four accounts,
// also the ones typed by hand. An owner is whose books they are, usually a
// tenant id. Amounts are integers in the currency's minor unit.
package taxes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
)

// Accounts the package needs besides books.DefaultChart.
const (
	// HeldAccount is tax customers kept back from what they paid. The
	// business takes it off its own income tax.
	HeldAccount = "1310"
	// KeptAccount is tax the business kept back from what it paid others,
	// and has to pay on.
	KeptAccount = "2210"
)

// Accounts are what a chart of accounts needs besides books.DefaultChart.
func Accounts() []books.Account {
	return []books.Account{
		{Code: HeldAccount, Name: "Tax customers kept back", Type: ledger.Asset, Help: "They paid it to the tax office for you. Take it off your own income tax."},
		{Code: KeptAccount, Name: "Tax you kept back", Type: ledger.Liability, Help: "From people you paid. You owe it to the tax office."},
	}
}

// Kind of a Period.
type Kind string

const (
	VAT  Kind = "vat"
	Kept Kind = "kept"
	Held Kind = "held"
)

// Rules are what the tax office of a country asks. The zero value is a VAT
// return each quarter, without days to pay by.
type Rules struct {
	// VATName is what people call it (default "VAT").
	VATName string
	// Months a VAT return covers: 1 or 3 (default 3).
	Months int
	// VATDay and KeptDay are the days of the next month to hand in the VAT
	// return and to pay what was kept back: 0 is none, LastDay the last.
	VATDay, KeptDay int
	// YearStart is the first month of a tax year (default January).
	YearStart time.Month
}

// LastDay of a month, whichever it is.
const LastDay = 31

// SriLanka are the rules of Sri Lanka: a VAT return each quarter by the end
// of the month after it, tax kept back by the 15th of the next month, and a
// tax year from April.
func SriLanka() Rules {
	return Rules{VATName: "VAT", Months: 3, VATDay: LastDay, KeptDay: 15, YearStart: time.April}
}

// Options configure Taxes. Books is required.
type Options struct {
	Books *books.Books
	// Scope is the context of an owner's books (default books.ForTenant).
	Scope func(ctx context.Context, owner string) context.Context
	Rules func(ctx context.Context, owner string) Rules
}

// Taxes are the taxes of all owners.
type Taxes struct{ o Options }

// New checks the options.
func New(o Options) (*Taxes, error) {
	if o.Books == nil {
		return nil, errors.New("taxes: Books is required")
	}
	if o.Scope == nil {
		o.Scope = books.ForTenant
	}
	return &Taxes{o}, nil
}

// ErrNotFound is returned for a period this owner has nothing in.
var ErrNotFound = errors.New("taxes: not found")

// FieldError is a mistake in what was typed, written for the person who typed
// it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

const (
	dayForm   = time.DateOnly
	monthForm = "2006-01"
)

// Line is one entry of the books with tax in it.
type Line struct {
	Date        string `json:"date"`
	Party       string `json:"party,omitempty"`
	Reference   string `json:"reference,omitempty"` // the number of the invoice or bill
	Description string `json:"description"`
	// Claim says it is VAT the business paid and can claim back.
	Claim bool `json:"claim,omitempty"`
	// On is what the tax is on, without it, and Tax the tax. Below zero is
	// something taken back. On is 0 when the books don't know.
	On  int64 `json:"on,omitempty"`
	Tax int64 `json:"tax"`
}

// Period is one tax for a month, a quarter or a year.
type Period struct {
	// ID is the kind and the first month: "vat:2026-10".
	ID       string `json:"id"`
	Kind     Kind   `json:"kind"`
	From, To string // the first and the last day
	Currency string `json:"currency"`
	// Charged is the tax on sales (VAT), or all that was kept back.
	Charged   int64 `json:"charged"`
	ChargedOn int64 `json:"charged_on"`
	// Claimed is the VAT on costs, and Before what was left to claim from
	// earlier periods, as a number above zero.
	Claimed   int64 `json:"claimed"`
	ClaimedOn int64 `json:"claimed_on"`
	Before    int64 `json:"before"`
	// Amount is what has to be paid for it; below zero is left for the next
	// period. Held periods have nothing to pay.
	Amount int64 `json:"amount"`
	Paid   int64 `json:"paid"`
	PaidOn string
	By     string // the day to hand it in or pay by ("": no day)
	Lines  []Line `json:"-"`

	settled int // payments recorded for it, also ones taken back
}

// Left is what is still to pay.
func (p *Period) Left() int64 { return max(p.Amount, 0) - p.Paid }

// Name is the period in words: "Oct to Dec 2026".
func (p *Period) Name() string {
	from, _ := time.Parse(dayForm, p.From)
	to, _ := time.Parse(dayForm, p.To)
	switch {
	case from.Format(monthForm) == to.Format(monthForm):
		return from.Format("January 2006")
	case from.Year() == to.Year():
		return from.Format("Jan") + " to " + to.Format("Jan 2006")
	}
	return from.Format("Jan 2006") + " to " + to.Format("Jan 2006")
}

// Rules are the owner's.
func (t *Taxes) Rules(ctx context.Context, owner string) Rules {
	var r Rules
	if t.o.Rules != nil {
		r = t.o.Rules(ctx, owner)
	}
	r.VATName = cmp.Or(r.VATName, "VAT")
	if r.Months != 1 {
		r.Months = 3
	}
	if r.YearStart < 1 || r.YearStart > 12 {
		r.YearStart = time.January
	}
	return r
}

// period is an empty one with the day in it.
func (r Rules) period(k Kind, day time.Time) *Period {
	first, months, due := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC), 1, r.KeptDay
	switch k {
	case VAT:
		months, due = r.Months, r.VATDay
		first = first.AddDate(0, -(int(first.Month())-1)%months, 0)
	case Held:
		months, due = 12, 0
		first = first.AddDate(0, -(int(first.Month()-r.YearStart)+12)%12, 0)
	}
	next := first.AddDate(0, months, 0)
	p := &Period{ID: string(k) + ":" + first.Format(monthForm), Kind: k, From: first.Format(dayForm), To: next.AddDate(0, 0, -1).Format(dayForm)}
	if due > 0 {
		last := next.AddDate(0, 1, -1)
		p.By = next.AddDate(0, 0, min(due, last.Day())-1).Format(dayForm)
	}
	return p
}

// Periods are the owner's taxes, the newest first. A period without anything
// in it is left out.
func (t *Taxes) Periods(ctx context.Context, owner string) ([]*Period, error) {
	var out []*Period
	for _, k := range []Kind{VAT, Kept, Held} {
		list, err := t.periods(ctx, owner, k)
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	slices.SortStableFunc(out, func(a, b *Period) int { return strings.Compare(b.To, a.To) })
	return out, nil
}

// Period is one of them.
func (t *Taxes) Period(ctx context.Context, owner, id string) (*Period, error) {
	k, _, _ := strings.Cut(id, ":")
	if kind := Kind(k); kind == VAT || kind == Kept || kind == Held {
		list, err := t.periods(ctx, owner, kind)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(list, func(p *Period) bool { return p.ID == id }); i >= 0 {
			return list[i], nil
		}
	}
	return nil, ErrNotFound
}

func accountsOf(k Kind) []string {
	switch k {
	case VAT:
		return []string{books.TaxDue, books.TaxPaid}
	case Kept:
		return []string{KeptAccount}
	}
	return []string{HeldAccount}
}

func refOf(id string) string { return "tax:" + id }

// entries are all entries with one of the accounts in them, oldest first.
func (t *Taxes) entries(ctx context.Context, codes []string, from, to time.Time) ([]*books.JournalEntry, error) {
	const page = 200
	var out []*books.JournalEntry
	seen := map[string]bool{}
	for _, code := range codes {
		for at := 0; ; at += page {
			list, _, err := t.o.Books.Entries(ctx, books.JournalQuery{Account: code, From: from, To: to, Limit: page, Offset: at})
			if err != nil {
				return nil, err
			}
			for _, e := range list {
				if !seen[e.ID] {
					seen[e.ID] = true
					out = append(out, e)
				}
			}
			if len(list) < page {
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b *books.JournalEntry) int {
		return cmp.Or(a.Date.Compare(b.Date), a.RecordedAt.Compare(b.RecordedAt))
	})
	return out, nil
}

func (t *Taxes) periods(ctx context.Context, owner string, k Kind) ([]*Period, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	rules, gc := t.Rules(ctx, owner), t.o.Scope(ctx, owner)
	set, err := t.o.Books.Settings(gc)
	if err != nil {
		return nil, err
	}
	accounts, err := t.o.Books.Accounts(gc)
	if err != nil {
		return nil, err
	}
	// money that moved to or from the tax office is on these and the tax
	// accounts alone
	purse := map[string]bool{}
	for _, a := range accounts {
		purse[a.Code] = a.Money || a.Type == ledger.Equity
	}
	taxed := accountsOf(k)
	list, err := t.entries(gc, taxed, time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	all := map[string]*Period{}
	at := func(p *Period) *Period {
		if all[p.ID] == nil {
			p.Currency = set.Base
			all[p.ID] = p
		}
		return all[p.ID]
	}
	loose := int64(0) // paid without saying for which period
	looseOn := ""
	for _, e := range list {
		day := e.Date.In(t.o.Books.Location())
		net := map[string]int64{} // debits less credits
		settles := true
		for _, l := range e.Lines {
			if l.Currency != set.Base {
				continue
			}
			net[l.Account] += l.Debit - l.Credit
			settles = settles && (purse[l.Account] || slices.Contains(taxed, l.Account))
		}
		var tax, other int64
		for code, n := range net {
			switch {
			case slices.Contains(taxed, code):
				tax += n
			case purse[code] || code == books.Receivable || code == books.Payable:
				other += n
			}
		}
		if settles && k != Held {
			if id, ok := strings.CutPrefix(e.Ref, "tax:"); ok {
				if first, err := time.Parse(monthForm, strings.TrimPrefix(id, string(k)+":")); err == nil {
					p := at(rules.period(k, first))
					p.Paid += tax
					p.settled++
					if tax > 0 {
						p.PaidOn = day.Format(dayForm)
					}
					continue
				}
			}
			loose += tax
			looseOn = day.Format(dayForm)
			continue
		}
		p := at(rules.period(k, day))
		for _, code := range taxed {
			n := net[code]
			if n == 0 {
				continue
			}
			x := Line{Date: day.Format(dayForm), Party: e.Party, Reference: e.Reference, Description: e.Description, Claim: code == books.TaxPaid}
			switch {
			case k == Held:
				x.Tax = n
			case k == Kept:
				x.Tax, x.On = -n, max(net[books.Payable], -net[books.Payable])
				if n > 0 {
					x.On = -x.On
				}
			case x.Claim:
				x.Tax, x.On = n, -other-tax
			default:
				x.Tax, x.On = -n, other+tax
			}
			if x.Claim {
				p.Claimed, p.ClaimedOn = p.Claimed+x.Tax, p.ClaimedOn+x.On
			} else {
				p.Charged, p.ChargedOn = p.Charged+x.Tax, p.ChargedOn+x.On
			}
			p.Lines = append(p.Lines, x)
		}
	}
	for _, p := range all {
		if p.Paid <= 0 {
			p.PaidOn = "" // taken back
		}
	}
	// what one period has left to claim goes on to the next
	out := make([]*Period, 0, len(all))
	for _, p := range all {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *Period) int { return strings.Compare(a.From, b.From) })
	var before int64
	for _, p := range out {
		if k == Held {
			continue
		}
		p.Before = before
		p.Amount = p.Charged - p.Claimed - before
		before = max(-p.Amount, 0)
	}
	// payments that don't say what for pay the oldest first
	for _, p := range out {
		if loose <= 0 {
			break
		}
		if n := min(loose, p.Left()); n > 0 {
			p.Paid, loose = p.Paid+n, loose-n
			p.PaidOn = max(p.PaidOn, looseOn)
		}
	}
	slices.Reverse(out)
	return out, nil
}

// Payment is money that went to the tax office.
type Payment struct {
	Amount    int64  // 0: all that is left
	Date      string // 2006-01-02; empty: today
	Money     string // the books' account it left
	Reference string
	By        string
}

// Pay records a payment for a period in the books.
func (t *Taxes) Pay(ctx context.Context, owner, id string, pay Payment) error {
	p, err := t.Period(ctx, owner, id)
	if err != nil {
		return err
	}
	gc := t.o.Scope(ctx, owner)
	today := t.o.Books.Today()
	pay.Amount, pay.Date = cmp.Or(pay.Amount, p.Left()), cmp.Or(pay.Date, today.Format(dayForm))
	day, err := time.ParseInLocation(dayForm, pay.Date, t.o.Books.Location())
	accounts, err2 := t.o.Books.Accounts(gc)
	switch {
	case err2 != nil:
		return err2
	case p.Kind == Held || p.Left() <= 0:
		return invalid("amount", "there is nothing to pay")
	case pay.Amount < 0 || pay.Amount > p.Left():
		return invalid("amount", "that is more than there is to pay")
	case err != nil || day.After(today):
		return invalid("date", "choose today or an earlier day")
	case !slices.ContainsFunc(accounts, func(a books.Account) bool { return a.Code == pay.Money && a.Money }):
		return invalid("money", "choose where the money came from")
	}
	name := "Tax kept back"
	if p.Kind == VAT {
		name = t.Rules(ctx, owner).VATName
	}
	tx, err := t.o.Books.Post(gc, books.Entry{Key: fmt.Sprintf("%s:%d", refOf(p.ID), p.settled+1), Ref: refOf(p.ID), Date: day.Add(12 * time.Hour),
		Description: name + " for " + p.Name(), Party: "Tax office", Reference: strings.TrimSpace(pay.Reference), By: pay.By, Auto: true,
		Lines: []books.Line{{Account: accountsOf(p.Kind)[0], Debit: pay.Amount, Currency: p.Currency}, {Account: pay.Money, Credit: pay.Amount, Currency: p.Currency}}})
	if err == nil && tx.Duplicate {
		return invalid("amount", "someone else recorded a payment at the same time. Please look again")
	}
	return err
}

// Undo takes back the last payment recorded with Pay.
func (t *Taxes) Undo(ctx context.Context, owner, id, by string) error {
	p, err := t.Period(ctx, owner, id)
	if err != nil {
		return err
	}
	// each one is taken back once: walk back over those that were
	gc := t.o.Scope(ctx, owner)
	list, _, err := t.o.Books.Entries(gc, books.JournalQuery{Ref: refOf(p.ID), Limit: 500})
	if err != nil {
		return err
	}
	undone := map[string]bool{}
	for _, e := range list {
		if key, ok := strings.CutPrefix(e.Key, "undo:"); ok {
			undone[key] = true
		}
	}
	number := func(e *books.JournalEntry) int {
		n, _ := strconv.Atoi(e.Key[strings.LastIndex(e.Key, ":")+1:])
		return n
	}
	slices.SortFunc(list, func(a, b *books.JournalEntry) int { return number(b) - number(a) })
	for _, e := range list {
		if undone[e.Key] || strings.HasPrefix(e.Key, "undo:") {
			continue
		}
		back := books.Entry{Key: "undo:" + e.Key, Ref: e.Ref, Date: e.Date, Description: "Undo: " + e.Description, Party: e.Party, Reference: e.Reference, By: by, Auto: true}
		for _, l := range e.Lines {
			back.Lines = append(back.Lines, books.Line{Account: l.Account, Debit: l.Credit, Credit: l.Debit, Currency: l.Currency})
		}
		_, err := t.o.Books.Post(gc, back)
		return err
	}
	return invalid("amount", "there is no payment to take back")
}
