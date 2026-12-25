package offers

import (
	"fmt"
	"slices"
	"time"
)

// Schedule is when an offer is on. The zero value is always.
type Schedule struct {
	Starts time.Time // zero: already started
	Ends   time.Time // the first moment it is no longer on; zero: never ends
	// Days limits it to these days of the week; empty is every day.
	Days []time.Weekday
	// From and Until limit it to hours of the day, in minutes after
	// midnight. Equal means all day. An Until before From runs past
	// midnight and belongs to the day it started on.
	From, Until int
}

// Window is one stretch of time an offer is on without a break. A zero Start
// or End means open on that side.
type Window struct{ Start, End time.Time }

// Contains reports whether at is in the window.
func (w Window) Contains(at time.Time) bool {
	return !at.Before(w.Start) && (w.End.IsZero() || at.Before(w.End))
}

// Always reports whether the schedule has no limits at all.
func (s Schedule) Always() bool {
	return s.Starts.IsZero() && s.Ends.IsZero() && !s.daily()
}

// On reports whether the offer is on at that time.
func (s Schedule) On(at time.Time) bool {
	w, ok := s.Window(at)
	return ok && w.Contains(at)
}

// Over reports whether the offer is never on again.
func (s Schedule) Over(at time.Time) bool {
	_, ok := s.Window(at)
	return !ok
}

// Window is the window at is in, or the next one, and false when there is
// none left. Days and hours are read in at's own time zone.
func (s Schedule) Window(at time.Time) (Window, bool) {
	if !s.Ends.IsZero() && !at.Before(s.Ends) {
		return Window{}, false
	}
	if !s.daily() {
		return Window{s.Starts, s.Ends}, s.Ends.IsZero() || s.Starts.Before(s.Ends)
	}
	from := at
	if s.Starts.After(from) {
		from = s.Starts.In(at.Location())
	}
	// from the day before, for hours that run past midnight, to a week on:
	// by then every day of the week has had its turn, and a stretch of
	// several whole days is complete
	var found Window
	ok := false
	for i := -1; i <= 14; i++ {
		start, end, on := s.day(from, i)
		if !on || !end.After(from) {
			continue
		}
		if s.Starts.After(start) {
			start = s.Starts
		}
		if !s.Ends.IsZero() && end.After(s.Ends) {
			end = s.Ends
		}
		if !start.Before(end) {
			continue
		}
		if ok && start.After(found.End) {
			break
		}
		if !ok {
			found, ok = Window{start, end}, true
		} else if end.After(found.End) {
			found.End = end
		}
	}
	return found, ok
}

// daily reports whether days or hours limit the schedule.
func (s Schedule) daily() bool {
	if s.From != s.Until {
		return true
	}
	for d := time.Sunday; d <= time.Saturday; d++ {
		if len(s.Days) > 0 && !slices.Contains(s.Days, d) {
			return true
		}
	}
	return false
}

// day is when the offer is on, on the day n days after at.
func (s Schedule) day(at time.Time, n int) (start, end time.Time, on bool) {
	y, m, d := at.Date()
	clock := func(day, minutes int) time.Time {
		return time.Date(y, m, d+day, 0, minutes, 0, 0, at.Location())
	}
	start, end = clock(n, 0), clock(n+1, 0)
	if len(s.Days) > 0 && !slices.Contains(s.Days, time.Date(y, m, d+n, 12, 0, 0, 0, at.Location()).Weekday()) {
		return start, end, false
	}
	switch {
	case s.From < s.Until:
		start, end = clock(n, s.From), clock(n, s.Until)
	case s.From > s.Until:
		start, end = clock(n, s.From), clock(n+1, s.Until)
	}
	return start, end, true
}

// Check returns what is wrong with the schedule as one sentence, or nil.
func (s Schedule) Check() error {
	const day = 24 * 60
	if !s.Starts.IsZero() && !s.Ends.IsZero() && !s.Starts.Before(s.Ends) {
		return fmt.Errorf("the end must be after the start")
	}
	if s.From < 0 || s.From >= day || s.Until < 0 || s.Until > day {
		return fmt.Errorf("the hours must be within one day")
	}
	return nil
}
