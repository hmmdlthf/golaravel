// Package contracts is the work a business does for a customer over time, and
// how it is invoiced: a support or maintenance plan every month, hosting by the
// year, a project paid in stages. It knows when the next invoice is due, counts
// the hours that are included, says which contracts end soon, and keeps the
// licences, domain names and other things customers have until a day.
//
//	c, err := contracts.New(contracts.Options{Store: store, Biller: invoices})
//	x, err := c.Save(ctx, owner, contracts.Contract{Name: "Support", Customer: contracts.Customer{ID: "42", Name: "Kade Mart"},
//		Kind: contracts.Repeats, Months: 1, Next: "2027-01-01", Lines: []contracts.Line{{Name: "Support", Quantity: 1, Price: 15_000_00}}}, "Kamal")
//	x, err = c.Bill(ctx, owner, x.ID, "Kamal") // the invoice of January; the next one is due on 1 February
//
// The invoices themselves are the app's (Biller), such as those of pkg/sales
// or of a till. An owner is whose contracts they are, usually a tenant id;
// every call is limited to one. Amounts are integers in the currency's minor
// unit.
package contracts

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

var (
	// ErrNotFound is returned for a contract or licence this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed it first.
	ErrConflict = records.ErrConflict
	// ErrNothing is returned by Bill when nothing is to be invoiced now.
	ErrNothing = errors.New("contracts: nothing to invoice now")
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "contracts: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Store keeps the contracts and licences.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// contract_records. A db that runs in the app's transaction makes an invoice
// and its contract change together, or not at all.
func NewSQLStore(db records.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"contract_records")
}

const (
	dayLayout    = "2006-01-02"
	kindContract = "contract"
	kindLicence  = "licence"
	kindCounter  = "counter"
	maxAmount    = 1_000_000_000_000_00
	maxLines     = 40
	maxLog       = 200
	maxPapers    = 400
)

// Kind is how a contract is invoiced.
type Kind string

const (
	Repeats Kind = "repeats" // the same invoice every so many months
	Staged  Kind = "stages"  // one invoice for each stage that is done
)

// Customer is who a contract is with. ID is the app's.
type Customer struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

// Line is one line of an invoice. Item is the app's id of what is sold.
type Line struct {
	Item     string `json:"item,omitempty"`
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Price    int64  `json:"price"` // of one
}

// Stage is a part of a project with its price.
type Stage struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Amount int64  `json:"amount"`
	// Day it should be done ("" when nobody said).
	Day string `json:"day,omitempty"`
	// Done is the day it was, and can be invoiced from.
	Done string `json:"done,omitempty"`
	// Paper is the number of its invoice.
	Paper string `json:"paper,omitempty"`
}

// Paper is an invoice made for a contract.
type Paper struct {
	ID     string `json:"id"` // the app's
	Number string `json:"number"`
	Day    string `json:"day"`
	Total  int64  `json:"total"`
	For    string `json:"for"` // "2027-01-01 to 2027-01-31", or a stage's name
}

// Event is something that happened to a contract or licence.
type Event struct {
	Day  string `json:"day"`
	By   string `json:"by,omitempty"`
	Text string `json:"text"`
}

// Contract is an agreement with a customer.
type Contract struct {
	ID       string   `json:"id"`
	Number   string   `json:"number"`
	Name     string   `json:"name"`
	Customer Customer `json:"customer"`
	Kind     Kind     `json:"kind"`
	Note     string   `json:"note,omitempty"`

	// Start is the first day, End the last one ("": until it is stopped).
	Start string `json:"start"`
	End   string `json:"end,omitempty"`
	// Term, in months, is added to End each time it is over (0: it ends).
	Term int `json:"term,omitempty"`
	// Notice is how many days before End the owner wants to know (0: 30).
	Notice int `json:"notice,omitempty"`

	// Lines are on each invoice that repeats, every Months months. Next is the
	// day of the next one, which is for the months that begin then.
	Lines  []Line `json:"lines,omitempty"`
	Months int    `json:"months,omitempty"`
	Next   string `json:"next,omitempty"`
	// First is the Next that was typed: it says the day of the month.
	First string `json:"first,omitempty"`

	// Minutes of work are included between two invoices. More is invoiced at
	// Rate an hour, as HourItem, on the next one. Keep adds what wasn't used
	// to the next months, once.
	Minutes  int    `json:"minutes,omitempty"`
	Rate     int64  `json:"rate,omitempty"`
	HourItem string `json:"hour_item,omitempty"`
	Keep     bool   `json:"keep,omitempty"`
	Kept     int    `json:"kept,omitempty"`

	// Stages of a project, sold as Item.
	Stages []Stage `json:"stages,omitempty"`
	Item   string  `json:"item,omitempty"`

	// Days the customer has to pay (nil: as the app says).
	Days *int `json:"days,omitempty"`
	// Auto makes the invoices without anyone pressing a button, and Mail
	// sends them to the customer.
	Auto bool `json:"auto,omitempty"`
	Mail bool `json:"mail,omitempty"`

	Paused bool `json:"paused,omitempty"`
	// Stopped is the day someone ended it, for a Reason.
	Stopped string `json:"stopped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Settled says that the hours after the last invoice are dealt with.
	Settled bool `json:"settled,omitempty"`

	Papers []Paper `json:"papers,omitempty"` // the newest last
	Log    []Event `json:"log,omitempty"`
	// Told is the End that Remind has told about.
	Told string `json:"told,omitempty"`
	// Problem is why the last invoice couldn't be made by itself.
	Problem   string    `json:"problem,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// UserID is the app's id of who made it.
	UserID string `json:"user_id,omitempty"`

	version int64
}

// Total is what one invoice comes to, or all stages together, without tax.
func (x *Contract) Total() int64 {
	var n int64
	for _, l := range x.Lines {
		n += l.Quantity * l.Price
	}
	for _, s := range x.Stages {
		n += s.Amount
	}
	return n
}

// Monthly is what a contract that repeats brings in a month, without tax.
func (x *Contract) Monthly() int64 {
	if x.Kind != Repeats || x.Months == 0 {
		return 0
	}
	return int64(math.Round(float64(x.Total()) / float64(x.Months)))
}

// Bill is an invoice the app is asked to make.
type Bill struct {
	Contract *Contract
	Lines    []Line
	// For is what it is for: "2027-01-01 to 2027-01-31", or a stage's name.
	For string
	// Days the customer has to pay (nil: as the app says).
	Days *int
	// Upto is the last day whose work is on it ("": none is). The app marks
	// that work, so that Time doesn't count it again. Worked is all of it and
	// Extra what the customer pays for, in minutes.
	Upto          string
	Worked, Extra int
	By            string
}

// Biller makes the app's invoices. When Bill fails, the contract stays as it
// was. A FieldError or an error the app shows is shown to the person who asked.
type Biller interface {
	Bill(ctx context.Context, owner string, b Bill) (Paper, error)
	// Work without an invoice: all of it was included.
	Covered(ctx context.Context, owner string, b Bill) error
}

// Options configures the contracts. Store and Biller are required.
type Options struct {
	Store  Store
	Biller Biller
	// Time counts the minutes worked under a contract up to a day that aren't
	// on an invoice yet. nil: hours aren't counted.
	Time func(ctx context.Context, owner, contract, upto string) (int, error)
	// Location is where an owner is: it says which day it is (nil: UTC).
	Location func(ctx context.Context, owner string) *time.Location
	Now      func() time.Time
	// Prefix starts the numbers ("C-").
	Prefix string
}

// Contracts are the contracts and licences of all owners.
type Contracts struct{ o Options }

// New checks the options.
func New(o Options) (*Contracts, error) {
	if o.Store == nil || o.Biller == nil {
		return nil, errors.New("contracts: Store and Biller are required")
	}
	if o.Location == nil {
		o.Location = func(context.Context, string) *time.Location { return time.UTC }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Prefix = cmp.Or(o.Prefix, "C-")
	return &Contracts{o}, nil
}

// Today is the day it is where the owner is.
func (c *Contracts) Today(ctx context.Context, owner string) string {
	return c.o.Now().In(c.o.Location(ctx, owner)).Format(dayLayout)
}

// CountsHours reports whether the app counts work (Options.Time).
func (c *Contracts) CountsHours() bool { return c.o.Time != nil }

// ---- where a contract stands ---------------------------------------------------

// State is where a contract stands on a day.
type State string

const (
	Coming State = "coming" // it hasn't started
	Active State = "active"
	Paused State = "paused"
	Ended  State = "ended"
)

// State says where the contract stands on a day.
func (x *Contract) State(today string) State {
	switch {
	case x.Stopped != "" && x.Stopped <= today, x.End != "" && x.Term == 0 && x.End < today, x.Kind == Staged && x.allBilled():
		return Ended
	case x.Paused:
		return Paused
	case x.Start > today:
		return Coming
	}
	return Active
}

func (x *Contract) allBilled() bool {
	return !slices.ContainsFunc(x.Stages, func(s Stage) bool { return s.Paper == "" })
}

// last is the last day that can be on an invoice ("": no end).
func (x *Contract) last() string {
	switch {
	case x.Stopped != "":
		return x.Stopped
	case x.Term > 0:
		return "" // it goes on by itself
	}
	return x.End
}

// Due says what can be invoiced on a day: "" for nothing. Stages that are done
// stay due after the contract has ended, and so do the months before its end.
func (x *Contract) Due(today string) string {
	if x.Paused {
		return ""
	}
	if x.Kind == Staged {
		for _, s := range x.Stages {
			if s.Done != "" && s.Paper == "" {
				return s.Name
			}
		}
		return ""
	}
	if x.Next == "" || x.Next > today || x.last() != "" && x.Next > x.last() {
		return ""
	}
	return x.period()
}

// HoursLeftOver reports whether it has ended with hours that may still have to
// be invoiced (Settle).
func (x *Contract) HoursLeftOver(today string) bool {
	return x.Kind == Repeats && x.Minutes > 0 && !x.Settled && len(x.Papers) > 0 && x.State(today) == Ended && x.Due(today) == ""
}

func (x *Contract) period() string {
	next, err := after(x.First, x.Next, x.Months)
	if err != nil {
		return x.Next
	}
	to := addDays(next, -1)
	if l := x.last(); l != "" && l < to {
		to = l
	}
	return x.Next + " to " + to
}

// EndsSoon reports whether it ends, or begins its next term, within its Notice.
func (x *Contract) EndsSoon(today string) bool {
	return x.State(today) != Ended && x.Stopped == "" && x.End != "" && x.End >= today && x.End <= addDays(today, cmp.Or(x.Notice, 30))
}

// ---- reading and writing --------------------------------------------------------

func read[T any](r records.Record, version func(*T) *int64) (*T, error) {
	var x T
	if err := json.Unmarshal(r.Body, &x); err != nil {
		return nil, fmt.Errorf("contracts: %s %s: %w", r.Kind, r.ID, err)
	}
	*version(&x) = r.Version
	return &x, nil
}

func put(ctx context.Context, s Store, owner, kind, id string, version *int64, x any) error {
	body, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if err := s.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err != nil {
		return err
	}
	*version++
	return nil
}

func contractVersion(x *Contract) *int64 { return &x.version }

// List are the owner's contracts: those to invoice first, by customer after.
func (c *Contracts) List(ctx context.Context, owner string) ([]*Contract, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := c.o.Store.List(ctx, owner, kindContract)
	if err != nil {
		return nil, err
	}
	today := c.Today(ctx, owner)
	out := make([]*Contract, len(list))
	for i, r := range list {
		if out[i], err = read(r, contractVersion); err != nil {
			return nil, err
		}
		out[i].goOn(today)
	}
	rank := func(x *Contract) int {
		switch {
		case x.Due(today) != "":
			return 0
		case x.State(today) == Ended:
			return 2
		}
		return 1
	}
	slices.SortFunc(out, func(a, b *Contract) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(strings.ToLower(a.Customer.Name), strings.ToLower(b.Customer.Name)), strings.Compare(a.Number, b.Number))
	})
	return out, nil
}

// goOn moves the end of a contract that renews by itself.
func (x *Contract) goOn(today string) {
	if x.Term <= 0 || x.End == "" || x.Stopped != "" {
		return
	}
	// from the first day of a term, so that month ends stay month ends
	first := addDays(x.End, 1)
	for n := 1; x.End < today && n <= 1200; n++ {
		next, err := after(first, first, x.Term*n)
		if err != nil {
			return
		}
		x.End = addDays(next, -1)
	}
}

// Contract is one of them.
func (c *Contracts) Contract(ctx context.Context, owner, id string) (*Contract, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := c.o.Store.Get(ctx, owner, kindContract, id)
	if err != nil {
		return nil, err
	}
	x, err := read(r, contractVersion)
	if err == nil {
		x.goOn(c.Today(ctx, owner))
	}
	return x, err
}

// number is the next number of an owner.
func (c *Contracts) number(ctx context.Context, owner string) (string, error) {
	type counter struct {
		Last int `json:"last"`
	}
	for range 20 {
		r, err := c.o.Store.Get(ctx, owner, kindCounter, "number")
		if errors.Is(err, ErrNotFound) {
			r, err = records.Record{Owner: owner, Kind: kindCounter, ID: "number"}, nil
		}
		if err != nil {
			return "", err
		}
		var n counter
		if len(r.Body) > 0 {
			if err := json.Unmarshal(r.Body, &n); err != nil {
				return "", err
			}
		}
		n.Last++
		err = put(ctx, c.o.Store, owner, kindCounter, "number", &r.Version, n)
		if errors.Is(err, ErrConflict) {
			continue
		}
		return fmt.Sprintf("%s%04d", c.o.Prefix, n.Last), err
	}
	return "", ErrConflict
}

// Save writes a contract (without ID) or changes one. What has happened to it,
// such as its invoices and which stages are done, changes with the other
// methods. by is who does it, by name.
func (c *Contracts) Save(ctx context.Context, owner string, x Contract, by string) (*Contract, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	today := c.Today(ctx, owner)
	var old *Contract
	if x.ID != "" {
		var err error
		if old, err = c.Contract(ctx, owner, x.ID); err != nil {
			return nil, err
		}
		if x.version != 0 && x.version != old.version {
			return nil, ErrConflict
		}
		if x.Kind != old.Kind && len(old.Papers) > 0 {
			return nil, invalid("kind", "it has invoices already, so this can't change")
		}
		x.Number, x.Papers, x.Log, x.CreatedAt, x.UserID, x.version = old.Number, old.Papers, old.Log, old.CreatedAt, old.UserID, old.version
		x.Paused, x.Stopped, x.Reason, x.Settled, x.Kept, x.First, x.Told, x.Problem = old.Paused, old.Stopped, old.Reason, old.Settled, old.Kept, old.First, old.Told, ""
	} else {
		x.Papers, x.Log, x.version = nil, nil, 0
		x.Paused, x.Stopped, x.Reason, x.Settled, x.Kept, x.First, x.Told, x.Problem = false, "", "", false, 0, "", "", ""
	}
	if err := x.check(today, old); err != nil {
		return nil, err
	}
	if old == nil {
		var err error
		if x.Number, err = c.number(ctx, owner); err != nil {
			return nil, err
		}
		x.ID, x.CreatedAt = strings.ToLower(rand.Text()), c.o.Now()
		x.note(today, by, "Written")
	} else if was, is := old.Total(), x.Total(); was != is {
		x.note(today, by, fmt.Sprintf("Price changed from %s to %s", plain(was), plain(is)))
	}
	return &x, c.put(ctx, owner, &x)
}

func (c *Contracts) put(ctx context.Context, owner string, x *Contract) error {
	return put(ctx, c.o.Store, owner, kindContract, x.ID, &x.version, x)
}

func (x *Contract) note(day, by, text string) { x.Log = log(x.Log, day, by, text) }

func log(list []Event, day, by, text string) []Event {
	list = append(slices.Clone(list), Event{day, by, text})
	return list[max(0, len(list)-maxLog):]
}

func (x *Contract) check(today string, old *Contract) error {
	x.Name, x.Note, x.Customer.Name, x.Customer.Email = strings.TrimSpace(x.Name), strings.TrimSpace(x.Note), strings.TrimSpace(x.Customer.Name), strings.TrimSpace(x.Customer.Email)
	switch {
	case x.Name == "" || len([]rune(x.Name)) > 200:
		return invalid("name", "say what it is for, in no more than 200 letters")
	case x.Customer.Name == "":
		return invalid("customer", "choose the customer")
	case len([]rune(x.Note)) > 5000:
		return invalid("note", "use no more than 5,000 letters")
	case x.Days != nil && (*x.Days < 0 || *x.Days > 365):
		return invalid("days", "use from 0 to 365 days")
	case x.Notice < 0 || x.Notice > 365:
		return invalid("notice", "use from 0 to 365 days")
	case x.Term < 0 || x.Term > 120:
		return invalid("term", "use no more than 120 months")
	}
	if x.Start == "" {
		x.Start = today
	}
	if !isDay(x.Start) {
		return invalid("start", "choose a day")
	}
	if x.End != "" && (!isDay(x.End) || x.End < x.Start) {
		return invalid("end", "choose a day after the first one, or leave it empty")
	}
	if x.Term > 0 && x.End == "" {
		return invalid("end", "choose the last day of the first term, or don't let it renew")
	}
	switch x.Kind {
	case Repeats:
		return x.checkRepeats(today, old)
	case Staged:
		return x.checkStages(old)
	}
	return invalid("kind", "choose how it is invoiced")
}

func (x *Contract) checkRepeats(today string, old *Contract) error {
	x.Stages, x.Item = nil, ""
	if len(x.Lines) == 0 || len(x.Lines) > maxLines {
		return invalid("lines", fmt.Sprintf("add from 1 to %d things to invoice", maxLines))
	}
	x.Lines = slices.Clone(x.Lines)
	for i := range x.Lines {
		l := &x.Lines[i]
		l.Name = strings.TrimSpace(l.Name)
		if l.Name == "" && l.Item == "" {
			return invalid("lines", fmt.Sprintf("line %d has no name", i+1))
		}
		if l.Quantity < 1 || l.Quantity > 1_000_000 || l.Price < 0 || l.Price > maxAmount/l.Quantity {
			return invalid("lines", fmt.Sprintf("check the quantity and price of line %d", i+1))
		}
	}
	if x.Total() <= 0 || x.Total() > maxAmount {
		return invalid("lines", "the invoice must come to more than zero")
	}
	if !slices.Contains([]int{1, 2, 3, 6, 12, 24, 36}, x.Months) {
		return invalid("months", "choose how often")
	}
	switch {
	case x.Minutes < 0 || x.Minutes > 60*10_000:
		return invalid("hours", "use no more than 10,000 hours")
	case x.Rate < 0 || x.Rate > maxAmount:
		return invalid("rate", "check the price of an hour")
	}
	if x.Minutes == 0 {
		x.Rate, x.HourItem, x.Keep = 0, "", false
	}
	if x.Next == "" {
		x.Next = max(x.Start, today)
	}
	if !isDay(x.Next) {
		return invalid("next", "choose a day")
	}
	if old == nil || old.Kind != Repeats || old.Next != x.Next {
		if x.Next < today {
			return invalid("next", "choose today or a later day")
		}
		x.First = x.Next
	}
	return nil
}

func (x *Contract) checkStages(old *Contract) error {
	x.Lines, x.Months, x.Next, x.First, x.Term = nil, 0, "", "", 0
	x.Minutes, x.Rate, x.HourItem, x.Keep = 0, 0, "", false
	if len(x.Stages) == 0 || len(x.Stages) > maxLines {
		return invalid("stages", fmt.Sprintf("add from 1 to %d stages", maxLines))
	}
	was := map[string]Stage{}
	if old != nil {
		for _, s := range old.Stages {
			was[s.ID] = s
		}
	}
	x.Stages = slices.Clone(x.Stages)
	for i := range x.Stages {
		s := &x.Stages[i]
		s.Name = strings.TrimSpace(s.Name)
		before, known := was[s.ID]
		delete(was, s.ID)
		if !known {
			s.ID = strings.ToLower(rand.Text())
		}
		s.Done, s.Paper = before.Done, before.Paper
		switch {
		case s.Name == "" || len([]rune(s.Name)) > 200:
			return invalid("stages", fmt.Sprintf("give stage %d a name", i+1))
		case s.Amount <= 0 || s.Amount > maxAmount:
			return invalid("stages", fmt.Sprintf("give %s a price", s.Name))
		case s.Day != "" && !isDay(s.Day):
			return invalid("stages", fmt.Sprintf("choose a day for %s", s.Name))
		case s.Paper != "" && s.Amount != before.Amount:
			return invalid("stages", s.Name+" is invoiced, so its price can't change")
		}
	}
	for _, s := range was {
		if s.Paper != "" {
			return invalid("stages", s.Name+" is invoiced, so it can't be taken out")
		}
	}
	if x.Total() > maxAmount {
		return invalid("stages", "check the prices")
	}
	return nil
}

// Delete forgets a contract that was written by mistake. One with invoices is
// stopped instead.
func (c *Contracts) Delete(ctx context.Context, owner, id string) error {
	x, err := c.Contract(ctx, owner, id)
	if err != nil {
		return err
	}
	if len(x.Papers) > 0 {
		return invalid("name", "it has invoices. End it instead")
	}
	list, err := c.Licences(ctx, owner)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(l *Licence) bool { return l.ContractID == id }) {
		return invalid("name", "licences belong to it. Take them off first")
	}
	return c.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindContract, ID: id, Version: x.version})
}

func (c *Contracts) change(ctx context.Context, owner, id string, fn func(x *Contract, today string) error) (*Contract, error) {
	x, err := c.Contract(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if err := fn(x, c.Today(ctx, owner)); err != nil {
		return nil, err
	}
	return x, c.put(ctx, owner, x)
}

// Pause makes no invoices until Resume.
func (c *Contracts) Pause(ctx context.Context, owner, id, by, why string) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		if s := x.State(today); s != Active && s != Coming {
			return invalid("state", "it isn't running")
		}
		x.Paused = true
		x.note(today, by, with("Paused", why))
		return nil
	})
}

// Resume goes on after a Pause. Months that began in between aren't invoiced:
// the next invoice is today or on its usual later day.
func (c *Contracts) Resume(ctx context.Context, owner, id, by string) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		if !x.Paused {
			return invalid("state", "it isn't paused")
		}
		x.Paused = false
		if x.Kind == Repeats && x.Next < today {
			x.Next, x.First = today, today
		}
		x.note(today, by, "Goes on")
		return nil
	})
}

// Stop ends it on a day (empty: today). No invoice is made for months that
// begin after it.
func (c *Contracts) Stop(ctx context.Context, owner, id, by, day, why string) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		if x.Stopped != "" {
			return invalid("state", "it has ended already")
		}
		day = cmp.Or(day, today)
		if !isDay(day) || day < x.Start {
			return invalid("day", "choose a day after the first one")
		}
		x.Stopped, x.Reason, x.Paused = day, strings.TrimSpace(why), false
		x.note(today, by, with("Ended on "+day, why))
		return nil
	})
}

// Reopen takes a Stop back.
func (c *Contracts) Reopen(ctx context.Context, owner, id, by string) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		if x.Stopped == "" {
			return invalid("state", "nobody ended it")
		}
		x.Stopped, x.Reason, x.Settled = "", "", false
		if x.Kind == Repeats && x.Next < today {
			x.Next, x.First = today, today
		}
		x.note(today, by, "Opened again")
		return nil
	})
}

// Raise changes the prices of the coming invoices by so many percent (below
// zero: down).
func (c *Contracts) Raise(ctx context.Context, owner, id, by string, percent float64) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		if x.Kind != Repeats {
			return invalid("percent", "only a price that repeats can be raised")
		}
		if percent == 0 || percent < -90 || percent > 500 || math.IsNaN(percent) {
			return invalid("percent", "use a number from -90 to 500")
		}
		was := x.Total()
		x.Lines = slices.Clone(x.Lines)
		for i := range x.Lines {
			x.Lines[i].Price = int64(math.Round(float64(x.Lines[i].Price) * (1 + percent/100)))
		}
		if x.Total() <= 0 || x.Total() > maxAmount {
			return invalid("percent", "the invoice must come to more than zero")
		}
		x.note(today, by, fmt.Sprintf("Price changed from %s to %s", plain(was), plain(x.Total())))
		return nil
	})
}

// StageDone says that a stage is done and can be invoiced, or takes that back.
func (c *Contracts) StageDone(ctx context.Context, owner, id, stage, by string, done bool) (*Contract, error) {
	return c.change(ctx, owner, id, func(x *Contract, today string) error {
		i := slices.IndexFunc(x.Stages, func(s Stage) bool { return s.ID == stage })
		if i < 0 {
			return invalid("stage", "choose a stage")
		}
		if x.Stages[i].Paper != "" {
			return invalid("stage", "it is invoiced already")
		}
		x.Stages = slices.Clone(x.Stages)
		if x.Stages[i].Done = ""; done {
			x.Stages[i].Done = today
			x.note(today, by, "Done: "+x.Stages[i].Name)
		} else {
			x.note(today, by, "Not done after all: "+x.Stages[i].Name)
		}
		return nil
	})
}

// ---- invoices --------------------------------------------------------------------

// Hours are the included hours of the months that run now, in minutes.
type Hours struct{ Included, Worked int }

// Hours counts the work since the last invoice.
func (c *Contracts) Hours(ctx context.Context, owner string, x *Contract) (Hours, error) {
	h := Hours{Included: x.Minutes + x.Kept}
	if c.o.Time == nil {
		return h, nil
	}
	var err error
	h.Worked, err = c.o.Time(ctx, owner, x.ID, c.Today(ctx, owner))
	return h, err
}

// Bill makes the invoice that is due (Due) and moves the contract on. When
// several are, it makes the oldest: call it again for the next. It returns
// ErrNothing when none is.
func (c *Contracts) Bill(ctx context.Context, owner, id, by string) (*Contract, error) {
	x, err := c.Contract(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	today := c.Today(ctx, owner)
	due := x.Due(today)
	if due == "" {
		return nil, ErrNothing
	}
	b := Bill{Contract: x, For: due, Days: x.Days, By: by}
	if x.Kind == Staged {
		i := slices.IndexFunc(x.Stages, func(s Stage) bool { return s.Done != "" && s.Paper == "" })
		s := &x.Stages[i]
		b.Lines = []Line{{Item: x.Item, Name: s.Name, Quantity: 1, Price: s.Amount}}
		p, err := c.o.Biller.Bill(ctx, owner, b)
		if err != nil {
			return nil, err
		}
		s.Paper = p.Number
		return x, c.billed(ctx, owner, x, p, b, today)
	}
	b.Lines = slices.Clone(x.Lines)
	kept := 0
	if len(x.Papers) > 0 { // the hours of the months before
		if kept, err = c.work(ctx, owner, &b, addDays(x.Next, -1)); err != nil {
			return nil, err
		}
	}
	next, err := after(x.First, x.Next, x.Months)
	if err != nil {
		return nil, err
	}
	p, err := c.o.Biller.Bill(ctx, owner, b)
	if err != nil {
		return nil, err
	}
	x.Next, x.Kept = next, kept
	return x, c.billed(ctx, owner, x, p, b, today)
}

// Settle deals with the hours after the last invoice of a contract that has
// ended: more than the included ones are invoiced.
func (c *Contracts) Settle(ctx context.Context, owner, id, by string) (*Contract, error) {
	x, err := c.Contract(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	today := c.Today(ctx, owner)
	if !x.HoursLeftOver(today) {
		return nil, ErrNothing
	}
	b := Bill{Contract: x, For: "Hours until " + cmp.Or(x.last(), today), Days: x.Days, By: by}
	if _, err = c.work(ctx, owner, &b, today); err != nil {
		return nil, err
	}
	x.Settled = true
	if len(b.Lines) == 0 {
		if b.Worked > 0 {
			if err := c.o.Biller.Covered(ctx, owner, b); err != nil {
				return nil, err
			}
		}
		x.note(today, by, "The last hours were included")
		return x, c.put(ctx, owner, x)
	}
	p, err := c.o.Biller.Bill(ctx, owner, b)
	if err != nil {
		return nil, err
	}
	return x, c.billed(ctx, owner, x, p, b, today)
}

// work puts the hours up to a day on a bill and returns what is kept for the
// next months.
func (c *Contracts) work(ctx context.Context, owner string, b *Bill, upto string) (kept int, err error) {
	x := b.Contract
	if c.o.Time == nil || x.Minutes == 0 {
		return 0, nil
	}
	if b.Worked, err = c.o.Time(ctx, owner, x.ID, upto); err != nil {
		return 0, err
	}
	b.Upto = upto
	left := x.Minutes + x.Kept - b.Worked
	if left >= 0 {
		if x.Keep {
			kept = min(left, x.Minutes) // once: what was kept before goes first
		}
		return kept, nil
	}
	if x.Rate > 0 {
		b.Extra = -left
		b.Lines = append(b.Lines, Line{Item: cmp.Or(x.HourItem, x.Lines[0].Item), Name: "Extra hours: " + Clock(b.Extra) + " at " + plain(x.Rate),
			Quantity: 1, Price: int64(math.Round(float64(b.Extra) / 60 * float64(x.Rate)))})
	}
	return 0, nil
}

func (c *Contracts) billed(ctx context.Context, owner string, x *Contract, p Paper, b Bill, today string) error {
	p.Day, p.For = cmp.Or(p.Day, today), b.For
	x.Papers = append(slices.Clone(x.Papers), p)
	x.Papers = x.Papers[max(0, len(x.Papers)-maxPapers):]
	x.Problem = ""
	x.note(today, b.By, "Invoice "+p.Number+" for "+b.For)
	return c.put(ctx, owner, x)
}

// Waiting are the contracts whose invoice is due and is made by itself (Auto).
// Call it every hour or so and Bill each, until ErrNothing.
func (c *Contracts) Waiting(ctx context.Context, owner string) ([]*Contract, error) {
	list, err := c.List(ctx, owner)
	today := c.Today(ctx, owner)
	return slices.DeleteFunc(list, func(x *Contract) bool { return !x.Auto || x.Due(today) == "" }), err
}

// Failed writes down why an invoice couldn't be made by itself, for the
// owner to read (Contract.Problem). It reports whether that is news.
func (c *Contracts) Failed(ctx context.Context, owner, id, why string) (bool, error) {
	x, err := c.Contract(ctx, owner, id)
	if err != nil || x.Problem == why {
		return false, err
	}
	x.Problem = why
	return true, c.put(ctx, owner, x)
}

// ---- how the business does ---------------------------------------------------------

// Summary is what an owner's contracts come to.
type Summary struct {
	Active int
	// Monthly is what the contracts that repeat bring in a month, without tax.
	Monthly int64
	// ToBill are due now, Soon end or renew soon.
	ToBill, Soon int
	// Open is what the stages of projects still bring that isn't invoiced.
	Open int64
	// New and Lost are the Monthly of contracts that began or ended this month.
	New, Lost int64
}

// Sum adds contracts up on a day.
func Sum(list []*Contract, today string) Summary {
	var s Summary
	month := today[:7]
	for _, x := range list {
		state := x.State(today)
		if state == Active {
			s.Active++
			s.Monthly += x.Monthly()
			if strings.HasPrefix(x.Start, month) {
				s.New += x.Monthly()
			}
		}
		if state == Ended && strings.HasPrefix(cmp.Or(x.Stopped, x.End), month) {
			s.Lost += x.Monthly()
		}
		if x.Due(today) != "" {
			s.ToBill++
		}
		if x.EndsSoon(today) {
			s.Soon++
		}
		if state != Ended {
			for _, g := range x.Stages {
				if g.Paper == "" {
					s.Open += g.Amount
				}
			}
		}
	}
	return s
}

// ---- days and words -----------------------------------------------------------------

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

// after is the day months later than day, on the day of the month of first or
// the month's last.
func after(first, day string, months int) (string, error) {
	from, err := time.Parse(dayLayout, first)
	if err != nil {
		return "", err
	}
	at, err := time.Parse(dayLayout, day)
	if err != nil {
		return "", err
	}
	begin := time.Date(at.Year(), at.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := begin.AddDate(0, 1, -1).Day()
	return begin.AddDate(0, 0, min(from.Day(), last)-1).Format(dayLayout), nil
}

// Clock writes minutes as "3 h 30 min".
func Clock(minutes int) string {
	h, m := minutes/60, minutes%60
	switch {
	case m == 0:
		return fmt.Sprintf("%d h", h)
	case h == 0:
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}

// plain writes an amount without its currency: 15000.00.
func plain(n int64) string { return fmt.Sprintf("%d.%02d", n/100, n%100) }

func with(text, why string) string {
	if why = strings.TrimSpace(why); why != "" {
		return text + ": " + why
	}
	return text
}
