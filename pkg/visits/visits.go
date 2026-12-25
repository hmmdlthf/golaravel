// Package visits shows an app's owner where visitors come from, what they
// look at and at which step they stop, without a third party.
//
//	rec, _ := visits.New(visits.Config{Store: store, Funnels: funnels})
//	rec.Routes(app.Router)       // the script, and where it reports to
//	rec.Tag()                    // the <script> for the pages
//	rec.Goal(ctx, r, "applied", visits.Who{...}) // what the server knows
//
// A visitor is a random number in a first-party cookie. No IP address is
// stored, and nothing typed in a form is ever sent: only the names of the
// fields. Browsers that ask not to be tracked (Global Privacy Control, Do Not
// Track) and known bots are left out. A visitor stays anonymous until the app
// says who it is, usually when a form is sent.
package visits

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// Kinds of events. The browser reports all but Goal.
const (
	Page    = "page"    // opened a page; the name is its path
	Leave   = "leave"   // looked at a page for Event.Seconds
	Click   = "click"   // pressed something with data-visit="name"
	Section = "section" // reached a part with data-visit-section="name"
	Start   = "start"   // began to fill in the form with data-visit-form="name"
	Field   = "field"   // moved on to the form's field Event.Value
	Submit  = "submit"  // pressed the form's button (it may still be refused)
	Goal    = "goal"    // recorded by the server with Recorder.Goal
)

var browserKinds = map[string]bool{Page: true, Leave: true, Click: true, Section: true, Start: true, Field: true, Submit: true}

// Match is an event that counts for a step. A Name that ends in * matches
// every name that starts with the rest.
type Match struct{ Kind, Name string }

// Step is one stage on the way to a goal, reached with any of its events.
type Step struct {
	Key, Name string
	Any       []Match
}

// Funnel is the stages people go through, first to last. Who reaches a step
// counts for all steps before it, also when they skipped some.
type Funnel struct {
	Key, Name string
	Steps     []Step
}

func (f *Funnel) step(key string) int {
	for i, s := range f.Steps {
		if s.Key == key {
			return i + 1
		}
	}
	return 0
}

// Who is a visitor the app knows, such as {"partner", "ptn_1", "Kandy Tech"}.
type Who struct{ Kind, ID, Name string }

func (w Who) key() string { return w.Kind + ":" + w.ID }

// Config configures a Recorder. Store is required.
type Config struct {
	Store   *SQLStore
	Funnels []Funnel

	// Prefix is where Routes answers (default "/visits").
	Prefix string
	// Cookie is the cookie's name (default "visit"), CookieDays how long it
	// lasts after the last visit (default 90).
	Cookie     string
	CookieDays int
	// Insecure lets the cookie travel over plain HTTP, for development.
	Insecure bool
	// KeepDays is how long a visitor is kept after the last visit (default
	// 365).
	KeepDays int
	// PageName names a path, for example without a token in it. "" leaves the
	// page out. nil records every path as it is.
	PageName func(path string) string
	// Now is the clock (nil: time.Now).
	Now func() time.Time
}

// Recorder records visits and reports on them.
type Recorder struct {
	cfg   Config
	store *SQLStore
}

// New checks the configuration.
func New(cfg Config) (*Recorder, error) {
	if cfg.Store == nil {
		return nil, errors.New("visits: Store is required")
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "/visits"
	}
	if cfg.Cookie == "" {
		cfg.Cookie = "visit"
	}
	if cfg.CookieDays <= 0 {
		cfg.CookieDays = 90
	}
	if cfg.KeepDays <= 0 {
		cfg.KeepDays = 365
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	seen := map[string]bool{}
	for _, f := range cfg.Funnels {
		if f.Key == "" || seen[f.Key] || len(f.Steps) == 0 {
			return nil, fmt.Errorf("visits: funnel %q needs a key of its own and steps", f.Key)
		}
		seen[f.Key] = true
		steps := map[string]bool{}
		for _, s := range f.Steps {
			if s.Key == "" || steps[s.Key] || len(s.Any) == 0 {
				return nil, fmt.Errorf("visits: step %q of funnel %q needs a key of its own and events", s.Key, f.Key)
			}
			steps[s.Key] = true
		}
	}
	return &Recorder{cfg: cfg, store: cfg.Store}, nil
}

// Funnels are the configured funnels.
func (r *Recorder) Funnels() []Funnel { return r.cfg.Funnels }

// KeepDays is how long visitors are kept.
func (r *Recorder) KeepDays() int { return r.cfg.KeepDays }

// OffPath is the page that stops recording the browser it is opened in;
// OnPath starts it again.
func (r *Recorder) OffPath() string { return r.cfg.Prefix + "/off" }

// OnPath undoes OffPath.
func (r *Recorder) OnPath() string { return r.cfg.Prefix + "/on" }

func (r *Recorder) funnel(key string) (*Funnel, error) {
	for i := range r.cfg.Funnels {
		if r.cfg.Funnels[i].Key == key {
			return &r.cfg.Funnels[i], nil
		}
	}
	return nil, fmt.Errorf("visits: no funnel %q", key)
}

// Visitor is one browser. Source, Medium and Campaign are where it first came
// from: an ad's utm_ labels, the ad network of a click, or the website that
// linked here. Source "direct" means the browser didn't say.
type Visitor struct {
	ID                       string
	FirstAt, LastAt          time.Time
	Source, Medium, Campaign string
	Landing                  string // the first page
	Device                   string // "phone", "tablet" or "computer"
	Who                      Who    // empty: anonymous
	// Reached is the number of the furthest step of the funnel asked for,
	// from 1; 0 when it reached none.
	Reached int
}

// Event is one thing a visitor did.
type Event struct {
	At                time.Time
	Kind, Name, Value string
	Seconds           int
}

// Direct is the Source of visitors who came without a link that says where
// from.
const Direct = "direct"

// Query limits a report to visitors who first came between From and To (zero:
// no limit), and to a source or campaign.
type Query struct {
	From, To         time.Time
	Source, Campaign string
}

// StepCount is one line of a funnel: who got at least here, and who got no
// further.
type StepCount struct {
	Step
	Reached, Stopped int
}

// Funnel counts the steps of a funnel.
func (r *Recorder) Funnel(ctx context.Context, key string, q Query) ([]StepCount, error) {
	f, err := r.funnel(key)
	if err != nil {
		return nil, err
	}
	groups, err := r.store.sources(ctx, f, q)
	if err != nil {
		return nil, err
	}
	out := make([]StepCount, len(f.Steps))
	for i, s := range f.Steps {
		out[i].Step = s
	}
	for _, g := range groups {
		for i := range g.reached {
			out[i].Reached += g.count
		}
		out[g.reached-1].Stopped += g.count
	}
	return out, nil
}

// SourceCount is what came from one source, medium and campaign. Reached has
// the visitors at each step of the funnel.
type SourceCount struct {
	Source, Medium, Campaign string
	Reached                  []int
}

// Sources compares where the visitors of a funnel came from, most first.
func (r *Recorder) Sources(ctx context.Context, key string, q Query) ([]SourceCount, error) {
	f, err := r.funnel(key)
	if err != nil {
		return nil, err
	}
	groups, err := r.store.sources(ctx, f, q)
	if err != nil {
		return nil, err
	}
	at := map[[3]string]int{}
	var out []SourceCount
	for _, g := range groups {
		k := [3]string{g.source, g.medium, g.campaign}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, SourceCount{g.source, g.medium, g.campaign, make([]int, len(f.Steps))})
		}
		for s := range g.reached {
			out[i].Reached[s] += g.count
		}
	}
	sortSources(out)
	return out, nil
}

// PageCount is how one page was used. Last is for how many visitors it was
// the last page they opened.
type PageCount struct {
	Path                  string
	Visitors, Views, Last int
	Seconds               int // looked at, all visitors together
}

// Pages lists the pages visitors opened, most visitors first.
func (r *Recorder) Pages(ctx context.Context, q Query) ([]PageCount, error) {
	return r.store.pages(ctx, q)
}

// VisitorQuery filters Visitors.
type VisitorQuery struct {
	Query
	// Funnel fills Visitor.Reached and leaves out who reached none of its
	// steps. StoppedAt keeps those whose furthest step it is.
	Funnel, StoppedAt string
	Known             bool   // only visitors the app knows
	Search            string // in the name, source and campaign
	Limit, Offset     int    // Limit 0: 50
}

// Visitors lists visitors, latest first, and how many match.
func (r *Recorder) Visitors(ctx context.Context, q VisitorQuery) ([]Visitor, int, error) {
	var f *Funnel
	if q.Funnel != "" {
		var err error
		if f, err = r.funnel(q.Funnel); err != nil {
			return nil, 0, err
		}
		if q.StoppedAt != "" && f.step(q.StoppedAt) == 0 {
			return nil, 0, fmt.Errorf("visits: funnel %q has no step %q", q.Funnel, q.StoppedAt)
		}
	}
	return r.store.visitors(ctx, f, q)
}

// Visitor returns one visitor with everything it did, oldest first. funnel
// ("" for none) fills Reached.
func (r *Recorder) Visitor(ctx context.Context, id, funnel string) (*Visitor, []Event, error) {
	var f *Funnel
	if funnel != "" {
		var err error
		if f, err = r.funnel(funnel); err != nil {
			return nil, nil, err
		}
	}
	return r.store.visitor(ctx, f, id)
}

// ErrNotFound: there is no such visitor.
var ErrNotFound = errors.New("visits: visitor not found")

// Forget deletes a visitor and all it did.
func (r *Recorder) Forget(ctx context.Context, id string) error { return r.store.forget(ctx, id) }

// GoalFor records a goal of someone Goal named before, such as an application
// approved days later. It does nothing for anyone else.
func (r *Recorder) GoalFor(ctx context.Context, who Who, name string) error {
	id, err := r.store.whoVisitor(ctx, who)
	if err != nil || id == "" {
		return err
	}
	return r.store.add(ctx, id, []Event{{At: r.cfg.Now(), Kind: Goal, Name: name, Value: who.key()}}, false)
}

// Prune deletes visitors whose last visit is longer ago than KeepDays.
func (r *Recorder) Prune(ctx context.Context) error {
	return r.store.prune(ctx, r.cfg.Now().AddDate(0, 0, -r.cfg.KeepDays))
}

// Start prunes now and once a day until ctx ends.
func (r *Recorder) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			if err := r.Prune(ctx); err != nil && ctx.Err() == nil {
				slog.Error("visits: prune", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9/][A-Za-z0-9:._/\-]{0,119}$`)

// clip makes a label from the outside safe to store and show.
func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == 0xfffd {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}
