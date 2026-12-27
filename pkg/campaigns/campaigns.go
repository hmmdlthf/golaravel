// Package campaigns tells an owner which of its posts, ads and leaflets bring
// customers. Each gets a link of its own; the app counts what happens there.
//
//	c, _ := campaigns.New(store)
//	x, err := c.Save(ctx, owner, campaigns.Campaign{Name: "Christmas post", Where: "Facebook"})
//	// the link: https://example.com/start/ + x.Code
//	c.Count(ctx, owner, x.ID, campaigns.Opened)
//
// Only numbers are kept: nothing about who opened a link. pkg/landing has a
// page to show there, and pkg/leads keeps who left their details
// (Lead.Campaign).
package campaigns

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"golang.org/x/text/unicode/norm"
)

var (
	// ErrNotFound is returned when the owner has no such campaign.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed it first.
	ErrConflict = records.ErrConflict
)

// FieldError is a value that can't be saved.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "campaigns: " + e.Field + ": " + e.Message }

// Campaign is one post, ad, leaflet or event.
type Campaign struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Where it is shown: "Facebook", "Leaflet".
	Where string `json:"where,omitempty"`
	// Topic is what its page is about, as the app calls it.
	Topic string `json:"topic,omitempty"`
	// Code is the end of its link. Save makes one from the name, and it
	// never changes: links are printed.
	Code string `json:"code"`
	// Ref is the app's own, such as a referral code that goes with it.
	Ref string `json:"ref,omitempty"`
	// Cost is what it cost, in minor units of Currency.
	Cost     int64  `json:"cost,omitempty"`
	Currency string `json:"currency,omitempty"`
	// Ended is there for one that is over. Its link keeps working.
	Ended     time.Time `json:"ended,omitzero"`
	CreatedAt time.Time `json:"created_at"`

	version int64
}

// What Count counts. An app may count more.
const (
	Opened = "opened" // the page was opened
)

// Page is what an owner decided about its page. The zero value is the page as
// the app makes it, switched off.
type Page struct {
	On bool `json:"on"`
	// Topic is what the page is about without a campaign.
	Topic string `json:"topic,omitempty"`
	// Headline and Text replace the app's.
	Headline string `json:"headline,omitempty"`
	Text     string `json:"text,omitempty"`
	// Thanks is what who left their details reads.
	Thanks string `json:"thanks,omitempty"`
	// HidePrices leaves the prices out.
	HidePrices bool `json:"hide_prices,omitempty"`

	// Theme is how it looks and Parts what is on it, in their order, as
	// pkg/landing calls them (nil: the theme's own).
	Theme string   `json:"theme,omitempty"`
	Parts []string `json:"parts,omitempty"`
	// About is a text about the owner. Points and Questions replace the
	// app's.
	About     string  `json:"about,omitempty"`
	Points    []Point `json:"points,omitempty"`
	Questions []Point `json:"questions,omitempty"`
	// Photos are the owner's, as the app stores them.
	Photos []string `json:"photos,omitempty"`
	// Lang is the language of the form and the buttons ("": the app's).
	Lang string `json:"lang,omitempty"`
	// Front shows it at the front of the owner's own website too.
	Front bool `json:"front,omitempty"`

	// Own is the ID of the page made elsewhere that is shown instead
	// (Publish). NoOwn says why the owner may not have one (TakeDown).
	Own   string `json:"own,omitempty"`
	NoOwn string `json:"no_own,omitempty"`

	version int64
}

// Point is a line with a sentence about it, or a question with its answer.
type Point struct {
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
}

// How much a page holds.
const (
	MaxPoints = 12
	MaxPhotos = 8
)

// PageID is what Count takes for visits without a campaign.
const PageID = "page"

const (
	kindCampaign = "campaign"
	kindPage     = "page"
	kindCount    = "count"
	// MaxCampaigns is how many one owner can keep.
	MaxCampaigns = 300
)

// Campaigns are those of all owners.
type Campaigns struct {
	store records.Store
	// Now is the clock.
	Now func() time.Time
}

// New keeps the campaigns in store (records.MemoryStore in tests).
func New(store records.Store) *Campaigns { return &Campaigns{store: store, Now: time.Now} }

// NewSQLStore keeps them in one table, <prefix>campaigns.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"campaigns")
}

func decode[T any](r records.Record, v *T) error {
	if err := json.Unmarshal(r.Body, v); err != nil {
		return fmt.Errorf("campaigns: %s %s: %w", r.Kind, r.ID, err)
	}
	return nil
}

func (c *Campaigns) put(ctx context.Context, owner, kind, id string, version int64, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: version, Body: body})
}

func campaign(r records.Record) (*Campaign, error) {
	x := &Campaign{}
	if err := decode(r, x); err != nil {
		return nil, err
	}
	x.ID, x.version = r.ID, r.Version
	return x, nil
}

// List are an owner's campaigns: running ones first, then the newest first.
func (c *Campaigns) List(ctx context.Context, owner string) ([]*Campaign, error) {
	rows, err := c.store.List(ctx, owner, kindCampaign)
	if err != nil {
		return nil, err
	}
	out := make([]*Campaign, len(rows))
	for i, r := range rows {
		if out[i], err = campaign(r); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Campaign) int {
		if e := cmp.Compare(btoi(!a.Ended.IsZero()), btoi(!b.Ended.IsZero())); e != 0 {
			return e
		}
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Campaign is one of them.
func (c *Campaigns) Campaign(ctx context.Context, owner, id string) (*Campaign, error) {
	r, err := c.store.Get(ctx, owner, kindCampaign, id)
	if err != nil {
		return nil, err
	}
	return campaign(r)
}

// ByCode finds the campaign of a link.
func (c *Campaigns) ByCode(ctx context.Context, owner, code string) (*Campaign, error) {
	list, err := c.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if strings.EqualFold(x.Code, code) {
			return x, nil
		}
	}
	return nil, ErrNotFound
}

// Save keeps a campaign: a new one without an ID, otherwise a change of the
// one that Campaign or List returned.
func (c *Campaigns) Save(ctx context.Context, owner string, x Campaign) (*Campaign, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"name", &x.Name, 100}, {"where", &x.Where, 60}, {"topic", &x.Topic, 100}, {"ref", &x.Ref, 100}, {"currency", &x.Currency, 3}} {
		*f.v = strings.TrimSpace(*f.v)
		if len([]rune(*f.v)) > f.max {
			return nil, &FieldError{f.name, fmt.Sprintf("keep it under %d letters", f.max)}
		}
	}
	if x.Name == "" {
		return nil, &FieldError{"name", "give it a name"}
	}
	if x.Cost < 0 {
		return nil, &FieldError{"cost", "an amount can't be below zero"}
	}
	list, err := c.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	if x.ID == "" {
		if len(list) >= MaxCampaigns {
			return nil, &FieldError{"name", "you have too many campaigns; delete one first"}
		}
		x.ID, x.version, x.CreatedAt = strings.ToLower(rand.Text()), 0, c.Now()
		base := slug(cmp.Or(x.Code, x.Name))
		if base == "" { // a name in Sinhala or Tamil letters
			base = strings.ToLower(rand.Text()[:6])
		}
		x.Code = base
		for n := 2; slices.ContainsFunc(list, func(o *Campaign) bool { return o.Code == x.Code }); n++ {
			x.Code = fmt.Sprintf("%s-%d", base, n)
		}
	} else {
		i := slices.IndexFunc(list, func(o *Campaign) bool { return o.ID == x.ID })
		if i < 0 {
			return nil, ErrNotFound
		}
		x.Code, x.CreatedAt = list[i].Code, list[i].CreatedAt
	}
	if err := c.put(ctx, owner, kindCampaign, x.ID, x.version, x); err != nil {
		return nil, err
	}
	x.version++
	return &x, nil
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r): // the accent of é
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 30 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

// Delete removes a campaign and its counts for good.
func (c *Campaigns) Delete(ctx context.Context, owner, id string) error {
	x, err := c.Campaign(ctx, owner, id)
	if err != nil {
		return err
	}
	if err := c.store.Delete(ctx, records.Record{Owner: owner, Kind: kindCampaign, ID: id, Version: x.version}); err != nil {
		return err
	}
	for range 5 {
		r, err := c.store.Get(ctx, owner, kindCount, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := c.store.Delete(ctx, r); !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return ErrConflict
}

// Page is what the owner decided about its page.
func (c *Campaigns) Page(ctx context.Context, owner string) (Page, error) {
	var p Page
	r, err := c.store.Get(ctx, owner, kindPage, PageID)
	if errors.Is(err, ErrNotFound) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	err = decode(r, &p)
	p.version = r.Version
	return p, err
}

// SavePage keeps a change of what Page returned.
func (c *Campaigns) SavePage(ctx context.Context, owner string, p Page) error {
	if owner == "" {
		return ErrNotFound
	}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"headline", &p.Headline, 120}, {"text", &p.Text, 1000}, {"thanks", &p.Thanks, 300}, {"topic", &p.Topic, 100}, {"about", &p.About, 2000}, {"theme", &p.Theme, 30}, {"lang", &p.Lang, 20}} {
		*f.v = strings.TrimSpace(strings.ReplaceAll(*f.v, "\r\n", "\n"))
		if len([]rune(*f.v)) > f.max {
			return &FieldError{f.name, fmt.Sprintf("keep it under %d letters", f.max)}
		}
	}
	var err error
	if p.Points, err = points("points", p.Points); err != nil {
		return err
	}
	if p.Questions, err = points("questions", p.Questions); err != nil {
		return err
	}
	if len(p.Photos) > MaxPhotos {
		return &FieldError{"photos", fmt.Sprintf("at most %d photos", MaxPhotos)}
	}
	return c.put(ctx, owner, kindPage, PageID, p.version, p)
}

func points(field string, list []Point) ([]Point, error) {
	var out []Point
	for _, x := range list {
		x.Title, x.Text = strings.TrimSpace(x.Title), strings.TrimSpace(strings.ReplaceAll(x.Text, "\r\n", "\n"))
		switch {
		case x == Point{}:
			continue
		case x.Title == "":
			return nil, &FieldError{field, "give each one a title"}
		case len([]rune(x.Title)) > 150 || len([]rune(x.Text)) > 800:
			return nil, &FieldError{field, "keep titles under 150 letters, and texts under 800"}
		}
		out = append(out, x)
	}
	if len(out) > MaxPoints {
		return nil, &FieldError{field, fmt.Sprintf("at most %d", MaxPoints)}
	}
	return out, nil
}

// Count adds one to a number of a campaign (PageID: of the page itself).
func (c *Campaigns) Count(ctx context.Context, owner, id, what string) error {
	for try := 0; ; try++ {
		n := map[string]int{}
		r, err := c.store.Get(ctx, owner, kindCount, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil {
			if err := decode(r, &n); err != nil {
				return err
			}
		}
		n[what]++
		if err = c.put(ctx, owner, kindCount, id, r.Version, n); !errors.Is(err, ErrConflict) || try == 20 {
			return err
		}
	}
}

// Counts are the numbers of all campaigns of an owner, by ID and what was
// counted.
func (c *Campaigns) Counts(ctx context.Context, owner string) (map[string]map[string]int, error) {
	rows, err := c.store.List(ctx, owner, kindCount)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	for _, r := range rows {
		n := map[string]int{}
		if err := decode(r, &n); err != nil {
			return nil, err
		}
		out[r.ID] = n
	}
	return out, nil
}
