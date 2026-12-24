// Package sorting puts a long list of named things in order with a few fixed
// rules: "Acid Tee Black Medium" is the Acid Tee, in Black, in Medium, and
// belongs under Tees.
//
// Rules say which words are options (sizes, colours), which words are noise
// and which words put a name under a label (a category, a brand). They are
// data, not code: a person can read and change them, Check refuses the ones
// that make no sense, and Apply always gives the same result for the same
// names. Apply only looks: what to do with its Result is up to the app, so
// it doubles as the preview.
//
// Names the rules aren't sure about are left alone, with a note that says
// why.
//
// Proposer has an AI write the rules from a sample of the names, so a list
// of any length costs one to three calls.
package sorting

import (
	"fmt"
	"slices"
	"strings"
)

// Rules is what to do with the names.
type Rules struct {
	Options    []Option    `json:"options,omitempty"`
	Remove     []string    `json:"remove,omitempty"` // words that belong in no name
	Labels     []Label     `json:"labels,omitempty"` // for each field, the first that matches wins
	Exceptions []Exception `json:"exceptions,omitempty"`
}

// Option is something otherwise equal things differ in, such as Size.
type Option struct {
	Name   string  `json:"name"`
	Values []Value `json:"values,omitempty"` // in the order to show them
	// Units finds amounts: with "ml", both "250ml" and "250 ML" are the
	// value "250 ml".
	Units []string `json:"units,omitempty"`
	// Numbers finds bare numbers in a range, such as shoe sizes.
	Numbers *Range `json:"numbers,omitempty"`
	// AtEnd finds the option only at the end of a name, where other options
	// and removed words may follow it. For values that are also ordinary
	// words, such as S, M and L.
	AtEnd bool `json:"at_end,omitempty"`
}

// Value is one choice of an option and the ways it is written. It is always
// found by its own text too.
type Value struct {
	Value string   `json:"value"`
	Words []string `json:"words,omitempty"`
}

// Range is a range of numbers, both ends included.
type Range struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// Label sets fields on the names that have one of Words and none of Not.
type Label struct {
	Words []string          `json:"words"`
	Not   []string          `json:"not,omitempty"`
	Set   map[string]string `json:"set"` // field name to value
}

// Exception decides one name by hand. Upper and lower case, spaces and
// punctuation don't matter.
type Exception struct {
	Name    string            `json:"name"`
	Leave   bool              `json:"leave,omitempty"`   // change nothing about it
	Group   string            `json:"group,omitempty"`   // the name it goes under
	Options map[string]string `json:"options,omitempty"` // with Group: its options
	Set     map[string]string `json:"set,omitempty"`     // fields, before any label
}

// Field is something a label can set.
type Field struct {
	Name string
	// Within is the field this one depends on: a subcategory within a
	// category. A label that sets both only sets this one where Within ends
	// up with the label's value.
	Within string
}

// Sorter says what rules may do in this app.
type Sorter struct {
	Fields     []Field
	MaxOptions int // 0: 3
}

// Limits of Rules, so a list stays readable and quick to apply.
const (
	MaxValues     = 300 // of an option
	MaxLabels     = 500
	MaxExceptions = 500
	MaxLength     = 100 // of a value, a word or an option's name
)

// Problems is what Check found wrong, one sentence each.
type Problems []string

func (p Problems) Error() string { return strings.Join(p, " ") }

func (s Sorter) maxOptions() int {
	if s.MaxOptions > 0 {
		return s.MaxOptions
	}
	return 3
}

func (s Sorter) field(name string) bool {
	return slices.ContainsFunc(s.Fields, func(f Field) bool { return f.Name == name })
}

// Check returns Problems for rules that can't be used, or nil.
func (s Sorter) Check(r Rules) error {
	var out Problems
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	text := func(what, v string) bool {
		switch {
		case strings.TrimSpace(v) == "":
			add("%s is empty.", what)
		case len([]rune(v)) > MaxLength:
			add("%s is longer than %d characters.", what, MaxLength)
		default:
			return true
		}
		return false
	}
	findable := func(what, v string) {
		if text(what, v) && len(tokenize(v)) == 0 {
			add("%s has no letters or numbers: %q.", what, v)
		}
	}

	if n := s.maxOptions(); len(r.Options) > n {
		add("There are %d options; at most %d are possible.", len(r.Options), n)
	}
	names := map[string]bool{}
	owner := map[string]string{} // written form to "Size Small"
	for _, o := range r.Options {
		if !text("An option's name", o.Name) {
			continue
		}
		if names[fold(o.Name)] {
			add("The option %s is there twice.", o.Name)
		}
		names[fold(o.Name)] = true
		if len(o.Values) == 0 && len(o.Units) == 0 && o.Numbers == nil {
			add("The option %s has no values, units or numbers.", o.Name)
		}
		if len(o.Values) > MaxValues {
			add("The option %s has more than %d values.", o.Name, MaxValues)
		}
		if o.Numbers != nil && o.Numbers.Min > o.Numbers.Max {
			add("The numbers of %s start after they end.", o.Name)
		}
		for _, u := range o.Units {
			if text("A unit of "+o.Name, u) {
				if t := tokenize(u); len(t) != 1 || t[0].fold[0] >= '0' && t[0].fold[0] <= '9' {
					add("%q isn't a unit: use one word without numbers.", u)
				}
			}
		}
		for _, v := range o.Values {
			if !text("A value of "+o.Name, v.Value) {
				continue
			}
			mine := o.Name + " " + v.Value
			for _, w := range v.forms() {
				if text("A word of "+mine, w) && len(tokenize(w)) == 0 {
					add("%q of %s has no letters or numbers.", w, mine)
					continue
				}
				if other, taken := owner[phraseKey(w)]; taken && other != mine {
					add("%q means both %s and %s.", w, other, mine)
				}
				owner[phraseKey(w)] = mine
			}
		}
	}
	for _, w := range r.Remove {
		findable("A word to remove", w)
		if other, taken := owner[phraseKey(w)]; taken {
			add("%q is both removed and %s.", w, other)
		}
	}
	set := func(what string, m map[string]string) {
		for f, v := range m {
			if !s.field(f) {
				add("%s sets %q, which isn't one of the fields.", what, f)
			} else {
				text(what+": "+f, v)
			}
		}
	}
	if len(r.Labels) > MaxLabels {
		add("There are more than %d labels.", MaxLabels)
	}
	for _, l := range r.Labels {
		what := "A label"
		if len(l.Words) > 0 {
			what = fmt.Sprintf("The label for %q", l.Words[0])
		}
		if len(l.Words) == 0 {
			add("A label has no words.")
		}
		if len(l.Set) == 0 {
			add("%s sets nothing.", what)
		}
		for _, w := range slices.Concat(l.Words, l.Not) {
			findable("A word of a label", w)
		}
		set(what, l.Set)
	}
	if len(r.Exceptions) > MaxExceptions {
		add("There are more than %d exceptions.", MaxExceptions)
	}
	for _, e := range r.Exceptions {
		if strings.TrimSpace(e.Name) == "" {
			add("An exception has no name.")
			continue
		}
		what := fmt.Sprintf("The exception for %q", e.Name)
		set(what, e.Set)
		if len(e.Options) > 0 && strings.TrimSpace(e.Group) == "" {
			add("%s has options but no group.", what)
		}
		for o, v := range e.Options {
			if !names[fold(o)] {
				add("%s uses %q, which isn't one of the options.", what, o)
			}
			text(what+": "+o, v)
		}
	}
	slices.Sort(out)
	if out = slices.Compact(out); len(out) > 0 {
		return out
	}
	return nil
}

// forms are the ways a value is written.
func (v Value) forms() []string { return append([]string{v.Value}, v.Words...) }
