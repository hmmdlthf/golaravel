package planner

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LeaveType is a kind of leave.
type LeaveType struct {
	Key, Label string
	// Unpaid leave is taken off the salary (Planner.UnpaidDays).
	Unpaid bool
}

// DefaultLeave are the kinds of leave most small teams use.
func DefaultLeave() []LeaveType {
	return []LeaveType{{Key: "annual", Label: "Annual leave"}, {Key: "casual", Label: "Casual leave"}, {Key: "sick", Label: "Sick leave"},
		{Key: "unpaid", Label: "Unpaid leave", Unpaid: true}, {Key: "other", Label: "Other"}}
}

// States of a leave.
const (
	Asked    = "asked"
	Approved = "approved"
	Refused  = "refused"
)

// Leave is some days somebody doesn't work, or asks for.
type Leave struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Type   string `json:"type"`
	From   string `json:"from"`
	To     string `json:"to"`             // the last day
	Half   bool   `json:"half,omitempty"` // half of that one day
	Note   string `json:"note,omitempty"`
	State  string `json:"state"`
	// DecidedBy is a name, and Answer what they wrote.
	DecidedBy string    `json:"decided_by,omitempty"`
	Answer    string    `json:"answer,omitempty"`
	AskedAt   time.Time `json:"asked_at"`

	version int64
}

// Rules are how an owner counts leave.
type Rules struct {
	// Days somebody can take in a year, by LeaveType.Key. A type that isn't
	// here is not counted.
	Days map[string]float64 `json:"days,omitempty"`
	// Rest are the days of the week nobody works, which take no leave.
	Rest []time.Weekday `json:"rest"`

	version int64
}

// days are the days worked from one to another.
func (r Rules) days(from, to string) []string {
	a, err1 := time.Parse(dayForm, from)
	b, err2 := time.Parse(dayForm, to)
	if err1 != nil || err2 != nil {
		return nil
	}
	var out []string
	for ; !a.After(b); a = a.AddDate(0, 0, 1) {
		if !slices.Contains(r.Rest, a.Weekday()) {
			out = append(out, a.Format(dayForm))
		}
	}
	return out
}

// Count is how many days a leave takes.
func (r Rules) Count(l *Leave) float64 { return r.countIn(l, "0", "9") }

// countIn counts only the days from first up to, not with, end.
func (r Rules) countIn(l *Leave, first, end string) float64 {
	n := 0.0
	for _, d := range r.days(l.From, l.To) {
		if d >= first && d < end {
			n++
		}
	}
	if l.Half {
		n /= 2
	}
	return n
}

// Types are the kinds of leave.
func (p *Planner) Types() []LeaveType { return slices.Clone(p.o.Types) }

func (p *Planner) leaveType(key string) (LeaveType, bool) {
	i := slices.IndexFunc(p.o.Types, func(t LeaveType) bool { return t.Key == key })
	if i < 0 {
		return LeaveType{}, false
	}
	return p.o.Types[i], true
}

// Rules are the owner's.
func (p *Planner) Rules(ctx context.Context, owner string) (Rules, error) {
	r, err := get(ctx, p, owner, kindRules, kindRules, func(r *Rules, v int64) { r.version = v })
	if errors.Is(err, ErrNotFound) {
		if p.o.Rules != nil {
			return p.o.Rules(ctx, owner), nil
		}
		return Rules{Rest: []time.Weekday{time.Sunday}}, nil
	}
	if err != nil {
		return Rules{}, err
	}
	return *r, nil
}

// SaveRules changes how the owner counts leave.
func (p *Planner) SaveRules(ctx context.Context, owner string, r Rules) error {
	if owner == "" {
		return ErrNotFound
	}
	for k, n := range r.Days {
		if _, ok := p.leaveType(k); !ok {
			return invalid("days", "there is no such leave")
		}
		if n < 0 || n > 366 {
			return invalid(k, "enter a number of days from 0 to 366")
		}
	}
	slices.Sort(r.Rest)
	r.Rest = slices.Compact(r.Rest)
	if len(r.Rest) > 6 {
		return invalid("rest", "somebody has to work on one day at least")
	}
	was, err := get(ctx, p, owner, kindRules, kindRules, func(r *Rules, v int64) { r.version = v })
	switch {
	case err == nil:
		r.version = was.version
	case errors.Is(err, ErrNotFound):
		r.version = 0
	default:
		return err
	}
	return p.put(ctx, owner, kindRules, kindRules, &r.version, r)
}

func leaveVersion(l *Leave, v int64) { l.version = v }

// Leaves are all of the owner's: those that wait for an answer first, then by
// day, the last first.
func (p *Planner) Leaves(ctx context.Context, owner string) ([]*Leave, error) {
	out, err := list(ctx, p, owner, kindLeave, leaveVersion)
	slices.SortFunc(out, func(a, b *Leave) int {
		if (a.State == Asked) != (b.State == Asked) {
			if a.State == Asked {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(b.From, a.From), strings.Compare(a.ID, b.ID))
	})
	return out, err
}

// Leave is one of the owner's.
func (p *Planner) Leave(ctx context.Context, owner, id string) (*Leave, error) {
	return get(ctx, p, owner, kindLeave, id, leaveVersion)
}

// Ask asks for leave.
func (p *Planner) Ask(ctx context.Context, owner string, l Leave) (*Leave, error) {
	l.State, l.DecidedBy, l.Answer = Asked, "", ""
	return p.addLeave(ctx, owner, l)
}

// Give writes down leave somebody has, without asking. by is a name.
func (p *Planner) Give(ctx context.Context, owner, by string, l Leave) (*Leave, error) {
	l.State, l.DecidedBy = Approved, by
	return p.addLeave(ctx, owner, l)
}

func (p *Planner) addLeave(ctx context.Context, owner string, l Leave) (*Leave, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	l.ID, l.version, l.AskedAt = strings.ToLower(rand.Text()), 0, p.o.Now()
	l.Note, l.To = strings.TrimSpace(l.Note), cmp.Or(l.To, l.From)
	from, err := time.Parse(dayForm, l.From)
	if err != nil {
		return nil, invalid("from", "choose the first day")
	}
	to, err := time.Parse(dayForm, l.To)
	_, known := p.leaveType(l.Type)
	switch {
	case l.UserID == "":
		return nil, invalid("user_id", "choose who it is for")
	case !known:
		return nil, invalid("type", "choose a kind of leave")
	case err != nil || to.Before(from):
		return nil, invalid("to", "the last day can't be before the first")
	case to.Sub(from) > 366*24*time.Hour:
		return nil, invalid("to", "that is more than a year")
	case l.Half && l.From != l.To:
		return nil, invalid("half", "half a day is for one day only")
	case len([]rune(l.Note)) > 2000:
		return nil, invalid("note", "that is too long")
	}
	rules, err := p.Rules(ctx, owner)
	if err != nil {
		return nil, err
	}
	if rules.Count(&l) == 0 {
		return nil, invalid("from", "nobody works then, so it takes no leave")
	}
	all, err := p.Leaves(ctx, owner)
	if err != nil {
		return nil, err
	}
	for _, x := range all {
		if x.UserID == l.UserID && x.State != Refused && x.From <= l.To && l.From <= x.To {
			return nil, invalid("from", "there is leave from "+x.From+" to "+x.To+" already")
		}
	}
	return &l, p.put(ctx, owner, kindLeave, l.ID, &l.version, l)
}

// Decide answers somebody who asked, or changes the answer. by is a name.
func (p *Planner) Decide(ctx context.Context, owner, id string, yes bool, by, answer string) (*Leave, error) {
	if answer = strings.TrimSpace(answer); len([]rune(answer)) > 2000 {
		return nil, invalid("answer", "that is too long")
	}
	l, err := p.Leave(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if yes && l.State == Refused {
		all, err := p.Leaves(ctx, owner)
		if err != nil {
			return nil, err
		}
		for _, x := range all {
			if x.ID != id && x.UserID == l.UserID && x.State != Refused && x.From <= l.To && l.From <= x.To {
				return nil, invalid("answer", "they have other leave on these days now")
			}
		}
	}
	l.State, l.DecidedBy, l.Answer = Refused, by, answer
	if yes {
		l.State = Approved
	}
	return l, p.put(ctx, owner, kindLeave, id, &l.version, l)
}

// TakeBack removes leave. userID is who asked, who can only take back what
// nobody answered yet, or leave that is still to come; "" is whoever decides.
func (p *Planner) TakeBack(ctx context.Context, owner, id, userID string) error {
	l, err := p.Leave(ctx, owner, id)
	if err != nil {
		return err
	}
	if userID != "" {
		if l.UserID != userID {
			return ErrNotFound
		}
		if l.State != Asked && l.From <= p.Today(0) {
			return invalid("id", "this leave has started. Ask to have it changed")
		}
	}
	return p.o.Store.Delete(ctx, recordOf(owner, kindLeave, id, l.version))
}

// Balance is how somebody stands with one kind of leave in a year.
type Balance struct {
	Type LeaveType
	// Days they can take (Counted: false when nobody counts them), Taken what
	// was approved, Asked what waits.
	Days, Taken, Asked float64
	Counted            bool
}

// Left is what they can still take, below zero when it was too much.
func (b Balance) Left() float64 { return b.Days - b.Taken }

// Balances are somebody's of a year, for the kinds of leave that are counted
// or were taken.
func (p *Planner) Balances(ctx context.Context, owner, userID string, year int) ([]Balance, error) {
	rules, err := p.Rules(ctx, owner)
	if err != nil {
		return nil, err
	}
	all, err := p.Leaves(ctx, owner)
	if err != nil {
		return nil, err
	}
	return p.balances(rules, all, userID, year), nil
}

// AllBalances are Balances of everyone who has leave, by user, with the
// owner's rules for the rest ("").
func (p *Planner) AllBalances(ctx context.Context, owner string, year int) (map[string][]Balance, error) {
	rules, err := p.Rules(ctx, owner)
	if err != nil {
		return nil, err
	}
	all, err := p.Leaves(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := map[string][]Balance{"": p.balances(rules, nil, "", year)}
	for _, l := range all {
		if out[l.UserID] == nil {
			out[l.UserID] = p.balances(rules, all, l.UserID, year)
		}
	}
	return out, nil
}

func (p *Planner) balances(rules Rules, all []*Leave, userID string, year int) []Balance {
	first, end := strconv.Itoa(year)+"-01-01", strconv.Itoa(year+1)+"-01-01"
	var out []Balance
	for _, t := range p.o.Types {
		b := Balance{Type: t}
		b.Days, b.Counted = rules.Days[t.Key]
		for _, l := range all {
			if l.UserID != userID || l.Type != t.Key {
				continue
			}
			switch n := rules.countIn(l, first, end); l.State {
			case Approved:
				b.Taken += n
			case Asked:
				b.Asked += n
			}
		}
		if b.Counted || b.Taken > 0 || b.Asked > 0 {
			out = append(out, b)
		}
	}
	return out
}

// UnpaidDays are the days of unpaid leave everyone has in a month
// ("2027-01"), by user, for payroll.Options.Unpaid.
func (p *Planner) UnpaidDays(ctx context.Context, owner, month string) (map[string]float64, error) {
	first, err := time.Parse("2006-01", month)
	if err != nil {
		return nil, err
	}
	rules, err := p.Rules(ctx, owner)
	if err != nil {
		return nil, err
	}
	all, err := p.Leaves(ctx, owner)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, l := range all {
		if t, _ := p.leaveType(l.Type); l.State == Approved && t.Unpaid {
			if n := rules.countIn(l, first.Format(dayForm), first.AddDate(0, 1, 0).Format(dayForm)); n > 0 {
				out[l.UserID] += n
			}
		}
	}
	return out, nil
}
