package reporting

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Queryer reads the rows a report is made of: a *sql.DB, a transaction, or
// an Ent client.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ResultColumn is a column of a made report.
type ResultColumn struct {
	Field string `json:"field"`
	Label string `json:"label"`
	Type  Type   `json:"type"`
	// Group is set on the columns of the groups, which come first; By is the
	// piece of a date they are for.
	Group  bool              `json:"group,omitempty"`
	By     Part              `json:"by,omitempty"`
	Total  Total             `json:"total,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// Row is a line of a made report: a cell for each column, which is a string,
// a float64, a bool or nil.
type Row struct {
	// Level is 0 for an ordinary line, and 1, 2 or 3 for the line over a
	// group with its totals, 1 being the outermost.
	Level int   `json:"l,omitempty"`
	Cells []any `json:"c"`
}

// query writes the SQL of one run of a template.
type query struct {
	d        database.Dialect
	s        *Source
	t        Template
	from, to string // first and last day, "" for no limit
	today    time.Time
	maxRows  int

	groups  []Field
	columns []Field
	lists   bool
	args    []any
}

func newQuery(d database.Dialect, s *Source, t Template, from, to string, today time.Time, maxRows int) (*query, error) {
	q := &query{d: d, s: s, t: t, from: from, to: to, today: today, maxRows: maxRows, lists: t.Lists()}
	for _, g := range t.Groups {
		f, ok := s.Field(g.Field)
		if !ok {
			return nil, Problem("The report groups by something that isn't there any more.")
		}
		q.groups = append(q.groups, f)
	}
	for _, c := range t.Columns {
		f, ok := s.Field(c.Field)
		if !ok {
			return nil, Problem("The report has a column that isn't there any more.")
		}
		q.columns = append(q.columns, f)
	}
	return q, nil
}

func (q *query) arg(v any) string {
	q.args = append(q.args, v)
	if q.d == database.Postgres {
		return "$" + strconv.Itoa(len(q.args))
	}
	return "?"
}

// asText and when write an expression as text.
func (q *query) asText(x string) string {
	if q.d == database.MySQL {
		return "CAST(" + x + " AS CHAR)"
	}
	return "CAST(" + x + " AS TEXT)"
}

func (q *query) when(x string, pg, mysql, lite string) string {
	switch q.d {
	case database.Postgres:
		return "to_char(" + x + ", '" + pg + "')"
	case database.MySQL:
		return "DATE_FORMAT(" + x + ", '" + mysql + "')"
	}
	return "strftime('" + lite + "', " + x + ")"
}

// shown is how a value leaves the database: days and times as sortable text.
func (q *query) shown(t Type, x string) string {
	switch t {
	case Date:
		return q.when(x, "YYYY-MM-DD", "%Y-%m-%d", "%Y-%m-%d")
	case DateTime:
		return q.when(x, "YYYY-MM-DD HH24:MI", "%Y-%m-%d %H:%i", "%Y-%m-%d %H:%M")
	}
	return x
}

// part cuts a date to the piece a group is for. Weeks are named by their
// Monday, days of the week are 1 (Monday) to 7.
func (q *query) part(x string, p Part) string {
	pg, my, lite := q.d == database.Postgres, q.d == database.MySQL, q.d == database.SQLite
	switch p {
	case Week:
		switch {
		case pg:
			return "to_char(date_trunc('week', " + x + "), 'YYYY-MM-DD')"
		case my:
			return "DATE_FORMAT(DATE_SUB(" + x + ", INTERVAL WEEKDAY(" + x + ") DAY), '%Y-%m-%d')"
		}
		return "date(" + x + ", 'weekday 0', '-6 days')"
	case Month:
		return q.when(x, "YYYY-MM", "%Y-%m", "%Y-%m")
	case Quarter:
		switch {
		case my:
			return "CONCAT(YEAR(" + x + "), '-Q', QUARTER(" + x + "))"
		case lite:
			return "strftime('%Y', " + x + ") || '-Q' || ((CAST(strftime('%m', " + x + ") AS INTEGER) + 2) / 3)"
		}
		return "to_char(" + x + `, 'YYYY-"Q"Q')`
	case Year:
		return q.when(x, "YYYY", "%Y", "%Y")
	case Weekday:
		switch {
		case pg:
			return "to_char(" + x + ", 'ID')"
		case my:
			return "CAST(WEEKDAY(" + x + ") + 1 AS CHAR)"
		}
		return "CAST((CAST(strftime('%w', " + x + ") AS INTEGER) + 6) % 7 + 1 AS TEXT)"
	case Hour:
		return q.when(x, "HH24", "%H", "%H")
	}
	return q.shown(Date, x)
}

func (q *query) group(i int) string {
	f := q.groups[i]
	if f.Type.dated() {
		return q.part(f.SQL, q.t.Groups[i].By)
	}
	return f.SQL
}

func (q *query) identity(i int) string {
	if f := q.groups[i]; f.Identity != "" {
		return f.Identity
	}
	return ""
}

// total is a column over many rows, "" when it has none.
func (q *query) total(i int) string {
	f, x := q.columns[i], q.columns[i].SQL
	if f.Measure {
		return x
	}
	switch q.t.Columns[i].Total {
	case Sum:
		return "SUM(" + x + ")"
	case Average:
		return "AVG(" + x + ")"
	case Smallest:
		return "MIN(" + x + ")"
	case Largest:
		return "MAX(" + x + ")"
	case Different:
		if f.Identity != "" {
			x = f.Identity
		}
		return "COUNT(DISTINCT " + x + ")"
	case Filled:
		return "COUNT(" + x + ")"
	}
	return ""
}

// totalType is what a column's total holds.
func totalType(f Field, t Total) Type {
	if t == Different || t == Filled {
		return Number
	}
	return f.Type
}

// where is everything after FROM, with its arguments.
func (q *query) where() string {
	conds := []string{}
	if q.s.Where != "" {
		conds = append(conds, "("+q.s.Where+")")
	}
	if d, ok := q.s.Field(q.t.Date); ok && q.t.Date != "" {
		if q.from != "" {
			conds = append(conds, q.since(d, q.from))
		}
		if q.to != "" {
			conds = append(conds, q.until(d, q.to))
		}
	}
	for _, f := range q.t.Filters {
		if d, ok := q.s.Field(f.Field); ok {
			if c := q.filter(d, f); c != "" {
				conds = append(conds, c)
			}
		}
	}
	out := " FROM " + q.s.From
	if len(conds) > 0 {
		out += " WHERE " + strings.Join(conds, " AND ")
	}
	return out
}

func (q *query) since(f Field, day string) string { return f.SQL + " >= " + q.arg(day) }

// until includes the day.
func (q *query) until(f Field, day string) string {
	if f.Type == Date {
		return f.SQL + " <= " + q.arg(day)
	}
	d, _ := time.Parse(dayLayout, day)
	return f.SQL + " < " + q.arg(d.AddDate(0, 0, 1).Format(dayLayout))
}

func (q *query) days(v string, sign int) string {
	n, _ := strconv.Atoi(v)
	return q.today.AddDate(0, 0, sign*n).Format(dayLayout)
}

func number(v string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err == nil && (math.IsNaN(n) || math.IsInf(n, 0)) {
		err = strconv.ErrRange
	}
	return n, err
}

var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func (q *query) filter(d Field, f Filter) string {
	x := d.SQL
	v := func(i int) string {
		if i < len(f.Values) {
			return f.Values[i]
		}
		return ""
	}
	like := func(pattern string) string {
		return "LOWER(" + q.asText(x) + ") LIKE " + q.arg(pattern) + " ESCAPE '!'"
	}
	switch f.Op {
	case Empty:
		if d.Type == Text {
			return "COALESCE(" + q.asText(x) + ", '') = ''"
		}
		return x + " IS NULL"
	case HasValue:
		if d.Type == Text {
			return "COALESCE(" + q.asText(x) + ", '') <> ''"
		}
		return x + " IS NOT NULL"
	case Yes:
		return "COALESCE(" + x + ", FALSE)"
	case No:
		return "NOT COALESCE(" + x + ", FALSE)"
	case Is, IsNot:
		marks := make([]string, len(f.Values))
		for i, s := range f.Values {
			marks[i] = q.arg(s)
		}
		in := q.asText(x) + " IN (" + strings.Join(marks, ", ") + ")"
		if f.Op == IsNot {
			return "(" + x + " IS NULL OR NOT " + in + ")"
		}
		return in
	case Contains:
		return like("%" + likeEscaper.Replace(strings.ToLower(strings.TrimSpace(v(0)))) + "%")
	case Starts:
		return like(likeEscaper.Replace(strings.ToLower(strings.TrimSpace(v(0)))) + "%")
	}
	if d.Type.dated() {
		switch f.Op {
		case Between:
			a := q.since(d, v(0))
			return a + " AND " + q.until(d, v(1))
		case More:
			return "NOT " + q.until(d, v(0))
		case Less:
			return x + " < " + q.arg(v(0))
		case OlderThan:
			return x + " < " + q.arg(q.days(v(0), -1))
		case WithinLast:
			a := q.since(d, q.days(v(0), -1))
			return a + " AND " + q.until(d, q.today.Format(dayLayout))
		case WithinNext:
			a := q.since(d, q.today.Format(dayLayout))
			return a + " AND " + q.until(d, q.days(v(0), 1))
		}
		return ""
	}
	n := func(i int) string { f, _ := number(v(i)); return q.arg(f) }
	switch f.Op {
	case More:
		return x + " > " + n(0)
	case AtLeast:
		return x + " >= " + n(0)
	case Less:
		return x + " < " + n(0)
	case AtMost:
		return x + " <= " + n(0)
	case Between:
		a := n(0)
		return x + " BETWEEN " + a + " AND " + n(1)
	}
	return ""
}

// header is the made report's columns.
func (q *query) header() []ResultColumn {
	var out []ResultColumn
	for i, f := range q.groups {
		out = append(out, ResultColumn{Field: f.Key, Label: f.Label, Type: f.Type, Group: true, By: q.t.Groups[i].By, Labels: f.Labels})
	}
	for i, f := range q.columns {
		c := q.t.Columns[i]
		rc := ResultColumn{Field: f.Key, Label: f.Label, Type: f.Type, Total: c.Total, Labels: f.Labels}
		if !q.lists {
			rc.Type = totalType(f, c.Total)
			rc.Label = totalLabel(f.Label, c.Total)
		}
		if c.Share {
			rc.Type, rc.Label = Percent, "Share of "+lowerFirst(rc.Label)
		}
		if c.Label != "" {
			rc.Label = c.Label
		}
		out = append(out, rc)
	}
	return out
}

func lowerFirst(s string) string {
	if len(s) > 1 && s[1] >= 'A' && s[1] <= 'Z' { // VAT
		return s
	}
	return strings.ToLower(s[:min(1, len(s))]) + s[min(1, len(s)):]
}

func totalLabel(label string, t Total) string {
	switch t {
	case Average:
		return "Average " + lowerFirst(label)
	case Smallest:
		return "Lowest " + lowerFirst(label)
	case Largest:
		return "Highest " + lowerFirst(label)
	case Different:
		return "Different " + lowerFirst(label)
	case Filled:
		return "Count of " + lowerFirst(label)
	}
	return label
}

// totals reads the totals of the first n groups: n 0 is the grand total.
func (q *query) totals(n int) string {
	q.args = nil
	var sel, by []string
	for i := range n {
		sel = append(sel, q.group(i))
		by = append(by, q.group(i))
		if id := q.identity(i); id != "" {
			sel = append(sel, id)
			by = append(by, id)
		}
	}
	for i := range q.columns {
		x := q.total(i)
		if x == "" {
			x = "NULL"
		} else {
			x = q.shown(totalType(q.columns[i], q.t.Columns[i].Total), x)
		}
		sel = append(sel, x)
	}
	if n == 0 {
		sel = append(sel, "COUNT(*)")
	}
	out := "SELECT " + strings.Join(sel, ", ") + q.where()
	if n > 0 {
		out += " GROUP BY " + strings.Join(by, ", ")
		out += " ORDER BY " + strings.Join(q.order(true, n), ", ") + " LIMIT " + strconv.Itoa(q.limit(n == len(q.groups) && !q.lists))
	}
	return out
}

func (q *query) limit(last bool) int {
	if last && q.t.Top > 0 {
		return q.t.Top
	}
	return q.maxRows + 1
}

// order sorts one level: the groups around it first, so that they stay
// together, then what the template says. Dates that have groups or rows in
// them stay in their own order.
func (q *query) order(totals bool, n int) []string {
	var out []string
	around := n
	if totals {
		around = n - 1
	}
	add := func(i int) {
		out = append(out, q.group(i))
		if id := q.identity(i); id != "" {
			out = append(out, id)
		}
	}
	for i := range around {
		add(i)
	}
	inner := n == len(q.groups) && !q.lists
	for _, s := range q.t.Sort {
		if totals && !inner && q.groups[n-1].Type.dated() {
			break
		}
		x := q.columns[s.Column].SQL
		if totals {
			if x = q.total(s.Column); x == "" {
				continue
			}
		} else if q.columns[s.Column].Measure {
			continue
		}
		if s.Desc {
			// what has no value comes last either way
			if q.d == database.Postgres {
				x += " DESC NULLS LAST"
			} else {
				x += " DESC"
			}
		}
		out = append(out, x)
	}
	if totals {
		add(n - 1)
	}
	return out
}

// rows reads every row, with the groups it is in.
func (q *query) rows() string {
	q.args = nil
	var sel []string
	for i := range q.groups {
		sel = append(sel, q.group(i))
		if id := q.identity(i); id != "" {
			sel = append(sel, id)
		}
	}
	for _, f := range q.columns {
		if f.Measure {
			sel = append(sel, "NULL")
		} else {
			sel = append(sel, q.shown(f.Type, f.SQL))
		}
	}
	out := "SELECT " + strings.Join(sel, ", ") + q.where()
	if order := q.order(false, len(q.groups)); len(order) > 0 {
		out += " ORDER BY " + strings.Join(order, ", ")
	}
	return out + " LIMIT " + strconv.Itoa(q.limit(true))
}

// result is what make found besides the rows.
type result struct {
	total   []any
	count   int // rows of the source that fit
	rows    int // lines written
	cropped bool
}

// line is one row of an answer: its groups' values and what tells them
// apart, and its cells.
type line struct {
	keys  []string // one per group, each with the ones before it
	cells []any
}

func (q *query) read(ctx context.Context, db Queryer, query string, groups, extra int, types func(i int) Type, fn func(line) error) error {
	rows, err := db.QueryContext(ctx, query, q.args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	ids := 0
	for i := range groups {
		if q.identity(i) != "" {
			ids++
		}
	}
	n := groups + ids + len(q.columns) + extra
	raw, to := make([]any, n), make([]any, n)
	for i := range raw {
		to[i] = &raw[i]
	}
	for rows.Next() {
		if err := rows.Scan(to...); err != nil {
			return err
		}
		l := line{cells: make([]any, len(q.groups), len(q.groups)+len(q.columns)+extra)}
		at, key := 0, ""
		for i := range groups {
			t := q.groups[i].Type
			if t.dated() {
				t = Text
			}
			l.cells[i] = cell(t, raw[at])
			key += fmt.Sprintf("%v\x00", plain(raw[at]))
			at++
			if q.identity(i) != "" {
				key += fmt.Sprintf("%v\x00", plain(raw[at]))
				at++
			}
			l.keys = append(l.keys, key)
		}
		for i := range len(q.columns) + extra {
			l.cells = append(l.cells, cell(types(i), raw[at+i]))
		}
		if err := fn(l); err != nil {
			return err
		}
	}
	return rows.Err()
}

func plain(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// cell turns what a driver gives into what a Row holds.
func cell(t Type, v any) any {
	v = plain(v)
	if v == nil {
		return nil
	}
	if t.numeric() {
		switch x := v.(type) {
		case int64:
			return float64(x)
		case float64:
			return x
		case string:
			if n, err := strconv.ParseFloat(x, 64); err == nil {
				return n
			}
		case bool:
			if x {
				return 1.0
			}
			return 0.0
		}
		return nil
	}
	switch x := v.(type) {
	case bool:
		if t == Bool {
			return x
		}
	case string:
		return x
	case time.Time:
		return x.Format("2006-01-02 15:04")
	case int64:
		if t == Bool {
			return x != 0
		}
	}
	return fmt.Sprint(v)
}

// make reads the report and gives its lines to emit, in order.
func (q *query) make(ctx context.Context, db Queryer, emit func(Row) error) (result, error) {
	var res result
	k := len(q.groups)
	totalTypes := func(i int) Type {
		if i >= len(q.columns) {
			return Number
		}
		return totalType(q.columns[i], q.t.Columns[i].Total)
	}
	if err := q.read(ctx, db, q.totals(0), 0, 1, totalTypes, func(l line) error {
		n, _ := l.cells[len(l.cells)-1].(float64)
		res.count, res.total = int(n), l.cells[:len(l.cells)-1]
		return nil
	}); err != nil {
		return res, err
	}
	if res.count == 0 {
		res.total = nil
		return res, nil
	}
	grand := append([]any(nil), res.total...)
	share := func(cells []any) []any {
		for i, c := range q.t.Columns {
			if !c.Share {
				continue
			}
			v, ok1 := cells[k+i].(float64)
			all, ok2 := grand[k+i].(float64)
			cells[k+i] = nil
			if ok1 && ok2 && all != 0 {
				cells[k+i] = v / all * 100
			}
		}
		return cells
	}
	res.total = share(res.total)

	if k == 0 && !q.lists { // only totals
		res.rows = 1
		return res, emit(Row{Cells: res.total})
	}
	over := k // how many levels have a line of their own over them
	if !q.lists {
		over = k - 1
	}
	heads, place := make([]map[string][]any, over), make([]map[string]int, over)
	for i := range over {
		heads[i], place[i] = map[string][]any{}, map[string]int{}
		if err := q.read(ctx, db, q.totals(i+1), i+1, 0, totalTypes, func(l line) error {
			heads[i][l.keys[i]] = share(l.cells)
			place[i][l.keys[i]] = len(place[i])
			return nil
		}); err != nil {
			return res, err
		}
	}
	sql, types := "", totalTypes
	if q.lists {
		sql, types = q.rows(), func(i int) Type { return q.columns[i].Type }
	} else {
		sql = q.totals(k)
	}
	// the rows come by the names of the groups around them; the groups have an
	// order of their own, which only their totals tell
	var lines []line
	if err := q.read(ctx, db, sql, k, 0, types, func(l line) error {
		if len(lines) == q.maxRows {
			res.cropped = true
			return nil
		}
		lines = append(lines, l)
		return nil
	}); err != nil {
		return res, err
	}
	if over > 0 {
		slices.SortStableFunc(lines, func(a, b line) int {
			for i := range over {
				if c := cmp.Compare(rank(place[i], a.keys[i]), rank(place[i], b.keys[i])); c != 0 {
					return c
				}
			}
			return 0
		})
	}
	last := make([]string, over)
	for _, l := range lines {
		for i := range over {
			if l.keys[i] == last[i] {
				continue
			}
			last[i] = l.keys[i]
			for j := i + 1; j < over; j++ {
				last[j] = ""
			}
			cells := heads[i][l.keys[i]]
			if cells == nil {
				cells = append(append([]any(nil), l.cells[:i+1]...), make([]any, k-i-1+len(q.columns))...)
			}
			res.rows++
			if err := emit(Row{Level: i + 1, Cells: cells}); err != nil {
				return res, err
			}
		}
		res.rows++
		if err := emit(Row{Cells: share(l.cells)}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// rank is a group's place; those without one come last.
func rank(place map[string]int, key string) int {
	if n, ok := place[key]; ok {
		return n
	}
	return math.MaxInt
}
