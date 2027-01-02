package quotes

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/approval"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

const (
	kindReady = "ready"
	maxReady  = 200
)

// Ready is a ready-made quotation: everything but the customer. People start
// new ones from it.
type Ready struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"` // in the owner's list
	Title    string    `json:"title,omitempty"`
	Sections []Section `json:"sections,omitempty"`
	Lines    []Line    `json:"lines"`
	Note     string    `json:"note,omitempty"`
	Head     string    `json:"head,omitempty"`

	version int64
}

// Readies are the owner's ready-made quotations, by name.
func (s *Quotes) Readies(ctx context.Context, owner string) ([]*Ready, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := s.o.Store.List(ctx, owner, kindReady)
	if err != nil {
		return nil, err
	}
	out := make([]*Ready, len(list))
	for i, r := range list {
		out[i] = &Ready{version: r.Version}
		if err := json.Unmarshal(r.Body, out[i]); err != nil {
			return nil, fmt.Errorf("quotes: %s: %w", r.ID, err)
		}
	}
	slices.SortFunc(out, func(a, b *Ready) int { return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID)) })
	return out, nil
}

// Ready is one of them.
func (s *Quotes) Ready(ctx context.Context, owner, id string) (*Ready, error) {
	r := &Ready{}
	var err error
	if r.version, err = s.load(ctx, owner, kindReady, id, r); err != nil {
		return nil, err
	}
	return r, nil
}

// SaveReady adds a ready-made quotation, or changes the one with the ID.
func (s *Quotes) SaveReady(ctx context.Context, owner string, r Ready) (*Ready, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	r.Name, r.Title, r.Note = strings.Join(strings.Fields(r.Name), " "), strings.Join(strings.Fields(r.Title), " "), strings.TrimSpace(r.Note)
	switch {
	case r.Name == "" || len([]rune(r.Name)) > 150:
		return nil, invalid("name", "give it a name for your list")
	case len([]rune(r.Title)) > 200:
		return nil, invalid("title", "use no more than 200 letters")
	case len([]rune(r.Note)) > 5000:
		return nil, invalid("note", "use no more than 5,000 letters")
	}
	var err error
	if r.Lines, err = checkLines(r.Lines, false); err != nil {
		return nil, err
	}
	for i := range r.Lines {
		r.Lines[i].Picked = false
	}
	if r.Sections, err = checkSections(r.Sections); err != nil {
		return nil, err
	}
	r.version = 0
	if r.ID != "" {
		old, err := s.Ready(ctx, owner, r.ID)
		if err != nil {
			return nil, err
		}
		r.version = old.version
	} else {
		all, err := s.Readies(ctx, owner)
		if err != nil {
			return nil, err
		}
		if len(all) >= maxReady {
			return nil, invalid("name", fmt.Sprintf("you can keep %d ready-made quotations", maxReady))
		}
		r.ID = strings.ToLower(rand.Text())
	}
	return &r, s.store(ctx, owner, kindReady, r.ID, &r.version, r)
}

// DeleteReady removes one.
func (s *Quotes) DeleteReady(ctx context.Context, owner, id string) error {
	r, err := s.Ready(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindReady, ID: id, Version: r.version})
}

// Keep saves a quotation as a ready-made one with that name, without the
// customer.
func (s *Quotes) Keep(ctx context.Context, owner, id, name string) (*Ready, error) {
	q, err := s.Quote(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	return s.SaveReady(ctx, owner, Ready{Name: name, Title: q.Title, Sections: q.Sections, Lines: q.Lines, Note: q.Note, Head: q.Head})
}

// From is a new quotation for a customer that starts as a copy.
type From struct {
	// Quote is the quotation to copy, or Ready the ready-made one.
	Quote, Ready string
	Customer     Customer
	// Data is the app's (Quote.Data). Nil: that of the copied quotation.
	Data json.RawMessage
	// Today gives the lines today's prices (Options.Prices).
	Today bool
}

// Start writes a new quotation from another one. It has its own number and
// no last day, needs its own approvals, and keeps the private note out.
func (s *Quotes) Start(ctx context.Context, owner string, f From, by approval.Person) (*Quote, error) {
	n, err := s.Draft(ctx, owner, f)
	if err != nil {
		return nil, err
	}
	return s.Save(ctx, owner, *n, by)
}

// Draft is what Start would save, for a form to start with.
func (s *Quotes) Draft(ctx context.Context, owner string, f From) (*Quote, error) {
	n := Quote{Customer: f.Customer, Data: f.Data}
	switch {
	case f.Quote != "":
		q, err := s.Quote(ctx, owner, f.Quote)
		if err != nil {
			return nil, err
		}
		n.Title, n.Sections, n.Lines, n.Note, n.Head = q.Title, q.Sections, q.Lines, q.Note, q.Head
		if n.Data == nil {
			n.Data = q.Data
		}
	case f.Ready != "":
		r, err := s.Ready(ctx, owner, f.Ready)
		if err != nil {
			return nil, err
		}
		n.Title, n.Sections, n.Lines, n.Note, n.Head = r.Title, r.Sections, r.Lines, r.Note, r.Head
	default:
		return nil, invalid("from", "choose what to start from")
	}
	if f.Today && s.o.Prices != nil {
		var err error
		if n.Lines, err = s.o.Prices(ctx, owner, slices.Clone(n.Lines)); err != nil {
			return nil, err
		}
	}
	n.Lines = slices.Clone(n.Lines)
	for i := range n.Lines {
		n.Lines[i].Picked = false
	}
	return &n, nil
}
