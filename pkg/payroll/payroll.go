// Package payroll pays the people of a small business: what each earns,
// salary advances, monthly payslips, and what the employer owes the state on
// them (contributions and salary tax). What is paid is recorded in the
// business's books (pkg/books).
//
//	pr, err := payroll.New(payroll.Options{Store: store, Books: b,
//		Rules: func(ctx context.Context, owner string) payroll.Rules { return payroll.SriLanka() }})
//	p, err := pr.SavePerson(ctx, owner, payroll.Person{Name: "Nimal", Currency: "LKR", Pay: 80_000_00, Contributions: true})
//	n, err := pr.MakePayslips(ctx, owner, "2026-12")                       // drafts, for everyone who worked that month
//	s, err := pr.Pay(ctx, owner, slip.ID, payroll.Payment{Money: books.Bank}) // fixes it and records it in the books
//
// A draft follows the person's salary and advances until it is paid. Paying
// can be undone. An owner is whose people they are, usually a tenant id;
// every call is limited to one. Amounts are integers in the currency's minor
// unit, as in pkg/books.
package payroll

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// ErrNotFound is returned for a record this owner doesn't have.
var ErrNotFound = records.ErrNotFound

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "payroll: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

const (
	dayLayout   = "2006-01-02"
	monthLayout = "2006-01"
)

// Per is what a salary is paid for.
type Per string

const (
	PerMonth Per = "month"
	PerDay   Per = "day"
)

// Person is someone on the payroll.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// UserID is the user they sign in as, who then sees their payslips.
	UserID string `json:"user_id,omitempty"`
	Title  string `json:"title,omitempty"`
	// IDNo is their identity card, MemberNo their number in the funds.
	IDNo     string `json:"id_no,omitempty"`
	MemberNo string `json:"member_no,omitempty"`
	Phone    string `json:"phone,omitempty"`
	// Bank is where the salary goes: bank, branch, name and number.
	Bank     string `json:"bank,omitempty"`
	Currency string `json:"currency"`
	Pay      int64  `json:"pay"`
	Per      Per    `json:"per"`
	HourRate int64  `json:"hour_rate,omitempty"` // for an hour of overtime
	// Items are added or taken off every month.
	Items []Item `json:"items,omitempty"`
	// Contributions and Taxed: do the Rules' funds and tax count for them?
	Contributions bool `json:"contributions,omitempty"`
	Taxed         bool `json:"taxed,omitempty"`
	// Start and End are their first and last day ("2026-12-01"); empty: they
	// worked before, or still do.
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`

	version int64
}

// daysIn is how many days of a month they were employed.
func (p Person) daysIn(first time.Time) float64 {
	from, to := first, first.AddDate(0, 1, -1)
	if d, err := time.Parse(dayLayout, p.Start); err == nil && d.After(from) {
		from = d
	}
	if d, err := time.Parse(dayLayout, p.End); err == nil && d.Before(to) {
		to = d
	}
	return max(to.Sub(from).Hours()/24+1, 0)
}

// Advance is money given before the salary.
type Advance struct {
	ID       string `json:"id"`
	PersonID string `json:"person_id"`
	Date     string `json:"date"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	// Monthly is the most to take back per payslip; 0: all of it.
	Monthly   int64  `json:"monthly,omitempty"`
	Money     string `json:"money,omitempty"` // the books' account it came from
	Reference string `json:"reference,omitempty"`
	Note      string `json:"note,omitempty"`
	By        string `json:"by,omitempty"`

	// Name of the person, and what they still owe of it.
	Name string `json:"-"`
	Left int64  `json:"-"`

	version int64
}

// Payslip is one person's salary for one month.
type Payslip struct {
	ID    string `json:"id"`
	Month string `json:"month"` // "2026-12"
	// Person is as they were when it was paid; a draft has them as they are.
	Person Person `json:"person"`
	Input  Input  `json:"input"`
	Sheet  Sheet  `json:"sheet"`
	// Problem says why a draft can't be worked out.
	Problem string `json:"-"`

	Paid      bool   `json:"paid,omitempty"`
	PaidOn    string `json:"paid_on,omitempty"`
	Money     string `json:"money,omitempty"`
	Reference string `json:"reference,omitempty"`
	By        string `json:"by,omitempty"`

	// Key names this payment in the books, and Booked says it is there.
	Key    string    `json:"key,omitempty"`
	Booked bool      `json:"booked,omitempty"`
	At     time.Time `json:"at,omitzero"`

	version int64
}

// Earning is something a person earned besides their salary.
type Earning struct {
	// Key names it: what was paid for a Key isn't paid again. An Amount that
	// went up since is paid the difference; nothing is taken back.
	Key    string
	UserID string // of the Person
	Month  string // "2026-12"
	// Name is the line of the payslip. Earnings of one name share a line.
	Name     string
	Kind     ItemKind // Allowance or Extra
	Amount   int64
	Currency string
}

// Payment says how money left. Money is an account of the books.
type Payment struct {
	Date      string // "2026-12-31"; empty: today
	Money     string
	Reference string
	By        string
}

// Due is what must be paid to a fund or the tax office for one month.
type Due struct {
	Month    string
	Code     string
	Name     string
	Currency string
	// Amount is all of it, of which Employees was taken off salaries. Left
	// is not paid yet; below zero, too much was paid.
	Amount, Employees, Left int64
	People                  int
	By                      string // the day it must be paid by
	PaidOn                  string // the last payment
}

// ID names a Due.
func (d Due) ID() string { return d.Month + ":" + d.Code }

type duePayment struct {
	ID        string `json:"id"`
	Month     string `json:"month"`
	Code      string `json:"code"`
	Name      string `json:"name"`
	Currency  string `json:"currency"`
	Amount    int64  `json:"amount"`
	Date      string `json:"date"`
	Money     string `json:"money"`
	Reference string `json:"reference,omitempty"`
	By        string `json:"by,omitempty"`
	Key       string `json:"key"`

	version int64
}

// Accounts of the books payroll posts to. Add Accounts to the chart.
const (
	AdvancesAccount      = "1350"
	OwedAccount          = "2250"
	SalariesAccount      = "6200" // in books.DefaultChart
	ContributionsAccount = "6210"
)

// Accounts are what a chart of accounts needs besides books.DefaultChart:
//
//	Chart: func(owner string) []books.Account { return books.WithAccounts(books.DefaultChart(), payroll.Accounts()...) }
func Accounts() []books.Account {
	return []books.Account{
		{Code: AdvancesAccount, Name: "Salary advances", Type: ledger.Asset, Auto: true, Help: "Given to employees and not yet taken off their salary."},
		{Code: OwedAccount, Name: "Salary contributions and tax to pay", Type: ledger.Liability, Auto: true, Help: "Kept for the funds and the tax office."},
		{Code: ContributionsAccount, Name: "Employer's contributions", Type: ledger.Expense, Auto: true, Help: "What you pay into funds for employees, on top of their salary."},
	}
}

// Options configure Payroll. Store is required.
type Options struct {
	Store Store
	// Books records what is paid. nil: nothing is recorded.
	Books *books.Books
	// Scope is the context of an owner's books (default books.ForTenant).
	Scope func(ctx context.Context, owner string) context.Context
	// Rules are the law where the owner is. nil: none.
	Rules func(ctx context.Context, owner string) Rules
	// Earned is what the owner's people earned besides their salary, such as
	// commissions (pkg/goals). Drafts pay it by themselves, each Key once:
	// what comes in after a month was paid is on the next payslip. nil:
	// nothing.
	Earned func(ctx context.Context, owner string) ([]Earning, error)
	// Unpaid are the days of unpaid leave everyone had in a month ("2027-01"),
	// by user, such as pkg/planner's. Drafts take them off a monthly salary by
	// themselves, with what is filled in as Input.UnpaidDays. nil: none.
	Unpaid func(ctx context.Context, owner, month string) (map[string]float64, error)
	// Location is where days start (default UTC) and Now the time.
	Location *time.Location
	Now      func() time.Time
}

// Payroll keeps the people, payslips and advances.
type Payroll struct{ o Options }

// New returns a Payroll.
func New(o Options) (*Payroll, error) {
	if o.Store == nil {
		return nil, errors.New("payroll: Store is required")
	}
	if o.Scope == nil {
		o.Scope = books.ForTenant
	}
	if o.Rules == nil {
		o.Rules = func(context.Context, string) Rules { return Rules{} }
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Payroll{o}, nil
}

// Today is today where the business is.
func (p *Payroll) Today() string { return p.o.Now().In(p.o.Location).Format(dayLayout) }

// Rules are the owner's.
func (p *Payroll) Rules(ctx context.Context, owner string) Rules { return p.o.Rules(ctx, owner) }

const (
	kindPerson  = "person"
	kindGiven   = "advance"
	kindPayslip = "payslip"
	kindDue     = "due"
	kindOffice  = "employer"
)

func newID() string { return strings.ToLower(rand.Text()) }

func load[T any](ctx context.Context, p *Payroll, owner, kind string, version func(*T) *int64) ([]T, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := p.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(list))
	for i, r := range list {
		if err := json.Unmarshal(r.Body, &out[i]); err != nil {
			return nil, fmt.Errorf("payroll: %s %s: %w", kind, r.ID, err)
		}
		*version(&out[i]) = r.Version
	}
	return out, nil
}

func (p *Payroll) put(ctx context.Context, owner, kind, id string, version *int64, v any) error {
	if owner == "" {
		return ErrNotFound
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = p.o.Store.Put(ctx, Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err == nil {
		*version++
	}
	return err
}

func (p *Payroll) remove(ctx context.Context, owner, kind, id string, version int64) error {
	return p.o.Store.Delete(ctx, Record{Owner: owner, Kind: kind, ID: id, Version: version})
}

func find[T any](list []T, is func(*T) bool) (*T, error) {
	for i := range list {
		if is(&list[i]) {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

// ---- people -----------------------------------------------------------------

// People are on the payroll, by name.
func (p *Payroll) People(ctx context.Context, owner string) ([]Person, error) {
	list, err := load(ctx, p, owner, kindPerson, func(x *Person) *int64 { return &x.version })
	slices.SortFunc(list, func(a, b Person) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return list, err
}

// Person returns one of them.
func (p *Payroll) Person(ctx context.Context, owner, id string) (*Person, error) {
	list, err := p.People(ctx, owner)
	if err != nil {
		return nil, err
	}
	return find(list, func(x *Person) bool { return x.ID == id })
}

// maxItems keeps a payslip on one page.
const maxItems = 10

func checkItems(items []Item) error {
	if len(items) > maxItems {
		return invalid("items", fmt.Sprintf("no more than %d amounts fit. Add some together", maxItems))
	}
	for i := range items {
		it := &items[i]
		it.Name = strings.TrimSpace(it.Name)
		switch {
		case it.Name == "":
			return invalid("items", "give each amount a name")
		case !it.Kind.valid():
			return invalid("items", "say what "+it.Name+" is")
		case it.Amount <= 0:
			return invalid("items", it.Name+" must be more than zero")
		}
	}
	return nil
}

func checkDate(field, s string) error {
	if s != "" {
		if _, err := time.Parse(dayLayout, s); err != nil {
			return invalid(field, "this is not a date")
		}
	}
	return nil
}

// SavePerson adds someone (ID "") or changes them. Payslips that are paid
// stay as they were.
func (p *Payroll) SavePerson(ctx context.Context, owner string, x Person) (*Person, error) {
	x.Name, x.Currency = strings.TrimSpace(x.Name), strings.ToUpper(strings.TrimSpace(x.Currency))
	x.Per = cmp.Or(x.Per, PerMonth)
	switch {
	case x.Name == "":
		return nil, invalid("name", "enter a name")
	case x.Pay < 0:
		return nil, invalid("pay", "the salary can't be below zero")
	case x.HourRate < 0:
		return nil, invalid("hour_rate", "this can't be below zero")
	case x.Per != PerMonth && x.Per != PerDay:
		return nil, invalid("per", "choose a month or a day")
	case len(x.Currency) != 3:
		return nil, invalid("currency", "choose a currency")
	case x.End != "" && x.Start != "" && x.End < x.Start:
		return nil, invalid("end", "the last day is before the first")
	}
	if err := errors.Join(checkDate("start", x.Start), checkDate("end", x.End)); err != nil {
		return nil, err
	}
	if err := checkItems(x.Items); err != nil {
		return nil, err
	}
	people, err := p.People(ctx, owner)
	if err != nil {
		return nil, err
	}
	x.version = 0
	for _, o := range people {
		switch {
		case o.ID == x.ID:
			x.version = o.version
			if o.Currency != x.Currency {
				adv, err := p.Advances(ctx, owner)
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(adv, func(a Advance) bool { return a.PersonID == x.ID && a.Left > 0 }) {
					return nil, invalid("currency", "they still owe an advance in "+o.Currency)
				}
			}
		case x.UserID != "" && o.UserID == x.UserID:
			return nil, invalid("user_id", o.Name+" already signs in as this user")
		}
	}
	if x.ID == "" {
		x.ID = newID()
	} else if x.version == 0 {
		return nil, ErrNotFound
	}
	if err := p.put(ctx, owner, kindPerson, x.ID, &x.version, x); err != nil {
		return nil, err
	}
	return &x, nil
}

// DeletePerson removes someone who was never paid anything. Others get an
// End.
func (p *Payroll) DeletePerson(ctx context.Context, owner, id string) error {
	x, err := p.Person(ctx, owner, id)
	if err != nil {
		return err
	}
	slips, err := p.slips(ctx, owner)
	if err != nil {
		return err
	}
	adv, err := p.given(ctx, owner)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(slips, func(s Payslip) bool { return s.Paid && s.Person.ID == id }) ||
		slices.ContainsFunc(adv, func(a Advance) bool { return a.PersonID == id }) {
		return invalid("end", x.Name+" was paid before. Fill in their last day instead")
	}
	for _, s := range slips {
		if s.Person.ID == id {
			if err := p.remove(ctx, owner, kindPayslip, s.ID, s.version); err != nil {
				return err
			}
		}
	}
	return p.remove(ctx, owner, kindPerson, id, x.version)
}

// ---- books ------------------------------------------------------------------

// checkPayment fills in the date and checks the account.
func (p *Payroll) checkPayment(ctx context.Context, owner string, pay *Payment) error {
	pay.Date = cmp.Or(pay.Date, p.Today())
	if err := checkDate("date", pay.Date); err != nil {
		return err
	}
	if pay.Date > p.Today() {
		return invalid("date", "this day is still to come")
	}
	if p.o.Books == nil {
		return nil
	}
	list, err := p.o.Books.Accounts(p.o.Scope(ctx, owner))
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(a books.Account) bool { return a.Money && !a.Hidden && a.Code == pay.Money }) {
		return invalid("money", "choose the bank or cash it was paid from")
	}
	return nil
}

func (p *Payroll) post(ctx context.Context, owner, date string, e books.Entry) error {
	if p.o.Books == nil {
		return nil
	}
	at, err := time.ParseInLocation(dayLayout, date, p.o.Books.Location())
	if err != nil {
		return err
	}
	// made by the app: it is undone here, never in the journal alone
	e.Date, e.Auto = at.Add(12*time.Hour), true
	e.Lines = slices.DeleteFunc(e.Lines, func(l books.Line) bool { return l.Debit == 0 && l.Credit == 0 })
	if len(e.Lines) == 0 {
		return nil
	}
	_, err = p.o.Books.Post(p.o.Scope(ctx, owner), e)
	if msg, ok := books.Message(err); ok {
		return invalid("money", msg)
	}
	return err
}

// unpost records the opposite of an entry.
func (p *Payroll) unpost(ctx context.Context, owner, date string, e books.Entry, by string) error {
	e.Key, e.Description, e.By = e.Key+":undo", "Undo: "+e.Description, by
	for i, l := range e.Lines {
		e.Lines[i].Debit, e.Lines[i].Credit = l.Credit, l.Debit
	}
	return p.post(ctx, owner, date, e)
}

// ---- advances ---------------------------------------------------------------

func (p *Payroll) given(ctx context.Context, owner string) ([]Advance, error) {
	return load(ctx, p, owner, kindGiven, func(x *Advance) *int64 { return &x.version })
}

// Advances given, newest first, with what is left of each.
func (p *Payroll) Advances(ctx context.Context, owner string) ([]Advance, error) {
	people, err := p.People(ctx, owner)
	if err != nil {
		return nil, err
	}
	slips, err := p.slips(ctx, owner)
	if err != nil {
		return nil, err
	}
	return p.advances(ctx, owner, people, slips)
}

func (p *Payroll) advances(ctx context.Context, owner string, people []Person, slips []Payslip) ([]Advance, error) {
	list, err := p.given(ctx, owner)
	if err != nil {
		return nil, err
	}
	back := map[string]int64{}
	for _, s := range slips {
		for _, l := range s.Sheet.Lines {
			if s.Paid && l.AdvanceID != "" {
				back[l.AdvanceID] -= l.Amount
			}
		}
	}
	names := map[string]string{}
	for _, x := range people {
		names[x.ID] = x.Name
	}
	for i := range list {
		list[i].Name, list[i].Left = names[list[i].PersonID], list[i].Amount-back[list[i].ID]
	}
	slices.SortFunc(list, func(a, b Advance) int {
		return cmp.Or(strings.Compare(b.Date, a.Date), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

func (a Advance) entry(name string) books.Entry {
	return books.Entry{Key: "payroll:advance:" + a.ID, Ref: "payroll:advance:" + a.ID, Description: "Salary advance, " + name, Party: name,
		Reference: a.Reference, Note: a.Note, By: a.By, Lines: []books.Line{
			{Account: AdvancesAccount, Debit: a.Amount, Currency: a.Currency}, {Account: a.Money, Credit: a.Amount, Currency: a.Currency}}}
}

// GiveAdvance records money given to someone before their salary. The next
// payslips take it back.
func (p *Payroll) GiveAdvance(ctx context.Context, owner string, a Advance, pay Payment) (*Advance, error) {
	x, err := p.Person(ctx, owner, a.PersonID)
	if errors.Is(err, ErrNotFound) {
		return nil, invalid("person_id", "choose who gets it")
	}
	if err != nil {
		return nil, err
	}
	if a.Amount <= 0 {
		return nil, invalid("amount", "the amount must be more than zero")
	}
	if a.Monthly < 0 {
		return nil, invalid("monthly", "this can't be below zero")
	}
	if err := p.checkPayment(ctx, owner, &pay); err != nil {
		return nil, err
	}
	a.ID, a.Currency, a.version = newID(), x.Currency, 0
	a.Date, a.Money, a.Reference, a.By = pay.Date, pay.Money, pay.Reference, pay.By
	// the books first: an entry without its advance shows in the journal, an
	// advance missing from the books shows nowhere
	if err := p.post(ctx, owner, a.Date, a.entry(x.Name)); err != nil {
		return nil, err
	}
	if err := p.put(ctx, owner, kindGiven, a.ID, &a.version, a); err != nil {
		return nil, errors.Join(err, p.unpost(context.WithoutCancel(ctx), owner, a.Date, a.entry(x.Name), a.By))
	}
	a.Name, a.Left = x.Name, a.Amount
	return &a, nil
}

// UndoAdvance removes an advance nothing was paid back of.
func (p *Payroll) UndoAdvance(ctx context.Context, owner, id, by string) error {
	list, err := p.Advances(ctx, owner)
	if err != nil {
		return err
	}
	a, err := find(list, func(x *Advance) bool { return x.ID == id })
	if err != nil {
		return err
	}
	if a.Left != a.Amount {
		return invalid("id", "a payslip already took some of it back. Undo that payment first")
	}
	if err := p.unpost(ctx, owner, a.Date, a.entry(a.Name), by); err != nil {
		return err
	}
	return p.remove(ctx, owner, kindGiven, id, a.version)
}

// ---- payslips ---------------------------------------------------------------

func (p *Payroll) slips(ctx context.Context, owner string) ([]Payslip, error) {
	return load(ctx, p, owner, kindPayslip, func(x *Payslip) *int64 { return &x.version })
}

func slipID(month, person string) string { return month + "-" + person }

// Payslips of everyone, the newest month first. Drafts are worked out from
// today's salaries and advances.
func (p *Payroll) Payslips(ctx context.Context, owner string) ([]Payslip, error) {
	people, err := p.People(ctx, owner)
	if err != nil {
		return nil, err
	}
	slips, err := p.slips(ctx, owner)
	if err != nil {
		return nil, err
	}
	adv, err := p.advances(ctx, owner, people, slips)
	if err != nil {
		return nil, err
	}
	slices.Reverse(adv) // the oldest is paid back first
	byID := map[string]Person{}
	for _, x := range people {
		byID[x.ID] = x
	}
	rules := p.o.Rules(ctx, owner)
	var earned []Earning
	paid := map[string]int64{} // of each earning
	if p.o.Earned != nil && slices.ContainsFunc(slips, func(s Payslip) bool { return !s.Paid }) {
		if earned, err = p.o.Earned(ctx, owner); err != nil {
			return nil, fmt.Errorf("payroll: what people earned besides their salary: %w", err)
		}
		for _, s := range slips {
			if s.Paid {
				countEarned(paid, s.Sheet.Lines)
			}
		}
	}
	months := map[string]map[string]float64{}
	away := func(s *Payslip) (float64, error) {
		if p.o.Unpaid == nil || s.Person.UserID == "" || s.Person.Per == PerDay {
			return 0, nil
		}
		days, ok := months[s.Month]
		if !ok {
			var err error
			if days, err = p.o.Unpaid(ctx, owner, s.Month); err != nil {
				return 0, err
			}
			months[s.Month] = days
		}
		return days[s.Person.UserID], nil
	}
	// the drafts of earlier months take advances back first
	slices.SortFunc(slips, func(a, b Payslip) int { return strings.Compare(a.Month, b.Month) })
	for i := range slips {
		s := &slips[i]
		if s.Paid {
			if !s.Booked && p.o.Now().Sub(s.At) > time.Minute {
				// it stopped between being paid and the books
				if err := p.book(ctx, owner, s); err != nil {
					slog.ErrorContext(ctx, "payroll: a payslip isn't in the books", "payslip", s.ID, "error", err)
				}
			}
			continue
		}
		if x, ok := byID[s.Person.ID]; ok {
			s.Person = x
		}
		if s.Input.away, err = away(s); err != nil {
			return nil, fmt.Errorf("payroll: unpaid leave: %w", err)
		}
		s.Input.earned = earnedLines(earned, paid, s.Person, s.Month)
		countEarned(paid, s.Input.earned)
		var bad *FieldError
		s.Sheet, err = Calculate(s.Person, s.Month, s.Input, rules, adv)
		switch {
		case errors.As(err, &bad):
			s.Problem = bad.Message
		case err != nil:
			return nil, err
		}
		for _, l := range s.Sheet.Lines {
			for j := range adv {
				if l.AdvanceID == adv[j].ID {
					adv[j].Left += l.Amount
				}
			}
		}
	}
	slices.SortFunc(slips, func(a, b Payslip) int {
		return cmp.Or(strings.Compare(b.Month, a.Month), strings.Compare(strings.ToLower(a.Person.Name), strings.ToLower(b.Person.Name)), strings.Compare(a.ID, b.ID))
	})
	return slips, nil
}

// earnedLines are what a draft pays of the earnings until its month.
func earnedLines(all []Earning, paid map[string]int64, x Person, month string) []Line {
	var out []Line
	for _, e := range all {
		left := e.Amount - paid[e.Key]
		if e.UserID == "" || e.UserID != x.UserID || e.Currency != x.Currency || e.Month > month || left <= 0 {
			continue
		}
		i := slices.IndexFunc(out, func(l Line) bool { return l.Name == e.Name && l.Kind == e.Kind })
		if i < 0 {
			i = len(out)
			out = append(out, Line{Item: Item{Name: e.Name, Kind: e.Kind}, Earned: map[string]int64{}})
		}
		out[i].Amount += left
		out[i].Earned[e.Key] += left
	}
	return out
}

func countEarned(paid map[string]int64, lines []Line) {
	for _, l := range lines {
		for k, n := range l.Earned {
			paid[k] += n
		}
	}
}

// Payslip returns one.
func (p *Payroll) Payslip(ctx context.Context, owner, id string) (*Payslip, error) {
	list, err := p.Payslips(ctx, owner)
	if err != nil {
		return nil, err
	}
	return find(list, func(x *Payslip) bool { return x.ID == id })
}

// MakePayslips makes a draft for everyone who worked in a month and has
// none yet, and returns how many it made.
func (p *Payroll) MakePayslips(ctx context.Context, owner, month string) (int, error) {
	first, err := time.Parse(monthLayout, month)
	if err != nil {
		return 0, invalid("month", "choose a month")
	}
	today, _ := time.Parse(dayLayout, p.Today())
	if first.After(today.AddDate(0, 1, 0)) {
		return 0, invalid("month", "this month is still to come")
	}
	people, err := p.People(ctx, owner)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range people {
		if x.daysIn(first) == 0 {
			continue
		}
		s := Payslip{ID: slipID(month, x.ID), Month: month, Person: x}
		switch err := p.put(ctx, owner, kindPayslip, s.ID, &s.version, s); {
		case errors.Is(err, ErrConflict): // there is one
		case err != nil:
			return n, err
		default:
			n++
		}
	}
	return n, nil
}

func (p *Payroll) draft(ctx context.Context, owner, id string) (*Payslip, error) {
	s, err := p.Payslip(ctx, owner, id)
	if err == nil && s.Paid {
		return nil, invalid("id", "this payslip is paid. Undo the payment to change it")
	}
	return s, err
}

// FillPayslip changes what is filled in on a draft.
func (p *Payroll) FillPayslip(ctx context.Context, owner, id string, in Input) (*Payslip, error) {
	s, err := p.draft(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if err := checkItems(in.Items); err != nil {
		return nil, err
	}
	in.earned, in.away = s.Input.earned, s.Input.away
	if _, err := Calculate(s.Person, s.Month, in, p.o.Rules(ctx, owner), nil); err != nil {
		return nil, err
	}
	s.Input = in
	if err := p.put(ctx, owner, kindPayslip, id, &s.version, s); err != nil {
		return nil, err
	}
	return p.Payslip(ctx, owner, id)
}

// DeletePayslip removes a draft.
func (p *Payroll) DeletePayslip(ctx context.Context, owner, id string) error {
	s, err := p.draft(ctx, owner, id)
	if err != nil {
		return err
	}
	return p.remove(ctx, owner, kindPayslip, id, s.version)
}

func monthName(month string) string {
	t, err := time.Parse(monthLayout, month)
	if err != nil {
		return month
	}
	return t.Format("January 2006")
}

func (s *Payslip) entry() books.Entry {
	var owed, employer int64
	for _, x := range s.Sheet.Shares {
		owed += x.Employee + x.Employer
		employer += x.Employer
	}
	cur := s.Person.Currency
	return books.Entry{Key: "payroll:payslip:" + s.Key, Ref: "payroll:payslip:" + s.ID,
		Description: "Salary for " + monthName(s.Month) + ", " + s.Person.Name, Party: s.Person.Name, Reference: s.Reference, By: s.By,
		Lines: []books.Line{
			{Account: SalariesAccount, Debit: s.Sheet.Gross - s.Sheet.Taken, Currency: cur},
			{Account: ContributionsAccount, Debit: employer, Currency: cur},
			{Account: OwedAccount, Credit: owed + s.Sheet.Tax, Currency: cur},
			{Account: AdvancesAccount, Credit: s.Sheet.Advances, Currency: cur},
			{Account: s.Money, Credit: s.Sheet.Net, Currency: cur},
		}}
}

func (p *Payroll) book(ctx context.Context, owner string, s *Payslip) error {
	if err := p.post(ctx, owner, s.PaidOn, s.entry()); err != nil {
		return err
	}
	s.Booked = true
	return p.put(ctx, owner, kindPayslip, s.ID, &s.version, s)
}

// Pay fixes a draft as it is now and records the payment in the books.
func (p *Payroll) Pay(ctx context.Context, owner, id string, pay Payment) (*Payslip, error) {
	s, err := p.draft(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if s.Problem != "" {
		return nil, invalid("id", s.Person.Name+": "+s.Problem)
	}
	if s.Sheet.Gross == 0 {
		why := "they earned nothing this month. Delete the payslip instead"
		if s.Person.Per == PerDay {
			why = "first fill in the days they worked"
		}
		return nil, invalid("id", s.Person.Name+": "+why)
	}
	if s.Person.Per == PerDay && s.Input.Days == 0 && len(s.Input.earned) > 0 {
		// a commission alone would hide that their pay is missing
		return nil, invalid("id", s.Person.Name+": first fill in the days they worked")
	}
	if err := p.checkPayment(ctx, owner, &pay); err != nil {
		return nil, err
	}
	was := *s
	s.Paid, s.PaidOn, s.Money, s.Reference, s.By, s.Key, s.At = true, pay.Date, pay.Money, strings.TrimSpace(pay.Reference), pay.By, newID(), p.o.Now()
	if err := p.put(ctx, owner, kindPayslip, id, &s.version, s); err != nil {
		return nil, err
	}
	if err := p.book(ctx, owner, s); err != nil {
		if s.Booked { // it is in the books: only saying so failed, which Payslips repeats
			return s, nil
		}
		was.version = s.version
		return nil, errors.Join(err, p.put(context.WithoutCancel(ctx), owner, kindPayslip, id, &was.version, was))
	}
	return s, nil
}

// UndoPay makes a paid payslip a draft again and records the opposite in
// the books.
func (p *Payroll) UndoPay(ctx context.Context, owner, id, by string) error {
	s, err := p.Payslip(ctx, owner, id)
	if err != nil {
		return err
	}
	if !s.Paid {
		return invalid("id", "this payslip isn't paid")
	}
	if !s.Booked {
		if err := p.book(ctx, owner, s); err != nil {
			return err
		}
	}
	if err := p.unpost(ctx, owner, s.PaidOn, s.entry(), by); err != nil {
		return err
	}
	s.Paid, s.Booked, s.PaidOn, s.Money, s.Reference, s.By, s.Key, s.At = false, false, "", "", "", "", "", time.Time{}
	s.Sheet = Sheet{}
	return p.put(ctx, owner, kindPayslip, id, &s.version, s)
}

// ---- contributions and tax --------------------------------------------------

func (p *Payroll) duePayments(ctx context.Context, owner string) ([]duePayment, error) {
	return load(ctx, p, owner, kindDue, func(x *duePayment) *int64 { return &x.version })
}

// Dues are what the paid payslips owe the funds and the tax office, the
// newest month first. Contributions belong to the month worked, tax to the
// month the salary was paid in.
func (p *Payroll) Dues(ctx context.Context, owner string) ([]Due, error) {
	slips, err := p.slips(ctx, owner)
	if err != nil {
		return nil, err
	}
	paid, err := p.duePayments(ctx, owner)
	if err != nil {
		return nil, err
	}
	rules := p.o.Rules(ctx, owner)
	day := map[string]int{}
	for _, c := range rules.Contributions {
		day[c.Code] = c.DueDay
	}
	if rules.Tax != nil {
		day[rules.Tax.Code] = rules.Tax.DueDay
	}
	all := map[string]*Due{}
	at := func(month, code, name, cur string) *Due {
		k := month + ":" + code
		if all[k] == nil {
			all[k] = &Due{Month: month, Code: code, Name: name, Currency: cur, By: due(month, day[code])}
		}
		return all[k]
	}
	for _, s := range slips {
		if !s.Paid {
			continue
		}
		for _, x := range s.Sheet.Shares {
			if x.Employee+x.Employer > 0 {
				d := at(s.Month, x.Code, x.Name, s.Person.Currency)
				d.Amount, d.Employees, d.People = d.Amount+x.Employee+x.Employer, d.Employees+x.Employee, d.People+1
			}
		}
		if s.Sheet.Tax > 0 {
			d := at(s.PaidOn[:len(monthLayout)], s.Sheet.TaxCode, s.Sheet.TaxName, s.Person.Currency)
			d.Amount, d.Employees, d.People = d.Amount+s.Sheet.Tax, d.Employees+s.Sheet.Tax, d.People+1
		}
	}
	for _, d := range all {
		d.Left = d.Amount
	}
	for _, x := range paid {
		d := at(x.Month, x.Code, x.Name, x.Currency)
		d.Left -= x.Amount
		d.PaidOn = max(d.PaidOn, x.Date)
	}
	out := make([]Due, 0, len(all))
	for _, d := range all {
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b Due) int {
		return cmp.Or(strings.Compare(b.Month, a.Month), strings.Compare(a.By, b.By), strings.Compare(a.Code, b.Code))
	})
	return out, nil
}

func (x duePayment) entry() books.Entry {
	return books.Entry{Key: "payroll:due:" + x.Key, Ref: "payroll:due:" + x.Month + ":" + x.Code, Description: x.Name + " for " + monthName(x.Month),
		Party: x.Name, Reference: x.Reference, By: x.By, Lines: []books.Line{
			{Account: OwedAccount, Debit: x.Amount, Currency: x.Currency}, {Account: x.Money, Credit: x.Amount, Currency: x.Currency}}}
}

// PayDue records that what is left of a Due was paid.
func (p *Payroll) PayDue(ctx context.Context, owner, id string, pay Payment) error {
	list, err := p.Dues(ctx, owner)
	if err != nil {
		return err
	}
	d, err := find(list, func(x *Due) bool { return x.ID() == id })
	if err != nil {
		return err
	}
	if d.Left <= 0 {
		return invalid("id", "this is paid already")
	}
	if err := p.checkPayment(ctx, owner, &pay); err != nil {
		return err
	}
	before, err := p.duePayments(ctx, owner)
	if err != nil {
		return err
	}
	n := 1
	for _, x := range before {
		if x.Month == d.Month && x.Code == d.Code {
			n++
		}
	}
	// two people who pay the same at once get the same ID, and one of them
	// ErrConflict
	x := duePayment{ID: fmt.Sprintf("%s:%d", id, n), Month: d.Month, Code: d.Code, Name: d.Name, Currency: d.Currency, Amount: d.Left,
		Date: pay.Date, Money: pay.Money, Reference: strings.TrimSpace(pay.Reference), By: pay.By, Key: newID()}
	if err := p.put(ctx, owner, kindDue, x.ID, &x.version, x); err != nil {
		return err
	}
	if err := p.post(ctx, owner, x.Date, x.entry()); err != nil {
		return errors.Join(err, p.remove(context.WithoutCancel(ctx), owner, kindDue, x.ID, x.version))
	}
	return nil
}

// UndoDue takes back the last payment of a Due.
func (p *Payroll) UndoDue(ctx context.Context, owner, id, by string) error {
	list, err := p.duePayments(ctx, owner)
	if err != nil {
		return err
	}
	var last *duePayment
	for i, x := range list {
		if x.Month+":"+x.Code == id && (last == nil || len(x.ID) > len(last.ID) || len(x.ID) == len(last.ID) && x.ID > last.ID) {
			last = &list[i]
		}
	}
	if last == nil {
		return invalid("id", "nothing was paid yet")
	}
	if err := p.unpost(ctx, owner, last.Date, last.entry(), by); err != nil {
		return err
	}
	return p.remove(ctx, owner, kindDue, last.ID, last.version)
}
