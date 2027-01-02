package reporting

import (
	"fmt"
	"time"
)

const dayLayout = "2006-01-02"

// Presets of a Period.
const (
	Today       = "today"
	Yesterday   = "yesterday"
	ThisWeek    = "this_week"
	LastWeek    = "last_week"
	ThisMonth   = "this_month"
	LastMonth   = "last_month"
	ThisQuarter = "this_quarter"
	LastQuarter = "last_quarter"
	ThisYear    = "this_year"
	LastYear    = "last_year"
	// Previous is the last N days, weeks, months or years.
	Previous = "previous"
	// Custom is From to To.
	Custom = "custom"
	// Always has no limits.
	Always = "always"
)

// Presets lists the presets in the order to offer them.
var Presets = []string{Today, Yesterday, ThisWeek, LastWeek, ThisMonth, LastMonth, ThisQuarter, LastQuarter,
	ThisYear, LastYear, Previous, Custom, Always}

// Period is the time a report is for. All but Custom move along with the day
// the report is run.
type Period struct {
	Preset string `json:"preset,omitempty"`
	// N and Unit ("day", "week", "month" or "year") are for Previous. Current
	// counts the day, week, month or year that isn't over yet as the last one.
	N       int    `json:"n,omitempty"`
	Unit    Part   `json:"unit,omitempty"`
	Current bool   `json:"current,omitempty"`
	From    string `json:"from,omitempty"` // 2006-01-02
	To      string `json:"to,omitempty"`   // included
}

func (p Period) check() error {
	_, _, err := p.Days(time.Now(), time.Monday)
	return err
}

// Days are the first and the last day of the period, both "" for Always. now
// is in the owner's time zone.
func (p Period) Days(now time.Time, weekStart time.Weekday) (from, to string, err error) {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := func(u Part) time.Time {
		switch u {
		case Week:
			return day.AddDate(0, 0, -((int(day.Weekday()) - int(weekStart) + 7) % 7))
		case Month:
			return day.AddDate(0, 0, 1-day.Day())
		case Quarter:
			return time.Date(day.Year(), (day.Month()-1)/3*3+1, 1, 0, 0, 0, 0, time.UTC)
		case Year:
			return time.Date(day.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return day
	}
	move := func(t time.Time, u Part, n int) time.Time {
		switch u {
		case Week:
			return t.AddDate(0, 0, 7*n)
		case Month:
			return t.AddDate(0, n, 0)
		case Quarter:
			return t.AddDate(0, 3*n, 0)
		case Year:
			return t.AddDate(n, 0, 0)
		}
		return t.AddDate(0, 0, n)
	}
	span := func(a, b time.Time) (string, string, error) {
		return a.Format(dayLayout), b.Format(dayLayout), nil
	}
	// a whole unit, n before the present one; the present one ends today
	whole := func(u Part, n int) (string, string, error) {
		a := move(start(u), u, -n)
		if n == 0 {
			return span(a, day)
		}
		return span(a, move(a, u, 1).AddDate(0, 0, -1))
	}
	switch p.Preset {
	case Today:
		return span(day, day)
	case Yesterday:
		return whole(Day, 1)
	case ThisWeek:
		return whole(Week, 0)
	case LastWeek:
		return whole(Week, 1)
	case ThisMonth:
		return whole(Month, 0)
	case LastMonth:
		return whole(Month, 1)
	case ThisQuarter:
		return whole(Quarter, 0)
	case LastQuarter:
		return whole(Quarter, 1)
	case ThisYear:
		return whole(Year, 0)
	case LastYear:
		return whole(Year, 1)
	case Previous:
		if p.N < 1 || p.N > 999 {
			return "", "", Problem("Type a number from 1 to 999 for the period.")
		}
		switch p.Unit {
		case Day, Week, Month, Year:
		default:
			return "", "", Problem("Choose days, weeks, months or years for the period.")
		}
		s := start(p.Unit)
		if p.Current {
			return span(move(s, p.Unit, 1-p.N), day)
		}
		return span(move(s, p.Unit, -p.N), s.AddDate(0, 0, -1))
	case Custom:
		a, err1 := time.Parse(dayLayout, p.From)
		b, err2 := time.Parse(dayLayout, p.To)
		if err1 != nil || err2 != nil {
			return "", "", Problem("Choose the first and the last day.")
		}
		if b.Before(a) {
			return "", "", Problem("The last day is before the first.")
		}
		return span(a, b)
	case Always:
		return "", "", nil
	}
	return "", "", Problem(fmt.Sprintf("Unknown period %q.", p.Preset))
}
