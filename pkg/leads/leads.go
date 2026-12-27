// Package leads keeps businesses (or people) that may become customers: who
// they are, how far the talks have got, what was said, and when to get back
// to them.
//
//	l, err := leads.New(leads.Options{Store: store})
//	lead, err := l.Add(ctx, owner, leads.Lead{Name: "Lanka Hardware", Phone: "077 123 4567", NextAt: "2026-12-28"}, "Nimal")
//	why := l.Due(lead) // "Follow up today"
//
// An owner is a company with its own list: nobody reads another owner's
// leads, except what Pass shares.
package leads

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/hmmdlthf/golaravel/pkg/records"
)

// ErrNotFound is returned when the owner has no such lead.
var ErrNotFound = records.ErrNotFound

// FieldError is a value that can't be saved.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "leads: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Stages every list has. Between StageNew and the last two an app has its
// own (Options.Stages).
const (
	StageNew  = "new"
	StageWon  = "won"
	StageLost = "lost"
	// StageOffer is where Offer moves a lead, in lists that have it.
	StageOffer = "offer"
)

// Stage is how far the talks with a lead have got.
type Stage struct{ Key, Label string }

// DefaultStages are used when Options.Stages is empty.
func DefaultStages() []Stage {
	return []Stage{{StageNew, "New"}, {"contacted", "Contacted"}, {"demo", "Shown"}, {StageOffer, "Offer sent"}, {StageWon, "Won"}, {StageLost, "Lost"}}
}

// Lead is someone who may become a customer.
type Lead struct {
	ID string `json:"id"`
	// Kind tells lists apart when an owner has several, such as future
	// customers and future resellers. Optional.
	Kind string `json:"kind,omitempty"`
	// Name is the business, Contact the person to ask for.
	Name     string `json:"name"`
	Contact  string `json:"contact,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Email    string `json:"email,omitempty"`
	Place    string `json:"place,omitempty"`
	Business string `json:"business,omitempty"` // "Grocery"
	Source   string `json:"source,omitempty"`   // "Visit", "Facebook"
	// Campaign is what brought them, such as the ID of a pkg/campaigns link.
	Campaign string `json:"campaign,omitempty"`
	Stage    string `json:"stage"`
	// Value is what winning them is worth, in minor units of Currency.
	Value    int64  `json:"value,omitempty"`
	Currency string `json:"currency,omitempty"`
	// Offer is what they were offered last ("Pro, Rs 4,900 a month").
	Offer string `json:"offer,omitempty"`
	// NextAt is the day to get back to them (2006-01-02) and Next what for.
	NextAt string `json:"next_at,omitempty"`
	Next   string `json:"next,omitempty"`
	// UserID is who looks after the lead, by sign-in.
	UserID string `json:"user_id,omitempty"`
	// Reason is why they were lost.
	Reason string `json:"reason,omitempty"`
	// CustomerID is who they became.
	CustomerID string `json:"customer_id,omitempty"`
	// PassedTo is the owner the lead was given to, PassedID its lead there.
	PassedTo string `json:"passed_to,omitempty"`
	PassedID string `json:"passed_id,omitempty"`
	// From is the owner who passed the lead on, FromID its lead there.
	From   string `json:"from,omitempty"`
	FromID string `json:"from_id,omitempty"`
	// NoMail says they don't want messages sent to many (Mailing).
	NoMail bool `json:"no_mail,omitempty"`
	// Reminded is the follow-up day Remind last told about.
	Reminded  string    `json:"reminded,omitempty"`
	Log       []Entry   `json:"log,omitempty"` // newest first
	CreatedAt time.Time `json:"created_at"`
	ChangedAt time.Time `json:"changed_at"`
	ClosedAt  time.Time `json:"closed_at,omitzero"`

	version int64
}

// Open reports whether the lead can still be won.
func (l *Lead) Open() bool { return l.Stage != StageWon && l.Stage != StageLost }

// Entry is something that happened with a lead.
type Entry struct {
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"` // a name
	What string    `json:"what"`         // "Call", "Visit", "Note", "Stage"
	Text string    `json:"text,omitempty"`
}

const (
	maxLog  = 500
	dayForm = time.DateOnly
)

// Options configure Leads. Store is required.
type Options struct {
	Store Store
	// Stages in order; StageNew must be the first, StageWon and StageLost
	// must be there too.
	Stages []Stage
	// QuietDays without anything happening make an open lead without a
	// follow-up day due (default 7; negative: never).
	QuietDays int
	Location  *time.Location // whose days count (default UTC)
	Now       func() time.Time
}

// Leads are the lists of all owners.
type Leads struct{ o Options }

// New checks the options.
func New(o Options) (*Leads, error) {
	if o.Store == nil {
		return nil, errors.New("leads: Store is required")
	}
	if len(o.Stages) == 0 {
		o.Stages = DefaultStages()
	}
	seen := map[string]bool{}
	for _, s := range o.Stages {
		if s.Key == "" || s.Label == "" || seen[s.Key] {
			return nil, errors.New("leads: every stage needs its own key and a label")
		}
		seen[s.Key] = true
	}
	if o.Stages[0].Key != StageNew || !seen[StageWon] || !seen[StageLost] {
		return nil, errors.New("leads: the stages start with new, and have won and lost")
	}
	o.QuietDays = cmp.Or(o.QuietDays, 7)
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Leads{o}, nil
}

// Stages are the stages, in order.
func (s *Leads) Stages() []Stage { return slices.Clone(s.o.Stages) }

func (s *Leads) stage(key string) string {
	for _, x := range s.o.Stages {
		if x.Key == key {
			return x.Label
		}
	}
	return ""
}

// Today is the day it is where the owners are.
func (s *Leads) Today() string { return s.o.Now().In(s.o.Location).Format(dayForm) }

// List are the owner's leads: the open ones first, those to get back to
// soonest at the top, then the closed ones, last closed first.
func (s *Leads) List(ctx context.Context, owner string) ([]*Lead, error) {
	if owner == "" {
		return nil, nil
	}
	recs, err := s.o.Store.List(ctx, owner, kindLead)
	if err != nil {
		return nil, err
	}
	out := make([]*Lead, len(recs))
	for i, r := range recs {
		if out[i], err = decode(r); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Lead) int {
		if a.Open() != b.Open() {
			if a.Open() {
				return -1
			}
			return 1
		}
		if !a.Open() {
			return cmp.Or(b.ClosedAt.Compare(a.ClosedAt), cmp.Compare(a.ID, b.ID))
		}
		// no day set comes after every day
		return cmp.Or(cmp.Compare(cmp.Or(a.NextAt, "9"), cmp.Or(b.NextAt, "9")), b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func decode(r Record) (*Lead, error) {
	l := &Lead{}
	if err := json.Unmarshal(r.Body, l); err != nil {
		return nil, err
	}
	l.version = r.Version
	return l, nil
}

// Lead is one of the owner's leads.
func (s *Leads) Lead(ctx context.Context, owner, id string) (*Lead, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := s.o.Store.Get(ctx, owner, kindLead, id)
	if err != nil {
		return nil, err
	}
	return decode(r)
}

func (s *Leads) put(ctx context.Context, owner string, l *Lead) error {
	body, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := s.o.Store.Put(ctx, Record{Owner: owner, Kind: kindLead, ID: l.ID, Version: l.version, Body: body}); err != nil {
		return err
	}
	l.version++
	return nil
}

// Update changes a lead: fn gets the current one, and again if someone else
// was quicker.
func (s *Leads) Update(ctx context.Context, owner, id, by string, fn func(l *Lead) error) (*Lead, error) {
	for try := 0; ; try++ {
		l, err := s.Lead(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		was := *l
		if err := fn(l); err != nil {
			return nil, err
		}
		// what only this package changes
		l.ID, l.CreatedAt, l.version = was.ID, was.CreatedAt, was.version
		l.From, l.FromID, l.PassedTo, l.PassedID = was.From, was.FromID, was.PassedTo, was.PassedID
		if err := s.check(l); err != nil {
			return nil, err
		}
		s.moved(l, was.Stage, by)
		l.ChangedAt = s.o.Now()
		err = s.put(ctx, owner, l)
		if errors.Is(err, ErrConflict) && try < 5 {
			continue
		}
		if err != nil {
			return nil, err
		}
		return l, nil
	}
}

// moved writes a change of stage in the log and closes or reopens the lead.
func (s *Leads) moved(l *Lead, was, by string) {
	if l.Stage != StageLost {
		l.Reason = ""
	}
	if l.Stage == was {
		return
	}
	l.ClosedAt = time.Time{}
	if !l.Open() {
		l.ClosedAt = s.o.Now()
		l.NextAt, l.Next = "", ""
	}
	text := s.stage(l.Stage)
	if l.Reason != "" {
		text += ": " + l.Reason
	}
	l.add(Entry{At: s.o.Now(), By: by, What: "Stage", Text: text})
}

func (l *Lead) add(e Entry) {
	l.Log = append([]Entry{e}, l.Log...)
	if len(l.Log) > maxLog {
		l.Log = l.Log[:maxLog]
	}
}

// Add writes down a new lead. by is the name of who does it. What is known
// about them already goes in Log: its What ("" is "Note") and Text are kept.
func (s *Leads) Add(ctx context.Context, owner string, l Lead, by string) (*Lead, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	l.From, l.FromID, l.PassedTo, l.PassedID = "", "", "", ""
	for _, e := range l.Log {
		if len([]rune(e.Text)) > 5000 || len([]rune(e.What)) > 60 {
			return nil, invalid("note", "that is too long")
		}
	}
	return s.add(ctx, owner, l, strings.ToLower(rand.Text()), by)
}

// Arrive writes down someone who got in touch by themselves, such as with a
// form on a website, and what they wrote. Someone who is on the owner's list
// already, by phone number or email address, stays the lead they were: they
// get a note, and are open again if they were lost. Either way they are due
// today. isNew says whether a lead was added.
func (s *Leads) Arrive(ctx context.Context, owner string, l Lead, text string) (lead *Lead, isNew bool, err error) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) > 5000 {
		return nil, false, invalid("text", "that is too long")
	}
	list, err := s.List(ctx, owner)
	if err != nil {
		return nil, false, err
	}
	note := func(l *Lead) error {
		l.add(Entry{At: s.o.Now(), What: "Got in touch", Text: text})
		return nil
	}
	known := Match(slices.DeleteFunc(list, func(x *Lead) bool { return x.Kind != l.Kind }), l.Phone, l.Email)
	if known != nil {
		lead, err = s.Update(ctx, owner, known.ID, "", func(x *Lead) error {
			if x.Stage == StageLost {
				x.Stage = StageNew
			}
			if x.Open() && x.PassedTo == "" {
				x.NextAt = s.Today()
			}
			x.Phone, x.Email, x.Contact = cmp.Or(x.Phone, l.Phone), cmp.Or(x.Email, l.Email), cmp.Or(x.Contact, l.Contact)
			x.Campaign = cmp.Or(x.Campaign, l.Campaign)
			return note(x)
		})
		return lead, false, err
	}
	l.NextAt = cmp.Or(l.NextAt, s.Today())
	if lead, err = s.Add(ctx, owner, l, ""); err != nil {
		return nil, false, err
	}
	if text != "" {
		lead, err = s.Update(ctx, owner, lead.ID, "", note)
	}
	return lead, true, err
}

func (s *Leads) add(ctx context.Context, owner string, l Lead, id, by string) (*Lead, error) {
	known := l.Log
	l.ID, l.version, l.Log = id, 0, nil
	l.Stage = cmp.Or(l.Stage, StageNew)
	if err := s.check(&l); err != nil {
		return nil, err
	}
	l.CreatedAt = s.o.Now()
	l.ChangedAt = l.CreatedAt
	l.add(Entry{At: l.CreatedAt, By: by, What: "Added"})
	for _, e := range slices.Backward(known) {
		if text := strings.TrimSpace(e.Text); text != "" {
			l.add(Entry{At: l.CreatedAt, By: by, What: cmp.Or(strings.TrimSpace(e.What), "Note"), Text: text})
		}
	}
	s.moved(&l, StageNew, by)
	return &l, s.put(ctx, owner, &l)
}

// Note writes down what happened: what is "Call", "Visit", "Message" or
// "Note". next is the day to get back to them ("": as it was).
func (s *Leads) Note(ctx context.Context, owner, id, by, what, text, next string) (*Lead, error) {
	what, text = strings.TrimSpace(what), strings.TrimSpace(text)
	if what == "" && text == "" {
		return nil, invalid("text", "write what happened")
	}
	if len([]rune(text)) > 5000 || len([]rune(what)) > 60 {
		return nil, invalid("text", "that is too long")
	}
	return s.Update(ctx, owner, id, by, func(l *Lead) error {
		l.add(Entry{At: s.o.Now(), By: by, What: cmp.Or(what, "Note"), Text: text})
		if next != "" {
			l.NextAt = next
		} else if l.NextAt != "" && l.NextAt <= s.Today() {
			l.NextAt, l.Next = "", "" // that was the follow-up
		}
		return nil
	})
}

// Offer writes down what an open lead was offered. value (minor units of
// currency) becomes what it is worth, unless it is 0.
func (s *Leads) Offer(ctx context.Context, owner, id, by, offer string, value int64, currency string) (*Lead, error) {
	offer = strings.TrimSpace(offer)
	if offer == "" || len([]rune(offer)) > 500 {
		return nil, invalid("offer", "write what you offer, in a few words")
	}
	return s.Update(ctx, owner, id, by, func(l *Lead) error {
		if !l.Open() {
			return invalid("offer", "this lead is closed")
		}
		l.Offer = offer
		if value != 0 {
			l.Value, l.Currency = value, currency
		}
		if s.stage(StageOffer) != "" {
			l.Stage = StageOffer
		}
		l.add(Entry{At: s.o.Now(), By: by, What: "Offer", Text: offer})
		return nil
	})
}

// Delete removes a lead for good.
func (s *Leads) Delete(ctx context.Context, owner, id string) error {
	l, err := s.Lead(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.o.Store.Delete(ctx, Record{Owner: owner, Kind: kindLead, ID: id, Version: l.version})
}

func (s *Leads) check(l *Lead) error {
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"name", &l.Name, 200}, {"contact", &l.Contact, 200}, {"phone", &l.Phone, 40}, {"email", &l.Email, 200}, {"place", &l.Place, 200},
		{"business", &l.Business, 100}, {"source", &l.Source, 100}, {"next", &l.Next, 200}, {"reason", &l.Reason, 500},
		{"next_at", &l.NextAt, 10}, {"currency", &l.Currency, 3}} {
		*f.v = strings.TrimSpace(*f.v)
		if len([]rune(*f.v)) > f.max {
			return invalid(f.name, "that is too long")
		}
	}
	if l.Name == "" {
		return invalid("name", "write the name of the business or person")
	}
	if l.Email != "" {
		if a, err := mail.ParseAddress(l.Email); err != nil || a.Address != l.Email {
			return invalid("email", "that is not an email address")
		}
	}
	if l.Phone != "" && len(digits(l.Phone)) < 5 {
		return invalid("phone", "that is not a phone number")
	}
	if l.NextAt != "" {
		if _, err := time.Parse(dayForm, l.NextAt); err != nil {
			return invalid("next_at", "choose a date")
		}
	}
	if l.Value < 0 {
		return invalid("value", "an amount can't be below zero")
	}
	if s.stage(l.Stage) == "" {
		return invalid("stage", "choose a stage")
	}
	return nil
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < unicode.MaxASCII && unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// Same finds a lead of the owner that seems to be the same business: the
// same phone number or email address. nil: none.
func (s *Leads) Same(ctx context.Context, owner, phone, email string) (*Lead, error) {
	list, err := s.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	return Match(list, phone, email), nil
}

// Match is the lead of a list with the same phone number or email address, or
// nil. Numbers match however they are written.
func Match(list []*Lead, phone, email string) *Lead {
	p, email := tail(phone), strings.TrimSpace(email)
	for _, l := range list {
		if p != "" && tail(l.Phone) == p || email != "" && strings.EqualFold(l.Email, email) {
			return l
		}
	}
	return nil
}

// tail are the last nine digits: 077 123 4567 and +94 77 123 4567 are the
// same phone.
func tail(phone string) string {
	d := digits(phone)
	if len(d) < 7 {
		return ""
	}
	return d[max(0, len(d)-9):]
}

// Due reports why a lead needs someone today ("" when it doesn't).
func (s *Leads) Due(l *Lead) string {
	if !l.Open() || l.PassedTo != "" {
		return ""
	}
	today := s.Today()
	switch {
	case l.NextAt == today:
		return "Follow up today"
	case l.NextAt != "" && l.NextAt < today:
		return "Follow-up was due " + l.NextAt
	case l.NextAt == "" && s.o.QuietDays > 0 && s.o.Now().Sub(l.ChangedAt) >= time.Duration(s.o.QuietDays)*24*time.Hour:
		return "Nothing happened for a while"
	}
	return ""
}

// Remind returns the owner's leads whose follow-up day came since the last
// call, each once per day chosen, for a message to who looks after them. Days
// more than two days ago are left out, so turning reminders on doesn't send
// old ones.
func (s *Leads) Remind(ctx context.Context, owner string) ([]*Lead, error) {
	list, err := s.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	today := s.Today()
	oldest := s.o.Now().In(s.o.Location).AddDate(0, 0, -2).Format(dayForm)
	var out []*Lead
	for _, l := range list {
		if s.Due(l) == "" || l.NextAt == "" || l.NextAt < oldest || l.Reminded == l.NextAt {
			continue
		}
		first := false
		for try := 0; ; try++ {
			if l, err = s.Lead(ctx, owner, l.ID); err != nil {
				break
			}
			if first = l.NextAt != "" && l.NextAt <= today && l.Reminded != l.NextAt; !first {
				break
			}
			l.Reminded = l.NextAt
			if err = s.put(ctx, owner, l); !errors.Is(err, ErrConflict) || try == 5 {
				break
			}
		}
		if errors.Is(err, ErrNotFound) { // deleted meanwhile
			continue
		}
		if err != nil {
			return out, err
		}
		if first {
			out = append(out, l)
		}
	}
	return out, nil
}

// Won closes the lead that became customerID, found by its phone or email.
// It returns nil when no open lead matches.
func (s *Leads) Won(ctx context.Context, owner, customerID, phone, email string) (*Lead, error) {
	list, err := s.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	l := Match(slices.DeleteFunc(list, func(l *Lead) bool { return !l.Open() }), phone, email)
	if l == nil {
		return nil, nil
	}
	return s.Update(ctx, owner, l.ID, "", func(l *Lead) error {
		l.Stage, l.CustomerID = StageWon, customerID
		return nil
	})
}

// Pass gives a lead to another owner, who works on their own copy. The first
// owner keeps the lead and sees with Passed how far it got; the notes stay
// behind.
func (s *Leads) Pass(ctx context.Context, owner, id, to, by string) (*Lead, error) {
	if to == "" || to == owner {
		return nil, invalid("to", "choose who gets the lead")
	}
	l, err := s.Lead(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if l.PassedTo != "" {
		return nil, invalid("to", "this lead was passed on already")
	}
	if !l.Open() {
		return nil, invalid("to", "this lead is closed")
	}
	there := Lead{Name: l.Name, Contact: l.Contact, Phone: l.Phone, Email: l.Email, Place: l.Place, Business: l.Business, Source: l.Source,
		From: owner, FromID: l.ID, NextAt: s.Today(), Reminded: s.Today()} // whoever passes it on tells them
	// the same id both times, so trying again never gives it twice
	thereID := "from-" + l.ID
	if _, err := s.Lead(ctx, to, thereID); errors.Is(err, ErrNotFound) {
		if _, err := s.add(ctx, to, there, thereID, ""); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	l.PassedTo, l.PassedID = to, thereID
	l.NextAt, l.Next = "", ""
	l.ChangedAt = s.o.Now()
	l.add(Entry{At: l.ChangedAt, By: by, What: "Passed on"})
	return l, s.put(ctx, owner, l)
}

// Passed is how far a lead that was passed on got there: its stage, or ""
// when the other owner deleted it.
func (s *Leads) Passed(ctx context.Context, l *Lead) (string, error) {
	if l.PassedTo == "" {
		return "", nil
	}
	there, err := s.Lead(ctx, l.PassedTo, l.PassedID)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return there.Stage, nil
}
