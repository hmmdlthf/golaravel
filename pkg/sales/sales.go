// Package sales is the quotes and invoices a small business writes for its
// own work and goods: setup, training, a printer, a visit, support by the
// year. It keeps a price list, turns an accepted quote into an invoice, says
// who still owes what, writes the invoices that come back every month or
// year, and records everything in the business's books (pkg/books).
//
//	s, err := sales.New(sales.Options{Store: store, Invoices: inv, Books: b, Business: businessOf, Currency: currencyOf})
//	q, err := s.SaveQuote(ctx, owner, sales.Quote{Paper: sales.Paper{Customer: sales.Customer{Name: "Lanka Hardware"},
//		Lines: []sales.Line{{Name: "Setup and training", Quantity: 1, Price: 15_000_00}}}})
//	q, err = s.Answer(ctx, owner, q.ID, true, "Nimal", "")       // the customer said yes
//	inv, err := s.Bill(ctx, owner, q.ID, "Kamal")                // a draft invoice
//	inv, err = s.Issue(ctx, owner, inv.ID)                       // numbered, and in the books
//	inv, err = s.Pay(ctx, owner, inv.ID, sales.Payment{Amount: inv.AmountDue, Money: books.Bank})
//
// An owner is whose papers they are, usually a tenant id; every call is
// limited to one. Amounts are integers in the currency's minor unit.
package sales

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/records"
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

func (e *FieldError) Error() string { return "sales: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Store keeps the price list, quotes, repeating invoices and settings.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// sales_records.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"sales_records")
}

const (
	dayLayout = "2006-01-02"
	maxLines  = 40
	maxAmount = 1_000_000_000_000_00
)

// Item is something on the price list.
type Item struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Price int64  `json:"price"`
	// About is written for the owner's own people.
	About string `json:"about,omitempty"`

	version int64
}

// Customer is who a paper is for.
type Customer struct {
	// ID is the app's own id for them, such as a tenant or a lead. Optional.
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Phone   string `json:"phone,omitempty"`
	Email   string `json:"email,omitempty"`
	Address string `json:"address,omitempty"`
	TaxID   string `json:"tax_id,omitempty"`
}

// Line is one line of a paper.
type Line struct {
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Price    int64  `json:"price"` // of one
}

// Paper is what a quote, an invoice and a repeating invoice have in common.
type Paper struct {
	Customer Customer `json:"customer"`
	Lines    []Line   `json:"lines"`
	// Discount is taken off the sum of the lines, before tax.
	Discount int64 `json:"discount,omitempty"`
	// Taxed adds the tax of the Settings.
	Taxed bool   `json:"taxed,omitempty"`
	Note  string `json:"note,omitempty"`
	// Days are how long the customer has to pay (nil: as the Settings say).
	Days *int `json:"days,omitempty"`
	// By is who wrote it, by name.
	By string `json:"by,omitempty"`
}

// Status is how far a quote has got.
type Status string

const (
	Draft    Status = "draft"
	Sent     Status = "sent"
	Accepted Status = "accepted"
	Declined Status = "declined"
	Billed   Status = "billed" // there is an invoice for it
)

// Quote is an offer in writing.
type Quote struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Paper
	Currency string `json:"currency"`
	Status   Status `json:"status"`
	// Until is the last day the offer stands (2006-01-02).
	Until string `json:"until"`
	// Plus is what comes on top and is billed elsewhere, such as "Pro plan,
	// LKR 4,900.00 a month".
	Plus string `json:"plus,omitempty"`
	// Tax is the tax when it was written.
	Tax       *invoice.Tax `json:"tax,omitempty"`
	SentAt    time.Time    `json:"sent_at,omitzero"`
	Answered  time.Time    `json:"answered,omitzero"`
	AnswerBy  string       `json:"answer_by,omitempty"`
	Reason    string       `json:"reason,omitempty"`
	InvoiceID string       `json:"invoice_id,omitempty"`
	CreatedAt time.Time    `json:"created_at"`

	// Sums are what it comes to. Lines, Subtotal, Taxes and Total are set.
	Sums *invoice.Invoice `json:"-"`

	version int64
}

// Repeat writes the same invoice again and again.
type Repeat struct {
	ID string `json:"id"`
	Paper
	Currency string `json:"currency"`
	// Months between two invoices: 1, 3, 12.
	Months int `json:"months"`
	// Next is the day of the next one, Last the last day it may be (empty:
	// until it is stopped).
	Next string `json:"next"`
	Last string `json:"last,omitempty"`
	Off  bool   `json:"off,omitempty"`
	// Start is the first Next, which says the day of the month.
	Start string `json:"start"`
	Made  int    `json:"made,omitempty"`

	Total int64 `json:"-"`

	version int64
}

// Over reports whether no invoice follows any more.
func (r *Repeat) Over() bool { return r.Off || r.Last != "" && r.Next > r.Last }

// Settings are what an owner's papers have in common.
type Settings struct {
	QuotePrefix   string `json:"quote_prefix"`
	InvoicePrefix string `json:"invoice_prefix"`
	QuoteDays     int    `json:"quote_days"` // how long a quote stands
	PayDays       int    `json:"pay_days"`   // how long customers have to pay
	// PayTo is printed on invoices: the bank account.
	PayTo string `json:"pay_to,omitempty"`
	Terms string `json:"terms,omitempty"` // printed on quotes
	// TaxName and TaxRate (basis points, 1800 is 18%) are added to papers
	// that are Taxed. 0: the owner charges no tax.
	TaxName string `json:"tax_name,omitempty"`
	TaxRate int    `json:"tax_rate,omitempty"`

	version int64
}

func (s Settings) tax() *invoice.Tax {
	if s.TaxRate == 0 {
		return nil
	}
	return &invoice.Tax{Name: cmp.Or(s.TaxName, "Tax"), Rate: s.TaxRate}
}

// Payment is money a customer paid.
type Payment struct {
	Amount    int64
	Date      string // 2006-01-02; empty: today
	Money     string // the books' account it went to
	Reference string
	// Held is the part of Amount the customer kept back as tax and pays to the
	// tax office for the owner (taxes.HeldAccount). The rest went to Money.
	Held int64
}

// Options configure Sales. Store, Invoices, Business and Currency are
// required.
type Options struct {
	Store Store
	// Invoices keeps the invoices. It needs Tenancy, and tables of its own
	// when the app has other invoices.
	Invoices *invoice.Manager
	// Books records invoices and payments. nil: nothing is recorded.
	Books *books.Books
	// Scope is the context of an owner's books (default books.ForTenant).
	Scope func(ctx context.Context, owner string) context.Context
	// Business is who writes the papers.
	Business func(ctx context.Context, owner string) (brandkit.Business, error)
	// Currency is the one the owner writes papers in.
	Currency func(ctx context.Context, owner string) (string, error)
	// Location is where days start (default UTC) and Now the time.
	Location *time.Location
	Now      func() time.Time
}

// Sales are the papers of all owners.
type Sales struct{ o Options }

// New checks the options.
func New(o Options) (*Sales, error) {
	if o.Store == nil || o.Invoices == nil || o.Business == nil || o.Currency == nil {
		return nil, errors.New("sales: Store, Invoices, Business and Currency are required")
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
	return &Sales{o}, nil
}

// Today is the day it is where the owners are.
func (s *Sales) Today() string { return s.o.Now().In(s.o.Location).Format(dayLayout) }

// Day is a time as a day there.
func (s *Sales) Day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(s.o.Location).Format(dayLayout)
}

func (s *Sales) in(days int) string {
	return s.o.Now().In(s.o.Location).AddDate(0, 0, days).Format(dayLayout)
}

// Currency is the owner's.
func (s *Sales) Currency(ctx context.Context, owner string) (string, error) {
	return s.o.Currency(ctx, owner)
}

const (
	kindItem     = "item"
	kindQuote    = "quote"
	kindRepeat   = "repeat"
	kindSettings = "settings"
	kindCounter  = "counter"
	kindUnbooked = "unbooked" // invoices whose books may be behind
)

func newID() string { return strings.ToLower(rand.Text()) }

func read[T any](r records.Record, version func(*T) *int64) (T, error) {
	var v T
	if err := json.Unmarshal(r.Body, &v); err != nil {
		return v, fmt.Errorf("sales: %s %s: %w", r.Kind, r.ID, err)
	}
	*version(&v) = r.Version
	return v, nil
}

func load[T any](ctx context.Context, s *Sales, owner, kind string, version func(*T) *int64) ([]T, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := s.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(list))
	for i, r := range list {
		if out[i], err = read(r, version); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func one[T any](ctx context.Context, s *Sales, owner, kind, id string, version func(*T) *int64) (T, error) {
	var none T
	if owner == "" || id == "" {
		return none, ErrNotFound
	}
	r, err := s.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return none, err
	}
	return read(r, version)
}

func (s *Sales) put(ctx context.Context, owner, kind, id string, version *int64, v any) error {
	if owner == "" {
		return ErrNotFound
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = s.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err == nil {
		*version++
	}
	return err
}

func (s *Sales) remove(ctx context.Context, owner, kind, id string, version int64) error {
	return s.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: version})
}

func (x *Item) ver() *int64     { return &x.version }
func (x *Quote) ver() *int64    { return &x.version }
func (x *Repeat) ver() *int64   { return &x.version }
func (x *Settings) ver() *int64 { return &x.version }

// ---- settings ---------------------------------------------------------------

// Settings are the owner's, or the usual ones.
func (s *Sales) Settings(ctx context.Context, owner string) (Settings, error) {
	set, err := one(ctx, s, owner, kindSettings, kindSettings, (*Settings).ver)
	if errors.Is(err, ErrNotFound) && owner != "" {
		return Settings{QuotePrefix: "Q-", InvoicePrefix: "INV-", QuoteDays: 14, PayDays: 7}, nil
	}
	return set, err
}

// SaveSettings changes them for papers written from now on.
func (s *Sales) SaveSettings(ctx context.Context, owner string, set Settings) error {
	old, err := s.Settings(ctx, owner)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		v    *string
		most int
	}{{"quote_prefix", &set.QuotePrefix, 12}, {"invoice_prefix", &set.InvoicePrefix, 12}, {"tax_name", &set.TaxName, 20},
		{"pay_to", &set.PayTo, 400}, {"terms", &set.Terms, 1000}} {
		if *f.v = strings.TrimSpace(*f.v); len([]rune(*f.v)) > f.most {
			return invalid(f.name, fmt.Sprintf("use no more than %d letters", f.most))
		}
	}
	switch {
	case set.QuotePrefix == "":
		return invalid("quote_prefix", "type what the numbers start with, such as Q-")
	case set.InvoicePrefix == "" || set.InvoicePrefix == creditPrefix:
		return invalid("invoice_prefix", "type what the numbers start with, such as INV-")
	case set.QuoteDays < 1 || set.QuoteDays > 365:
		return invalid("quote_days", "between 1 and 365 days")
	case set.PayDays < 0 || set.PayDays > 365:
		return invalid("pay_days", "between 0 and 365 days")
	case set.TaxRate < 0 || set.TaxRate > 100_00:
		return invalid("tax_rate", "between 0 and 100 percent")
	}
	set.version = old.version
	return s.put(ctx, owner, kindSettings, kindSettings, &set.version, set)
}

// ---- price list -------------------------------------------------------------

// Items are the owner's price list, by name.
func (s *Sales) Items(ctx context.Context, owner string) ([]Item, error) {
	list, err := load(ctx, s, owner, kindItem, (*Item).ver)
	slices.SortFunc(list, func(a, b Item) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return list, err
}

// Item is one of them.
func (s *Sales) Item(ctx context.Context, owner, id string) (*Item, error) {
	it, err := one(ctx, s, owner, kindItem, id, (*Item).ver)
	return &it, err
}

// SaveItem adds an item (without ID) or changes one.
func (s *Sales) SaveItem(ctx context.Context, owner string, it Item) (*Item, error) {
	it.Name, it.About = strings.TrimSpace(it.Name), strings.TrimSpace(it.About)
	if it.Name == "" || len([]rune(it.Name)) > 200 {
		return nil, invalid("name", "type a name of up to 200 letters")
	}
	if it.Price < 0 || it.Price > maxAmount {
		return nil, invalid("price", "type a price")
	}
	if it.ID == "" {
		it.ID, it.version = newID(), 0
	} else {
		old, err := s.Item(ctx, owner, it.ID)
		if err != nil {
			return nil, err
		}
		it.version = old.version
	}
	return &it, s.put(ctx, owner, kindItem, it.ID, &it.version, it)
}

// DeleteItem takes it off the list. Papers keep their lines.
func (s *Sales) DeleteItem(ctx context.Context, owner, id string) error {
	it, err := s.Item(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.remove(ctx, owner, kindItem, id, it.version)
}

// ---- papers -----------------------------------------------------------------

func (p *Paper) check() error {
	c := &p.Customer
	for _, f := range []struct {
		name string
		v    *string
		most int
	}{{"name", &c.Name, 200}, {"phone", &c.Phone, 40}, {"email", &c.Email, 200}, {"address", &c.Address, 400}, {"tax_id", &c.TaxID, 40},
		{"note", &p.Note, 1000}} {
		if *f.v = strings.TrimSpace(*f.v); len([]rune(*f.v)) > f.most {
			return invalid(f.name, fmt.Sprintf("use no more than %d letters", f.most))
		}
	}
	if c.Name == "" {
		return invalid("name", "type who it is for")
	}
	if c.Email != "" {
		if a, err := mail.ParseAddress(c.Email); err != nil || a.Address != c.Email {
			return invalid("email", "that is not an email address")
		}
	}
	if len(p.Lines) == 0 {
		return invalid("lines", "add at least one line")
	}
	if len(p.Lines) > maxLines {
		return invalid("lines", fmt.Sprintf("no more than %d lines fit", maxLines))
	}
	var sum int64
	for i := range p.Lines {
		l := &p.Lines[i]
		l.Name = strings.TrimSpace(l.Name)
		if l.Quantity == 0 {
			l.Quantity = 1
		}
		at := fmt.Sprintf("line %d: ", i+1)
		switch {
		case l.Name == "" || len([]rune(l.Name)) > 200:
			return invalid("lines", at+"say what it is, in up to 200 letters")
		case l.Quantity < 1 || l.Quantity > 100_000:
			return invalid("lines", at+"the quantity is a whole number from 1")
		case l.Price < 0 || l.Price > maxAmount/l.Quantity:
			return invalid("lines", at+"type a price")
		}
		sum += l.Quantity * l.Price
	}
	if sum > maxAmount {
		return invalid("lines", "that is too much for one paper")
	}
	if p.Discount < 0 || p.Discount > sum {
		return invalid("discount", "it can't be more than the lines come to")
	}
	if p.Days != nil && (*p.Days < 0 || *p.Days > 365) {
		return invalid("days", "between 0 and 365 days")
	}
	return nil
}

// lines are the paper's as an invoice has them. The discount is shared out,
// so that the tax is on what is really paid.
func (p *Paper) lines(tax *invoice.Tax) []invoice.Line {
	if !p.Taxed {
		tax = nil
	}
	var sum int64
	for _, l := range p.Lines {
		sum += l.Quantity * l.Price
	}
	out := make([]invoice.Line, len(p.Lines))
	var before, given int64
	for i, l := range p.Lines {
		out[i] = invoice.Line{Description: l.Name, Quantity: l.Quantity, UnitAmount: l.Price, Tax: tax}
		if sum > 0 && p.Discount > 0 {
			before += l.Quantity * l.Price
			// of the whole up to here, so that nothing is lost in rounding
			upTo := int64(float64(p.Discount) * (float64(before) / float64(sum)))
			if before == sum {
				upTo = p.Discount
			}
			n := min(max(upTo-given, 0), l.Quantity*l.Price)
			out[i].Discount = n
			given += n
		}
	}
	for i := range out { // what rounding left over
		n := min(p.Discount-given, out[i].Quantity*out[i].UnitAmount-out[i].Discount)
		if n > 0 {
			out[i].Discount += n
			given += n
		}
	}
	return out
}

func sums(p *Paper, currency string, tax *invoice.Tax) (*invoice.Invoice, error) {
	inv := &invoice.Invoice{Currency: currency, Lines: p.lines(tax)}
	return inv, inv.Compute()
}

// next is the next number of a sequence.
func (s *Sales) next(ctx context.Context, owner, name string) (int64, error) {
	type counter struct {
		N       int64 `json:"n"`
		version int64
	}
	for range 20 {
		c, err := one(ctx, s, owner, kindCounter, name, func(c *counter) *int64 { return &c.version })
		if err != nil && !errors.Is(err, ErrNotFound) {
			return 0, err
		}
		c.N++
		if err = s.put(ctx, owner, kindCounter, name, &c.version, c); !errors.Is(err, ErrConflict) {
			return c.N, err
		}
	}
	return 0, ErrConflict
}

// ---- quotes -----------------------------------------------------------------

// Quotes are the owner's, newest first.
func (s *Sales) Quotes(ctx context.Context, owner string) ([]*Quote, error) {
	list, err := load(ctx, s, owner, kindQuote, (*Quote).ver)
	if err != nil {
		return nil, err
	}
	out := make([]*Quote, len(list))
	for i := range list {
		out[i] = &list[i]
		if out[i].Sums, err = sums(&out[i].Paper, out[i].Currency, out[i].Tax); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Quote) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(b.ID, a.ID))
	})
	return out, nil
}

// Quote is one of them.
func (s *Sales) Quote(ctx context.Context, owner, id string) (*Quote, error) {
	q, err := one(ctx, s, owner, kindQuote, id, (*Quote).ver)
	if err != nil {
		return nil, err
	}
	q.Sums, err = sums(&q.Paper, q.Currency, q.Tax)
	return &q, err
}

// Expired reports whether the quote's last day is over without an answer.
func (s *Sales) Expired(q *Quote) bool {
	return (q.Status == Draft || q.Status == Sent) && q.Until < s.Today()
}

// SaveQuote writes a quote (without ID) or changes one the customer hasn't
// answered. Currency, Tax, Number and Status are filled in.
func (s *Sales) SaveQuote(ctx context.Context, owner string, q Quote) (*Quote, error) {
	if err := q.check(); err != nil {
		return nil, err
	}
	if q.Plus = strings.TrimSpace(q.Plus); len([]rune(q.Plus)) > 200 {
		return nil, invalid("plus", "use no more than 200 letters")
	}
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	if q.Until == "" {
		q.Until = s.in(set.QuoteDays)
	} else if _, err := time.Parse(dayLayout, q.Until); err != nil {
		return nil, invalid("until", "choose a date")
	}
	if q.ID == "" {
		n := int64(0)
		if q.Currency, err = s.o.Currency(ctx, owner); err != nil {
			return nil, err
		}
		if n, err = s.next(ctx, owner, "quote"); err != nil {
			return nil, err
		}
		q.ID, q.Number, q.version = newID(), fmt.Sprintf("%s%05d", set.QuotePrefix, n), 0
		q.Status, q.CreatedAt, q.InvoiceID = Draft, s.o.Now(), ""
	} else {
		old, err := s.Quote(ctx, owner, q.ID)
		if err != nil {
			return nil, err
		}
		if old.Status != Draft && old.Status != Sent {
			return nil, invalid("name", "the customer has answered this quote. Write a new one")
		}
		n := *old
		n.Paper, n.Until, n.Plus = q.Paper, q.Until, q.Plus
		n.By = cmp.Or(old.By, q.By)
		q = n
	}
	q.Tax = nil
	if q.Taxed {
		q.Tax = set.tax()
	}
	q.Taxed = q.Tax != nil
	if q.Sums, err = sums(&q.Paper, q.Currency, q.Tax); err != nil {
		return nil, err
	}
	return &q, s.put(ctx, owner, kindQuote, q.ID, &q.version, q)
}

// change reads, changes and saves a quote, again when someone else was
// faster.
func (s *Sales) change(ctx context.Context, owner, id string, fn func(*Quote) error) (*Quote, error) {
	for range 5 {
		q, err := s.Quote(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		if err = fn(q); err != nil {
			return q, err
		}
		if err = s.put(ctx, owner, kindQuote, id, &q.version, q); !errors.Is(err, ErrConflict) {
			return q, err
		}
	}
	return nil, ErrConflict
}

// QuoteSent says the customer has it.
func (s *Sales) QuoteSent(ctx context.Context, owner, id string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote) error {
		if q.Status == Draft {
			q.Status = Sent
		}
		q.SentAt = s.o.Now()
		return nil
	})
}

// ErrAnswered is returned for a second answer to a quote, and ErrExpired for
// a yes after its last day.
var (
	ErrAnswered = errors.New("sales: the quote is answered already")
	ErrExpired  = errors.New("sales: the quote is no longer valid")
)

// Answer records what the customer said. by is who said it, reason why not.
func (s *Sales) Answer(ctx context.Context, owner, id string, yes bool, by, reason string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote) error {
		if q.Status != Draft && q.Status != Sent {
			return ErrAnswered
		}
		if yes && s.Expired(q) {
			return ErrExpired
		}
		q.Status = Declined
		if yes {
			q.Status = Accepted
		}
		q.Answered, q.AnswerBy, q.Reason = s.o.Now(), short(by, 100), short(reason, 500)
		return nil
	})
}

func short(t string, most int) string {
	r := []rune(strings.TrimSpace(t))
	return string(r[:min(len(r), most)])
}

// Reopen takes an answer back, such as one typed by mistake.
func (s *Sales) Reopen(ctx context.Context, owner, id string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote) error {
		if q.Status != Accepted && q.Status != Declined {
			return invalid("name", "there is no answer to take back")
		}
		q.Status, q.Answered, q.AnswerBy, q.Reason = Sent, time.Time{}, "", ""
		return nil
	})
}

// DeleteQuote removes one that isn't billed.
func (s *Sales) DeleteQuote(ctx context.Context, owner, id string) error {
	q, err := s.Quote(ctx, owner, id)
	if err != nil {
		return err
	}
	if q.Status == Billed {
		return invalid("name", "there is an invoice for this quote, so it stays")
	}
	return s.remove(ctx, owner, kindQuote, id, q.version)
}

// Bill writes a draft invoice with what the quote says, once.
func (s *Sales) Bill(ctx context.Context, owner, id, by string) (*invoice.Invoice, error) {
	q, err := s.Quote(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if q.Status == Billed {
		inv, err := s.Invoice(ctx, owner, q.InvoiceID)
		if err == nil && inv.Status != invoice.Void {
			return nil, invalid("name", "there is an invoice for this quote already")
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	p := q.Paper
	p.By = by
	// numbered by what it is for, so that two clicks make one invoice
	inv, err := s.draft(ctx, owner, "inv_"+q.ID+fmt.Sprintf("_%d", q.version), p, q.Tax, "quote:"+q.ID, q.Number)
	if err != nil {
		return nil, err
	}
	_, err = s.change(ctx, owner, id, func(q *Quote) error {
		if q.Answered.IsZero() {
			q.Answered = s.o.Now()
		}
		q.Status, q.InvoiceID = Billed, inv.ID
		return nil
	})
	return inv, err
}

// ---- repeating invoices -------------------------------------------------------

// Repeats are the owner's repeating invoices, the next ones first.
func (s *Sales) Repeats(ctx context.Context, owner string) ([]*Repeat, error) {
	list, err := load(ctx, s, owner, kindRepeat, (*Repeat).ver)
	if err != nil {
		return nil, err
	}
	out := make([]*Repeat, len(list))
	for i := range list {
		out[i] = &list[i]
		if err := s.total(ctx, owner, out[i]); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Repeat) int {
		if a.Over() != b.Over() {
			if b.Over() {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(a.Next, b.Next), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (s *Sales) total(ctx context.Context, owner string, r *Repeat) error {
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return err
	}
	sum, err := sums(&r.Paper, r.Currency, set.tax())
	r.Total = sum.Total
	return err
}

// Repeat is one of them.
func (s *Sales) Repeat(ctx context.Context, owner, id string) (*Repeat, error) {
	r, err := one(ctx, s, owner, kindRepeat, id, (*Repeat).ver)
	if err != nil {
		return nil, err
	}
	return &r, s.total(ctx, owner, &r)
}

// SaveRepeat adds a repeating invoice (without ID) or changes one.
func (s *Sales) SaveRepeat(ctx context.Context, owner string, r Repeat) (*Repeat, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	if !slices.Contains([]int{1, 2, 3, 6, 12}, r.Months) {
		return nil, invalid("months", "choose how often")
	}
	if _, err := time.Parse(dayLayout, r.Next); err != nil {
		return nil, invalid("next", "choose a date")
	}
	if r.Last != "" {
		if _, err := time.Parse(dayLayout, r.Last); err != nil || r.Last < r.Next {
			return nil, invalid("last", "choose a day after the next invoice, or leave it empty")
		}
	}
	var err error
	if r.ID == "" {
		if r.Next < s.Today() {
			return nil, invalid("next", "choose today or a later day")
		}
		if r.Currency, err = s.o.Currency(ctx, owner); err != nil {
			return nil, err
		}
		r.ID, r.Start, r.Made, r.version = newID(), r.Next, 0, 0
	} else {
		old, err := s.Repeat(ctx, owner, r.ID)
		if err != nil {
			return nil, err
		}
		r.Currency, r.Start, r.Made, r.version, r.By = old.Currency, old.Start, old.Made, old.version, cmp.Or(old.By, r.By)
		if r.Next != old.Next {
			if r.Next < s.Today() {
				return nil, invalid("next", "choose today or a later day")
			}
			r.Start = r.Next
		}
	}
	if err = s.total(ctx, owner, &r); err != nil {
		return nil, err
	}
	return &r, s.put(ctx, owner, kindRepeat, r.ID, &r.version, r)
}

// DeleteRepeat stops and removes it. Its invoices stay.
func (s *Sales) DeleteRepeat(ctx context.Context, owner, id string) error {
	r, err := s.Repeat(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.remove(ctx, owner, kindRepeat, id, r.version)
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

// Run writes the drafts of the owner's repeating invoices whose day has come
// and returns them, and brings the books up to date where something went
// wrong before. Call it every hour or so. When the app was off for long, each
// missed day gets its invoice.
func (s *Sales) Run(ctx context.Context, owner string) ([]*invoice.Invoice, error) {
	errs := []error{s.catchUp(ctx, owner)}
	list, err := s.Repeats(ctx, owner)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	var out []*invoice.Invoice
	for _, r := range list {
		for range 24 {
			if r.Over() || r.Next > s.Today() {
				break
			}
			inv, err := s.draft(ctx, owner, "inv_"+r.ID+"_"+r.Next, r.Paper, set.tax(), "repeat:"+r.ID, "")
			if err == nil {
				r.Next, err = after(r.Start, r.Next, r.Months)
			}
			if err == nil {
				r.Made++
				err = s.put(ctx, owner, kindRepeat, r.ID, &r.version, r)
			}
			if err != nil {
				if !errors.Is(err, ErrConflict) { // someone changed it: next time
					errs = append(errs, fmt.Errorf("sales: repeating invoice %s: %w", r.ID, err))
				}
				break
			}
			out = append(out, inv)
		}
	}
	return out, errors.Join(errs...)
}

// ---- helpers ------------------------------------------------------------------

func (s *Sales) logError(ctx context.Context, what, id string, err error) {
	slog.ErrorContext(ctx, "sales: "+what, "id", id, "error", err)
}
