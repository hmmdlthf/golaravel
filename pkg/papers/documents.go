package papers

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"html/template"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/signing"
)

// State is where a document stands.
type State string

const (
	Draft     State = "draft"     // being written
	Waiting   State = "waiting"   // for the people who sign it
	Issued    State = "issued"    // finished
	Cancelled State = "cancelled" // no longer valid
)

// States are all of them.
var States = []State{Draft, Waiting, Issued, Cancelled}

// Label names the state.
func (s State) Label() string {
	switch s {
	case Draft:
		return "Draft"
	case Waiting:
		return "Waiting for a signature"
	case Issued:
		return "Finished"
	case Cancelled:
		return "Cancelled"
	}
	return string(s)
}

// Entry is something that happened to a document.
type Entry struct {
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"`
	Text string    `json:"text"`
}

// Fact is a line of the check page.
type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Side is the other side of an agreement.
type Side struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	// Customer is the app's id of them.
	Customer string       `json:"customer,omitempty"`
	Rule     signing.Rule `json:"rule,omitempty"`
	// Signature is theirs. One on paper counts when Confirmed.
	Signature *signing.Signature `json:"signature,omitempty"`
	Confirmed bool               `json:"confirmed,omitempty"`
	// Reason is why their last paper was sent back.
	Reason string `json:"reason,omitempty"`
}

// Document is one that is written here.
type Document struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Number is given when it is finished the first time, and stays.
	Number string `json:"number,omitempty"`
	Title  string `json:"title"`
	// To is the address it is written to, in lines.
	To string `json:"to,omitempty"`
	// Date is printed on it ("2006-01-02"). Empty: the day it is finished.
	Date string `json:"date,omitempty"`
	// Body is Markdown, with marks such as {{employee.name}} to fill in.
	Body string `json:"body"`
	// About is the app's id of who or what it is about, such as an employee.
	About string `json:"about,omitempty"`
	// Head is the app's id of the letterhead. Empty: the one of its kind.
	Head string `json:"head,omitempty"`
	// Own says People, Seals and When replace the rule of its kind.
	Own    bool     `json:"own,omitempty"`
	People []string `json:"people,omitempty"`
	Seals  []string `json:"seals,omitempty"`
	When   When     `json:"when,omitempty"`
	// Check prints the QR code of the check page.
	Check bool `json:"check,omitempty"`
	// Until is the last day it is valid ("": no end).
	Until string `json:"until,omitempty"`
	// Facts are shown on the check page, so that a changed copy is noticed:
	// the name and the dates in a service letter. They come from Options.Facts
	// when it is finished. Leave out what others need not know.
	Facts []Fact `json:"facts,omitempty"`
	// Old is the code of a check page from before, whose links still work
	// (ByOld).
	Old string `json:"old,omitempty"`
	// Other is the side that signs it too. nil: nobody.
	Other *Side `json:"other,omitempty"`

	State State `json:"state"`
	// Reason is why it was sent back or cancelled.
	Reason string `json:"reason,omitempty"`
	// Needs are the people who must sign it, as it was finished, and
	// Approvals when those who did approved.
	Needs     []string             `json:"needs,omitempty"`
	Approvals map[string]time.Time `json:"approvals,omitempty"`
	// Placed is what was put on it (Marks).
	Placed    string    `json:"placed,omitempty"`
	IssuedAt  time.Time `json:"issued_at,omitzero"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	Log       []Entry   `json:"log,omitempty"`

	Version int64 `json:"-"`
}

func (d *Document) note(at time.Time, by, text string) {
	d.Log = append(d.Log, Entry{at, by, text})
	if len(d.Log) > maxLog {
		d.Log = d.Log[len(d.Log)-maxLog:]
	}
}

// OtherSigned says the other side signed, and that it counts.
func (d *Document) OtherSigned() bool {
	return d.Other != nil && d.Other.Signature != nil && (d.Other.Signature.Way != signing.Paper || d.Other.Confirmed)
}

// Checking says a signed paper of the other side waits for a look.
func (d *Document) Checking() bool {
	return d.Other != nil && d.Other.Signature != nil && !d.OtherSigned()
}

// Text is everything that is signed.
func (d *Document) Text() string {
	return strings.Join([]string{d.Number, d.Date, d.To, d.Title, d.Body, d.Until}, "\n\x00")
}

var (
	markRE = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_. -]+?)\s*\}\}`)
	nRE    = regexp.MustCompile(`\{n(?::([1-9]))?\}`)
)

// Fill puts values in the marks of a text. Marks without a value stay.
func Fill(text string, vars map[string]string) string {
	return markRE.ReplaceAllStringFunc(text, func(m string) string {
		if v := strings.TrimSpace(vars[markRE.FindStringSubmatch(m)[1]]); v != "" {
			return v
		}
		return m
	})
}

// Missing are the marks still in a text, each once.
func Missing(text string) []string {
	var out []string
	for _, m := range markRE.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

func defaultFormat(k Kind) string {
	return cmp.Or(k.Code, strings.ToUpper(k.ID)) + "/{year}/{n:3}"
}

func checkFormat(f string) error {
	switch rest := nRE.ReplaceAllString(strings.ReplaceAll(f, "{year}", ""), ""); {
	case len(nRE.FindAllString(f, -1)) != 1:
		return &FieldError{"format", "Write {n} once, where the number goes, or {n:3} for 001"}
	case strings.ContainsAny(rest, "{}"):
		return &FieldError{"format", "Only {year} and {n} can be filled in"}
	case tooLong(f, 60) || strings.ContainsAny(f, "\r\n<>"):
		return &FieldError{"format", "Keep this under 60 letters, without < or >"}
	}
	return nil
}

// Number writes a number in a format: {year}, and {n} or {n:3} for 001.
func Number(format string, year, n int) string {
	return nRE.ReplaceAllStringFunc(strings.ReplaceAll(format, "{year}", strconv.Itoa(year)), func(m string) string {
		wide, _ := strconv.Atoi(nRE.FindStringSubmatch(m)[1])
		return fmt.Sprintf("%0*d", wide, n)
	})
}

// next counts a kind, from 1 again each year when the format has it.
func (b *Book) next(ctx context.Context, owner, kind, format string, year int) (string, error) {
	id := kind
	if strings.Contains(format, "{year}") {
		id += ":" + strconv.Itoa(year)
	}
	for range 20 {
		n, v, err := get[int](ctx, b, owner, kindCounter, id)
		if errors.Is(err, ErrNotFound) {
			n, v, err = new(int), 0, nil
		}
		if err != nil {
			return "", err
		}
		*n++
		if err = b.put(ctx, owner, kindCounter, id, v, *n); err == nil {
			return Number(format, year, *n), nil
		}
		if !errors.Is(err, ErrConflict) {
			return "", err
		}
	}
	return "", ErrConflict
}

// Documents are the owner's, the last changed first. A kind limits them.
func (b *Book) Documents(ctx context.Context, owner, kind string) ([]*Document, error) {
	all, err := list(ctx, b, owner, kindDocument, func(d *Document, v int64) { d.Version = v })
	if kind != "" {
		all = slices.DeleteFunc(all, func(d *Document) bool { return d.Kind != kind })
	}
	slices.SortFunc(all, func(x, y *Document) int { return cmp.Or(y.UpdatedAt.Compare(x.UpdatedAt), strings.Compare(x.ID, y.ID)) })
	return all, err
}

// Document is one of them.
func (b *Book) Document(ctx context.Context, owner, id string) (*Document, error) {
	d, v, err := get[Document](ctx, b, owner, kindDocument, id)
	if err == nil {
		d.Version = v
	}
	return d, err
}

func (b *Book) store(ctx context.Context, owner string, d *Document) (*Document, error) {
	d.UpdatedAt = b.o.Now()
	if err := b.put(ctx, owner, kindDocument, d.ID, d.Version, d); err != nil {
		return nil, err
	}
	d.Version++
	return d, nil
}

func day(field, v string) (string, error) {
	v, _, _ = strings.Cut(strings.TrimSpace(v), "T")
	if v == "" {
		return "", nil
	}
	if _, err := time.Parse(time.DateOnly, v); err != nil {
		return "", &FieldError{field, "Choose a day"}
	}
	return v, nil
}

// vars are what every document knows, and the app's.
func (b *Book) vars(ctx context.Context, owner string, d *Document) (map[string]string, error) {
	out := map[string]string{}
	if b.o.Vars != nil {
		more, err := b.o.Vars(ctx, owner, d)
		if err != nil {
			return nil, err
		}
		maps.Copy(out, more)
	}
	if d.Number != "" {
		out["number"] = d.Number
	}
	if d.Date != "" {
		out["date"] = LongDay(d.Date)
	}
	if d.Until != "" {
		out["until"] = LongDay(d.Until)
	}
	if d.Other != nil && d.Other.Name != "" {
		out["other.name"] = d.Other.Name
	}
	return out, nil
}

// LongDay is "2 January 2027" for "2027-01-02".
func LongDay(v string) string {
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t.Format("2 January 2006")
	}
	return v
}

// Save adds a document, or changes what is written in the one with the ID:
// everything up to Other. Changing a finished one takes its signatures off
// and makes it a draft again with the same number. What the other side
// signed can't be changed: cancel it and write a new one (Copy).
func (b *Book) Save(ctx context.Context, owner string, in Document, by string) (*Document, error) {
	k, ok := b.Kind(in.Kind)
	if !ok || !k.Written {
		return nil, &FieldError{"kind", "Choose what to write"}
	}
	in.Title, in.To, in.Body = oneLine(in.Title), strings.TrimSpace(in.To), strings.TrimSpace(in.Body)
	var err error
	switch {
	case in.Title == "" || tooLong(in.Title, 200):
		return nil, &FieldError{"title", "Say in a few words what it is about"}
	case tooLong(in.To, 500):
		return nil, &FieldError{"to", "Keep this under 500 letters"}
	case tooLong(in.Body, 100_000):
		return nil, &FieldError{"body", "This text is too long"}
	}
	if in.Date, err = day("date", in.Date); err != nil {
		return nil, err
	}
	if in.Until, err = day("until", in.Until); err != nil {
		return nil, err
	}
	if in.Own {
		if !slices.Contains(Whens(), in.When) {
			return nil, &FieldError{"when", "Choose when it is signed"}
		}
		if in.People, err = b.cleanPeople(ctx, owner, in.People); err != nil {
			return nil, err
		}
		in.Seals = unique(in.Seals)
	} else {
		in.People, in.Seals, in.When = nil, nil, ""
	}
	if in.Other != nil && !k.Both {
		in.Other = nil
	}
	if in.Other != nil {
		o := Side{Name: oneLine(in.Other.Name), Email: strings.TrimSpace(in.Other.Email), Customer: in.Other.Customer, Rule: in.Other.Rule}
		if o.Name == "" || tooLong(o.Name, 200) {
			return nil, &FieldError{"other_name", "Say who signs it too"}
		}
		if !o.Rule.Valid() {
			return nil, &FieldError{"other_rule", "Choose how they sign"}
		}
		in.Other = &o
	}
	d, now := &Document{ID: newID(), State: Draft, CreatedAt: b.o.Now(), CreatedBy: by}, b.o.Now()
	if in.ID != "" {
		if d, err = b.Document(ctx, owner, in.ID); err != nil {
			return nil, err
		}
		switch {
		case d.State == Cancelled:
			return nil, stateError("This document is cancelled. Copy it to write a new one")
		case d.Other != nil && d.Other.Signature != nil:
			return nil, stateError("The other side signed this, so it can't be changed. Cancel it and copy it to write a new one")
		case d.Kind != in.Kind:
			return nil, &FieldError{"kind", "This can't be changed any more"}
		}
	}
	before := d.State
	d.Kind, d.Title, d.To, d.Date, d.Body, d.About, d.Head = in.Kind, in.Title, in.To, in.Date, in.Body, in.About, in.Head
	d.Own, d.People, d.Seals, d.When, d.Check, d.Until, d.Other = in.Own, in.People, in.Seals, in.When, in.Check, in.Until, in.Other
	d.State, d.Needs, d.Approvals, d.Placed, d.IssuedAt = Draft, nil, nil, "", time.Time{}
	vars, err := b.vars(ctx, owner, d)
	if err != nil {
		return nil, err
	}
	delete(vars, "number") // both can change until it is finished
	delete(vars, "date")
	d.Body, d.To, d.Title = Fill(d.Body, vars), Fill(d.To, vars), Fill(d.Title, vars)
	switch {
	case in.ID == "":
		d.note(now, by, "Written")
	case before == Draft:
		d.note(now, by, "Changed")
	default:
		d.note(now, by, "Changed. The signatures were taken off")
	}
	return b.store(ctx, owner, d)
}

// Copy is a new draft with the same words, without number, day and
// signatures.
func (b *Book) Copy(ctx context.Context, owner, id, by string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	c := *d
	c.ID, c.Date, c.Until = "", "", ""
	if d.Number != "" { // the old number isn't this one's
		c.Body = strings.ReplaceAll(c.Body, d.Number, "{{number}}")
	}
	return b.Save(ctx, owner, c, by)
}

// Delete removes a draft that never had a number. Others are cancelled.
func (b *Book) Delete(ctx context.Context, owner, id string) error {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return err
	}
	if d.State != Draft || d.Number != "" {
		return stateError("This document has a number, so it is kept. Cancel it instead")
	}
	return b.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindDocument, ID: id, Version: d.Version})
}

func (b *Book) rule(ctx context.Context, owner string, d *Document) (*Rule, error) {
	r, err := b.Rule(ctx, owner, d.Kind)
	if err == nil && d.Own {
		r.People, r.Seals, r.When = d.People, d.Seals, d.When
	}
	return r, err
}

// Finish gives the document its number and its day, and signs it, or asks
// the people who must approve it first.
func (b *Book) Finish(ctx context.Context, owner, id, by string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if d.State != Draft {
		return nil, stateError("This document is already finished")
	}
	r, err := b.rule(ctx, owner, d)
	if err != nil {
		return nil, err
	}
	now := b.o.Now()
	today := now.In(b.zone(ctx, owner))
	if d.Date == "" {
		d.Date = today.Format(time.DateOnly)
	}
	// what is missing is found before a number is used up
	try := *d
	try.Number = cmp.Or(d.Number, "0")
	vars, err := b.vars(ctx, owner, &try)
	if err != nil {
		return nil, err
	}
	if left := Missing(Fill(d.Title+"\n"+d.To+"\n"+d.Body, vars)); len(left) > 0 {
		return nil, &FieldError{"body", "Fill this in first: " + strings.Join(left, ", ")}
	}
	people, err := b.signers(ctx, owner, r.People)
	if err != nil {
		return nil, err
	}
	signed := map[string]time.Time{}
	if r.When != ByHand {
		for _, p := range people {
			switch {
			case r.When == Ready && p.Signed() && slices.Contains(p.Free, d.Kind):
				signed[p.ID] = now
			case p.UserID == "":
				return nil, &FieldError{"people", p.Name + " has no account here, so they can't approve it. Choose their account under Who signs, or print it to sign by hand"}
			}
		}
	}
	if d.Number == "" {
		year := today.Year()
		if t, err := time.Parse(time.DateOnly, d.Date); err == nil {
			year = t.Year()
		}
		if d.Number, err = b.next(ctx, owner, d.Kind, r.Format, year); err != nil {
			return nil, err
		}
	}
	vars["number"] = d.Number
	d.Title, d.To, d.Body = Fill(d.Title, vars), Fill(d.To, vars), Fill(d.Body, vars)
	d.Reason, d.Needs, d.Approvals = "", nil, signed
	if b.o.Facts != nil {
		if d.Facts, err = b.o.Facts(ctx, owner, d); err != nil {
			return nil, err
		}
	}
	for _, p := range people {
		d.Needs = append(d.Needs, p.ID)
	}
	return b.advance(ctx, owner, d, r, people, by, "Finished")
}

// advance issues the document when everyone signed, or waits.
func (b *Book) advance(ctx context.Context, owner string, d *Document, r *Rule, people []*Person, by, text string) (*Document, error) {
	now := b.o.Now()
	var wait []*Person
	if r.When != ByHand {
		for _, p := range people {
			if _, ok := d.Approvals[p.ID]; !ok {
				wait = append(wait, p)
			}
		}
	}
	d.note(now, by, text)
	if len(wait) > 0 {
		d.State = Waiting
	} else {
		x, err := b.place(ctx, owner, On{Kind: d.Kind, Ref: "document:" + d.ID, Title: strings.TrimSpace(d.Number + " " + d.Title), Text: d.Text(), By: by},
			people, r.Seals, r.When, d.Approvals)
		if err != nil {
			return nil, err
		}
		if x != nil {
			d.Placed = x.ID
		}
		d.State, d.IssuedAt = Issued, now
	}
	d, err := b.store(ctx, owner, d)
	if err != nil {
		return nil, err
	}
	if d.State == Issued {
		b.tell(ctx, owner, Event{Name: EventIssued, Document: d})
	} else if text == "Finished" {
		for _, p := range wait {
			b.tell(ctx, owner, Event{Name: EventWaiting, Document: d, Person: p})
		}
	}
	return d, nil
}

// For says whether the document waits for this user's signature, and as
// whom.
func (b *Book) For(ctx context.Context, owner string, d *Document, userID string) (*Person, error) {
	if d.State != Waiting || userID == "" {
		return nil, nil
	}
	people, err := b.signers(ctx, owner, d.Needs)
	for _, p := range people {
		if _, done := d.Approvals[p.ID]; p.UserID == userID && !done {
			return p, err
		}
	}
	return nil, err
}

// Approve puts the signature of the user on a document that waits for it.
func (b *Book) Approve(ctx context.Context, owner, id, userID string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	p, err := b.For(ctx, owner, d, userID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, stateError("This document doesn't wait for your signature")
	}
	if !p.Signed() {
		return nil, stateError("Add your signature under Who signs first")
	}
	r, err := b.rule(ctx, owner, d)
	if err != nil {
		return nil, err
	}
	if r.When == ByHand { // the rule changed while it waited
		r.When = Approved
	}
	people, err := b.signers(ctx, owner, d.Needs)
	if err != nil {
		return nil, err
	}
	if d.Approvals == nil {
		d.Approvals = map[string]time.Time{}
	}
	d.Approvals[p.ID] = b.o.Now()
	return b.advance(ctx, owner, d, r, people, p.Name, "Signed")
}

// Return sends a document that waits back to who wrote it, with a reason.
func (b *Book) Return(ctx context.Context, owner, id, userID, reason string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	p, err := b.For(ctx, owner, d, userID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, stateError("This document doesn't wait for your signature")
	}
	if reason = oneLine(reason); reason == "" || tooLong(reason, 500) {
		return nil, &FieldError{"reason", "Say what to change"}
	}
	d.State, d.Needs, d.Approvals, d.Reason = Draft, nil, nil, reason
	d.note(b.o.Now(), p.Name, "Sent back: "+reason)
	if d, err = b.store(ctx, owner, d); err == nil {
		b.tell(ctx, owner, Event{Name: EventReturned, Document: d, Person: p})
	}
	return d, err
}

// Cancel says that a document no longer counts. Its check page says so too.
func (b *Book) Cancel(ctx context.Context, owner, id, by, reason string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if d.State == Cancelled {
		return d, nil
	}
	d.State, d.Reason = Cancelled, oneLine(reason)
	d.note(b.o.Now(), by, strings.TrimSuffix("Cancelled: "+d.Reason, ": "))
	return b.store(ctx, owner, d)
}

// Sign keeps the other side's signature. One on paper waits for
// ConfirmPaper.
func (b *Book) Sign(ctx context.Context, owner, id string, s *signing.Signature) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if d.State != Issued || d.Other == nil || d.Other.Signature != nil {
		return nil, signing.Problem("This document can't be signed now.")
	}
	if err := s.Check(d.Other.Rule); err != nil {
		return nil, err
	}
	d.Other.Signature, d.Other.Confirmed, d.Other.Reason = s, false, ""
	event, text := EventSigned, "Signed by the other side"
	if s.Way == signing.Paper {
		event, text = EventPaper, "A signed copy came back"
	}
	d.note(b.o.Now(), s.Name, text)
	if d, err = b.store(ctx, owner, d); err == nil {
		b.tell(ctx, owner, Event{Name: event, Document: d})
	}
	return d, err
}

// ConfirmPaper accepts the signed copy of the other side, or with a reason
// sends it back for them to sign again.
func (b *Book) ConfirmPaper(ctx context.Context, owner, id, by, reason string) (*Document, error) {
	d, err := b.Document(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if !d.Checking() || d.State != Issued {
		return nil, stateError("There is no signed copy to check")
	}
	if reason = oneLine(reason); reason == "" {
		d.Other.Confirmed = true
		d.note(b.o.Now(), by, "The signed copy is right")
	} else {
		d.Other.Signature, d.Other.Reason = nil, reason
		d.note(b.o.Now(), by, "The signed copy was sent back: "+reason)
	}
	return b.store(ctx, owner, d)
}

// Import keeps a document that was issued before the owner used this, with
// its own number, day and facts. It has no signatures here. One with the same
// Old is not added again.
func (b *Book) Import(ctx context.Context, owner string, d Document, by string) (*Document, error) {
	if k, ok := b.Kind(d.Kind); !ok || !k.Written || d.Number == "" || d.Title == "" {
		return nil, &FieldError{"kind", "A kind, a number and a title are needed"}
	}
	if d.Old != "" {
		old, err := b.ByOld(ctx, owner, d.Old)
		if err == nil || !errors.Is(err, ErrNotFound) {
			return old, err
		}
	}
	now := b.o.Now()
	at, err := time.Parse(time.DateOnly, d.Date)
	if err != nil {
		return nil, &FieldError{"date", "Choose a day"}
	}
	d.ID, d.State, d.IssuedAt, d.CreatedAt, d.CreatedBy, d.Version = newID(), Issued, at, now, by, 0
	d.Own, d.People, d.Seals, d.When, d.Needs, d.Approvals, d.Placed = true, nil, nil, ByHand, nil, nil, ""
	d.Log = nil
	d.note(now, by, "Brought over, issued before")
	return b.store(ctx, owner, &d)
}

// ByOld finds a document by the code of its old check page.
func (b *Book) ByOld(ctx context.Context, owner, old string) (*Document, error) {
	all, err := b.Documents(ctx, owner, "")
	for _, d := range all {
		if old != "" && d.Old == old {
			return d, nil
		}
	}
	return nil, cmp.Or(err, ErrNotFound)
}

// Text is a ready-made one to start a document from.
type Text struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Name is what the list calls it; Title and Body go on the document.
	Name  string `json:"name"`
	Title string `json:"title"`
	To    string `json:"to,omitempty"`
	Body  string `json:"body"`
	Check bool   `json:"check,omitempty"`
	// Hidden is a starter the owner took out of the list.
	Hidden bool `json:"hidden,omitempty"`

	// Starter says it came with the app and wasn't changed.
	Starter bool  `json:"-"`
	Version int64 `json:"-"`
}

// Texts are the ready-made ones, the owner's own and the starters it didn't
// change or hide.
func (b *Book) Texts(ctx context.Context, owner, kind string) ([]*Text, error) {
	all, err := list(ctx, b, owner, kindText, func(t *Text, v int64) { t.Version = v })
	if err != nil {
		return nil, err
	}
	for _, s := range b.o.Starters {
		if !slices.ContainsFunc(all, func(t *Text) bool { return t.ID == s.ID }) {
			s.Starter = true
			all = append(all, &s)
		}
	}
	all = slices.DeleteFunc(all, func(t *Text) bool { return t.Hidden || kind != "" && t.Kind != kind })
	slices.SortFunc(all, func(x, y *Text) int { return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.ID, y.ID)) })
	return all, nil
}

// TextByID is one of Texts.
func (b *Book) TextByID(ctx context.Context, owner, id string) (*Text, error) {
	all, err := b.Texts(ctx, owner, "")
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return nil, cmp.Or(err, ErrNotFound)
}

// SaveText adds a ready-made text, or changes the one with the ID. Changing
// a starter makes it the owner's own.
func (b *Book) SaveText(ctx context.Context, owner string, in Text) (*Text, error) {
	k, ok := b.Kind(in.Kind)
	in.Name, in.Title, in.To, in.Body = oneLine(in.Name), oneLine(in.Title), strings.TrimSpace(in.To), strings.TrimSpace(in.Body)
	switch {
	case !ok || !k.Written:
		return nil, &FieldError{"kind", "Choose what it is for"}
	case in.Name == "" || tooLong(in.Name, 120):
		return nil, &FieldError{"name", "Give it a name for your list"}
	case tooLong(in.Title, 200):
		return nil, &FieldError{"title", "Keep this under 200 letters"}
	case in.Body == "" || tooLong(in.Body, 100_000):
		return nil, &FieldError{"body", "Write the text"}
	}
	in.Version, in.Starter, in.Hidden = 0, false, false
	if in.ID == "" {
		in.ID = newID()
	} else {
		old, err := b.TextByID(ctx, owner, in.ID)
		if err != nil {
			return nil, err
		}
		in.Version = old.Version
	}
	if err := b.put(ctx, owner, kindText, in.ID, in.Version, in); err != nil {
		return nil, err
	}
	in.Version++
	return &in, nil
}

// DeleteText removes a ready-made text from the list.
func (b *Book) DeleteText(ctx context.Context, owner, id string) error {
	t, err := b.TextByID(ctx, owner, id)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(b.o.Starters, func(s Text) bool { return s.ID == id }) {
		t.Hidden = true
		return b.put(ctx, owner, kindText, id, t.Version, t)
	}
	return b.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindText, ID: id, Version: t.Version})
}

var aboveTemplate = template.Must(template.New("").Parse(`<style>
.pp-ref{display:flex;flex-wrap:wrap;justify-content:space-between;gap:4px 24px;margin-bottom:20px}
.pp-to{white-space:pre-line;margin:0 0 20px}.pp-title{font-size:1.25rem;line-height:1.35;margin:0 0 16px}
.pp-end{display:flex;gap:14px;align-items:center;color:#4b5563;font-size:.8rem;line-height:1.4}.pp-end svg{flex:none}
.pp-void{padding:10px 14px;margin-bottom:20px;border:2px solid #b91c1c;color:#b91c1c;font-weight:700}
</style>{{if .Void}}<div class="pp-void">{{.Void}}</div>{{end}}
<div class="pp-ref"><span>{{with .Number}}<span>Ref</span>: <span>{{.}}</span>{{end}}</span><span>{{.Date}}</span></div>
{{with .To}}<p class="pp-to">{{.}}</p>{{end}}<h1 class="pp-title">{{.Title}}</h1>`))

// Page is the document as signing.Site shows and prints it. The app adds
// From, Color and Sheet. check is the address of the check page (CheckLink),
// or "".
func (b *Book) Page(ctx context.Context, owner string, d *Document, from, check string) (*signing.Document, error) {
	out := &signing.Document{Title: strings.TrimSpace(d.Number + " " + d.Title), Body: d.Body, From: from, Plain: true, State: signing.Reading,
		Zone: b.zone(ctx, owner), AskRole: true}
	v := struct{ Number, Date, To, Title, Void string }{d.Number, LongDay(d.Date), d.To, d.Title, ""}
	switch d.State {
	case Draft, Waiting:
		v.Void = "Draft, not signed yet"
	case Cancelled:
		v.Void = "Cancelled. This document is no longer valid"
	}
	if d.Date == "" {
		v.Date = LongDay(b.o.Now().In(out.Zone).Format(time.DateOnly))
	}
	var above bytes.Buffer
	if err := aboveTemplate.Execute(&above, v); err != nil {
		return nil, err
	}
	out.Start = template.HTML(above.String()) // #nosec G203 -- escaped by the template
	sigs, stamps, err := b.Marks(ctx, owner, d.Placed)
	if err != nil {
		return nil, err
	}
	if d.Placed == "" && d.State != Cancelled { // who will sign it
		r, err := b.rule(ctx, owner, d)
		if err != nil {
			return nil, err
		}
		people, err := b.signers(ctx, owner, r.People)
		if err != nil {
			return nil, err
		}
		for _, p := range people {
			sigs = append(sigs, &signing.Signature{Name: p.Name, Role: p.Role})
		}
	}
	label := "For " + from
	if d.Kind != "" && d.Other != nil {
		label = "On behalf of " + from
	}
	if len(sigs) > 0 || len(stamps) > 0 {
		out.Parties = append(out.Parties, signing.Party{Label: label, Signatures: sigs, Stamps: stamps})
	}
	if o := d.Other; o != nil {
		out.Plain = false
		if len(out.Parties) == 0 {
			out.Parties = append(out.Parties, signing.Party{Label: label})
		}
		out.Parties = append(out.Parties, signing.Party{Label: "On behalf of " + o.Name, Signature: o.Signature, Signer: d.State == Issued && o.Signature == nil})
		out.Rule = o.Rule
		switch {
		case d.State != Issued:
		case d.Checking():
			out.State, out.Copies = signing.Checking, o.Signature.Files
		case d.OtherSigned():
			out.State, out.Copies = signing.Done, o.Signature.Files
		default:
			out.State = signing.Open
			if o.Reason != "" {
				out.Note = "Your signed copy was sent back: " + o.Reason
			}
		}
	}
	if d.Check && check != "" && d.State != Draft {
		code, err := qrSVG(check, 26)
		if err != nil {
			return nil, err
		}
		out.End = template.HTML(`<div class="pp-end">` + code + `<span><span>Scan to check that this document is real.</span><br><span>` + html.EscapeString(strings.TrimPrefix(strings.TrimPrefix(check, "https://"), "http://")) + `</span></span></div>`) // #nosec G203 -- escaped
	}
	return out, nil
}
