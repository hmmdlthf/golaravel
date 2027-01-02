// Package papers writes the documents of a business and puts its signatures
// and seals on them: letters, board resolutions, agreements with customers,
// and what other packages make, such as quotations.
//
//	b, err := papers.New(papers.Options{Store: store, Key: key, Kinds: kinds, Seals: seals})
//	p, err := b.SavePerson(ctx, owner, papers.Person{Name: "D. Perera", Role: "Director", UserID: "7"})
//	p, err = b.SetInk(ctx, owner, p.ID, "7", png, []string{"quotation"}) // only user 7 can
//	_, err = b.SaveRule(ctx, owner, papers.Rule{Kind: "letter", People: []string{p.ID}, Seals: []string{seal}, When: papers.Approved})
//
//	d, err := b.Save(ctx, owner, papers.Document{Kind: "letter", Title: "Our new office", Body: text}, by)
//	d, err = b.Finish(ctx, owner, d.ID, by)      // gets its number, and waits for D. Perera
//	d, err = b.Approve(ctx, owner, d.ID, "7")    // signed and sealed
//
// The rules that protect people:
//   - Only the person can add their signature, say what it may be put on
//     without asking, and take it back.
//   - Every change to a signed document takes the signatures off.
//   - Everything a signature or a seal was put on is kept (Log).
//
// An owner is whose papers they are, usually a tenant id; every call is
// limited to one.
package papers

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/signing"
)

var (
	// ErrNotFound is returned for something this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed it first.
	ErrConflict = records.ErrConflict
	// ErrNotYours is returned when someone touches another person's
	// signature.
	ErrNotYours = errors.New("papers: only the person can do this with their own signature")
	// ErrState is wrapped by what can't be done with a document now. Its text
	// is for the user.
	ErrState = errors.New("papers: not now")
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "papers: " + e.Field + ": " + e.Message }

type stateError string

func (e stateError) Error() string   { return string(e) }
func (e stateError) Unwrap() error   { return ErrState }
func (e stateError) StatusCode() int { return 409 }

// Store keeps everything here.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// paper_records.
func NewSQLStore(db records.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"paper_records")
}

const (
	kindPerson   = "person"
	kindRule     = "rule"
	kindPlaced   = "placed"
	kindImage    = "image"
	kindDocument = "document"
	kindText     = "text"
	kindCounter  = "counter"

	maxPeople  = 50
	maxSigners = 6
	maxLog     = 200
)

// When says when a kind of document is signed.
type When string

const (
	// Ready: it is signed as soon as it is finished, by everyone who allowed
	// that for this kind. The others are asked.
	Ready When = "ready"
	// Approved: each person approves each document first.
	Approved When = "approved"
	// ByHand: names and empty places are printed, and nothing else.
	ByHand When = "hand"
)

// Whens are all of them, for a form.
func Whens() []When { return []When{Ready, Approved, ByHand} }

// Label names it.
func (w When) Label() string {
	switch w {
	case Ready:
		return "Already signed"
	case Approved:
		return "After each person approves it"
	case ByHand:
		return "By hand on paper"
	}
	return string(w)
}

// Kind is a kind of document the app has.
type Kind struct {
	ID, Label string
	// Code stands for the kind in numbers, such as "LTR".
	Code string
	// When is the suggestion for a new Rule (default Approved).
	When When
	// Written says people write it here (Save); others are made elsewhere
	// and only get their marks here (Place).
	Written bool
	// Both says another side can sign it too.
	Both bool
}

// Person signs for the owner.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
	// UserID is the app's user this person is. Only they can add the
	// signature and approve documents.
	UserID string `json:"user_id,omitempty"`
	// Seal is their own one, by the app's id, put beside their signature.
	Seal string `json:"seal,omitempty"`
	// Ink is the signature, a PNG (signing.Ink). InkAt is when they added it.
	Ink   []byte    `json:"ink,omitempty"`
	InkAt time.Time `json:"ink_at,omitzero"`
	// Free are the kinds it may be put on without asking.
	Free []string `json:"free,omitempty"`

	Version int64 `json:"-"`
}

// Signed says there is a signature to use.
func (p *Person) Signed() bool { return len(p.Ink) > 0 }

// Rule says who signs a kind of document, with which seals, and how it is
// numbered.
type Rule struct {
	Kind   string   `json:"kind"`
	People []string `json:"people,omitempty"`
	// Seals are of the business, by the app's ids.
	Seals []string `json:"seals,omitempty"`
	When  When     `json:"when"`
	// Format makes the numbers: "CAAQIT/LTR/{year}/{n:3}". See Number.
	Format string `json:"format,omitempty"`

	Version int64 `json:"-"`
}

// Seal is one that the app has.
type Seal struct {
	ID, Name string
	Image    []byte  // PNG, clear where there is no ink
	Width    float64 // in millimetres
}

// Event is what Options.Tell hears.
type Event struct {
	Name     string
	Document *Document
	// Person is who is asked (EventWaiting).
	Person *Person
}

// The events.
const (
	EventWaiting  = "waiting"  // a person must approve it
	EventIssued   = "issued"   // it is finished, and signed
	EventReturned = "returned" // a person sent it back
	EventSigned   = "signed"   // the other side signed
	EventPaper    = "paper"    // the other side sent a signed copy to check
)

// Options configure a Book. Store, Key and Kinds are required.
type Options struct {
	Store Store
	// Key signs the codes of the check page.
	Key   []byte
	Kinds []Kind
	// Seals are the owner's. Optional.
	Seals func(ctx context.Context, owner string) ([]Seal, error)
	// Vars are what the texts of a document can be filled in with, such as
	// "employee.name". Optional.
	Vars func(ctx context.Context, owner string, d *Document) (map[string]string, error)
	// Facts are what the check page shows of a document besides its number and
	// day (Document.Facts). Optional.
	Facts func(ctx context.Context, owner string, d *Document) ([]Fact, error)
	// Starters are texts every owner begins with. Optional.
	Starters []Text
	// Tell hears what happened. Optional.
	Tell func(ctx context.Context, owner string, e Event)
	// Zone is the owner's time zone (default UTC).
	Zone func(ctx context.Context, owner string) *time.Location
	Now  func() time.Time
}

// Book is the papers of many owners.
type Book struct{ o Options }

// New checks the options.
func New(o Options) (*Book, error) {
	if o.Store == nil || len(o.Key) == 0 || len(o.Kinds) == 0 {
		return nil, errors.New("papers: Store, Key and Kinds are required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Book{o}, nil
}

// Kinds are the kinds the app has.
func (b *Book) Kinds() []Kind { return b.o.Kinds }

// Kind is one of them.
func (b *Book) Kind(id string) (Kind, bool) {
	for _, k := range b.o.Kinds {
		if k.ID == id {
			return k, true
		}
	}
	return Kind{}, false
}

// Zone is the time zone of an owner.
func (b *Book) Zone(ctx context.Context, owner string) *time.Location {
	if b.o.Zone != nil {
		if z := b.o.Zone(ctx, owner); z != nil {
			return z
		}
	}
	return time.UTC
}

func (b *Book) tell(ctx context.Context, owner string, e Event) {
	if b.o.Tell != nil {
		b.o.Tell(ctx, owner, e)
	}
}

func newID() string { return strings.ToLower(rand.Text()) }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func tooLong(s string, n int) bool { return len([]rune(s)) > n }

func get[T any](ctx context.Context, b *Book, owner, kind, id string) (*T, int64, error) {
	r, err := b.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return nil, 0, err
	}
	x := new(T)
	if err := json.Unmarshal(r.Body, x); err != nil {
		return nil, 0, fmt.Errorf("papers: %s %s: %w", kind, id, err)
	}
	return x, r.Version, nil
}

func list[T any](ctx context.Context, b *Book, owner, kind string, version func(*T, int64)) ([]*T, error) {
	rows, err := b.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]*T, 0, len(rows))
	for _, r := range rows {
		x := new(T)
		if err := json.Unmarshal(r.Body, x); err != nil {
			return nil, fmt.Errorf("papers: %s %s: %w", kind, r.ID, err)
		}
		if version != nil {
			version(x, r.Version)
		}
		out = append(out, x)
	}
	return out, nil
}

func (b *Book) put(ctx context.Context, owner, kind, id string, version int64, x any) error {
	body, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return b.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: version, Body: body})
}

// People are who can sign for the owner, by name.
func (b *Book) People(ctx context.Context, owner string) ([]*Person, error) {
	out, err := list(ctx, b, owner, kindPerson, func(p *Person, v int64) { p.Version = v })
	slices.SortFunc(out, func(x, y *Person) int { return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.ID, y.ID)) })
	return out, err
}

// Person is one of them.
func (b *Book) Person(ctx context.Context, owner, id string) (*Person, error) {
	p, v, err := get[Person](ctx, b, owner, kindPerson, id)
	if err == nil {
		p.Version = v
	}
	return p, err
}

// SavePerson adds a person, or changes the one with the ID. The signature
// stays as it is, and is removed when it would belong to another name or
// user: nobody gets the signature of somebody else.
func (b *Book) SavePerson(ctx context.Context, owner string, in Person) (*Person, error) {
	in.Name, in.Role, in.UserID = oneLine(in.Name), oneLine(in.Role), strings.TrimSpace(in.UserID)
	switch {
	case in.Name == "" || tooLong(in.Name, 120):
		return nil, &FieldError{"name", "Give the full name"}
	case tooLong(in.Role, 120):
		return nil, &FieldError{"role", "Keep this under 120 letters"}
	}
	all, err := b.People(ctx, owner)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.ID != in.ID && in.UserID != "" && p.UserID == in.UserID {
			return nil, &FieldError{"user_id", p.Name + " already uses this account"}
		}
	}
	p := &Person{}
	if in.ID != "" {
		if p, err = b.Person(ctx, owner, in.ID); err != nil {
			return nil, err
		}
	} else if len(all) >= maxPeople {
		return nil, &FieldError{"name", fmt.Sprintf("You can keep %d people", maxPeople)}
	}
	if p.ID == "" {
		p.ID = newID()
	} else if p.Name != in.Name || p.UserID != in.UserID {
		p.Ink, p.InkAt, p.Free = nil, time.Time{}, nil
	}
	p.Name, p.Role, p.UserID, p.Seal = in.Name, in.Role, in.UserID, in.Seal
	if err := b.put(ctx, owner, kindPerson, p.ID, p.Version, p); err != nil {
		return nil, err
	}
	p.Version++
	return p, nil
}

// DeletePerson takes a person out of the rules too. Documents they signed
// keep their signature.
func (b *Book) DeletePerson(ctx context.Context, owner, id string) error {
	p, err := b.Person(ctx, owner, id)
	if err != nil {
		return err
	}
	if err := b.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindPerson, ID: id, Version: p.Version}); err != nil {
		return err
	}
	rules, err := b.Rules(ctx, owner)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if !slices.Contains(r.People, id) {
			continue
		}
		r.People = slices.DeleteFunc(r.People, func(x string) bool { return x == id })
		if err := b.put(ctx, owner, kindRule, r.Kind, r.Version, r); err != nil {
			return err
		}
	}
	return nil
}

// SetInk keeps a person's signature and what it may be put on without
// asking. Only the user who is that person can, and with a nil ink they
// only change the second. ink is a PNG from signing.Ink.
func (b *Book) SetInk(ctx context.Context, owner, id, userID string, ink []byte, free []string) (*Person, error) {
	p, err := b.Person(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if userID == "" || p.UserID != userID {
		return nil, ErrNotYours
	}
	if ink != nil {
		p.Ink, p.InkAt = ink, b.o.Now()
	}
	if !p.Signed() {
		return nil, &FieldError{"ink", "Add your signature first"}
	}
	p.Free = nil
	for _, k := range b.o.Kinds {
		if slices.Contains(free, k.ID) {
			p.Free = append(p.Free, k.ID)
		}
	}
	if err := b.put(ctx, owner, kindPerson, p.ID, p.Version, p); err != nil {
		return nil, err
	}
	p.Version++
	return p, nil
}

// RemoveInk takes a signature back. Documents that carry it keep it. Any
// user may: it can only stop something.
func (b *Book) RemoveInk(ctx context.Context, owner, id string) (*Person, error) {
	p, err := b.Person(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	p.Ink, p.InkAt, p.Free = nil, time.Time{}, nil
	if err := b.put(ctx, owner, kindPerson, p.ID, p.Version, p); err != nil {
		return nil, err
	}
	p.Version++
	return p, nil
}

// Rules are the rules of every kind, in the order of Options.Kinds.
func (b *Book) Rules(ctx context.Context, owner string) ([]*Rule, error) {
	saved, err := list(ctx, b, owner, kindRule, func(r *Rule, v int64) { r.Version = v })
	if err != nil {
		return nil, err
	}
	out := make([]*Rule, len(b.o.Kinds))
	for i, k := range b.o.Kinds {
		out[i] = &Rule{Kind: k.ID, When: cmp.Or(k.When, Approved)}
		for _, r := range saved {
			if r.Kind == k.ID {
				out[i] = r
			}
		}
		if out[i].Format == "" && k.Written {
			out[i].Format = defaultFormat(k)
		}
	}
	return out, nil
}

// Rule is the one of a kind.
func (b *Book) Rule(ctx context.Context, owner, kind string) (*Rule, error) {
	all, err := b.Rules(ctx, owner)
	for _, r := range all {
		if r.Kind == kind {
			return r, nil
		}
	}
	return nil, cmp.Or(err, ErrNotFound)
}

// SaveRule changes the rule of a kind. Documents that are finished stay as
// they are.
func (b *Book) SaveRule(ctx context.Context, owner string, in Rule) (*Rule, error) {
	r, err := b.Rule(ctx, owner, in.Kind)
	if err != nil {
		return nil, err
	}
	if in.When == "" {
		in.When = r.When
	}
	if !slices.Contains(Whens(), in.When) {
		return nil, &FieldError{"when", "Choose when it is signed"}
	}
	if in.People, err = b.cleanPeople(ctx, owner, in.People); err != nil {
		return nil, err
	}
	in.Seals = unique(in.Seals)
	k, _ := b.Kind(in.Kind)
	if k.Written {
		if in.Format = strings.TrimSpace(in.Format); in.Format == "" {
			in.Format = defaultFormat(k)
		}
		if err := checkFormat(in.Format); err != nil {
			return nil, err
		}
	}
	version := r.Version
	if err := b.put(ctx, owner, kindRule, in.Kind, version, in); err != nil {
		return nil, err
	}
	in.Version = version + 1
	return &in, nil
}

func unique(in []string) []string {
	var out []string
	for _, v := range in {
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (b *Book) cleanPeople(ctx context.Context, owner string, ids []string) ([]string, error) {
	ids = unique(ids)
	if len(ids) > maxSigners {
		return nil, &FieldError{"people", fmt.Sprintf("At most %d people can sign one document", maxSigners)}
	}
	for _, id := range ids {
		if _, err := b.Person(ctx, owner, id); errors.Is(err, ErrNotFound) {
			return nil, &FieldError{"people", "Choose people from the list"}
		} else if err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// Mark is a signature or a place for one on a document.
type Mark struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	Role   string `json:"role,omitempty"`
	// Image is the id of the signature's picture; "" is a place to sign.
	Image string    `json:"image,omitempty"`
	At    time.Time `json:"at,omitzero"`
}

// SealMark is a seal on a document.
type SealMark struct {
	Seal  string  `json:"seal"`
	Name  string  `json:"name"`
	Image string  `json:"image"`
	Width float64 `json:"width,omitempty"`
}

// Placed is what was put on one document, and the entry of the log.
type Placed struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Ref is the document in the app's own terms, and Title what people call
	// it.
	Ref   string `json:"ref"`
	Title string `json:"title"`
	// Hash is signing.Hash of the text it was put on.
	Hash  string     `json:"hash"`
	Marks []Mark     `json:"marks,omitempty"`
	Seals []SealMark `json:"seals,omitempty"`
	By    string     `json:"by,omitempty"`
	At    time.Time  `json:"at"`
}

// Signed says every person signed it.
func (p *Placed) Signed() bool {
	return p != nil && len(p.Marks) > 0 && !slices.ContainsFunc(p.Marks, func(m Mark) bool { return m.Image == "" })
}

// On is a document made elsewhere that gets its marks (Place).
type On struct {
	Kind, Ref, Title string
	// Text is everything that is signed.
	Text string
	// By is who did what put them on it.
	By string
}

// Place puts the signatures and seals of the kind's rule on a document that
// is made elsewhere, such as a quotation, and writes it in the log. Only
// people who allowed it for this kind are signed for; for the others there
// is a place with their name, and the seals wait until everyone signed. The
// same document gets the same marks again, without a new entry.
//
// nil means that nobody signs this kind. Keep the ID with the document, and
// read the pictures with Marks.
func (b *Book) Place(ctx context.Context, owner string, on On) (*Placed, error) {
	r, err := b.Rule(ctx, owner, on.Kind)
	if err != nil {
		return nil, err
	}
	people, err := b.signers(ctx, owner, r.People)
	if err != nil {
		return nil, err
	}
	signed := map[string]time.Time{}
	for _, p := range people {
		if r.When == Ready && p.Signed() && slices.Contains(p.Free, on.Kind) {
			signed[p.ID] = b.o.Now()
		}
	}
	return b.place(ctx, owner, on, people, r.Seals, r.When, signed)
}

// signers are the people with these ids who still exist, in that order.
func (b *Book) signers(ctx context.Context, owner string, ids []string) ([]*Person, error) {
	var out []*Person
	for _, id := range ids {
		p, err := b.Person(ctx, owner, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// place puts the marks of who is in signed on a document.
func (b *Book) place(ctx context.Context, owner string, on On, people []*Person, seals []string, when When, signed map[string]time.Time) (*Placed, error) {
	if len(people) == 0 && (len(seals) == 0 || when == ByHand) {
		return nil, nil
	}
	x := &Placed{Kind: on.Kind, Ref: on.Ref, Title: oneLine(on.Title), Hash: signing.Hash(on.Text), By: on.By, At: b.o.Now()}
	all, own := true, []string{}
	for _, p := range people {
		m := Mark{Person: p.ID, Name: p.Name, Role: p.Role}
		if at, ok := signed[p.ID]; ok && p.Signed() && when != ByHand {
			id, err := b.image(ctx, owner, p.Ink)
			if err != nil {
				return nil, err
			}
			m.Image, m.At = id, at
			own = append(own, p.Seal)
		} else {
			all = false
		}
		x.Marks = append(x.Marks, m)
	}
	if all && when != ByHand && b.o.Seals != nil {
		// without anyone to sign, a seal still needs the rule's word that the
		// document is ready
		have, err := b.o.Seals(ctx, owner)
		if err != nil {
			return nil, err
		}
		for _, id := range unique(append(slices.Clone(seals), own...)) {
			for _, s := range have {
				if s.ID != id || len(s.Image) == 0 {
					continue
				}
				img, err := b.image(ctx, owner, s.Image)
				if err != nil {
					return nil, err
				}
				x.Seals = append(x.Seals, SealMark{id, s.Name, img, s.Width})
			}
		}
	}
	key := x.Kind + "\x00" + x.Ref + "\x00" + x.Hash
	for _, m := range x.Marks {
		key += "\x00" + m.Person + "\x00" + m.Name + "\x00" + m.Role + "\x00" + m.Image
	}
	for _, s := range x.Seals {
		key += "\x00" + s.Seal + "\x00" + s.Image
	}
	sum := sha256.Sum256([]byte(key))
	x.ID = hex.EncodeToString(sum[:16])
	err := b.put(ctx, owner, kindPlaced, x.ID, 0, x)
	if errors.Is(err, ErrConflict) { // it has them already
		return b.Placed(ctx, owner, x.ID)
	}
	return x, err
}

// image keeps a picture once, by its content.
func (b *Book) image(ctx context.Context, owner string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:16])
	err := b.put(ctx, owner, kindImage, id, 0, data)
	if errors.Is(err, ErrConflict) {
		err = nil
	}
	return id, err
}

// Placed reads what Place returned.
func (b *Book) Placed(ctx context.Context, owner, id string) (*Placed, error) {
	p, _, err := get[Placed](ctx, b, owner, kindPlaced, id)
	return p, err
}

// Marks are the pictures of what was placed, for a signing.Party. Without an
// id, or with one that isn't there, there are none.
func (b *Book) Marks(ctx context.Context, owner, placedID string) ([]*signing.Signature, []signing.Stamp, error) {
	if placedID == "" {
		return nil, nil, nil
	}
	x, err := b.Placed(ctx, owner, placedID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	picture := func(id string) ([]byte, error) {
		data, _, err := get[[]byte](ctx, b, owner, kindImage, id)
		if err != nil {
			return nil, err
		}
		return *data, nil
	}
	var sigs []*signing.Signature
	for _, m := range x.Marks {
		s := &signing.Signature{Name: m.Name, Role: m.Role}
		if m.Image != "" {
			if s.Image, err = picture(m.Image); err != nil {
				return nil, nil, err
			}
			s.Way, s.At, s.DocHash = signing.Saved, m.At, x.Hash
		}
		sigs = append(sigs, s)
	}
	var stamps []signing.Stamp
	for _, m := range x.Seals {
		img, err := picture(m.Image)
		if err != nil {
			return nil, nil, err
		}
		stamps = append(stamps, signing.Stamp{Name: m.Name, Image: img, Width: m.Width})
	}
	return sigs, stamps, nil
}

// Log is what signatures and seals were put on, newest first. Documents
// without any are left out.
func (b *Book) Log(ctx context.Context, owner string) ([]*Placed, error) {
	all, err := list[Placed](ctx, b, owner, kindPlaced, nil)
	all = slices.DeleteFunc(all, func(p *Placed) bool {
		return len(p.Seals) == 0 && !slices.ContainsFunc(p.Marks, func(m Mark) bool { return m.Image != "" })
	})
	slices.SortFunc(all, func(x, y *Placed) int { return cmp.Or(y.At.Compare(x.At), strings.Compare(x.ID, y.ID)) })
	return all, err
}
