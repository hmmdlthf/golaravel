// Package quotes is for things that have no price for everyone: a customer
// asks for a quotation, people write one, the ones who must approve it do
// (pkg/approval), and the customer accepts it, says no or asks for a change.
//
//	q, err := quotes.New(quotes.Options{Store: store, Maker: orders, Tell: mails})
//	x, err := q.Ask(ctx, owner, quotes.Request{Customer: quotes.Customer{Name: "Kade Mart", Email: "kade@example.com"},
//		Lines: []quotes.Line{{Item: "7", Name: "Website", Quantity: 1, List: 150_000_00}}, Message: "By March?"})
//	x.Lines[0].Price = 140_000_00
//	x, err = q.Save(ctx, owner, *x, kamal)        // written, the customer doesn't see it yet
//	x, err = q.Send(ctx, owner, x.ID, kamal)      // to the first approval, or to the customer
//	x, err = q.Approve(ctx, owner, x.ID, nimal, "") // the last approval sends it
//	x, err = q.Accept(ctx, owner, x.ID, "K. Perera") // makes the order (Maker)
//
// An owner is whose quotations they are, usually a tenant id; every call is
// limited to one. Amounts are integers in the currency's minor unit.
package quotes

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/approval"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

var (
	// ErrNotFound is returned for a quotation this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed it first.
	ErrConflict = records.ErrConflict
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "quotes: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Store keeps the quotations.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// quote_records. A db that runs in the app's transaction makes an order and
// its quotation change together, or not at all.
func NewSQLStore(db records.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"quote_records")
}

const (
	dayLayout    = "2006-01-02"
	kindQuote    = "quote"
	kindSettings = "settings"
	kindCounter  = "counter"
	maxAmount    = 1_000_000_000_000_00
	maxLines     = 100
	maxLog       = 200
	maxDays      = 365
)

// Customer is who asks. ID is the app's, when it knows them.
type Customer struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Company string `json:"company,omitempty"`
	Email   string `json:"email,omitempty"`
	Phone   string `json:"phone,omitempty"`
	// Lang is the language the customer reads ("" when nobody knows).
	Lang string `json:"lang,omitempty"`
}

// Line is one thing in a quotation. Item is the app's id of what is sold.
type Line struct {
	Item     string  `json:"item,omitempty"`
	Name     string  `json:"name"`
	Quantity float64 `json:"quantity"`
	Price    int64   `json:"price"` // of one, for this customer
	// List is the usual price of one, which the customer never sees. 0: it has
	// none.
	List int64 `json:"list,omitempty"`
	// Note is what the customer said about it, or what is included.
	Note string `json:"note,omitempty"`
	// Every is how many months one payment covers: 0 is paid once, 1 each
	// month, 12 each year.
	Every int `json:"every,omitempty"`
	// Optional is an extra that only counts when the customer picked it.
	Optional bool `json:"optional,omitempty"`
	Picked   bool `json:"picked,omitempty"`
	// Data is the app's, such as the choices that were picked.
	Data json.RawMessage `json:"data,omitempty"`
}

// Counts says the line is part of what the customer pays.
func (l Line) Counts() bool { return !l.Optional || l.Picked }

// Amount is what the line comes to.
func (l Line) Amount() int64 { return times(l.Quantity, l.Price) }

func times(quantity float64, price int64) int64 {
	return int64(math.Round(quantity * float64(price)))
}

// Extra is an amount next to the lines, such as a tax. Included is already in
// the prices of the lines, so it doesn't change the total.
type Extra struct {
	Name     string `json:"name"`
	Amount   int64  `json:"amount"`
	Included bool   `json:"included,omitempty"`
	// Every is for an amount on the lines paid every so many months.
	Every int `json:"every,omitempty"`
}

// Section is a text of the quotation, such as what is included or the
// terms. Body is Markdown.
type Section struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body"`
	// Below puts it under the prices.
	Below bool `json:"below,omitempty"`
}

// State is where a quotation stands.
type State string

const (
	Asked    State = "asked"    // the customer asked, nobody has written it
	Writing  State = "writing"  // being written
	Approval State = "approval" // waits for an approval
	Returned State = "returned" // an approver sent it back
	Sent     State = "sent"     // the customer has it
	Change   State = "change"   // the customer asked for a change
	Expired  State = "expired"  // sent, and not answered in time
	Accepted State = "accepted"
	Declined State = "declined" // by the customer
	Closed   State = "closed"   // by the owner
)

// States are all of them, in the order of the work.
var States = []State{Asked, Change, Returned, Writing, Approval, Sent, Accepted, Expired, Declined, Closed}

// Event is something that happened to a quotation.
type Event struct {
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"`
	Text string    `json:"text"`
}

// Made is what an accepted quotation became, such as an order.
type Made struct {
	Kind   string `json:"kind,omitempty"` // the app's
	ID     string `json:"id"`
	Number string `json:"number"`
	// Also is what else it became, such as a contract for what is paid every
	// month.
	Also []Made `json:"also,omitempty"`
}

// Quote is a request for a quotation, and what was written for it.
type Quote struct {
	ID       string   `json:"id"`
	Number   string   `json:"number"`
	Customer Customer `json:"customer"`
	// Request is what the customer asked for, as they sent it. Nil for a
	// quotation that people wrote without being asked.
	Request *Request `json:"request,omitempty"`
	// Data is the app's, such as the branch.
	Data json.RawMessage `json:"data,omitempty"`

	// Title says what it is for. Optional.
	Title    string    `json:"title,omitempty"`
	Sections []Section `json:"sections,omitempty"`
	// Head is the app's id of the letterhead ("": the usual one), and Placed
	// of the signatures and seals that are on it (Options.Sign).
	Head   string `json:"head,omitempty"`
	Placed string `json:"placed,omitempty"`

	Lines  []Line  `json:"lines"`
	Extras []Extra `json:"extras,omitempty"`
	// Note is what the customer reads with it, Private what only the owner's
	// people read.
	Note    string `json:"note,omitempty"`
	Private string `json:"private,omitempty"`
	// Until is the last day it can be accepted. Empty: so many days after it
	// is sent (Settings.Days).
	Until string `json:"until,omitempty"`

	Approval approval.Run `json:"approval"`
	// Offers counts how often it was sent.
	Offers int        `json:"offers,omitempty"`
	SentAt *time.Time `json:"sent_at,omitempty"`
	SentBy string     `json:"sent_by,omitempty"`
	// SeenAt is when the customer first opened what was sent last.
	SeenAt *time.Time `json:"seen_at,omitempty"`
	// Answer is what the customer wrote with a no or a change, and AnsweredBy
	// the name they typed.
	Answer     string     `json:"answer,omitempty"`
	AnsweredBy string     `json:"answered_by,omitempty"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	// Ink is the signature they drew with a yes, a PNG. Paper is the app's
	// path of a copy they signed by hand, and RecordedBy who kept it.
	Ink        []byte `json:"ink,omitempty"`
	Paper      string `json:"paper,omitempty"`
	RecordedBy string `json:"recorded_by,omitempty"`
	// Made is what it became, and Problem why that didn't work yet.
	Made    *Made  `json:"made,omitempty"`
	Problem string `json:"problem,omitempty"`

	Log       []Event   `json:"log,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Step State `json:"state"` // see State
	// auto says that Until came from the settings
	Auto    bool `json:"auto_until,omitempty"`
	version int64
}

// Request is what a customer asks for.
type Request struct {
	Customer Customer        `json:"-"`
	Lines    []Line          `json:"lines"`
	Message  string          `json:"message,omitempty"`
	At       time.Time       `json:"at"`
	Data     json.RawMessage `json:"-"` // Quote.Data
}

// State is where it stands on a day.
func (q *Quote) State(today string) State {
	if q.Step == Sent && q.Until != "" && q.Until < today {
		return Expired
	}
	return q.Step
}

// Open reports whether somebody still has to do something.
func (q *Quote) Open(today string) bool {
	return !slices.Contains([]State{Accepted, Declined, Closed, Expired}, q.State(today))
}

// Total is what the customer pays once. See TotalEvery for the rest.
func (q *Quote) Total() int64 { return q.TotalEvery(0) }

// Net is what the lines that are paid once come to.
func (q *Quote) Net() int64 { return q.NetEvery(0) }

// TotalEvery is what the customer pays every so many months, 0 for once.
func (q *Quote) TotalEvery(months int) int64 {
	n := q.NetEvery(months)
	for _, e := range q.Extras {
		if !e.Included && e.Every == months {
			n += e.Amount
		}
	}
	return n
}

// NetEvery is TotalEvery without the extras on top.
func (q *Quote) NetEvery(months int) int64 {
	var n int64
	for _, l := range q.Lines {
		if l.Counts() && l.Every == months {
			n += l.Amount()
		}
	}
	return n
}

// Periods are the Every of the lines that count, the shortest first. 0 is
// among them when something is paid once.
func (q *Quote) Periods() []int {
	var out []int
	for _, l := range q.Lines {
		if l.Counts() && !slices.Contains(out, l.Every) {
			out = append(out, l.Every)
		}
	}
	slices.Sort(out)
	return out
}

// Worth is what the quotation is about, for the limits of an approval: what
// is paid once and the first year of the rest, with every extra picked.
func (q *Quote) Worth() int64 {
	x := *q
	x.Lines = slices.Clone(q.Lines)
	n := int64(0)
	for i := range x.Lines {
		l := &x.Lines[i]
		if l.Optional && !l.Picked {
			n += l.Amount() * perYear(l.Every)
		}
	}
	for _, m := range x.Periods() {
		n += x.TotalEvery(m) * perYear(m)
	}
	return n
}

func perYear(months int) int64 {
	if months <= 0 {
		return 1
	}
	return int64(max(1, 12/months))
}

// Discount is how many percent the lines with a usual price are below it.
func (q *Quote) Discount() float64 {
	var usual, price int64
	for _, l := range q.Lines {
		if l.List > 0 {
			usual, price = usual+times(l.Quantity, l.List), price+l.Amount()
		}
	}
	if usual == 0 || price >= usual {
		return 0
	}
	return math.Round(float64(usual-price)/float64(usual)*10000) / 100
}

// Settings are an owner's.
type Settings struct {
	// Approval is who must approve a quotation before the customer gets it.
	Approval approval.Flow `json:"approval"`
	// Days a quotation can be accepted; 0: 30.
	Days int `json:"days,omitempty"`
	// Note is what a new quotation starts with, such as the payment terms.
	Note    string `json:"note,omitempty"`
	version int64
}

// What happened, for Options.Tell.
type What string

const (
	ToldAsked    What = "asked"    // a customer asks: tell the owner's people
	ToldApprove  What = "approve"  // tell those who can give Quote.Approval.Next()
	ToldReturned What = "returned" // tell who wrote it
	ToldSent     What = "sent"     // tell the customer
	ToldAccepted What = "accepted" // tell the owner's people, and thank the customer
	ToldDeclined What = "declined" // tell the owner's people
	ToldChange   What = "change"   // tell the owner's people
)

// Options are the parts of the app.
type Options struct {
	Store Store
	// Maker makes what an accepted quotation becomes, such as an order. Nil:
	// nothing.
	Maker func(ctx context.Context, owner string, q *Quote) (*Made, error)
	// Extras are the taxes of a quotation. Nil: none.
	Extras func(ctx context.Context, owner string, q *Quote) ([]Extra, error)
	// Tell is called after something happened that people want to know. Send
	// the messages when what was done is saved.
	Tell func(ctx context.Context, owner string, what What, q *Quote)
	// Location is the owner's time zone. Nil: UTC.
	Location func(ctx context.Context, owner string) *time.Location
	// Sign puts the owner's signatures and seals on a quotation that goes to
	// the customer, and returns their id for Quote.Placed. Nil: nothing.
	Sign func(ctx context.Context, owner string, q *Quote) (string, error)
	// Prices gives the lines today's prices, for a copy of an old quotation.
	// Nil: a copy keeps its prices.
	Prices func(ctx context.Context, owner string, lines []Line) ([]Line, error)
	Now    func() time.Time
	Prefix string // of the numbers; empty: Q-
}

// Quotes are the quotations of every owner.
type Quotes struct{ o Options }

// New needs a Store.
func New(o Options) (*Quotes, error) {
	if o.Store == nil {
		return nil, errors.New("quotes: no store")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = func(context.Context, string) *time.Location { return time.UTC }
	}
	o.Prefix = cmp.Or(o.Prefix, "Q-")
	return &Quotes{o}, nil
}

// Today is the owner's day.
func (s *Quotes) Today(ctx context.Context, owner string) string {
	return s.o.Now().In(s.o.Location(ctx, owner)).Format(dayLayout)
}

// Local is a time as the owner's clock shows it.
func (s *Quotes) Local(ctx context.Context, owner string, t time.Time) time.Time {
	return t.In(s.o.Location(ctx, owner))
}

func (s *Quotes) tell(ctx context.Context, owner string, what What, q *Quote) {
	if s.o.Tell != nil {
		s.o.Tell(ctx, owner, what, q)
	}
}

// ---- storage ----------------------------------------------------------------------

func (s *Quotes) load(ctx context.Context, owner, kind, id string, x any) (int64, error) {
	if owner == "" || id == "" {
		return 0, ErrNotFound
	}
	r, err := s.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return 0, err
	}
	return r.Version, json.Unmarshal(r.Body, x)
}

func (s *Quotes) store(ctx context.Context, owner, kind, id string, version *int64, x any) error {
	body, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if err := s.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err != nil {
		return err
	}
	*version++
	return nil
}

func (s *Quotes) put(ctx context.Context, owner string, q *Quote) error {
	q.UpdatedAt = s.o.Now()
	return s.store(ctx, owner, kindQuote, q.ID, &q.version, q)
}

func (s *Quotes) note(q *Quote, by, text string) {
	q.Log = append(slices.Clone(q.Log), Event{s.o.Now(), by, text})
	q.Log = q.Log[max(0, len(q.Log)-maxLog):]
}

func (s *Quotes) number(ctx context.Context, owner string) (string, error) {
	for range 20 {
		var n struct {
			Last int `json:"last"`
		}
		version, err := s.load(ctx, owner, kindCounter, "number", &n)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return "", err
		}
		n.Last++
		if err = s.store(ctx, owner, kindCounter, "number", &version, n); errors.Is(err, ErrConflict) {
			continue
		}
		return fmt.Sprintf("%s%04d", s.o.Prefix, n.Last), err
	}
	return "", ErrConflict
}

// List are the owner's quotations: those to work on first, then the latest.
func (s *Quotes) List(ctx context.Context, owner string) ([]*Quote, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := s.o.Store.List(ctx, owner, kindQuote)
	if err != nil {
		return nil, err
	}
	out := make([]*Quote, len(list))
	for i, r := range list {
		q := &Quote{version: r.Version}
		if err := json.Unmarshal(r.Body, q); err != nil {
			return nil, fmt.Errorf("quotes: %s: %w", r.ID, err)
		}
		out[i] = q
	}
	today := s.Today(ctx, owner)
	rank := func(q *Quote) int {
		switch q.State(today) {
		case Asked, Change, Returned, Writing:
			return 0
		case Approval:
			return 1
		case Sent:
			return 2
		}
		if q.Problem != "" {
			return 0
		}
		return 3
	}
	slices.SortStableFunc(out, func(a, b *Quote) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.UpdatedAt.Compare(a.UpdatedAt), strings.Compare(b.Number, a.Number))
	})
	return out, nil
}

// Quote is one of them.
func (s *Quotes) Quote(ctx context.Context, owner, id string) (*Quote, error) {
	q := &Quote{}
	var err error
	if q.version, err = s.load(ctx, owner, kindQuote, id, q); err != nil {
		return nil, err
	}
	return q, nil
}

// Settings of an owner.
func (s *Quotes) Settings(ctx context.Context, owner string) (Settings, error) {
	var x Settings
	var err error
	if x.version, err = s.load(ctx, owner, kindSettings, "all", &x); err != nil && !errors.Is(err, ErrNotFound) {
		return x, err
	}
	if x.Days == 0 {
		x.Days = 30
	}
	return x, nil
}

// SaveSettings keeps them. Quotations that wait for an approval already keep
// the stages they started with.
func (s *Quotes) SaveSettings(ctx context.Context, owner string, x Settings) (Settings, error) {
	if owner == "" {
		return x, ErrNotFound
	}
	x.Note = strings.TrimSpace(x.Note)
	switch {
	case x.Days < 0 || x.Days > maxDays:
		return x, invalid("days", fmt.Sprintf("use from 1 to %d days", maxDays))
	case len([]rune(x.Note)) > 5000:
		return x, invalid("note", "use no more than 5,000 letters")
	}
	if err := x.Approval.Check(); err != nil {
		return x, own(err)
	}
	if x.version == 0 { // over what is there: the last one to save wins
		old, err := s.Settings(ctx, owner)
		if err != nil {
			return x, err
		}
		x.version = old.version
	}
	return x, s.store(ctx, owner, kindSettings, "all", &x.version, x)
}

// own turns a mistake of pkg/approval into one of this package.
func own(err error) error {
	var e *approval.FieldError
	if errors.As(err, &e) {
		return invalid(e.Field, e.Message)
	}
	return err
}

// ---- asking and writing -------------------------------------------------------------

func (c *Customer) check() error {
	c.Name, c.Company, c.Email, c.Phone = strings.TrimSpace(c.Name), strings.TrimSpace(c.Company), strings.TrimSpace(c.Email), strings.TrimSpace(c.Phone)
	if c.Name == "" || len([]rune(c.Name)) > 150 {
		return invalid("name", "say the customer's name")
	}
	if len([]rune(c.Company)) > 150 {
		return invalid("company", "use no more than 150 letters")
	}
	if len(c.Phone) > 40 {
		return invalid("phone", "check the phone number")
	}
	if c.Email != "" {
		if a, err := mail.ParseAddress(c.Email); err != nil || a.Address != c.Email || len(c.Email) > 200 {
			return invalid("email", "check the email address")
		}
	}
	if c.Email == "" && c.Phone == "" {
		return invalid("email", "an email address or a phone number is needed")
	}
	return nil
}

func checkLines(in []Line, priced bool) ([]Line, error) {
	if len(in) == 0 || len(in) > maxLines {
		return nil, invalid("lines", fmt.Sprintf("add from 1 to %d things", maxLines))
	}
	out := slices.Clone(in)
	var total int64
	for i := range out {
		l := &out[i]
		l.Name, l.Note = strings.TrimSpace(l.Name), strings.TrimSpace(l.Note)
		l.Quantity = math.Round(l.Quantity*1000) / 1000
		switch {
		case l.Name == "" || len([]rune(l.Name)) > 300:
			return nil, invalid("lines", fmt.Sprintf("give line %d a name", i+1))
		case !(l.Quantity > 0 && l.Quantity <= 1_000_000):
			return nil, invalid("lines", fmt.Sprintf("check the quantity of line %d", i+1))
		case l.Price < 0 || l.Price > maxAmount || l.Quantity*float64(l.Price) > maxAmount:
			return nil, invalid("lines", fmt.Sprintf("check the price of line %d", i+1))
		case l.Every < 0 || l.Every > 60:
			return nil, invalid("lines", fmt.Sprintf("check how often line %d is paid", i+1))
		case len([]rune(l.Note)) > 1000:
			return nil, invalid("lines", fmt.Sprintf("the note of line %d is too long", i+1))
		}
		if total += l.Amount(); total > maxAmount {
			return nil, invalid("lines", "check the prices")
		}
	}
	if priced && total <= 0 {
		return nil, invalid("lines", "the quotation must come to more than zero")
	}
	return out, nil
}

const (
	maxSections = 30
	maxSection  = 20_000
)

func checkSections(in []Section) ([]Section, error) {
	if len(in) > maxSections {
		return nil, invalid("sections", fmt.Sprintf("use no more than %d texts", maxSections))
	}
	var out []Section
	for _, x := range in {
		x.Title, x.Body = strings.TrimSpace(x.Title), strings.TrimSpace(x.Body)
		if x.Title == "" && x.Body == "" {
			continue
		}
		if len([]rune(x.Title)) > 200 || len([]rune(x.Body)) > maxSection {
			return nil, invalid("sections", "the text "+x.Title+" is too long")
		}
		out = append(out, x)
	}
	return out, nil
}

// Ask is a customer's request. The quotation starts with the usual prices.
func (s *Quotes) Ask(ctx context.Context, owner string, r Request) (*Quote, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	if err := r.Customer.check(); err != nil {
		return nil, err
	}
	if r.Message = strings.TrimSpace(r.Message); len([]rune(r.Message)) > 5000 {
		return nil, invalid("message", "use no more than 5,000 letters")
	}
	var err error
	if r.Lines, err = checkLines(r.Lines, false); err != nil {
		return nil, err
	}
	for i := range r.Lines {
		r.Lines[i].Price = 0 // only people say what it costs
	}
	r.At = s.o.Now()
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	q := &Quote{ID: strings.ToLower(rand.Text()), Customer: r.Customer, Request: &r, Data: r.Data, Note: set.Note, CreatedAt: r.At, Step: Asked}
	q.Lines = slices.Clone(r.Lines)
	for i := range q.Lines {
		q.Lines[i].Price = q.Lines[i].List
	}
	if q.Number, err = s.number(ctx, owner); err != nil {
		return nil, err
	}
	s.note(q, r.Customer.Name, "Asked for a quotation")
	if err := s.put(ctx, owner, q); err != nil {
		return nil, err
	}
	s.tell(ctx, owner, ToldAsked, q)
	return q, nil
}

// Save writes a quotation (without ID: one nobody asked for). Customer, Data,
// Title, Sections, Head, Lines, Note, Private and Until are taken from q. One that waits for an
// approval, or that the customer has, is taken back: it needs its approvals
// again and has to be sent again.
func (s *Quotes) Save(ctx context.Context, owner string, q Quote, by approval.Person) (*Quote, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	x := &Quote{Step: Writing, CreatedAt: s.o.Now()}
	if q.ID != "" {
		var err error
		if x, err = s.Quote(ctx, owner, q.ID); err != nil {
			return nil, err
		}
		if q.version != 0 && q.version != x.version {
			return nil, ErrConflict
		}
		if x.Step == Accepted {
			return nil, invalid("state", "the customer accepted it, so it can't change")
		}
	}
	was, before := x.Total(), x.Step
	x.Customer, x.Data = q.Customer, q.Data
	x.Note, x.Private, x.Until = strings.TrimSpace(q.Note), strings.TrimSpace(q.Private), q.Until
	if x.Auto && q.Until == "" {
		x.Auto = false
	}
	if err := x.Customer.check(); err != nil {
		return nil, err
	}
	switch {
	case len([]rune(x.Note)) > 5000:
		return nil, invalid("note", "use no more than 5,000 letters")
	case len([]rune(x.Private)) > 5000:
		return nil, invalid("private", "use no more than 5,000 letters")
	case x.Until != "" && !isDay(x.Until):
		return nil, invalid("until", "choose a day")
	}
	var err error
	if x.Lines, err = checkLines(q.Lines, false); err != nil {
		return nil, err
	}
	for i := range x.Lines {
		x.Lines[i].Picked = false // that is up to the customer
	}
	if x.Title = strings.Join(strings.Fields(q.Title), " "); len([]rune(x.Title)) > 200 {
		return nil, invalid("title", "use no more than 200 letters")
	}
	if x.Sections, err = checkSections(q.Sections); err != nil {
		return nil, err
	}
	x.Head, x.Placed = q.Head, ""
	if x.Extras, err = s.extras(ctx, owner, x); err != nil {
		return nil, err
	}
	x.Step, x.Approval = Writing, approval.Run{}
	switch {
	case x.ID == "":
		if x.Number, err = s.number(ctx, owner); err != nil {
			return nil, err
		}
		x.ID = strings.ToLower(rand.Text())
		s.note(x, by.Name, "Written")
	case before == Sent || before == Approval:
		s.note(x, by.Name, "Taken back to change it")
	case was != x.Total():
		s.note(x, by.Name, "Total changed from "+plain(was)+" to "+plain(x.Total()))
	default:
		s.note(x, by.Name, "Changed")
	}
	return x, s.put(ctx, owner, x)
}

func (s *Quotes) extras(ctx context.Context, owner string, q *Quote) ([]Extra, error) {
	if s.o.Extras == nil {
		return nil, nil
	}
	return s.o.Extras(ctx, owner, q)
}

func (s *Quotes) change(ctx context.Context, owner, id string, fn func(q *Quote, today string) error) (*Quote, error) {
	q, err := s.Quote(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if err := fn(q, s.Today(ctx, owner)); err != nil {
		return nil, err
	}
	return q, s.put(ctx, owner, q)
}

// Send asks for the approvals it needs, or sends it to the customer when it
// needs none. See State for which.
func (s *Quotes) Send(ctx context.Context, owner, id string, by approval.Person) (*Quote, error) {
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	q, err := s.change(ctx, owner, id, func(q *Quote, today string) error {
		if st := q.State(today); st == Approval || st == Accepted || st == Sent {
			return invalid("state", "it was sent already")
		}
		var err error
		if q.Lines, err = checkLines(q.Lines, true); err != nil {
			return err
		}
		if q.Extras, err = s.extras(ctx, owner, q); err != nil {
			return err
		}
		if q.Until != "" && q.Until < today {
			if !q.Auto {
				return invalid("until", "the last day to accept it is over")
			}
			q.Until = ""
		}
		q.Approval = set.Approval.Start(by, approval.Subject{Amount: q.Worth(), Discount: q.Discount()})
		if q.Approval.State() == approval.Waiting {
			q.Step = Approval
			s.note(q, by.Name, "Asked for approval: "+q.Approval.Next().Stage.Name)
			return nil
		}
		return s.sent(ctx, owner, q, by.Name, today, set.Days)
	})
	if err != nil {
		return nil, err
	}
	s.sentOrNext(ctx, owner, q)
	return q, nil
}

func (s *Quotes) sentOrNext(ctx context.Context, owner string, q *Quote) {
	if q.Step == Approval {
		s.tell(ctx, owner, ToldApprove, q)
	} else {
		s.tell(ctx, owner, ToldSent, q)
	}
}

func (s *Quotes) sent(ctx context.Context, owner string, q *Quote, by, today string, days int) error {
	now := s.o.Now()
	q.Step, q.SentAt, q.SentBy, q.SeenAt, q.Offers = Sent, &now, by, nil, q.Offers+1
	q.Answer, q.AnsweredBy, q.AnsweredAt = "", "", nil
	if q.Until == "" || q.Auto {
		q.Until, q.Auto = addDays(today, days), true
	}
	if s.o.Sign != nil {
		var err error
		if q.Placed, err = s.o.Sign(ctx, owner, q); err != nil {
			return err
		}
	}
	s.note(q, by, "Sent to the customer: "+plain(q.Total()))
	return nil
}

// Approve gives the approval that q waits for. After the last one it goes to
// the customer. Besides those of this package, it returns the errors of
// approval.Run.
func (s *Quotes) Approve(ctx context.Context, owner, id string, by approval.Person, note string) (*Quote, error) {
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	q, err := s.change(ctx, owner, id, func(q *Quote, today string) error {
		if q.Step != Approval {
			return approval.ErrNotWaiting
		}
		step := q.Approval.Next()
		if err := q.Approval.Approve(by, note, s.o.Now()); err != nil {
			return own(err)
		}
		s.note(q, by.Name, with("Approved: "+step.Stage.Name, note))
		if q.Approval.State() != approval.Approved {
			return nil
		}
		if q.Until != "" && q.Until < today {
			q.Until, q.Auto = "", true // the approval took longer than that
		}
		return s.sent(ctx, owner, q, q.Approval.AskedBy, today, set.Days)
	})
	if err != nil {
		return nil, err
	}
	s.sentOrNext(ctx, owner, q)
	return q, nil
}

// Return sends it back to who wrote it, with what should change.
func (s *Quotes) Return(ctx context.Context, owner, id string, by approval.Person, why string) (*Quote, error) {
	q, err := s.change(ctx, owner, id, func(q *Quote, _ string) error {
		if q.Step != Approval {
			return approval.ErrNotWaiting
		}
		if err := q.Approval.Return(by, why); err != nil {
			return own(err)
		}
		q.Step = Returned
		s.note(q, by.Name, with("Sent back", why))
		return nil
	})
	if err == nil {
		s.tell(ctx, owner, ToldReturned, q)
	}
	return q, err
}

// Extend gives the customer until another day.
func (s *Quotes) Extend(ctx context.Context, owner, id, by, until string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote, today string) error {
		if q.Step != Sent {
			return invalid("state", "the customer doesn't have it")
		}
		if !isDay(until) || until < today {
			return invalid("until", "choose today or a later day")
		}
		q.Until, q.Auto = until, false
		s.note(q, by, "Can be accepted until "+until)
		return nil
	})
}

// Close ends it without an order, for example because the shop can't do it.
func (s *Quotes) Close(ctx context.Context, owner, id, by, why string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote, _ string) error {
		if q.Step == Accepted || q.Step == Closed {
			return invalid("state", "it has ended already")
		}
		q.Step = Closed
		s.note(q, by, with("Closed", why))
		return nil
	})
}

// ---- the customer ---------------------------------------------------------------------

// Seen notes that the customer opened it.
func (s *Quotes) Seen(ctx context.Context, owner, id string) (*Quote, error) {
	q, err := s.Quote(ctx, owner, id)
	if err != nil || q.Step != Sent || q.SeenAt != nil {
		return q, err
	}
	now := s.o.Now()
	q.SeenAt = &now
	s.note(q, q.Customer.Name, "Opened it")
	return q, s.put(ctx, owner, q)
}

func (s *Quotes) answer(ctx context.Context, owner, id string, fn func(q *Quote) error) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote, today string) error {
		switch q.State(today) {
		case Sent:
		case Expired:
			return invalid("state", "this quotation has expired. Ask for a new one")
		case Accepted:
			return invalid("state", "it was accepted already")
		default:
			return invalid("state", "this quotation is being changed")
		}
		now := s.o.Now()
		q.AnsweredAt = &now
		return fn(q)
	})
}

// Yes is how a customer accepts a quotation.
type Yes struct {
	Name string
	// Ink is the signature they drew, a PNG. Optional.
	Ink []byte
	// Extras are the optional lines they picked, by their place in
	// Quote.Lines.
	Extras []int
	// Paper is the app's path of a copy signed by hand, and By the person of
	// the owner who kept it.
	Paper, By string
	// Problem is why the order could not be made: the yes is kept without
	// it, and Make tries again.
	Problem string
}

// Accept is the customer's yes, with the name they typed. It makes the order
// (Options.Maker). When that fails nothing is changed: use AcceptWith to keep
// the yes, and Make to try again.
func (s *Quotes) Accept(ctx context.Context, owner, id, name string) (*Quote, error) {
	return s.AcceptAs(ctx, owner, id, Yes{Name: name})
}

// AcceptWith is the customer's yes when the order could not be made, with why.
func (s *Quotes) AcceptWith(ctx context.Context, owner, id, name, problem string) (*Quote, error) {
	return s.AcceptAs(ctx, owner, id, Yes{Name: name, Problem: cmp.Or(problem, "unknown")})
}

// AcceptAs is Accept with all a customer can say.
func (s *Quotes) AcceptAs(ctx context.Context, owner, id string, y Yes) (*Quote, error) {
	q, err := s.answer(ctx, owner, id, func(q *Quote) error {
		if y.Name = strings.TrimSpace(y.Name); y.Name == "" || len([]rune(y.Name)) > 150 {
			return invalid("name", "type your name")
		}
		for _, i := range y.Extras {
			if i < 0 || i >= len(q.Lines) || !q.Lines[i].Optional {
				return invalid("extras", "choose from the list")
			}
			q.Lines[i].Picked = true
		}
		if len(y.Extras) > 0 {
			var err error
			if q.Extras, err = s.extras(ctx, owner, q); err != nil {
				return err
			}
		}
		q.Step, q.AnsweredBy, q.Answer, q.Ink, q.Paper, q.RecordedBy = Accepted, y.Name, "", y.Ink, y.Paper, y.By
		text := "Accepted: " + plain(q.Total())
		if y.By != "" {
			text = "Accepted on paper by " + y.Name + ": " + plain(q.Total())
		}
		s.note(q, cmp.Or(y.By, y.Name), text)
		if y.Problem != "" {
			q.Problem = y.Problem
			s.note(q, "", with("The order was not made", y.Problem))
			return nil
		}
		return s.make(ctx, owner, q)
	})
	if err != nil {
		return nil, err
	}
	s.tell(ctx, owner, ToldAccepted, q)
	return q, nil
}

func (s *Quotes) make(ctx context.Context, owner string, q *Quote) error {
	if s.o.Maker == nil {
		return nil
	}
	made, err := s.o.Maker(ctx, owner, q)
	if err != nil {
		return err
	}
	q.Made, q.Problem = made, ""
	if made != nil {
		for _, m := range append([]Made{*made}, made.Also...) {
			s.note(q, "", "Became "+m.Number)
		}
	}
	return nil
}

// Make makes the order of an accepted quotation that has none yet.
func (s *Quotes) Make(ctx context.Context, owner, id string) (*Quote, error) {
	return s.change(ctx, owner, id, func(q *Quote, _ string) error {
		if q.Step != Accepted || q.Made != nil {
			return invalid("state", "there is nothing to make")
		}
		return s.make(ctx, owner, q)
	})
}

// Decline is the customer's no.
func (s *Quotes) Decline(ctx context.Context, owner, id, why string) (*Quote, error) {
	return s.say(ctx, owner, id, why, Declined, ToldDeclined, "Said no")
}

// AskChange is the customer asking for another quotation, with what should
// change.
func (s *Quotes) AskChange(ctx context.Context, owner, id, what string) (*Quote, error) {
	if strings.TrimSpace(what) == "" {
		return nil, invalid("message", "say what should change")
	}
	return s.say(ctx, owner, id, what, Change, ToldChange, "Asked for a change")
}

func (s *Quotes) say(ctx context.Context, owner, id, text string, to State, what What, log string) (*Quote, error) {
	q, err := s.answer(ctx, owner, id, func(q *Quote) error {
		if text = strings.TrimSpace(text); len([]rune(text)) > 2000 {
			return invalid("message", "use no more than 2,000 letters")
		}
		q.Step, q.Answer, q.AnsweredBy = to, text, q.Customer.Name
		s.note(q, q.Customer.Name, with(log, text))
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.tell(ctx, owner, what, q)
	return q, nil
}

// ---- small things ------------------------------------------------------------------------

func isDay(s string) bool {
	_, err := time.Parse(dayLayout, s)
	return err == nil
}

func addDays(day string, n int) string {
	t, err := time.Parse(dayLayout, day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format(dayLayout)
}

func plain(n int64) string { return fmt.Sprintf("%d.%02d", n/100, n%100) }

func with(text, why string) string {
	if why = strings.TrimSpace(why); why != "" {
		return text + ". " + why
	}
	return text
}
