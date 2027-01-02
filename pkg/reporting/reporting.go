// Package reporting lets an app's users make their own reports: lists with
// columns, groups, totals and filters, saved as templates and run for a
// period.
//
// The app declares Sources, what a report can be about, each with the fields
// people may choose. They never write SQL: a Template only names fields, and
// every value they type is a query parameter.
//
// A run is not made while the user waits. Start puts it in a queue that is
// kept in the database, so a restart loses nothing; Work makes a few at a
// time and one per owner, each with a time limit and a limit on rows. The
// result is stored and can be read again until it expires.
package reporting

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Type is what a field holds.
type Type string

const (
	Text     Type = "text"
	Number   Type = "number"
	Money    Type = "money"
	Percent  Type = "percent"
	Date     Type = "date"
	DateTime Type = "datetime"
	Bool     Type = "bool"
)

func (t Type) numeric() bool { return t == Number || t == Money || t == Percent }
func (t Type) dated() bool   { return t == Date || t == DateTime }

// Field is something a report can show, group by or filter on.
type Field struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Group is the heading the field is listed under, such as "Customer".
	Group string `json:"group,omitempty"`
	Type  Type   `json:"type"`
	// SQL is the expression. It is trusted: never build it from what a user
	// typed. It must not hold placeholders.
	SQL string `json:"-"`
	// Identity tells apart what has the same name: two customers called
	// Perera stay two groups with Identity "c.id".
	Identity string `json:"-"`
	// Measure marks SQL that is already over many rows, such as
	// SUM(profit) / SUM(sales) * 100. It is shown on groups and totals.
	Measure bool `json:"measure,omitempty"`
	// Labels are the words for a code, in Order (default: by word).
	Labels map[string]string `json:"labels,omitempty"`
	// Values is a query of one column, the values to choose from in a filter,
	// such as the names of the branches.
	Values string `json:"-"`
	// Permission is asked of the app before the field is offered or shown.
	Permission string `json:"-"`
	// PerRow marks a number that isn't worth adding up, such as a price: it
	// gets no total unless the user picks one.
	PerRow bool `json:"per_row,omitempty"`
}

// Source is what a report is about: one row of it per bill, per item sold,
// per customer.
type Source struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	// Subject is the heading the source's reports are listed under.
	Subject string `json:"subject,omitempty"`
	// From is everything after FROM and Where a condition that always holds.
	// Both are trusted SQL without placeholders. A join must not repeat rows,
	// or the totals count them twice.
	From  string `json:"-"`
	Where string `json:"-"`
	// Rows is what one row is, in the plural: "Bills".
	Rows   string  `json:"rows"`
	Fields []Field `json:"fields"`
	// Dates are the keys of the fields a period can be for, the usual one
	// first. Without any, the report shows how things are now.
	Dates []string `json:"dates,omitempty"`
	// Permission is asked of the app before the source is offered.
	Permission string `json:"-"`
}

// Field finds a field; RowCount is one every source has.
func (s *Source) Field(key string) (Field, bool) {
	if key == RowCount {
		return Field{Key: RowCount, Label: "Number of " + strings.ToLower(s.Rows), Type: Number, SQL: "COUNT(*)", Measure: true}, true
	}
	i := slices.IndexFunc(s.Fields, func(f Field) bool { return f.Key == key })
	if i < 0 {
		return Field{}, false
	}
	return s.Fields[i], true
}

// RowCount is the key of the field that counts a source's rows.
const RowCount = "*"

// Total is how a column adds up over many rows.
type Total string

const (
	None     Total = ""
	Sum      Total = "sum"
	Average  Total = "avg"
	Smallest Total = "min"
	Largest  Total = "max"
	// Different counts the different values.
	Different Total = "distinct"
	// Filled counts the rows that have a value.
	Filled Total = "count"
)

// Part is the piece of a date a group is for.
type Part string

const (
	Day     Part = "day"
	Week    Part = "week"
	Month   Part = "month"
	Quarter Part = "quarter"
	Year    Part = "year"
	Weekday Part = "weekday"
	Hour    Part = "hour"
)

// Group is one level of grouping.
type Group struct {
	Field string `json:"field"`
	// By is the piece of a date: needed for dates, empty for the rest.
	By Part `json:"by,omitempty"`
}

// Column is one column after those of the groups.
type Column struct {
	Field string `json:"field"`
	Total Total  `json:"total,omitempty"`
	Label string `json:"label,omitempty"` // "": the field's
	// Share shows what part of the grand total it is, in percent.
	Share bool `json:"share,omitempty"`
}

// Op is how a filter compares.
type Op string

const (
	Is       Op = "is" // any of the values
	IsNot    Op = "is_not"
	Contains Op = "contains"
	Starts   Op = "starts"
	More     Op = "more" // numbers; dates: after
	AtLeast  Op = "at_least"
	Less     Op = "less" // numbers; dates: before
	AtMost   Op = "at_most"
	Between  Op = "between"
	Empty    Op = "empty"
	HasValue Op = "filled"
	Yes      Op = "yes"
	No       Op = "no"
	// The next take a number of days.
	OlderThan  Op = "older_than"
	WithinLast Op = "within_last"
	WithinNext Op = "within_next"
)

// Ops lists the comparisons a type has, the usual one first.
func Ops(t Type) []Op {
	switch {
	case t == Text:
		return []Op{Is, IsNot, Contains, Starts, Empty, HasValue}
	case t.numeric():
		return []Op{More, AtLeast, Less, AtMost, Between, Empty, HasValue}
	case t.dated():
		return []Op{Between, More, Less, OlderThan, WithinLast, WithinNext, Empty, HasValue}
	}
	return []Op{Yes, No}
}

// Filter leaves out the rows that don't fit.
type Filter struct {
	Field  string   `json:"field"`
	Op     Op       `json:"op"`
	Values []string `json:"values,omitempty"`
	// Ask lets whoever runs the report choose the values. Without any, the
	// filter is left out.
	Ask bool `json:"ask,omitempty"`
}

// Sort orders the rows by a column, counted from 0, and the groups around
// them by their total of it. Groups of dates stay in the order of time.
type Sort struct {
	Column int  `json:"column"`
	Desc   bool `json:"desc,omitempty"`
}

// Template is a report someone made, or a ready-made one of the app.
type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	// Date is the field the period is for ("": the source's first).
	Date   string `json:"date,omitempty"`
	Period Period `json:"period"` // the one offered first
	// Groups go from the outside in, three at most.
	Groups  []Group  `json:"groups,omitempty"`
	Columns []Column `json:"columns"`
	// Details lists every row under its group. Without groups and without
	// totals in the columns it is always so.
	Details bool     `json:"details,omitempty"`
	Filters []Filter `json:"filters,omitempty"`
	Sort    []Sort   `json:"sort,omitempty"`
	// Top keeps the first rows only, for a list or one level of groups.
	// Totals are still over everything.
	Top int `json:"top,omitempty"`

	Ready     bool      `json:"ready,omitempty"` // the app's own
	By        string    `json:"by,omitempty"`    // who made it: an id
	ByName    string    `json:"by_name,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	Version   int64     `json:"version,omitempty"`
}

// Limits of a template.
const (
	MaxGroups  = 3
	MaxColumns = 20
	MaxFilters = 15
	MaxValues  = 100
	MaxTop     = 1000
	MaxName    = 120
)

// Problem is something wrong with what a user asked for, in words for them.
type Problem string

func (p Problem) Error() string { return string(p) }

// Fields lists the keys of every field a template uses.
func (t *Template) Fields() []string {
	var out []string
	add := func(k string) {
		if k != "" && k != RowCount && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	add(t.Date)
	for _, g := range t.Groups {
		add(g.Field)
	}
	for _, c := range t.Columns {
		add(c.Field)
	}
	for _, f := range t.Filters {
		add(f.Field)
	}
	return out
}

// Lists reports whether the report lists single rows of its source.
func (t *Template) Lists() bool {
	if t.Details {
		return true
	}
	return len(t.Groups) == 0 && !slices.ContainsFunc(t.Columns, func(c Column) bool { return c.Total != None || c.Field == RowCount })
}

// Check says what is wrong with a template, and tidies it.
func Check(s *Source, t *Template) error {
	t.Name, t.Description = strings.TrimSpace(t.Name), strings.TrimSpace(t.Description)
	switch {
	case t.Name == "":
		return Problem("Give the report a name.")
	case len([]rune(t.Name)) > MaxName:
		return Problem("The name is too long.")
	case len([]rune(t.Description)) > 500:
		return Problem("The description is too long.")
	case len(t.Columns) == 0:
		return Problem("Choose at least one column.")
	case len(t.Columns) > MaxColumns:
		return Problem(fmt.Sprintf("A report can have %d columns at most.", MaxColumns))
	case len(t.Groups) > MaxGroups:
		return Problem(fmt.Sprintf("A report can have %d levels of groups at most.", MaxGroups))
	case len(t.Filters) > MaxFilters:
		return Problem(fmt.Sprintf("A report can have %d filters at most.", MaxFilters))
	case t.Top < 0 || t.Top > MaxTop:
		return Problem(fmt.Sprintf("Show the first 1 to %d.", MaxTop))
	}
	if len(s.Dates) == 0 {
		t.Date, t.Period = "", Period{}
	} else {
		if t.Date == "" {
			t.Date = s.Dates[0]
		}
		if !slices.Contains(s.Dates, t.Date) {
			return Problem("The period can't be for that date.")
		}
		if t.Period.Preset == "" {
			t.Period.Preset = ThisMonth
		}
		if err := t.Period.check(); err != nil {
			return err
		}
	}
	seen := map[Group]bool{}
	for i, g := range t.Groups {
		f, ok := s.Field(g.Field)
		switch {
		case !ok || f.Measure:
			return Problem("The report groups by something that isn't there any more.")
		case f.Type.dated():
			if g.By == "" {
				t.Groups[i].By = Day
			} else if !slices.Contains([]Part{Day, Week, Month, Quarter, Year, Weekday, Hour}, g.By) || g.By == Hour && f.Type == Date {
				return Problem(f.Label + " can't be grouped like that.")
			}
		case f.Type.numeric():
			return Problem("The report can't group by " + f.Label + ".")
		default:
			t.Groups[i].By = ""
		}
		if seen[t.Groups[i]] {
			return Problem("The report groups by " + f.Label + " twice.")
		}
		seen[t.Groups[i]] = true
	}
	lists := t.Lists()
	for i := range t.Columns {
		c := &t.Columns[i]
		f, ok := s.Field(c.Field)
		if !ok {
			return Problem("The report has a column that isn't there any more.")
		}
		if c.Label = strings.TrimSpace(c.Label); len([]rune(c.Label)) > 60 {
			return Problem("The heading of " + f.Label + " is too long.")
		}
		switch {
		case f.Measure:
			c.Total = None
		case c.Total == None && !lists:
			return Problem("Choose how " + f.Label + " adds up, or show every row.")
		case (c.Total == Sum || c.Total == Average) && !f.Type.numeric():
			return Problem(f.Label + " can't be added up. Count it instead.")
		case !slices.Contains([]Total{None, Sum, Average, Smallest, Largest, Different, Filled}, c.Total):
			return Problem("Unknown total.")
		}
		if c.Share && c.Total != Sum && c.Total != Filled && c.Field != RowCount {
			return Problem("A share of the total needs a sum or a count.")
		}
	}
	for i, f := range t.Filters {
		if err := checkFilter(s, f, f.Ask); err != nil {
			return err
		}
		if f.Op == Empty || f.Op == HasValue || f.Op == Yes || f.Op == No {
			t.Filters[i].Values, t.Filters[i].Ask = nil, false
		}
	}
	for _, o := range t.Sort {
		if o.Column < 0 || o.Column >= len(t.Columns) {
			return Problem("The report is sorted by a column that isn't there.")
		}
	}
	if t.Top > 0 && (len(t.Groups) > 1 || lists && len(t.Groups) > 0) {
		return Problem("Showing only the first rows works for a plain list or one level of groups.")
	}
	return nil
}

func checkFilter(s *Source, f Filter, mayBeEmpty bool) error {
	d, ok := s.Field(f.Field)
	if !ok || d.Measure {
		return Problem("The report filters on something that isn't there any more.")
	}
	if !slices.Contains(Ops(d.Type), f.Op) {
		return Problem("The filter on " + d.Label + " doesn't fit.")
	}
	want := 1
	switch f.Op {
	case Empty, HasValue, Yes, No:
		return nil
	case Between:
		want = 2
	}
	if len(f.Values) == 0 && mayBeEmpty {
		return nil
	}
	if len(f.Values) < want || len(f.Values) > MaxValues || want == 2 && len(f.Values) > 2 {
		return Problem("Fill in the filter on " + d.Label + ".")
	}
	for _, v := range f.Values {
		switch {
		case len(v) > 300 || strings.ContainsRune(v, 0):
			return Problem("The filter on " + d.Label + " is too long.")
		case f.Op == OlderThan || f.Op == WithinLast || f.Op == WithinNext:
			if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 36500 {
				return Problem("Type a number of days for " + d.Label + ".")
			}
		case d.Type.numeric():
			if _, err := number(v); err != nil {
				return Problem("Type a number for " + d.Label + ".")
			}
		case d.Type.dated():
			if _, err := time.Parse(dayLayout, v); err != nil {
				return Problem("Choose a date for " + d.Label + ".")
			}
		}
	}
	return nil
}

// Answers are the values for a template's Ask filters, by the filter's place
// in it.
type Answers map[int][]string

// answered is the template with the answers in it, and without the filters
// nobody answered.
func answered(s *Source, t Template, a Answers) (Template, error) {
	var out []Filter
	for i, f := range t.Filters {
		if f.Ask {
			if v, ok := a[i]; ok {
				f.Values = slices.DeleteFunc(slices.Clone(v), func(s string) bool { return strings.TrimSpace(s) == "" })
			}
			if len(f.Values) == 0 {
				continue
			}
			if err := checkFilter(s, f, false); err != nil {
				return t, err
			}
		}
		out = append(out, f)
	}
	t.Filters = out
	return t, nil
}
