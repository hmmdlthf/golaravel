// Package costs is what a small business spends: rent, a supplier's bill, the
// petrol an employee paid. It keeps the suppliers, says what must be paid by
// when, writes the costs that come back every month, lets employees claim what
// they paid themselves, and records everything in the business's books
// (pkg/books).
//
//	c, err := costs.New(costs.Options{Store: store, Books: b, Currency: currencyOf})
//	x, err := c.Save(ctx, owner, costs.Cost{Supplier: "Dialog", For: "6400", Amount: 2_500_00}, &costs.Payment{Money: books.Cash})
//	x, err = c.Save(ctx, owner, costs.Cost{Supplier: "Printer House", For: "6800", Amount: 85_000_00, Due: "2027-01-15"}, nil)
//	x, err = c.Pay(ctx, owner, x.ID, costs.Payment{Amount: 40_000_00, Money: books.Bank}) // a part
//	x, err = c.Claim(ctx, owner, costs.Person{ID: "7", Name: "Nimal"}, costs.Cost{For: "6500", Amount: 900_00})
//	x, err = c.Approve(ctx, owner, x.ID, "Kamal")
//
// An owner is whose costs they are, usually a tenant id; every call is limited
// to one. Amounts are integers in the currency's minor unit.
package costs

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

var (
	// ErrNotFound is returned for a record this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed the record first.
	ErrConflict = records.ErrConflict
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "costs: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Store keeps the costs, suppliers and repeating costs.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// cost_records.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"cost_records")
}

const (
	dayLayout   = "2006-01-02"
	maxAmount   = 1_000_000_000_000_00
	maxPayments = 100
)

// OwnMoney as the Money of a payment says that the business's owner paid from
// their own pocket.
const OwnMoney = books.OwnerIn

// Supplier is who the business buys from.
type Supplier struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phone string `json:"phone,omitempty"`
	Email string `json:"email,omitempty"`
	// PayTo is where to pay them: the bank account.
	PayTo string `json:"pay_to,omitempty"`
	// For is what their bills are usually for, an account of the books.
	For  string `json:"for,omitempty"`
	Note string `json:"note,omitempty"`

	version int64
}

// Person is one of the owner's own people.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Payment is money that went to pay a cost.
type Payment struct {
	ID string `json:"id"`
	// Amount paid; 0 is all that is left.
	Amount    int64  `json:"amount"`
	Date      string `json:"date"`            // 2006-01-02; empty: today
	Money     string `json:"money,omitempty"` // the books' account it left, or OwnMoney
	Reference string `json:"reference,omitempty"`
	By        string `json:"by,omitempty"`
	// Held is the part of Amount that was kept back as tax, for the tax
	// office (taxes.KeptAccount). The rest left Money.
	Held int64 `json:"held,omitempty"`
	// Undone payments were a mistake. They stay for the books.
	Undone bool `json:"undone,omitempty"`
}

// Status of a cost.
type Status string

const (
	Waiting  Status = "waiting"  // an employee's claim nobody decided on
	Declined Status = "declined" // a claim that isn't paid back
	Owed     Status = "owed"
	Late     Status = "late" // owed, and its day is over
	Paid     Status = "paid"
)

// Cost is one thing the business paid or has to pay.
type Cost struct {
	ID string `json:"id"`
	// Supplier is who it was bought from, by name. SupplierID is theirs when
	// they are on the list; the name then follows from it.
	Supplier   string `json:"supplier,omitempty"`
	SupplierID string `json:"supplier_id,omitempty"`
	// For is the account that says what it was for: Categories.
	For string `json:"for"`
	// Amount is all of it, Tax the part the business can claim back.
	Amount   int64  `json:"amount"`
	Tax      int64  `json:"tax,omitempty"`
	Currency string `json:"currency"`
	Date     string `json:"date"` // of the bill or receipt; empty: today
	// Due is the last day to pay. Empty: at once.
	Due string `json:"due,omitempty"`
	// Number is the supplier's own number of the bill.
	Number string `json:"number,omitempty"`
	Note   string `json:"note,omitempty"`
	// File is where the app keeps the photo of the receipt.
	File string `json:"file,omitempty"`
	By   string `json:"by,omitempty"`

	// ClaimBy is the employee who paid it and gets the money back.
	ClaimBy *Person `json:"claim_by,omitempty"`
	// Decision is what was said about a claim: "", "yes" or "no".
	Decision  string    `json:"decision,omitempty"`
	DecidedBy string    `json:"decided_by,omitempty"`
	DecidedAt time.Time `json:"decided_at,omitzero"`
	Reason    string    `json:"reason,omitempty"`

	Payments []Payment `json:"payments,omitempty"`
	// RepeatID is the repeating cost that wrote it.
	RepeatID  string    `json:"repeat_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	// Rev counts what the books were told about it: a change is the opposite
	// of the last entry, and a new one.
	Rev     int  `json:"rev"`
	Deleted bool `json:"deleted,omitempty"`

	version int64
}

// PaidSum is what was paid, and Left what still has to be.
func (c *Cost) PaidSum() (n int64) {
	for _, p := range c.Payments {
		if !p.Undone {
			n += p.Amount
		}
	}
	return n
}

// Left is what still has to be paid.
func (c *Cost) Left() int64 { return c.Amount - c.PaidSum() }

// To is who is paid: the employee who claims it, or the supplier.
func (c *Cost) To() string {
	if c.ClaimBy != nil {
		return c.ClaimBy.Name
	}
	return c.Supplier
}

// open reports whether the business accepted the cost.
func (c *Cost) open() bool { return !c.Deleted && (c.ClaimBy == nil || c.Decision == "yes") }

// Repeat writes the same cost again and again, such as the rent.
type Repeat struct {
	ID         string `json:"id"`
	Supplier   string `json:"supplier,omitempty"`
	SupplierID string `json:"supplier_id,omitempty"`
	For        string `json:"for"`
	Amount     int64  `json:"amount"`
	Tax        int64  `json:"tax,omitempty"`
	Currency   string `json:"currency"`
	Note       string `json:"note,omitempty"`
	// Months between two: 1, 3, 12. Days are how long there is to pay.
	Months int `json:"months"`
	Days   int `json:"days,omitempty"`
	// Next is the day of the next one, Last the last day it may be (empty:
	// until it is stopped), Start the first, which says the day of the month.
	Next  string `json:"next"`
	Last  string `json:"last,omitempty"`
	Start string `json:"start"`
	Off   bool   `json:"off,omitempty"`
	Made  int    `json:"made,omitempty"`
	By    string `json:"by,omitempty"`

	version int64
}

// Over reports whether none follows any more.
func (r *Repeat) Over() bool { return r.Off || r.Last != "" && r.Next > r.Last }

// Options configure Costs. Store, Books and Currency are required.
type Options struct {
	Store Store
	Books *books.Books
	// Scope is the context of an owner's books (default books.ForTenant).
	Scope func(ctx context.Context, owner string) context.Context
	// Currency is the one the owner pays in.
	Currency func(ctx context.Context, owner string) (string, error)
	// Location is where days start (default UTC) and Now the time.
	Location *time.Location
	Now      func() time.Time
}

// Costs are the costs of all owners.
type Costs struct{ o Options }

// New checks the options.
func New(o Options) (*Costs, error) {
	if o.Store == nil || o.Books == nil || o.Currency == nil {
		return nil, errors.New("costs: Store, Books and Currency are required")
	}
	if o.Scope == nil {
		o.Scope = books.ForTenant
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Costs{o}, nil
}

// Today is the day it is where the owners are.
func (c *Costs) Today() string { return c.o.Now().In(c.o.Location).Format(dayLayout) }

// Day is a time as a day there.
func (c *Costs) Day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(c.o.Location).Format(dayLayout)
}

// Currency is the owner's.
func (c *Costs) Currency(ctx context.Context, owner string) (string, error) {
	return c.o.Currency(ctx, owner)
}

// Status of a cost today.
func (c *Costs) Status(x *Cost) Status {
	switch {
	case x.ClaimBy != nil && x.Decision == "":
		return Waiting
	case x.ClaimBy != nil && x.Decision == "no":
		return Declined
	case x.Left() <= 0:
		return Paid
	case x.Due != "" && x.Due < c.Today():
		return Late
	}
	return Owed
}

const (
	kindSupplier = "supplier"
	kindCost     = "cost"
	kindRepeat   = "repeat"
	kindUnbooked = "unbooked" // costs whose books may be behind
)

func newID() string { return strings.ToLower(rand.Text()) }

func (x *Supplier) ver() *int64 { return &x.version }
func (x *Cost) ver() *int64     { return &x.version }
func (x *Repeat) ver() *int64   { return &x.version }

func read[T any](r records.Record, version func(*T) *int64) (*T, error) {
	v := new(T)
	if err := json.Unmarshal(r.Body, v); err != nil {
		return nil, fmt.Errorf("costs: %s %s: %w", r.Kind, r.ID, err)
	}
	*version(v) = r.Version
	return v, nil
}

func load[T any](ctx context.Context, c *Costs, owner, kind string, version func(*T) *int64) ([]*T, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := c.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]*T, len(list))
	for i, r := range list {
		if out[i], err = read(r, version); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func one[T any](ctx context.Context, c *Costs, owner, kind, id string, version func(*T) *int64) (*T, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := c.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return nil, err
	}
	return read(r, version)
}

func (c *Costs) put(ctx context.Context, owner, kind, id string, version *int64, v any) error {
	if owner == "" {
		return ErrNotFound
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = c.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err == nil {
		*version++
	}
	return err
}

type limit struct {
	name string
	v    *string
	most int
}

func trim(list ...limit) error {
	for _, f := range list {
		if *f.v = strings.TrimSpace(*f.v); len([]rune(*f.v)) > f.most {
			return invalid(f.name, fmt.Sprintf("use no more than %d letters", f.most))
		}
	}
	return nil
}

func isDay(d string) bool {
	_, err := time.Parse(dayLayout, d)
	return err == nil
}

// ---- accounts ----------------------------------------------------------------

// Categories are what a cost can be for: the expenses of the owner's books
// that the app doesn't write by itself.
func (c *Costs) Categories(ctx context.Context, owner string) ([]books.Account, error) {
	return c.accounts(ctx, owner, func(a books.Account) bool { return a.Type == ledger.Expense && !a.Auto })
}

// MoneyAccounts are where a payment can come from, with OwnMoney last.
func (c *Costs) MoneyAccounts(ctx context.Context, owner string) ([]books.Account, error) {
	list, err := c.accounts(ctx, owner, func(a books.Account) bool { return a.Money })
	return append(list, books.Account{Code: OwnMoney, Name: ownMoney, Type: ledger.Equity}), err
}

const ownMoney = "Your own money"

// Names are what the accounts are called, by code, also of hidden ones.
func (c *Costs) Names(ctx context.Context, owner string) (map[string]string, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := c.o.Books.Accounts(c.o.Scope(ctx, owner))
	out := map[string]string{}
	for _, a := range list {
		out[a.Code] = a.Name
	}
	out[OwnMoney] = ownMoney
	return out, err
}

func (c *Costs) accounts(ctx context.Context, owner string, want func(books.Account) bool) ([]books.Account, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := c.o.Books.Accounts(c.o.Scope(ctx, owner))
	return slices.DeleteFunc(list, func(a books.Account) bool { return a.Hidden || !want(a) }), err
}

func has(list []books.Account, code string) bool {
	return slices.ContainsFunc(list, func(a books.Account) bool { return a.Code == code })
}

// ---- suppliers ----------------------------------------------------------------

// Suppliers are the owner's, by name.
func (c *Costs) Suppliers(ctx context.Context, owner string) ([]*Supplier, error) {
	list, err := load(ctx, c, owner, kindSupplier, (*Supplier).ver)
	slices.SortFunc(list, func(a, b *Supplier) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return list, err
}

// Supplier is one of them.
func (c *Costs) Supplier(ctx context.Context, owner, id string) (*Supplier, error) {
	return one(ctx, c, owner, kindSupplier, id, (*Supplier).ver)
}

// SaveSupplier adds a supplier (without ID) or changes one.
func (c *Costs) SaveSupplier(ctx context.Context, owner string, s Supplier) (*Supplier, error) {
	if err := trim(limit{"name", &s.Name, 200}, limit{"phone", &s.Phone, 40}, limit{"email", &s.Email, 200},
		limit{"pay_to", &s.PayTo, 400}, limit{"note", &s.Note, 1000}); err != nil {
		return nil, err
	}
	if s.Name == "" {
		return nil, invalid("name", "type a name")
	}
	if s.Email != "" {
		if a, err := mail.ParseAddress(s.Email); err != nil || a.Address != s.Email {
			return nil, invalid("email", "that is not an email address")
		}
	}
	if s.For != "" {
		if list, err := c.Categories(ctx, owner); err != nil {
			return nil, err
		} else if !has(list, s.For) {
			return nil, invalid("for", "choose what it is for")
		}
	}
	list, err := c.Suppliers(ctx, owner)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(list, func(o *Supplier) bool { return o.ID != s.ID && strings.EqualFold(o.Name, s.Name) }) {
		return nil, invalid("name", "they are on your list already")
	}
	if s.ID == "" {
		s.ID, s.version = newID(), 0
	} else {
		old, err := c.Supplier(ctx, owner, s.ID)
		if err != nil {
			return nil, err
		}
		s.version = old.version
	}
	return &s, c.put(ctx, owner, kindSupplier, s.ID, &s.version, s)
}

// DeleteSupplier takes them off the list. Their bills stay.
func (c *Costs) DeleteSupplier(ctx context.Context, owner, id string) error {
	s, err := c.Supplier(ctx, owner, id)
	if err != nil {
		return err
	}
	return c.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindSupplier, ID: id, Version: s.version})
}

// who fills in the supplier's name, or finds the supplier with that name.
func (c *Costs) who(ctx context.Context, owner string, id, name *string) error {
	if *id != "" {
		s, err := c.Supplier(ctx, owner, *id)
		if err == nil {
			*name = s.Name
			return nil
		}
		if !errors.Is(err, ErrNotFound) || *name == "" {
			return err
		}
		*id = "" // off the list since; the name stays
	}
	if *name == "" {
		return nil
	}
	list, err := c.Suppliers(ctx, owner)
	for _, s := range list {
		if strings.EqualFold(s.Name, *name) {
			*id, *name = s.ID, s.Name
		}
	}
	return err
}

// ---- costs ---------------------------------------------------------------------

// Costs are the owner's, newest first.
func (c *Costs) Costs(ctx context.Context, owner string) ([]*Cost, error) {
	list, err := load(ctx, c, owner, kindCost, (*Cost).ver)
	list = slices.DeleteFunc(list, func(x *Cost) bool { return x.Deleted })
	slices.SortFunc(list, func(a, b *Cost) int {
		return cmp.Or(strings.Compare(b.Date, a.Date), b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return list, err
}

// Cost is one of them.
func (c *Costs) Cost(ctx context.Context, owner, id string) (*Cost, error) {
	x, err := one(ctx, c, owner, kindCost, id, (*Cost).ver)
	if err == nil && x.Deleted {
		return nil, ErrNotFound
	}
	return x, err
}

func (c *Costs) check(ctx context.Context, owner string, x *Cost) error {
	if err := trim(limit{"supplier", &x.Supplier, 200}, limit{"number", &x.Number, 60}, limit{"note", &x.Note, 1000}, limit{"file", &x.File, 500}); err != nil {
		return err
	}
	if err := c.sum(ctx, owner, x.For, x.Amount, x.Tax); err != nil {
		return err
	}
	x.Date = cmp.Or(x.Date, c.Today())
	switch {
	case !isDay(x.Date):
		return invalid("date", "choose a date")
	case x.Date > c.Today():
		return invalid("date", "choose today or an earlier day")
	case x.Due != "" && !isDay(x.Due):
		return invalid("due", "choose a date")
	case x.Due != "" && x.Due < x.Date:
		return invalid("due", "choose a day after the bill's own date")
	}
	return c.who(ctx, owner, &x.SupplierID, &x.Supplier)
}

func (c *Costs) sum(ctx context.Context, owner, what string, amount, tax int64) error {
	list, err := c.Categories(ctx, owner)
	switch {
	case err != nil:
		return err
	case amount <= 0 || amount > maxAmount:
		return invalid("amount", "type how much it was")
	case tax < 0 || tax >= amount:
		return invalid("tax", "the tax is a part of the amount")
	case !has(list, what):
		return invalid("for", "choose what it was for")
	}
	return nil
}

// twice says when a supplier's bill is there already.
func (c *Costs) twice(ctx context.Context, owner string, x *Cost) error {
	if x.Number == "" || x.Supplier == "" {
		return nil
	}
	list, err := c.Costs(ctx, owner)
	for _, o := range list {
		if o.ID != x.ID && o.Decision != "no" && strings.EqualFold(o.Number, x.Number) && strings.EqualFold(o.Supplier, x.Supplier) {
			return invalid("number", "bill "+x.Number+" from "+x.Supplier+" is written down already")
		}
	}
	return err
}

// Save writes a cost down (without ID) or changes one. paid says that a new
// one is paid already, and how; its Amount 0 is all of it.
func (c *Costs) Save(ctx context.Context, owner string, x Cost, paid *Payment) (*Cost, error) {
	if err := c.check(ctx, owner, &x); err != nil {
		return nil, err
	}
	if x.ID != "" {
		return c.edit(ctx, owner, x, nil)
	}
	if err := c.twice(ctx, owner, &x); err != nil {
		return nil, err
	}
	var err error
	if x.Currency, err = c.o.Currency(ctx, owner); err != nil {
		return nil, err
	}
	x.ID, x.CreatedAt, x.Rev, x.version = newID(), c.o.Now(), 1, 0
	x.ClaimBy, x.Decision, x.Payments, x.RepeatID, x.Deleted = nil, "", nil, "", false
	if paid != nil {
		if paid.Date == "" {
			paid.Date = x.Date
		}
		if err := c.pay(ctx, owner, &x, *paid); err != nil {
			return nil, err
		}
	}
	return &x, c.store(ctx, owner, &x)
}

// edit takes over what a form can change. mine is the employee who may change
// only a claim of theirs.
func (c *Costs) edit(ctx context.Context, owner string, x Cost, mine *Person) (*Cost, error) {
	if err := c.twice(ctx, owner, &x); err != nil {
		return nil, err
	}
	return c.change(ctx, owner, x.ID, func(old *Cost) error {
		if err := waiting(old, mine); err != nil {
			return err
		}
		before := *old
		old.Supplier, old.SupplierID, old.For, old.Amount, old.Tax = x.Supplier, x.SupplierID, x.For, x.Amount, x.Tax
		old.Date, old.Due, old.Number, old.Note, old.File = x.Date, x.Due, x.Number, x.Note, x.File
		if before.Amount != old.Amount {
			// paid at once and typed wrong: the payment was as wrong. With
			// tax kept back only they know how much of it was tax.
			if i := slices.IndexFunc(old.Payments, func(p Payment) bool { return !p.Undone }); i >= 0 && old.Payments[i].Amount == before.Amount && old.Payments[i].Held == 0 {
				again := old.Payments[i]
				again.ID, again.Amount = newID(), old.Amount
				old.Payments = slices.Clone(old.Payments)
				old.Payments[i].Undone = true
				old.Payments = append(old.Payments, again)
			}
			if old.Left() < 0 {
				return invalid("amount", "more than that is paid already. Take a payment back first")
			}
		}
		if before.Supplier != old.Supplier || before.For != old.For || before.Amount != old.Amount || before.Tax != old.Tax ||
			before.Date != old.Date || before.Number != old.Number {
			old.Rev++
		}
		return nil
	})
}

// waiting says when an employee can't change a cost: it isn't their claim, or
// it is decided on. mine nil may always.
func waiting(x *Cost, mine *Person) error {
	if mine == nil {
		return nil
	}
	if x.ClaimBy == nil || x.ClaimBy.ID != mine.ID {
		return ErrNotFound
	}
	if x.Decision != "" {
		return invalid("amount", "this is decided already, so it can't change")
	}
	return nil
}

// change reads, changes and saves a cost, again when someone else was faster,
// and brings the books up to date.
func (c *Costs) change(ctx context.Context, owner, id string, fn func(*Cost) error) (*Cost, error) {
	for range 5 {
		x, err := c.Cost(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		if err = fn(x); err != nil {
			return nil, err
		}
		if err = c.store(ctx, owner, x); !errors.Is(err, ErrConflict) {
			return x, err
		}
	}
	return nil, ErrConflict
}

// Delete removes a cost and its payments, also from the books.
func (c *Costs) Delete(ctx context.Context, owner, id string) error {
	_, err := c.change(ctx, owner, id, func(x *Cost) error { x.Deleted = true; return nil })
	return err
}

// ---- payments ------------------------------------------------------------------

func (c *Costs) pay(ctx context.Context, owner string, x *Cost, p Payment) error {
	if err := trim(limit{"reference", &p.Reference, 100}); err != nil {
		return err
	}
	if p.Amount == 0 {
		p.Amount = x.Left()
	}
	p.ID, p.Undone, p.Date = newID(), false, cmp.Or(p.Date, c.Today())
	list, err := c.MoneyAccounts(ctx, owner)
	switch {
	case err != nil:
		return err
	case !x.open():
		return invalid("amount", "say yes to the claim first")
	case x.Left() <= 0:
		return invalid("amount", "it is paid already")
	case p.Amount < 0:
		return invalid("amount", "type how much was paid")
	case p.Amount > x.Left():
		return invalid("amount", "that is more than there is to pay")
	case p.Held < 0 || p.Held >= p.Amount:
		return invalid("held", "the tax is a part of the payment")
	case p.Held > 0 && !c.KeepsTax(ctx, owner):
		return invalid("held", "your accounting has no account for tax you keep back")
	case !isDay(p.Date) || p.Date > c.Today():
		return invalid("date", "choose today or an earlier day")
	case !has(list, p.Money):
		return invalid("money", "choose where the money came from")
	case len(x.Payments) >= maxPayments:
		return invalid("amount", "it has too many payments")
	}
	x.Payments = append(slices.Clone(x.Payments), p)
	return nil
}

// KeepsTax says whether a Payment of this owner may have Held: their books
// have the account for it.
func (c *Costs) KeepsTax(ctx context.Context, owner string) bool {
	list, err := c.o.Books.Accounts(c.o.Scope(ctx, owner))
	return err == nil && slices.ContainsFunc(list, func(a books.Account) bool { return a.Code == taxes.KeptAccount })
}

// Pay writes down a payment, all of what is left or a part.
func (c *Costs) Pay(ctx context.Context, owner, id string, p Payment) (*Cost, error) {
	return c.change(ctx, owner, id, func(x *Cost) error { return c.pay(ctx, owner, x, p) })
}

// UndoPayment takes the last payment back.
func (c *Costs) UndoPayment(ctx context.Context, owner, id string) (*Cost, error) {
	return c.change(ctx, owner, id, func(x *Cost) error {
		x.Payments = slices.Clone(x.Payments)
		for i := len(x.Payments) - 1; i >= 0; i-- {
			if !x.Payments[i].Undone {
				x.Payments[i].Undone = true
				return nil
			}
		}
		return invalid("amount", "there is no payment to take back")
	})
}

// ---- claims --------------------------------------------------------------------

// Claims are what one of the owner's people claimed, newest first.
func (c *Costs) Claims(ctx context.Context, owner, person string) ([]*Cost, error) {
	list, err := c.Costs(ctx, owner)
	return slices.DeleteFunc(list, func(x *Cost) bool { return person == "" || x.ClaimBy == nil || x.ClaimBy.ID != person }), err
}

// Claim writes down what an employee paid for the business (without ID), or
// changes a claim of theirs nobody decided on. It is in the books when it is
// approved.
func (c *Costs) Claim(ctx context.Context, owner string, who Person, x Cost) (*Cost, error) {
	if who.ID == "" {
		return nil, ErrNotFound
	}
	x.Due = ""
	if err := c.check(ctx, owner, &x); err != nil {
		return nil, err
	}
	if x.ID != "" {
		return c.edit(ctx, owner, x, &who)
	}
	if err := c.twice(ctx, owner, &x); err != nil {
		return nil, err
	}
	var err error
	if x.Currency, err = c.o.Currency(ctx, owner); err != nil {
		return nil, err
	}
	x.ID, x.CreatedAt, x.Rev, x.version = newID(), c.o.Now(), 1, 0
	x.ClaimBy, x.By, x.Decision, x.Payments, x.RepeatID, x.Deleted = &who, who.Name, "", nil, "", false
	return &x, c.store(ctx, owner, &x)
}

// DeleteClaim takes back a claim of theirs nobody decided on.
func (c *Costs) DeleteClaim(ctx context.Context, owner, person, id string) error {
	_, err := c.change(ctx, owner, id, func(x *Cost) error {
		if err := waiting(x, &Person{ID: person}); err != nil {
			return err
		}
		x.Deleted = true
		return nil
	})
	return err
}

// Approve accepts a claim: the business owes it to the employee now.
func (c *Costs) Approve(ctx context.Context, owner, id, by string) (*Cost, error) {
	return c.decide(ctx, owner, id, "yes", by, "")
}

// Decline says that a claim isn't paid back, and why.
func (c *Costs) Decline(ctx context.Context, owner, id, by, reason string) (*Cost, error) {
	if err := trim(limit{"reason", &reason, 300}); err != nil {
		return nil, err
	}
	if reason == "" {
		return nil, invalid("reason", "say why, so that they know")
	}
	return c.decide(ctx, owner, id, "no", by, reason)
}

func (c *Costs) decide(ctx context.Context, owner, id, what, by, reason string) (*Cost, error) {
	return c.change(ctx, owner, id, func(x *Cost) error {
		if x.ClaimBy == nil {
			return invalid("reason", "nobody claimed this")
		}
		if x.Decision != "" {
			return invalid("reason", "this is decided already")
		}
		x.Decision, x.DecidedBy, x.DecidedAt, x.Reason = what, by, c.o.Now(), reason
		return nil
	})
}

// ---- repeating costs ------------------------------------------------------------

// Repeats are the owner's repeating costs, the next ones first.
func (c *Costs) Repeats(ctx context.Context, owner string) ([]*Repeat, error) {
	list, err := load(ctx, c, owner, kindRepeat, (*Repeat).ver)
	slices.SortFunc(list, func(a, b *Repeat) int {
		if a.Over() != b.Over() {
			if b.Over() {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(a.Next, b.Next), strings.Compare(a.ID, b.ID))
	})
	return list, err
}

// Repeat is one of them.
func (c *Costs) Repeat(ctx context.Context, owner, id string) (*Repeat, error) {
	return one(ctx, c, owner, kindRepeat, id, (*Repeat).ver)
}

// SaveRepeat adds a repeating cost (without ID) or changes one.
func (c *Costs) SaveRepeat(ctx context.Context, owner string, r Repeat) (*Repeat, error) {
	if err := trim(limit{"supplier", &r.Supplier, 200}, limit{"note", &r.Note, 1000}); err != nil {
		return nil, err
	}
	if err := c.sum(ctx, owner, r.For, r.Amount, r.Tax); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains([]int{1, 2, 3, 6, 12}, r.Months):
		return nil, invalid("months", "choose how often")
	case r.Days < 0 || r.Days > 365:
		return nil, invalid("days", "between 0 and 365 days")
	case !isDay(r.Next):
		return nil, invalid("next", "choose a date")
	case r.Last != "" && (!isDay(r.Last) || r.Last < r.Next):
		return nil, invalid("last", "choose a day after the next one, or leave it empty")
	}
	if err := c.who(ctx, owner, &r.SupplierID, &r.Supplier); err != nil {
		return nil, err
	}
	old := &Repeat{}
	var err error
	if r.ID == "" {
		if r.Currency, err = c.o.Currency(ctx, owner); err != nil {
			return nil, err
		}
		r.ID, r.Made, r.version = newID(), 0, 0
	} else {
		if old, err = c.Repeat(ctx, owner, r.ID); err != nil {
			return nil, err
		}
		r.Currency, r.Start, r.Made, r.version, r.By = old.Currency, old.Start, old.Made, old.version, cmp.Or(old.By, r.By)
	}
	if r.Next != old.Next {
		if r.Next < c.Today() {
			return nil, invalid("next", "choose today or a later day")
		}
		r.Start = r.Next
	}
	return &r, c.put(ctx, owner, kindRepeat, r.ID, &r.version, r)
}

// StopRepeat stops one or starts it again. What was missed while it was
// stopped is not written.
func (c *Costs) StopRepeat(ctx context.Context, owner, id string, off bool) (*Repeat, error) {
	r, err := c.Repeat(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	for r.Off && !off && r.Next < c.Today() {
		if r.Next, err = after(r.Start, r.Next, r.Months); err != nil {
			return nil, err
		}
	}
	r.Off = off
	return r, c.put(ctx, owner, kindRepeat, id, &r.version, r)
}

// DeleteRepeat stops and removes it. What it wrote stays.
func (c *Costs) DeleteRepeat(ctx context.Context, owner, id string) error {
	r, err := c.Repeat(ctx, owner, id)
	if err != nil {
		return err
	}
	return c.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindRepeat, ID: id, Version: r.version})
}

// after is the day months later than day, on the day of the month of start or
// the month's last.
func after(start, day string, months int) (string, error) {
	from, err := time.Parse(dayLayout, start)
	if err != nil {
		return "", err
	}
	at, err := time.Parse(dayLayout, day)
	if err != nil {
		return "", err
	}
	first := time.Date(at.Year(), at.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(from.Day(), last)-1).Format(dayLayout), nil
}

// Run writes the owner's repeating costs whose day has come and returns them,
// and brings the books up to date where something went wrong before. Call it
// every hour or so.
func (c *Costs) Run(ctx context.Context, owner string) ([]*Cost, error) {
	errs := []error{c.catchUp(ctx, owner)}
	list, err := c.Repeats(ctx, owner)
	errs = append(errs, err)
	var out []*Cost
	for _, r := range list {
		for range 24 {
			if r.Over() || r.Next > c.Today() {
				break
			}
			x, made, err := c.write(ctx, owner, r)
			if err == nil {
				r.Next, err = after(r.Start, r.Next, r.Months)
			}
			if err == nil {
				r.Made++
				err = c.put(ctx, owner, kindRepeat, r.ID, &r.version, r)
			}
			if err != nil {
				if !errors.Is(err, ErrConflict) { // someone changed it: next time
					errs = append(errs, fmt.Errorf("costs: repeating cost %s: %w", r.ID, err))
				}
				break
			}
			if made {
				out = append(out, x)
			}
		}
	}
	return out, errors.Join(errs...)
}

// write makes the cost of a repeat's next day, once.
func (c *Costs) write(ctx context.Context, owner string, r *Repeat) (x *Cost, made bool, err error) {
	id := r.ID + "-" + r.Next
	if x, err = one(ctx, c, owner, kindCost, id, (*Cost).ver); err == nil || !errors.Is(err, ErrNotFound) {
		return x, false, err
	}
	at, err := time.Parse(dayLayout, r.Next)
	if err != nil {
		return nil, false, err
	}
	x = &Cost{ID: id, Supplier: r.Supplier, SupplierID: r.SupplierID, For: r.For, Amount: r.Amount, Tax: r.Tax, Currency: r.Currency, Date: r.Next,
		Due: at.AddDate(0, 0, r.Days).Format(dayLayout), Note: r.Note, By: r.By, RepeatID: r.ID, CreatedAt: c.o.Now(), Rev: 1}
	return x, true, c.store(ctx, owner, x)
}

// ---- summary ---------------------------------------------------------------------

// Summary is what an owner has to pay.
type Summary struct {
	Currency string
	// Owed is all of it, Late what should have been paid by now, Soon what
	// falls due in the next 7 days (or has no day). They count Bills.
	Owed, Late, Soon                int64
	OwedBills, LateBills, SoonBills int
	// Waiting are the claims to decide on.
	Waiting int
	// Next are the bills to pay, the most urgent first.
	Next []*Cost
}

// Summary adds up what there is to pay.
func (c *Costs) Summary(ctx context.Context, owner string) (*Summary, error) {
	list, err := c.Costs(ctx, owner)
	if err != nil {
		return nil, err
	}
	s := &Summary{}
	if s.Currency, err = c.o.Currency(ctx, owner); err != nil {
		return nil, err
	}
	week := c.o.Now().In(c.o.Location).AddDate(0, 0, 7).Format(dayLayout)
	for _, x := range list {
		st, left := c.Status(x), x.Left()
		switch st {
		case Waiting:
			s.Waiting++
			continue
		case Late, Owed:
		default:
			continue
		}
		s.Next = append(s.Next, x)
		if x.Currency != s.Currency {
			continue // the workspace changed its currency since
		}
		s.Owed, s.OwedBills = s.Owed+left, s.OwedBills+1
		if st == Late {
			s.Late, s.LateBills = s.Late+left, s.LateBills+1
		} else if x.Due <= week {
			s.Soon, s.SoonBills = s.Soon+left, s.SoonBills+1
		}
	}
	slices.SortStableFunc(s.Next, func(a, b *Cost) int { return strings.Compare(cmp.Or(a.Due, a.Date), cmp.Or(b.Due, b.Date)) })
	return s, nil
}
