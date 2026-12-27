// Package planner is the days of a small team: who does what when, together
// with what other parts of the app already know has to be done, and who is on
// leave.
//
//	p, err := planner.New(planner.Options{Store: store, Also: []planner.Source{planner.LeadFollowUps(leads)}})
//	t, err := p.Add(ctx, owner, planner.Task{Kind: planner.Visit, Title: "Install the printer", Day: "2026-12-28", Time: "10:00", UserID: "7"})
//	list, err := p.Plan(ctx, owner)                       // everyone's, the first to do first
//	_, err = p.Done(ctx, owner, t.ID, "Nimal", "It prints") // a repeating task comes back by itself
//	l, err := p.Ask(ctx, owner, planner.Leave{UserID: "7", Type: "annual", From: "2027-01-04", To: "2027-01-06"})
//	l, err = p.Decide(ctx, owner, l.ID, true, "Kamal", "")
//
// An owner is whose team it is, usually a tenant id; every call is limited to
// one. Days are written 2006-01-02 and times 15:04.
package planner

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

var (
	// ErrNotFound is returned for a record this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed the record first.
	ErrConflict = records.ErrConflict
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "planner: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// planner_records.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"planner_records")
}

// Kinds of things to do.
const (
	Todo  = "task"
	Visit = "visit"
	Call  = "call"
	// FollowUp is what a Source brings.
	FollowUp = "follow_up"
	// Away is a day somebody is on leave.
	Away = "away"
)

// How often a task comes back.
const (
	Daily   = "day"
	Weekly  = "week"
	Monthly = "month"
)

const (
	kindTask    = "task"
	kindLeave   = "leave"
	kindRules   = "leave_rules"
	kindMorning = "morning"
	dayForm     = time.DateOnly
	timeForm    = "15:04"
)

// Task is something somebody has to do on a day.
type Task struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // Todo, Visit or Call
	Title string `json:"title"`
	Day   string `json:"day"`
	Time  string `json:"time,omitempty"`
	// UserID is who does it, by sign-in ("": nobody yet).
	UserID string `json:"user_id,omitempty"`
	// About is the customer it is for: a name, and the app's own key.
	About    string `json:"about,omitempty"`
	AboutKey string `json:"about_key,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Place    string `json:"place,omitempty"`
	Note     string `json:"note,omitempty"`
	// Repeat is Daily, Weekly, Monthly or "": once it is done, the next one
	// is there.
	Repeat string `json:"repeat,omitempty"`
	// Monthday is the day a monthly task started on, for short months.
	Monthday int       `json:"monthday,omitempty"`
	By       string    `json:"by,omitempty"` // who planned it, a name
	DoneAt   time.Time `json:"done_at,omitzero"`
	DoneBy   string    `json:"done_by,omitempty"`
	// Result is what came of it.
	Result    string    `json:"result,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	version int64
}

// IsDone reports whether it was done.
func (t *Task) IsDone() bool { return !t.DoneAt.IsZero() }

// Item is one line of a plan.
type Item struct {
	// Key names it: "task:" and the task's ID, "leave:", the leave's ID and
	// the day, or what a Source calls it.
	Key    string
	Kind   string
	Title  string
	Day    string
	Time   string
	UserID string
	About  string
	Phone  string
	Place  string
	Note   string
	// Late says its day has passed.
	Late bool
	// Away says who should do it is on leave that day.
	Away bool
	Done bool
	// Task is there when it is one.
	Task *Task
}

// Source is something else that has a day, such as the follow-ups of a list
// of leads: all that is open, of everyone.
type Source func(ctx context.Context, owner string) ([]Item, error)

// Options configure a Planner. Store is required.
type Options struct {
	Store records.Store
	// Also is what comes from other parts of the app.
	Also []Source
	// Types are the kinds of leave (default DefaultLeave).
	Types []LeaveType
	// Rules are an owner's until it chose its own. nil: Sunday is the day of
	// rest, and nobody counts the days.
	Rules func(ctx context.Context, owner string) Rules
	// Location is where days start (default UTC) and Now the time.
	Location *time.Location
	Now      func() time.Time
}

// Planner keeps the tasks and the leave of all owners.
type Planner struct{ o Options }

// New checks the options.
func New(o Options) (*Planner, error) {
	if o.Store == nil {
		return nil, errors.New("planner: Store is required")
	}
	if len(o.Types) == 0 {
		o.Types = DefaultLeave()
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Planner{o}, nil
}

// Today is the day it is where the owners are; add moves it.
func (p *Planner) Today(add int) string {
	return p.o.Now().In(p.o.Location).AddDate(0, 0, add).Format(dayForm)
}

func list[T any](ctx context.Context, p *Planner, owner, kind string, version func(*T, int64)) ([]*T, error) {
	if owner == "" {
		return nil, nil
	}
	recs, err := p.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]*T, len(recs))
	for i, r := range recs {
		out[i] = new(T)
		if err := json.Unmarshal(r.Body, out[i]); err != nil {
			return nil, fmt.Errorf("planner: %s: %w", r.ID, err)
		}
		version(out[i], r.Version)
	}
	return out, nil
}

func get[T any](ctx context.Context, p *Planner, owner, kind, id string, version func(*T, int64)) (*T, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := p.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return nil, err
	}
	x := new(T)
	if err := json.Unmarshal(r.Body, x); err != nil {
		return nil, err
	}
	version(x, r.Version)
	return x, nil
}

func (p *Planner) put(ctx context.Context, owner, kind, id string, version *int64, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := p.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: *version, Body: body}); err != nil {
		return err
	}
	*version++
	return nil
}

func recordOf(owner, kind, id string, version int64) records.Record {
	return records.Record{Owner: owner, Kind: kind, ID: id, Version: version}
}

func taskVersion(t *Task, v int64) { t.version = v }

// Tasks are all of the owner's, done ones too, in no particular order.
func (p *Planner) Tasks(ctx context.Context, owner string) ([]*Task, error) {
	return list(ctx, p, owner, kindTask, taskVersion)
}

// Task is one of the owner's.
func (p *Planner) Task(ctx context.Context, owner, id string) (*Task, error) {
	return get(ctx, p, owner, kindTask, id, taskVersion)
}

func (p *Planner) check(t *Task) error {
	for _, s := range []*string{&t.Title, &t.Day, &t.Time, &t.About, &t.Phone, &t.Place, &t.Note, &t.Result} {
		*s = strings.TrimSpace(*s)
	}
	t.Kind = cmp.Or(t.Kind, Todo)
	day, err := time.Parse(dayForm, t.Day)
	switch {
	case t.Title == "":
		return invalid("title", "say what has to be done")
	case !slices.Contains([]string{Todo, Visit, Call}, t.Kind):
		return invalid("kind", "choose what it is")
	case err != nil:
		return invalid("day", "choose a day")
	case !slices.Contains([]string{"", Daily, Weekly, Monthly}, t.Repeat):
		return invalid("repeat", "choose how often")
	}
	if t.Time != "" {
		at, err := time.Parse(timeForm, t.Time)
		if err != nil {
			if at, err = time.Parse("15:04:05", t.Time); err != nil {
				return invalid("time", "write the time like 14:30")
			}
		}
		t.Time = at.Format(timeForm)
	}
	for field, s := range map[string]struct {
		v   string
		max int
	}{"title": {t.Title, 200}, "about": {t.About, 200}, "phone": {t.Phone, 60}, "place": {t.Place, 300}, "note": {t.Note, 5000}, "result": {t.Result, 5000}} {
		if len([]rune(s.v)) > s.max {
			return invalid(field, "that is too long")
		}
	}
	if t.Repeat != Monthly {
		t.Monthday = 0
	} else if t.Monthday == 0 {
		t.Monthday = day.Day()
	}
	return nil
}

// Add plans a task.
func (p *Planner) Add(ctx context.Context, owner string, t Task) (*Task, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	t.ID, t.version, t.CreatedAt = strings.ToLower(rand.Text()), 0, p.o.Now()
	t.DoneAt, t.DoneBy, t.Result, t.Monthday = time.Time{}, "", "", 0
	if err := p.check(&t); err != nil {
		return nil, err
	}
	return &t, p.put(ctx, owner, kindTask, t.ID, &t.version, t)
}

// Update changes a task: fn gets the current one, and again if someone else
// was quicker.
func (p *Planner) Update(ctx context.Context, owner, id string, fn func(t *Task) error) (*Task, error) {
	for try := 0; ; try++ {
		t, err := p.Task(ctx, owner, id)
		if err != nil {
			return nil, err
		}
		was := *t
		if err := fn(t); err != nil {
			return nil, err
		}
		t.ID, t.CreatedAt, t.version = was.ID, was.CreatedAt, was.version // what only this package changes
		if t.Day != was.Day || t.Repeat != was.Repeat {
			t.Monthday = 0
		}
		if err := p.check(t); err != nil {
			return nil, err
		}
		err = p.put(ctx, owner, kindTask, id, &t.version, t)
		if errors.Is(err, ErrConflict) && try < 5 {
			continue
		}
		if err != nil {
			return nil, err
		}
		return t, nil
	}
}

// Done says a task was done, by whom (a name) and what came of it. The next
// one of a repeating task is planned.
func (p *Planner) Done(ctx context.Context, owner, id, by, result string) (*Task, error) {
	t, err := p.Task(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if t.IsDone() {
		return t, nil
	}
	if t.Repeat != "" {
		// first the next one, so that a task never stops coming back; it has
		// an ID of its own, so it is there once
		root, n, _ := strings.Cut(t.ID, ".")
		i, _ := strconv.Atoi(n)
		next := *t
		next.ID, next.version, next.CreatedAt, next.Result = fmt.Sprintf("%s.%d", root, i+1), 0, p.o.Now(), ""
		next.Day = p.next(t)
		if err := p.put(ctx, owner, kindTask, next.ID, &next.version, next); err != nil && !errors.Is(err, ErrConflict) {
			return nil, err
		}
	}
	return p.Update(ctx, owner, id, func(t *Task) error {
		if !t.IsDone() {
			t.DoneAt, t.DoneBy, t.Result = p.o.Now(), by, result
		}
		return nil
	})
}

// next is the day a repeating task comes back: the first of its days after
// today, so that a task that was forgotten doesn't come back late.
func (p *Planner) next(t *Task) string {
	at, _ := time.Parse(dayForm, t.Day)
	today, day := p.Today(0), t.Day
	for i := 1; day <= t.Day || day <= today; i++ {
		switch t.Repeat {
		case Daily:
			day = at.AddDate(0, 0, i).Format(dayForm)
		case Weekly:
			day = at.AddDate(0, 0, 7*i).Format(dayForm)
		default:
			first := time.Date(at.Year(), at.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC)
			last := first.AddDate(0, 1, -1).Day()
			day = first.AddDate(0, 0, min(cmp.Or(t.Monthday, at.Day()), last)-1).Format(dayForm)
		}
	}
	return day
}

// Reopen says a task wasn't done after all.
func (p *Planner) Reopen(ctx context.Context, owner, id string) (*Task, error) {
	return p.Update(ctx, owner, id, func(t *Task) error {
		t.DoneAt, t.DoneBy, t.Result, t.Repeat = time.Time{}, "", "", "" // the next one is planned already
		return nil
	})
}

// Delete takes a task off the plan for good.
func (p *Planner) Delete(ctx context.Context, owner, id string) error {
	t, err := p.Task(ctx, owner, id)
	if err != nil {
		return err
	}
	return p.o.Store.Delete(ctx, recordOf(owner, kindTask, id, t.version))
}

// GiveAll gives everything a person still has to do to someone else, and
// returns how much that was.
func (p *Planner) GiveAll(ctx context.Context, owner, from, to string) (int, error) {
	all, err := p.Tasks(ctx, owner)
	if err != nil || from == "" || from == to {
		return 0, err
	}
	n := 0
	for _, t := range all {
		if t.UserID != from || t.IsDone() {
			continue
		}
		if _, err := p.Update(ctx, owner, t.ID, func(t *Task) error { t.UserID = to; return nil }); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// awayAhead is for how many days a plan shows who is on leave.
const awayAhead = 14

// Plan is everything of an owner that has a day: tasks, what the Sources
// bring, and who is on leave in the next two weeks. What is open comes first,
// by day and time, then what was done, the last first.
func (p *Planner) Plan(ctx context.Context, owner string) ([]Item, error) {
	if owner == "" {
		return nil, nil
	}
	tasks, err := p.Tasks(ctx, owner)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, t := range tasks {
		out = append(out, Item{Key: "task:" + t.ID, Kind: t.Kind, Title: t.Title, Day: t.Day, Time: t.Time, UserID: t.UserID, About: t.About,
			Phone: t.Phone, Place: t.Place, Note: t.Note, Done: t.IsDone(), Task: t})
	}
	for _, s := range p.o.Also {
		more, err := s(ctx, owner)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	leaves, err := p.Leaves(ctx, owner)
	if err != nil {
		return nil, err
	}
	rules, err := p.Rules(ctx, owner)
	if err != nil {
		return nil, err
	}
	today := p.Today(0)
	away := map[string]bool{}
	for _, l := range leaves {
		if l.State != Approved {
			continue
		}
		for _, d := range rules.days(l.From, l.To) {
			away[l.UserID+" "+d] = !l.Half
			if d >= today && d < p.Today(awayAhead) {
				title := "On leave"
				if l.Half {
					title = "On leave, half a day"
				}
				out = append(out, Item{Key: "leave:" + l.ID + ":" + d, Kind: Away, Title: title, Day: d, UserID: l.UserID})
			}
		}
	}
	for i := range out {
		x := &out[i]
		x.Late = !x.Done && x.Day < today
		x.Away = !x.Done && x.Kind != Away && x.UserID != "" && away[x.UserID+" "+x.Day]
	}
	slices.SortStableFunc(out, func(a, b Item) int {
		if a.Done != b.Done {
			if b.Done {
				return -1
			}
			return 1
		}
		if a.Done {
			return b.Task.DoneAt.Compare(a.Task.DoneAt)
		}
		// without a time it is for the whole day
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.Time, b.Time), cmp.Compare(a.Title, b.Title), cmp.Compare(a.Key, b.Key))
	})
	return out, nil
}

// Morning gives send the tasks each person has today, with those that are
// late, by user ("" is nobody's), once a day for an owner. What only the
// Sources bring is left to them.
func (p *Planner) Morning(ctx context.Context, owner string, send func(byUser map[string][]Item)) error {
	type sent struct {
		Day     string `json:"day"`
		version int64
	}
	today := p.Today(0)
	last, err := get(ctx, p, owner, kindMorning, kindMorning, func(s *sent, v int64) { s.version = v })
	if errors.Is(err, ErrNotFound) {
		last, err = &sent{}, nil
	}
	if err != nil || last.Day >= today {
		return err
	}
	plan, err := p.Plan(ctx, owner)
	if err != nil {
		return err
	}
	by := map[string][]Item{}
	for _, x := range plan {
		if x.Task != nil && !x.Done && !x.Away && x.Day <= today {
			by[x.UserID] = append(by[x.UserID], x)
		}
	}
	if len(by) == 0 {
		return nil // later today there may be something
	}
	last.Day = today
	if err := p.put(ctx, owner, kindMorning, kindMorning, &last.version, last); err != nil {
		if errors.Is(err, ErrConflict) {
			return nil // another server just did
		}
		return err
	}
	send(by)
	return nil
}
