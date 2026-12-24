package sorting

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Item is a thing to sort.
type Item struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"` // what its fields hold now
	// In is the group the item is in already. It stays there, and new items
	// that belong to the group are added to it.
	In *Place `json:"in,omitempty"`
}

// Place is an item's place in a group that exists already.
type Place struct {
	Group   string            `json:"group"` // the app's ID of it
	Name    string            `json:"name"`
	Options map[string]string `json:"options"`
}

// Sorted is what the rules make of an item.
type Sorted struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Set is the fields to change, and Was what they hold now.
	Set map[string]string `json:"set,omitempty"`
	Was map[string]string `json:"was,omitempty"`
	// Note says why the rules left the item out of a group it nearly fits.
	Note string `json:"note,omitempty"`
	// Known: a rule recognised something in the name.
	Known bool `json:"known"`
}

// Changed reports whether the item's fields change.
func (s Sorted) Changed() bool { return len(s.Set) > 0 }

// Member is an item in a group and its value for each of the group's options.
type Member struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Options map[string]string `json:"options"`
}

// Group is items that are one thing in several options.
type Group struct {
	// Into is the group to add the members to; empty for a new one.
	Into    string   `json:"into,omitempty"`
	Name    string   `json:"name"`
	Options []string `json:"options"` // names, in the rules' order
	Members []Member `json:"members"` // sorted by their options
}

// Result is what Apply would do.
type Result struct {
	Groups []Group  `json:"groups"`
	Items  []Sorted `json:"items"` // every item, in the order given
}

// Counts sums a Result up.
type Counts struct {
	Items    int `json:"items"`
	Groups   int `json:"groups"`
	Grouped  int `json:"grouped"`  // items in groups
	Labelled int `json:"labelled"` // items whose fields change
	Noted    int `json:"noted"`    // items left alone with a note
	Unknown  int `json:"unknown"`  // items no rule recognised anything in
}

// Counts of the result.
func (r Result) Counts() Counts {
	c := Counts{Items: len(r.Items), Groups: len(r.Groups)}
	for _, g := range r.Groups {
		c.Grouped += len(g.Members)
	}
	for _, i := range r.Items {
		if i.Changed() {
			c.Labelled++
		}
		if i.Note != "" {
			c.Noted++
		}
		if !i.Known {
			c.Unknown++
		}
	}
	return c
}

// parsed is a name read by the rules.
type parsed struct {
	item    int
	toks    []token
	owner   []int // per token: option index, removed or free
	values  []string
	base    string // the name without options and removed words
	written string // base in the item's own upper and lower case
}

const (
	free    = -1
	removed = -2
)

// Apply says what the rules do to the items. Fields that hold something are
// only changed when replace is on. Check the rules first.
func (s Sorter) Apply(r Rules, items []Item, replace bool) Result {
	m := newMatcher(r)
	res := Result{Groups: []Group{}, Items: make([]Sorted, len(items))}
	exceptions := map[string]Exception{}
	for _, e := range r.Exceptions {
		exceptions[phraseKey(e.Name)] = e
	}

	byBase := map[string][]parsed{}
	var order []string
	existing := map[string][]*standing{}
	byID := map[string]*standing{}
	for i, it := range items {
		out := &res.Items[i]
		out.ID, out.Name = it.ID, it.Name
		p, note := m.read(it.Name)
		p.item = i
		e, special := exceptions[strings.Join(folds(p.toks), " ")]
		if special && e.Leave {
			out.Known = true
			continue
		}
		if special && e.Group != "" {
			note, p.written = "", strings.TrimSpace(e.Group)
			for oi, o := range r.Options {
				p.values[oi] = ""
				for name, v := range e.Options {
					if fold(name) == fold(o.Name) {
						p.values[oi] = strings.TrimSpace(v)
					}
				}
			}
			p.owner = nil // the name says nothing about its options
		}
		out.Known = special || note != "" || slices.ContainsFunc(p.values, func(v string) bool { return v != "" })
		if s.label(r, m, it, e, p.toks, replace, out) {
			out.Known = true
		}
		if it.In != nil {
			g := byID[it.In.Group]
			if g == nil {
				g = m.standing(it.In)
				byID[it.In.Group] = g
				existing[g.base] = append(existing[g.base], g)
			}
			g.taken[g.key(func(name string) string { return it.In.Options[name] })] = it.Name
			continue
		}
		if note != "" {
			out.Note = note
			continue
		}
		if slices.IndexFunc(p.values, func(v string) bool { return v != "" }) < 0 {
			continue
		}
		p.base = phraseKey(p.written)
		if p.base == "" {
			out.Note = "Nothing is left of the name without its options."
			continue
		}
		if byBase[p.base] == nil {
			order = append(order, p.base)
		}
		byBase[p.base] = append(byBase[p.base], p)
	}
	for _, base := range order {
		left := m.join(items, byBase[base], existing[base], &res)
		if g, ok := m.group(items, left, &res); ok {
			res.Groups = append(res.Groups, g)
		}
	}
	return res
}

// label fills the item's Set and Was, and reports whether a label matched.
func (s Sorter) label(r Rules, m *matcher, it Item, e Exception, toks []token, replace bool, out *Sorted) bool {
	want := map[string]string{}
	from := map[string]map[string]string{} // field to the Set it came from
	take := func(set map[string]string) {
		for f, v := range set {
			if _, done := want[f]; !done {
				want[f], from[f] = strings.TrimSpace(v), set
			}
		}
	}
	take(e.Set)
	for i, l := range r.Labels {
		if has(toks, m.labels[i]) && !has(toks, m.nots[i]) {
			take(l.Set)
		}
	}
	final := func(f string) string {
		if now := it.Labels[f]; now != "" && (!replace || want[f] == "") {
			return now
		}
		return want[f]
	}
	for _, f := range s.Fields {
		v, now := want[f.Name], it.Labels[f.Name]
		if v == "" || fold(v) == fold(now) || now != "" && !replace {
			continue
		}
		if f.Within != "" {
			// a subcategory only fits its own category
			parent, ok := from[f.Name][f.Within]
			if ok && fold(final(f.Within)) != fold(parent) {
				continue
			}
		}
		if out.Set == nil {
			out.Set = map[string]string{}
		}
		out.Set[f.Name] = v
		if now != "" {
			if out.Was == nil {
				out.Was = map[string]string{}
			}
			out.Was[f.Name] = now
		}
	}
	return len(want) > 0
}

// matcher is rules ready to be used on many names.
type matcher struct {
	rules  Rules
	free   map[string]found // phrases found anywhere
	end    map[string]found // phrases found at the end
	most   int              // words in the longest phrase
	units  []map[string]string
	labels [][][]string
	nots   [][][]string
	rank   []map[string]int // per option: value to its place in the rules
}

type found struct {
	option int // or removed
	value  string
}

func newMatcher(r Rules) *matcher {
	m := &matcher{rules: r, free: map[string]found{}, end: map[string]found{}}
	add := func(to map[string]found, phrase string, f found) {
		key := phraseKey(phrase)
		if _, taken := to[key]; key == "" || taken {
			return
		}
		to[key] = f
		m.most = max(m.most, strings.Count(key, " ")+1)
	}
	for i, o := range r.Options {
		to := m.free
		if o.AtEnd {
			to = m.end
		}
		rank := map[string]int{}
		for n, v := range o.Values {
			rank[v.Value] = n
			for _, w := range v.forms() {
				add(to, w, found{i, strings.TrimSpace(v.Value)})
			}
		}
		m.rank = append(m.rank, rank)
		units := map[string]string{}
		for _, u := range o.Units {
			units[fold(u)] = strings.TrimSpace(u)
		}
		m.units = append(m.units, units)
		if len(units) > 0 {
			m.most = max(m.most, 2)
		}
		if o.Numbers != nil {
			m.most = max(m.most, 1)
		}
	}
	for _, w := range r.Remove {
		add(m.free, w, found{option: removed})
	}
	phrases := func(words []string) [][]string {
		var out [][]string
		for _, w := range words {
			if f := folds(tokenize(w)); len(f) > 0 {
				out = append(out, f)
			}
		}
		return out
	}
	for _, l := range r.Labels {
		m.labels, m.nots = append(m.labels, phrases(l.Words)), append(m.nots, phrases(l.Not))
	}
	return m
}

func folds(toks []token) []string {
	out := make([]string, len(toks))
	for i, t := range toks {
		out[i] = t.fold
	}
	return out
}

// has reports whether any of the phrases is in the words.
func has(toks []token, phrases [][]string) bool {
	for _, p := range phrases {
		for i := 0; i+len(p) <= len(toks); i++ {
			if slices.EqualFunc(toks[i:i+len(p)], p, func(t token, w string) bool { return t.fold == w }) {
				return true
			}
		}
	}
	return false
}

// match is what words [i, j) are, at the end of a name or anywhere.
func (m *matcher) match(toks []token, i, j int, atEnd bool) (found, bool) {
	phrases := m.free
	if atEnd {
		phrases = m.end
	}
	if f, ok := phrases[strings.Join(folds(toks[i:j]), " ")]; ok {
		return f, true
	}
	for o, opt := range m.rules.Options {
		if opt.AtEnd != atEnd {
			continue
		}
		if len(m.units[o]) > 0 {
			number, unit := "", ""
			switch j - i {
			case 1:
				t := toks[i].fold
				n := strings.IndexFunc(t, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
				if n > 0 {
					number, unit = t[:n], t[n:]
				}
			case 2:
				number, unit = toks[i].fold, toks[i+1].fold
			}
			if u, ok := m.units[o][unit]; ok {
				if _, err := strconv.ParseFloat(number, 64); err == nil {
					return found{o, number + " " + u}, true
				}
			}
		}
		if opt.Numbers != nil && j-i == 1 {
			if n, err := strconv.ParseFloat(toks[i].fold, 64); err == nil && n >= opt.Numbers.Min && n <= opt.Numbers.Max {
				return found{o, toks[i].fold}, true
			}
		}
	}
	return found{}, false
}

// read finds the options in a name. The note says why it can't be sure.
func (m *matcher) read(name string) (parsed, string) {
	p := parsed{toks: tokenize(name), values: make([]string, len(m.rules.Options))}
	p.owner = make([]int, len(p.toks))
	for i := range p.owner {
		p.owner[i] = free
	}
	type hit struct {
		found
		from, to int
	}
	var hits []hit
	claim := func(f found, i, j int) {
		for k := i; k < j; k++ {
			p.owner[k] = f.option
		}
		if f.option >= 0 {
			hits = append(hits, hit{f, i, j})
		}
	}
	unclaimed := func(i, j int) bool {
		return !slices.ContainsFunc(p.owner[i:j], func(o int) bool { return o != free })
	}
	// anywhere: the longest phrases first, so "navy blue" isn't "blue"
	for n := min(m.most, len(p.toks)); n > 0; n-- {
		for i := 0; i+n <= len(p.toks); i++ {
			if unclaimed(i, i+n) {
				if f, ok := m.match(p.toks, i, i+n, false); ok {
					claim(f, i, i+n)
				}
			}
		}
	}
	// at the end: from the last word back, until one that is part of the name
	for j := len(p.toks); j > 0; {
		if p.owner[j-1] != free {
			j--
			continue
		}
		n := min(m.most, j)
		for ; n > 0; n-- {
			if unclaimed(j-n, j) {
				if f, ok := m.match(p.toks, j-n, j, true); ok && !slices.ContainsFunc(hits, func(h hit) bool { return h.option == f.option }) {
					claim(f, j-n, j)
					break
				}
			}
		}
		if n == 0 {
			break
		}
		j -= n
	}

	slices.SortFunc(hits, func(a, b hit) int { return cmp.Compare(a.from, b.from) })
	for o, opt := range m.rules.Options {
		var values []string
		apart, last := false, -1
		for _, h := range hits {
			if h.option != o || slices.Contains(values, h.value) {
				if h.option == o {
					last = h.to
				}
				continue
			}
			apart = apart || last >= 0 && h.from != last
			values, last = append(values, h.value), h.to
		}
		if apart {
			return p, fmt.Sprintf("The name has more than one %s: %s.", opt.Name, strings.Join(values, ", "))
		}
		// "Black/White" is one colour with two names
		p.values[o] = strings.Join(values, " / ")
	}
	p.written = without(name, p.toks, func(i int) bool { return p.owner[i] != free })
	return p, ""
}

// standing is a group that exists already.
type standing struct {
	id, name, base string
	options        []string          // its options' names
	fixed          []string          // per option of the rules: the value its name has
	taken          map[string]string // its options' values to the name that has them
	add            *Group
}

func (g *standing) key(value func(option string) string) string {
	v := make([]string, len(g.options))
	for i, o := range g.options {
		v[i] = fold(value(o))
	}
	return strings.Join(v, "\x00")
}

// standing reads an existing group's name like any other: "Polo Black" in S
// and M takes a "Polo Black L", but no "Polo White L".
func (m *matcher) standing(in *Place) *standing {
	g := &standing{id: in.Group, name: in.Name, taken: map[string]string{}}
	for o := range in.Options {
		g.options = append(g.options, o)
	}
	rank := func(name string) int {
		return slices.IndexFunc(m.rules.Options, func(o Option) bool { return fold(o.Name) == fold(name) })
	}
	slices.SortFunc(g.options, func(a, b string) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a, b)) })
	p, _ := m.read(in.Name)
	g.fixed, g.base = p.values, phraseKey(p.written)
	return g
}

// join adds items to the groups they belong to and returns the others.
func (m *matcher) join(items []Item, ps []parsed, groups []*standing, res *Result) []parsed {
	if len(groups) == 0 {
		return ps
	}
	var left []parsed
	touched := map[*standing]bool{}
	for _, p := range ps {
		i := slices.IndexFunc(groups, func(g *standing) bool {
			mine := map[string]bool{}
			for o, opt := range m.rules.Options {
				if slices.ContainsFunc(g.options, func(n string) bool { return fold(n) == fold(opt.Name) }) {
					mine[fold(opt.Name)] = true
					if p.values[o] == "" {
						return false
					}
				} else if fold(p.values[o]) != fold(g.fixed[o]) {
					return false
				}
			}
			return len(mine) == len(g.options)
		})
		if i < 0 {
			left = append(left, p)
			continue
		}
		g := groups[i]
		value := func(name string) string {
			for o, opt := range m.rules.Options {
				if fold(opt.Name) == fold(name) {
					return p.values[o]
				}
			}
			return ""
		}
		key := g.key(value)
		if other, dup := g.taken[key]; dup {
			res.Items[p.item].Note = fmt.Sprintf("It is the same as %s.", other)
			continue
		}
		g.taken[key] = items[p.item].Name
		if g.add == nil {
			g.add = &Group{Into: g.id, Name: g.name, Options: g.options}
		}
		mem := Member{ID: items[p.item].ID, Name: items[p.item].Name, Options: map[string]string{}}
		for _, o := range g.options {
			mem.Options[o] = value(o)
		}
		g.add.Members = append(g.add.Members, mem)
		touched[g] = true
	}
	for _, g := range groups {
		if touched[g] {
			res.Groups = append(res.Groups, *g.add)
		}
	}
	return left
}

// group makes one group of names that are the same without their options.
func (m *matcher) group(items []Item, ps []parsed, res *Result) (Group, bool) {
	if len(ps) < 2 {
		return Group{}, false
	}
	// all must have the same options: the most common set stays
	kinds := map[string]int{}
	kind := func(p parsed) string {
		var b strings.Builder
		for i, v := range p.values {
			if v != "" {
				b.WriteString(strconv.Itoa(i) + ",")
			}
		}
		return b.String()
	}
	var best string
	for _, p := range ps {
		kinds[kind(p)]++
	}
	for _, p := range ps {
		if k := kind(p); best == "" || kinds[k] > kinds[best] {
			best = k
		}
	}
	if kinds[best] < 2 {
		return Group{}, false
	}
	note := func(p parsed, format string, args ...any) {
		res.Items[p.item].Note = fmt.Sprintf(format, args...)
	}
	var in []parsed
	for _, p := range ps {
		if kind(p) == best {
			in = append(in, p)
		}
	}
	for _, p := range ps {
		if kind(p) == best {
			continue
		}
		for i, o := range m.rules.Options {
			if had := in[0].values[i] != ""; had != (p.values[i] != "") {
				if had {
					note(p, "It has no %s, unlike the others called %s.", o.Name, in[0].written)
				} else {
					note(p, "It has a %s, unlike the others called %s.", o.Name, in[0].written)
				}
				break
			}
		}
	}

	// two of the same: the first stays, the others are for a person to look at
	seen := map[string]int{}
	kept := in[:0:0]
	for _, p := range in {
		key := fold(strings.Join(p.values, "\x00"))
		if first, dup := seen[key]; dup {
			note(p, "It is the same as %s.", items[first].Name)
			continue
		}
		seen[key] = p.item
		kept = append(kept, p)
	}
	if in = kept; len(in) < 2 {
		return Group{}, false
	}

	// an option they all share is part of the name: "Acid Tee Black" in S, M
	g := Group{}
	var use []int
	shared := map[int]bool{}
	for i, o := range m.rules.Options {
		if in[0].values[i] == "" {
			continue
		}
		if slices.ContainsFunc(in, func(p parsed) bool { return fold(p.values[i]) != fold(in[0].values[i]) }) {
			use = append(use, i)
			g.Options = append(g.Options, o.Name)
		} else {
			shared[i] = true
		}
	}
	spelled := map[string]int{}
	for _, p := range in {
		name := p.written
		if len(shared) > 0 && p.owner != nil {
			name = without(items[p.item].Name, p.toks, func(i int) bool { return p.owner[i] != free && !shared[p.owner[i]] })
		}
		if spelled[name]++; g.Name == "" || spelled[name] > spelled[g.Name] {
			g.Name = name
		}
	}
	slices.SortStableFunc(in, func(a, b parsed) int {
		for _, i := range use {
			if c := m.compare(i, a.values[i], b.values[i]); c != 0 {
				return c
			}
		}
		return 0
	})
	for _, p := range in {
		mem := Member{ID: items[p.item].ID, Name: items[p.item].Name, Options: map[string]string{}}
		for _, i := range use {
			mem.Options[m.rules.Options[i].Name] = p.values[i]
		}
		g.Members = append(g.Members, mem)
	}
	return g, true
}

// compare puts values in the rules' order, then amounts by unit and size.
func (m *matcher) compare(option int, a, b string) int {
	ra, aok := m.rank[option][a]
	rb, bok := m.rank[option][b]
	switch {
	case aok && bok:
		return cmp.Compare(ra, rb)
	case aok != bok:
		if aok {
			return -1
		}
		return 1
	}
	number := func(s string) (float64, int) {
		n, unit, _ := strings.Cut(s, " ")
		f, _ := strconv.ParseFloat(n, 64)
		return f, slices.Index(m.rules.Options[option].Units, unit)
	}
	na, ua := number(a)
	nb, ub := number(b)
	return cmp.Or(cmp.Compare(ua, ub), cmp.Compare(na, nb), strings.Compare(a, b))
}
