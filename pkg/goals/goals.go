// Package goals gives the people who sell for a small business a goal for
// each month, and works out their commission from what they sold.
//
//	g, err := goals.New(goals.Options{Store: store, Sales: goals.WonLeads(leads, nil)})
//	err = g.Save(ctx, owner, userID, goals.Terms{From: "2026-12", Goal: 5, Each: 1_000_00, Bonus: 5_000_00, Currency: "LKR"})
//	list, err := g.Month(ctx, owner, "2026-12") // who sold how much, and what they earn with it
//
//	pr, err := payroll.New(payroll.Options{Store: store, Earned: g.Earned}) // on their payslips by itself
//
// What somebody gets may change every month; months that are over keep what
// was agreed then. An owner is whose people they are, usually a tenant id.
// Amounts are integers in the currency's minor unit.
package goals

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/payroll"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// MonthLayout is how a month is written.
const MonthLayout = "2006-01"

const kind = "goal"

// ErrConflict is returned when someone else changed the goal first.
var ErrConflict = records.ErrConflict

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Terms are what somebody is asked for and gets in a month.
type Terms struct {
	// From is the first month they count for, until the next Terms.
	From string `json:"from"`
	// Goal is how many sales are asked for (0: no goal).
	Goal int `json:"goal,omitempty"`
	// Each is the commission of one sale, and Rate a part of what the sale is
	// worth, in hundredths of a percent (1000 is 10%). Both can be set.
	Each int64 `json:"each,omitempty"`
	Rate int64 `json:"rate,omitempty"`
	// Bonus comes on top when the goal is reached.
	Bonus    int64  `json:"bonus,omitempty"`
	Currency string `json:"currency"`
	By       string `json:"by,omitempty"`
}

// None reports whether nothing is asked for or paid.
func (t Terms) None() bool { return t.Goal == 0 && t.Each == 0 && t.Rate == 0 }

// of is the commission of a sale.
func (t Terms) of(s Sale) int64 {
	n := t.Each
	if s.Currency == t.Currency && s.Worth > 0 {
		n += (s.Worth*t.Rate + 5000) / 10000
	}
	return n
}

// Sale is something somebody sold.
type Sale struct {
	// ID names it. A sale is paid once, also when its day changes.
	ID     string
	UserID string
	Name   string // the customer
	Day    string // "2026-12-24"
	// Worth is what a Rate is taken of.
	Worth    int64
	Currency string
	// Proof says how it is known, for whoever pays the commission.
	Proof string
	// Commission is worked out by Month.
	Commission int64
}

// Standing is how somebody did in a month.
type Standing struct {
	UserID string
	Month  string
	Terms  Terms
	Sales  []Sale // the last one first
	// Commission is that of the Sales; Bonus is set once the goal is reached.
	Commission, Bonus int64
}

// Reached reports whether there was a goal and it was reached.
func (s *Standing) Reached() bool { return s.Terms.Goal > 0 && len(s.Sales) >= s.Terms.Goal }

// Total is what they earned.
func (s *Standing) Total() int64 { return s.Commission + s.Bonus }

// Options configure Goals. Store and Sales are required.
type Options struct {
	Store records.Store
	// Sales are all sales of an owner's people since the first day given.
	Sales func(ctx context.Context, owner, since string) ([]Sale, error)
	// Location is where days start (default UTC) and Now the time.
	Location *time.Location
	Now      func() time.Time
}

// Goals keeps what was agreed with everyone.
type Goals struct{ o Options }

// New returns Goals.
func New(o Options) (*Goals, error) {
	if o.Store == nil || o.Sales == nil {
		return nil, errors.New("goals: Store and Sales are required")
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Goals{o}, nil
}

// NewSQLStore keeps them in db; prefix (optional) is prepended to the name of
// the table, goal_records.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"goal_records")
}

// ThisMonth is the month it is where the business is; add moves it.
func (g *Goals) ThisMonth(add int) string {
	now := g.o.Now().In(g.o.Location)
	return time.Date(now.Year(), now.Month()+time.Month(add), 1, 0, 0, 0, 0, time.UTC).Format(MonthLayout)
}

// deal is everything agreed with one person, the oldest first.
type deal struct {
	UserID string  `json:"user_id"`
	Terms  []Terms `json:"terms"`

	version int64
}

func (d *deal) in(month string) Terms {
	var out Terms
	for _, t := range d.Terms {
		if t.From <= month {
			out = t
		}
	}
	return out
}

func (g *Goals) deals(ctx context.Context, owner string) ([]deal, error) {
	if owner == "" {
		return nil, records.ErrNotFound
	}
	list, err := g.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]deal, len(list))
	for i, r := range list {
		if err := json.Unmarshal(r.Body, &out[i]); err != nil {
			return nil, fmt.Errorf("goals: %s: %w", r.ID, err)
		}
		out[i].version = r.Version
	}
	return out, nil
}

// Save agrees on t with a person, from the month t.From on: this month, the
// next, or an earlier one while nothing was agreed yet. Terms of later months
// are replaced. Empty Terms end them.
func (g *Goals) Save(ctx context.Context, owner, userID string, t Terms) error {
	t.Currency = strings.ToUpper(strings.TrimSpace(t.Currency))
	_, err := time.Parse(MonthLayout, t.From)
	switch {
	case userID == "":
		return invalid("user_id", "choose who it is for")
	case err != nil:
		return invalid("from", "choose a month")
	case t.Goal < 0 || t.Goal > 100000:
		return invalid("goal", "this can't be a goal")
	case t.Each < 0:
		return invalid("each", "this can't be below zero")
	case t.Rate < 0 || t.Rate > 10000:
		return invalid("rate", "enter a percentage from 0 to 100")
	case t.Bonus < 0:
		return invalid("bonus", "this can't be below zero")
	case t.Bonus > 0 && t.Goal == 0:
		return invalid("goal", "say how many sales the bonus is for")
	case len(t.Currency) != 3:
		return invalid("currency", "choose a currency")
	}
	list, err := g.deals(ctx, owner)
	if err != nil {
		return err
	}
	d := deal{UserID: userID}
	if i := slices.IndexFunc(list, func(x deal) bool { return x.UserID == userID }); i >= 0 {
		d = list[i]
	}
	if len(d.Terms) > 0 && t.From < g.ThisMonth(0) {
		return invalid("from", "months that are over keep what was agreed")
	}
	d.Terms = append(slices.DeleteFunc(d.Terms, func(x Terms) bool { return x.From >= t.From }), t)
	body, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return g.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: userID, Version: d.version, Body: body})
}

// Terms are what is agreed for a month, by user. Who has none is left out.
func (g *Goals) Terms(ctx context.Context, owner, month string) (map[string]Terms, error) {
	list, err := g.deals(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := map[string]Terms{}
	for _, d := range list {
		if t := d.in(month); !t.None() {
			out[d.UserID] = t
		}
	}
	return out, nil
}

// standings are everyone's since a month ("": since the first Terms), the
// newest month first, for the months anything was agreed for.
func (g *Goals) standings(ctx context.Context, owner, since string) ([]*Standing, error) {
	list, err := g.deals(ctx, owner)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	first := ""
	for _, d := range list {
		if len(d.Terms) > 0 && (first == "" || d.Terms[0].From < first) {
			first = d.Terms[0].From
		}
	}
	since = max(since, first)
	now := g.ThisMonth(0)
	if first == "" || since > now {
		return nil, nil
	}
	sales, err := g.o.Sales(ctx, owner, since+"-01")
	if err != nil {
		return nil, err
	}
	by := map[string][]Sale{}
	for _, s := range sales {
		if len(s.Day) == len(time.DateOnly) {
			k := s.UserID + " " + s.Day[:7]
			by[k] = append(by[k], s)
		}
	}
	var out []*Standing
	at, err := time.Parse(MonthLayout, since)
	if err != nil {
		return nil, err
	}
	for ; at.Format(MonthLayout) <= now; at = at.AddDate(0, 1, 0) {
		month := at.Format(MonthLayout)
		for _, d := range list {
			t := d.in(month)
			if t.None() {
				continue
			}
			st := &Standing{UserID: d.UserID, Month: month, Terms: t, Sales: by[d.UserID+" "+month]}
			slices.SortStableFunc(st.Sales, func(a, b Sale) int { return cmp.Or(strings.Compare(b.Day, a.Day), strings.Compare(a.ID, b.ID)) })
			for i := range st.Sales {
				st.Sales[i].Commission = t.of(st.Sales[i])
				st.Commission += st.Sales[i].Commission
			}
			if st.Reached() {
				st.Bonus = t.Bonus
			}
			out = append(out, st)
		}
	}
	slices.SortStableFunc(out, func(a, b *Standing) int {
		return cmp.Or(strings.Compare(b.Month, a.Month), cmp.Compare(len(b.Sales), len(a.Sales)), strings.Compare(a.UserID, b.UserID))
	})
	return out, nil
}

// Month is how everyone with Terms did in a month, who sold most first.
func (g *Goals) Month(ctx context.Context, owner, month string) ([]*Standing, error) {
	list, err := g.standings(ctx, owner, month)
	return slices.DeleteFunc(list, func(s *Standing) bool { return s.Month != month }), err
}

// Of is how one person did since a month, the newest month first.
func (g *Goals) Of(ctx context.Context, owner, userID, since string) ([]*Standing, error) {
	list, err := g.standings(ctx, owner, since)
	return slices.DeleteFunc(list, func(s *Standing) bool { return s.UserID != userID }), err
}

// Earned is everything the owner's people earned so far, for
// payroll.Options.Earned. A commission is part of the salary, a bonus is not.
func (g *Goals) Earned(ctx context.Context, owner string) ([]payroll.Earning, error) {
	list, err := g.standings(ctx, owner, "")
	if err != nil {
		return nil, err
	}
	var out []payroll.Earning
	slices.Reverse(list) // the oldest first
	for _, s := range list {
		at, _ := time.Parse(MonthLayout, s.Month)
		of := " for " + at.Format("January 2006")
		for _, x := range s.Sales {
			if x.Commission > 0 {
				out = append(out, payroll.Earning{Key: "sale:" + x.ID, UserID: s.UserID, Month: s.Month, Name: "Commission" + of,
					Kind: payroll.Allowance, Amount: x.Commission, Currency: s.Terms.Currency})
			}
		}
		if s.Bonus > 0 {
			out = append(out, payroll.Earning{Key: "goal:" + s.UserID + ":" + s.Month, UserID: s.UserID, Month: s.Month, Name: "Goal bonus" + of,
				Kind: payroll.Extra, Amount: s.Bonus, Currency: s.Terms.Currency})
		}
	}
	return out, nil
}
