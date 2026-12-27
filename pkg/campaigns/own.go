package campaigns

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Own is a page an owner had made elsewhere, such as by an AI. Its HTML never
// changes: a change is another Own, so the owner can go back. Check it with
// pkg/landing before SaveOwn.
type Own struct {
	ID string `json:"id"`
	// Name tells it from the others, By is who put it there.
	Name string `json:"name"`
	By   string `json:"by,omitempty"`
	// Published is when it was last put on show.
	Published time.Time `json:"published,omitzero"`
	// TakenDown is there when the people who run the app took it away, and
	// Reason what they told the owner. It can't be shown again.
	TakenDown time.Time `json:"taken_down,omitzero"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	version int64
}

// OwnOf is somebody's Own, for the people who run the app.
type OwnOf struct {
	Own
	Owner string
	// Shown is there for the one visitors see, if the page is on.
	Shown bool
	// Stopped is why the owner may not publish any ("": they may).
	Stopped string
}

const (
	kindOwn  = "own"
	kindHTML = "own_html" // apart, so that lists stay small
	// MaxOwns is how many one owner keeps. With another one, the oldest that
	// isn't on show goes.
	MaxOwns = 15
)

func own(r records.Record) (*Own, error) {
	x := &Own{}
	if err := decode(r, x); err != nil {
		return nil, err
	}
	x.ID, x.version = r.ID, r.Version
	return x, nil
}

// Owns are an owner's own pages, the newest first.
func (c *Campaigns) Owns(ctx context.Context, owner string) ([]*Own, error) {
	rows, err := c.store.List(ctx, owner, kindOwn)
	if err != nil {
		return nil, err
	}
	out := make([]*Own, len(rows))
	for i, r := range rows {
		if out[i], err = own(r); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Own) int { return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID)) })
	return out, nil
}

// Own is one of them, with its HTML.
func (c *Campaigns) Own(ctx context.Context, owner, id string) (*Own, string, error) {
	r, err := c.store.Get(ctx, owner, kindOwn, id)
	if err != nil {
		return nil, "", err
	}
	x, err := own(r)
	if err != nil {
		return nil, "", err
	}
	var html string
	if r, err = c.store.Get(ctx, owner, kindHTML, id); err == nil {
		err = decode(r, &html)
	}
	return x, html, err
}

// AddOwn keeps another page of the owner's. Nobody sees it before Publish.
func (c *Campaigns) AddOwn(ctx context.Context, owner, name, by, html string) (*Own, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return nil, &FieldError{"name", "give it a name"}
	case len([]rune(name)) > 100:
		return nil, &FieldError{"name", "keep it under 100 letters"}
	case strings.TrimSpace(html) == "":
		return nil, &FieldError{"html", "there is no page"}
	}
	p, err := c.Page(ctx, owner)
	if err != nil {
		return nil, err
	}
	list, err := c.Owns(ctx, owner)
	if err != nil {
		return nil, err
	}
	for i := len(list) - 1; i >= 0 && len(list) >= MaxOwns; i-- {
		if list[i].ID != p.Own {
			if err := c.DeleteOwn(ctx, owner, list[i].ID); err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			list = slices.Delete(list, i, i+1)
		}
	}
	x := &Own{ID: strings.ToLower(rand.Text()), Name: name, By: by, CreatedAt: c.Now()}
	if err := c.put(ctx, owner, kindHTML, x.ID, 0, html); err != nil {
		return nil, err
	}
	if err := c.put(ctx, owner, kindOwn, x.ID, 0, x); err != nil {
		return nil, err
	}
	x.version = 1
	return x, nil
}

// DeleteOwn removes one for good, but not the one on show.
func (c *Campaigns) DeleteOwn(ctx context.Context, owner, id string) error {
	p, err := c.Page(ctx, owner)
	if err != nil {
		return err
	}
	if p.Own == id {
		return &FieldError{"", "visitors see this one: publish another one or go back to the ready-made page first"}
	}
	for _, kind := range []string{kindOwn, kindHTML} {
		r, err := c.store.Get(ctx, owner, kind, id)
		if err == nil {
			err = c.store.Delete(ctx, r)
		}
		if err != nil && (kind == kindOwn || !errors.Is(err, ErrNotFound)) {
			return err
		}
	}
	return nil
}

// Publish shows one of the owner's own pages to everyone, and turns the page
// on. id "" goes back to the ready-made page.
func (c *Campaigns) Publish(ctx context.Context, owner, id string) error {
	if id != "" {
		x, _, err := c.Own(ctx, owner, id)
		if err != nil {
			return err
		}
		if !x.TakenDown.IsZero() {
			return &FieldError{"", "this page was taken down"}
		}
		x.Published = c.Now()
		if err := c.put(ctx, owner, kindOwn, id, x.version, x); err != nil {
			return err
		}
	}
	return c.page(ctx, owner, func(p *Page) error {
		if id != "" {
			if p.NoOwn != "" {
				return &FieldError{"", "pages of your own are switched off: " + p.NoOwn}
			}
			p.On = true
		}
		p.Own = id
		return nil
	})
}

// page changes an owner's page, also when others change it.
func (c *Campaigns) page(ctx context.Context, owner string, change func(*Page) error) error {
	for try := 0; ; try++ {
		p, err := c.Page(ctx, owner)
		if err != nil {
			return err
		}
		if err := change(&p); err != nil {
			return err
		}
		if err = c.SavePage(ctx, owner, p); !errors.Is(err, ErrConflict) || try == 10 {
			return err
		}
	}
}

// Shown is the HTML of the own page that p shows, "" when it is the
// ready-made one.
func (c *Campaigns) Shown(ctx context.Context, owner string, p Page) (string, error) {
	if p.Own == "" || p.NoOwn != "" {
		return "", nil
	}
	x, html, err := c.Own(ctx, owner, p.Own)
	if errors.Is(err, ErrNotFound) || err == nil && !x.TakenDown.IsZero() {
		return "", nil
	}
	return html, err
}

// AllOwns are the own pages of every owner, the newest first, for the people
// who run the app. The store must be a records.Lister.
func (c *Campaigns) AllOwns(ctx context.Context) ([]*OwnOf, error) {
	all, ok := c.store.(records.Lister)
	if !ok {
		return nil, errors.New("campaigns: the store can't list all owners")
	}
	rows, err := all.All(ctx, kindPage)
	if err != nil {
		return nil, err
	}
	pages := map[string]Page{}
	for _, r := range rows {
		var p Page
		if err := decode(r, &p); err != nil {
			return nil, err
		}
		pages[r.Owner] = p
	}
	if rows, err = all.All(ctx, kindOwn); err != nil {
		return nil, err
	}
	out := make([]*OwnOf, len(rows))
	for i, r := range rows {
		x, err := own(r)
		if err != nil {
			return nil, err
		}
		p := pages[r.Owner]
		out[i] = &OwnOf{Own: *x, Owner: r.Owner, Shown: p.Own == x.ID, Stopped: p.NoOwn}
	}
	slices.SortStableFunc(out, func(a, b *OwnOf) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

// TakeDown takes an own page away for good: the ready-made one is there
// instead, at the same address. With stop the owner can't publish another one
// until AllowOwn.
func (c *Campaigns) TakeDown(ctx context.Context, owner, id, reason string, stop bool) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return &FieldError{"reason", "say why, the owner reads it"}
	}
	if len([]rune(reason)) > 500 {
		return &FieldError{"reason", "keep it under 500 letters"}
	}
	x, _, err := c.Own(ctx, owner, id)
	if err != nil {
		return err
	}
	x.TakenDown, x.Reason = c.Now(), reason
	if err := c.put(ctx, owner, kindOwn, id, x.version, x); err != nil {
		return err
	}
	return c.page(ctx, owner, func(p *Page) error {
		if p.Own == id || stop {
			p.Own = ""
		}
		if stop {
			p.NoOwn = reason
		}
		return nil
	})
}

// AllowOwn lets an owner publish own pages again.
func (c *Campaigns) AllowOwn(ctx context.Context, owner string) error {
	return c.page(ctx, owner, func(p *Page) error { p.NoOwn = ""; return nil })
}
