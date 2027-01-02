package reporting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
)

var ctx = context.Background()

type app struct {
	*Reports
	t   *testing.T
	now time.Time
	o   Options
}

// open gives an empty database.
var open = func(t *testing.T) (database.Dialect, *sql.DB, error) {
	db, err := sql.Open("sqlite3", t.TempDir()+"/x.db?_busy_timeout=5000")
	return database.SQLite, db, err
}

// start makes a small shop.
func start(t *testing.T, change ...func(*Options)) *app {
	t.Helper()
	ratelimit.SetStore(ratelimit.NewMemoryStore())
	a := &app{t: t, now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)} // a Wednesday
	d, db, err := open(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT, seen DATE)`,
		`CREATE TABLE sales (id INTEGER PRIMARY KEY, customer_id INTEGER, branch TEXT, kind TEXT, sold_at TIMESTAMP, amount NUMERIC(12,2), cost NUMERIC(12,2), paid BOOLEAN)`,
		`INSERT INTO customers VALUES (1, 'Perera', '2026-12-10'), (2, 'Perera', '2026-08-01'), (3, 'Silva_100%', NULL)`,
		`INSERT INTO sales VALUES
			(1, 1, 'Kandy', 'CASH', '2026-12-01 08:00:00', 100, 60, TRUE),
			(2, 2, 'Kandy', 'CARD', '2026-12-02 23:59:59', 50.50, 30, TRUE),
			(3, 2, 'Galle', 'CASH', '2026-12-02 10:00:00', 200, 150, FALSE),
			(4, 3, 'Galle', 'CASH', '2026-11-30 10:00:00', 10, 5, TRUE),
			(5, NULL, NULL, 'CARD', '2026-12-15 10:00:00', 40, 20, NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	a.o = Options{DB: db, Dialect: d, Now: func() time.Time { return a.now },
		Sources: []Source{{
			Key: "sales", Label: "Sales", Rows: "Bills", From: "sales s LEFT JOIN customers c ON c.id = s.customer_id", Dates: []string{"sold", "seen"},
			Fields: []Field{
				{Key: "id", Label: "Number", Type: Number, SQL: "s.id", PerRow: true},
				{Key: "sold", Label: "Sold at", Type: DateTime, SQL: "s.sold_at"},
				{Key: "seen", Label: "Last seen", Type: Date, SQL: "c.seen"},
				{Key: "customer", Label: "Customer", Type: Text, SQL: "c.name", Identity: "c.id"},
				{Key: "branch", Label: "Branch", Type: Text, SQL: "s.branch", Values: "SELECT branch AS v FROM sales"},
				{Key: "kind", Label: "Paid by", Type: Text, SQL: "s.kind", Labels: map[string]string{"CASH": "Cash", "CARD": "Card"}},
				{Key: "amount", Label: "Amount", Type: Money, SQL: "s.amount"},
				{Key: "paid", Label: "Paid", Type: Bool, SQL: "s.paid"},
				{Key: "margin", Label: "Margin", Type: Percent, SQL: "SUM(s.amount - s.cost) * 100.0 / NULLIF(SUM(s.amount), 0)", Measure: true},
			},
		}},
		Ready: []Template{{ID: "by-branch", Name: "Sales by branch", Source: "sales", Period: Period{Preset: ThisMonth},
			Groups: []Group{{Field: "branch"}}, Columns: []Column{{Field: RowCount}, {Field: "amount", Total: Sum}, {Field: "amount", Total: Sum, Share: true}, {Field: "margin"}},
			Sort: []Sort{{Column: 1, Desc: true}}}},
	}
	for _, f := range change {
		f(&a.o)
	}
	if a.Reports, err = New(a.o); err == nil {
		err = a.Migrate(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *app) save(t Template) Template {
	a.t.Helper()
	t.Source = "sales"
	if t.Name == "" {
		t.Name = "Mine"
	}
	if t.Period.Preset == "" {
		t.Period.Preset = ThisMonth
	}
	if err := a.Save(ctx, "shop", &t); err != nil {
		a.t.Fatal(err)
	}
	return t
}

// result runs a template and writes its lines, groups with their level.
func (a *app) result(id string, p Period, ans Answers) (Run, []string) {
	a.t.Helper()
	ratelimit.SetStore(ratelimit.NewMemoryStore())
	run, err := a.Start(ctx, "shop", Request{Template: id, Period: p, Answers: ans})
	if err != nil {
		a.t.Fatal(err)
	}
	if did, err := a.Next(ctx); !did || err != nil {
		a.t.Fatal(did, err)
	}
	if run, err = a.Run(ctx, "shop", run.ID); err != nil || run.Status != Done {
		a.t.Fatal(run.Status, run.Error, err)
	}
	var out []string
	for p := 1; p <= run.Pages(); p++ {
		rows, err := a.Page(ctx, run, p)
		if err != nil {
			a.t.Fatal(err)
		}
		for _, r := range rows {
			out = append(out, line2(r))
		}
	}
	return run, out
}

func line2(r Row) string {
	var s []string
	for _, c := range r.Cells {
		if f, ok := c.(float64); ok {
			c = fmt.Sprintf("%.4g", f)
		}
		if c == nil {
			c = "-"
		}
		s = append(s, fmt.Sprint(c))
	}
	return strings.Repeat(">", r.Level) + strings.Join(s, "|")
}

func (a *app) want(got []string, want ...string) {
	a.t.Helper()
	if !slices.Equal(got, want) {
		a.t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOneGroupWithShareAndMeasure(t *testing.T) {
	a := start(t)
	run, got := a.result("ready-by-branch", Period{}, nil)
	a.want(got, "Galle|1|200|51.22|25", "Kandy|2|150.5|38.54|40.2", "-|1|40|10.24|50")
	if s := line2(Row{Cells: run.Total}); s != "-|4|390.5|100|33.42" || run.Count != 4 || run.From != "2026-12-01" || run.To != "2026-12-16" {
		t.Fatal(s, run.Count, run.From, run.To)
	}
	if run.Columns[1].Label != "Number of bills" || run.Columns[3].Label != "Share of amount" || !run.Columns[0].Group {
		t.Fatalf("%+v", run.Columns)
	}
}

func TestGroupsInGroupsWithEveryRow(t *testing.T) {
	a := start(t)
	tpl := a.save(Template{Groups: []Group{{"sold", Month}, {"customer", ""}}, Details: true, Period: Period{Preset: Always},
		Columns: []Column{{Field: "kind"}, {Field: "amount", Total: Sum}}, Sort: []Sort{{Column: 1, Desc: true}}})
	_, got := a.result(tpl.ID, Period{}, nil)
	// two customers with the same name stay apart
	nobody := []string{">>2026-12|-|-|40", "2026-12|-|CARD|40"}
	perera := []string{">>2026-12|Perera|-|100", "2026-12|Perera|CASH|100", ">>2026-12|Perera|-|250.5", "2026-12|Perera|CASH|200", "2026-12|Perera|CARD|50.5"}
	dec := append(append([]string{}, nobody...), perera...)
	if a.o.Dialect == database.Postgres { // empty comes last there
		dec = append(append([]string{}, perera...), nobody...)
	}
	a.want(got, append([]string{">2026-11|-|-|10", ">>2026-11|Silva_100%|-|10", "2026-11|Silva_100%|CASH|10", ">2026-12|-|-|390.5"}, dec...)...)
}

func TestDateParts(t *testing.T) {
	a := start(t)
	for by, want := range map[Part][]string{
		Day:     {"2026-11-30|1", "2026-12-01|1", "2026-12-02|2", "2026-12-15|1"},
		Week:    {"2026-11-30|4", "2026-12-14|1"},
		Quarter: {"2026-Q4|5"}, Year: {"2026|5"},
		Weekday: {"1|1", "2|2", "3|2"},
		Hour:    {"08|1", "10|3", "23|1"},
	} {
		tpl := a.save(Template{Name: string(by), Groups: []Group{{"sold", by}}, Period: Period{Preset: Always}, Columns: []Column{{Field: RowCount}}})
		_, got := a.result(tpl.ID, Period{}, nil)
		a.want(got, want...)
	}
}

func TestListFiltersAndAnswers(t *testing.T) {
	a := start(t)
	list := func(f ...Filter) string {
		tpl := a.save(Template{Columns: []Column{{Field: "id"}}, Filters: f, Period: Period{Preset: Always}})
		_, got := a.result(tpl.ID, Period{}, nil)
		slices.Sort(got)
		return strings.Join(got, "")
	}
	for _, c := range []struct {
		f    Filter
		want string
	}{
		{Filter{Field: "branch", Op: Is, Values: []string{"Kandy", "x' OR 1=1 --"}}, "12"},
		{Filter{Field: "branch", Op: IsNot, Values: []string{"Kandy"}}, "345"},
		{Filter{Field: "branch", Op: Empty}, "5"},
		{Filter{Field: "branch", Op: HasValue}, "1234"},
		{Filter{Field: "customer", Op: Contains, Values: []string{"_100%"}}, "4"},
		{Filter{Field: "customer", Op: Contains, Values: []string{"%"}}, "4"},
		{Filter{Field: "customer", Op: Starts, Values: []string{"PER"}}, "123"},
		{Filter{Field: "amount", Op: More, Values: []string{"50.5"}}, "13"},
		{Filter{Field: "amount", Op: AtLeast, Values: []string{"50.5"}}, "123"},
		{Filter{Field: "amount", Op: Less, Values: []string{"40"}}, "4"},
		{Filter{Field: "amount", Op: AtMost, Values: []string{"40"}}, "45"},
		{Filter{Field: "amount", Op: Between, Values: []string{"40", "100"}}, "125"},
		{Filter{Field: "paid", Op: Yes}, "124"},
		{Filter{Field: "paid", Op: No}, "35"},
		{Filter{Field: "sold", Op: Between, Values: []string{"2026-12-01", "2026-12-02"}}, "123"},
		{Filter{Field: "sold", Op: More, Values: []string{"2026-12-02"}}, "5"},
		{Filter{Field: "sold", Op: Less, Values: []string{"2026-12-01"}}, "4"},
		{Filter{Field: "seen", Op: OlderThan, Values: []string{"60"}}, "23"},
		{Filter{Field: "seen", Op: WithinLast, Values: []string{"6"}}, "1"},
	} {
		if got := list(c.f); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.f, got, c.want)
		}
	}

	tpl := a.save(Template{Columns: []Column{{Field: "id"}, {Field: "sold"}, {Field: "amount", Total: Sum}}, Details: true, Sort: []Sort{{Column: 0}},
		Filters: []Filter{{Field: "branch", Op: Is, Ask: true}}})
	run, got := a.result(tpl.ID, Period{}, Answers{0: {"Galle"}})
	a.want(got, "3|2026-12-02 10:00|200")
	if line2(Row{Cells: run.Total}) != "-|-|200" {
		t.Fatal(run.Total)
	}
	if _, got = a.result(tpl.ID, Period{}, nil); len(got) != 4 { // nothing chosen: all of them
		t.Fatal(got)
	}
}

func TestTopAndCropped(t *testing.T) {
	a := start(t, func(o *Options) { o.MaxRows = 3 })
	tpl := a.save(Template{Groups: []Group{{Field: "branch"}}, Columns: []Column{{Field: "amount", Total: Sum}}, Sort: []Sort{{0, true}}, Top: 1})
	run, got := a.result(tpl.ID, Period{}, nil)
	a.want(got, "Galle|200")
	if line2(Row{Cells: run.Total}) != "-|390.5" || run.Cropped { // over everything
		t.Fatal(run.Total)
	}
	tpl = a.save(Template{Columns: []Column{{Field: "amount", Total: Sum}}, Details: true, Sort: []Sort{{0, false}}})
	run, got = a.result(tpl.ID, Period{}, nil)
	a.want(got, "40", "50.5", "100")
	if !run.Cropped || line2(Row{Cells: run.Total}) != "390.5" {
		t.Fatal(run.Cropped, run.Total)
	}
	// nothing fits
	run, got = a.result(tpl.ID, Period{Preset: Custom, From: "2020-01-01", To: "2020-01-02"}, nil)
	if run.Rows != 0 || got != nil || run.Total != nil {
		t.Fatal(run, got)
	}
}

func TestPeriods(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		p    Period
		want string
	}{
		{Period{Preset: Today}, "2026-12-16 2026-12-16"}, {Period{Preset: Yesterday}, "2026-12-15 2026-12-15"},
		{Period{Preset: ThisWeek}, "2026-12-14 2026-12-16"}, {Period{Preset: LastWeek}, "2026-12-07 2026-12-13"},
		{Period{Preset: LastMonth}, "2026-11-01 2026-11-30"}, {Period{Preset: ThisQuarter}, "2026-10-01 2026-12-16"},
		{Period{Preset: LastQuarter}, "2026-07-01 2026-09-30"}, {Period{Preset: LastYear}, "2025-01-01 2025-12-31"},
		{Period{Preset: Previous, N: 3, Unit: Month}, "2026-09-01 2026-11-30"},
		{Period{Preset: Previous, N: 3, Unit: Month, Current: true}, "2026-10-01 2026-12-16"},
		{Period{Preset: Previous, N: 7, Unit: Day}, "2026-12-09 2026-12-15"}, {Period{Preset: Always}, " "},
	} {
		from, to, err := c.p.Days(now, time.Monday)
		if got := from + " " + to; got != c.want || err != nil {
			t.Errorf("%+v: %s %v, want %s", c.p, got, err, c.want)
		}
	}
	for _, p := range []Period{{Preset: "x"}, {Preset: Previous}, {Preset: Previous, N: 1, Unit: Hour}, {Preset: Custom, From: "2026-12-02", To: "2026-12-01"}, {Preset: Custom}} {
		if _, _, err := p.Days(now, time.Monday); err == nil {
			t.Error("no error for", p)
		}
	}
}

func TestCheck(t *testing.T) {
	a := start(t)
	one := []Column{{Field: "amount", Total: Sum}}
	for name, tpl := range map[string]Template{
		"no columns":        {},
		"unknown column":    {Columns: []Column{{Field: "amount; DROP TABLE sales"}}},
		"no total":          {Groups: []Group{{Field: "branch"}}, Columns: []Column{{Field: "kind"}}},
		"sum of words":      {Groups: []Group{{Field: "branch"}}, Columns: []Column{{Field: "kind", Total: Sum}}},
		"group by money":    {Groups: []Group{{Field: "amount"}}, Columns: one},
		"group by a part":   {Groups: []Group{{Field: "sold", By: "x'"}}, Columns: one},
		"hour of a day":     {Groups: []Group{{Field: "seen", By: Hour}}, Columns: one},
		"twice":             {Groups: []Group{{Field: "branch"}, {Field: "branch"}}, Columns: one},
		"four groups":       {Groups: make([]Group, 4), Columns: one},
		"filter of a total": {Columns: one, Filters: []Filter{{Field: "margin", Op: More, Values: []string{"1"}}}},
		"not a number":      {Columns: one, Filters: []Filter{{Field: "amount", Op: More, Values: []string{"NaN"}}}},
		"wrong filter":      {Columns: one, Filters: []Filter{{Field: "amount", Op: Contains, Values: []string{"1"}}}},
		"empty filter":      {Columns: one, Filters: []Filter{{Field: "branch", Op: Is}}},
		"sort":              {Columns: one, Sort: []Sort{{Column: 1}}},
		"top of two":        {Groups: []Group{{Field: "branch"}, {Field: "kind"}}, Columns: one, Top: 5},
		"date":              {Columns: one, Date: "branch"},
	} {
		tpl.Name, tpl.Source = "x", "sales"
		var p Problem
		if err := a.Save(ctx, "shop", &tpl); !errors.As(err, &p) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTemplatesBelongToTheirOwner(t *testing.T) {
	a := start(t)
	tpl := a.save(Template{Columns: []Column{{Field: "amount", Total: Sum}}})
	if _, err := a.Template(ctx, "other", tpl.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := a.Start(ctx, "other", Request{Template: tpl.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	run, _ := a.result(tpl.ID, Period{}, nil)
	if _, err := a.Run(ctx, "other", run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	old := tpl
	if err := a.Save(ctx, "shop", &tpl); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(ctx, "shop", &old); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	ready, _ := a.Template(ctx, "shop", "ready-by-branch")
	if err := a.Save(ctx, "shop", &ready); err == nil {
		t.Fatal("a ready-made report was changed")
	}
	if err := a.Delete(ctx, "other", tpl.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "shop", tpl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(ctx, "shop", run.ID); err != nil { // its results stay
		t.Fatal(err)
	}
	if v, err := a.Values(ctx, "shop", "sales", "branch", "AN"); err != nil || fmt.Sprint(v) != "[Kandy]" {
		t.Fatal(v, err)
	}
}

func TestQueueIsFairAndLimited(t *testing.T) {
	a := start(t, func(o *Options) {
		o.Limits = func(context.Context, string) Limits { return Limits{Waiting: 2, PerHour: 3} }
	})
	go1 := func(owner, from string) (Run, error) {
		a.now = a.now.Add(time.Second)
		return a.Start(ctx, owner, Request{Template: "ready-by-branch", Period: Period{Preset: Custom, From: from, To: "2026-12-31"}})
	}
	r1, err1 := go1("busy", "2026-12-01")
	r2, err2 := go1("busy", "2026-12-02")
	if err1 != nil || err2 != nil || r2.Ahead != 1 {
		t.Fatal(err1, err2, r2.Ahead)
	}
	if again, err := go1("busy", "2026-12-02"); err != nil || again.ID != r2.ID {
		t.Fatal("made twice", again.ID, err)
	}
	var busy *Busy
	if _, err := go1("busy", "2026-12-03"); !errors.As(err, &busy) {
		t.Fatal(err)
	}
	r3, err := go1("quiet", "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	status := func(owner, id string) Status {
		run, err := a.Run(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		return run.Status
	}
	a.now = a.now.Add(time.Second)
	_, _ = a.Next(ctx)
	_, _ = a.Next(ctx) // quiet came later, but busy just had its turn
	if status("busy", r1.ID) != Done || status("quiet", r3.ID) != Done || status("busy", r2.ID) != Queued {
		t.Fatal(status("busy", r1.ID), status("quiet", r3.ID), status("busy", r2.ID))
	}
	_, _ = a.Next(ctx)
	if _, err := go1("busy", "2026-12-04"); err != nil {
		t.Fatal(err)
	}
	if _, err := go1("busy", "2026-12-05"); !errors.As(err, &busy) || busy.RetryAfter == 0 {
		t.Fatal("more than 3 in an hour", err)
	}
}

func TestInterruptedCancelledAndSlow(t *testing.T) {
	var during func(ctx context.Context) error
	done := []Status{}
	var a *app
	a = start(t, func(o *Options) {
		o.Timeout = 300 * time.Millisecond
		o.Done = func(_ context.Context, r Run) { done = append(done, r.Status) }
		o.Read = func(ctx context.Context, owner string, fn func(context.Context, Queryer) error) error {
			if during != nil {
				if err := during(ctx); err != nil {
					return err
				}
			}
			return fn(ctx, a.o.DB)
		}
	})
	queue := func() Run {
		ratelimit.SetStore(ratelimit.NewMemoryStore())
		r, err := a.Start(ctx, "shop", Request{Template: "ready-by-branch"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	now := func(r Run) Run {
		r, err := a.Run(ctx, "shop", r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// the server stops in the middle: the report is made again
	r := queue()
	stopping, stop := context.WithCancel(ctx)
	during = func(c context.Context) error { stop(); return c.Err() }
	_, _ = a.Next(stopping)
	if s := now(r); s.Status != Queued || s.Tries != 0 {
		t.Fatal(s.Status, s.Tries)
	}
	// the server dies: another one notices
	if _, err := a.exec(ctx, `UPDATE %sreport_runs SET status = 'running', tries = 1, beat_at = ?`, a.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if did, _ := a.Next(ctx); did {
		t.Fatal("taken while it was being made")
	}
	during = nil
	a.now = a.now.Add(2 * time.Minute)
	if did, err := a.Next(ctx); !did || err != nil || now(r).Status != Done {
		t.Fatal(did, err, now(r).Status)
	}
	// too slow
	r = queue()
	during = func(c context.Context) error { <-c.Done(); return c.Err() }
	_, _ = a.Next(ctx)
	if s := now(r); s.Status != Failed || !strings.Contains(s.Error, "too long") {
		t.Fatal(s.Status, s.Error)
	}
	// an error of the database isn't shown to the user
	r = queue()
	during = func(context.Context) error { return errors.New("pq: secret table") }
	_, _ = a.Next(ctx)
	if s := now(r); s.Status != Failed || strings.Contains(s.Error, "secret") {
		t.Fatal(s.Error)
	}
	// cancelled while it is made
	r = queue()
	during = func(c context.Context) error { return a.Remove(ctx, "shop", r.ID) }
	_, _ = a.Next(ctx)
	if now(r).Status != Cancelled {
		t.Fatal(now(r).Status)
	}
	if got := fmt.Sprint(done); got != "[done failed failed]" {
		t.Fatal(got)
	}
	// and old results go
	a.now = a.now.Add(31 * 24 * time.Hour)
	if err := a.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var n, pages int
	_ = a.o.DB.QueryRow("SELECT COUNT(*) FROM report_runs").Scan(&n)
	_ = a.o.DB.QueryRow("SELECT COUNT(*) FROM report_pages").Scan(&pages)
	if n != 0 || pages != 0 {
		t.Fatal(n, pages)
	}
}

func TestWorkMakesWhatIsQueued(t *testing.T) {
	a := start(t, func(o *Options) { o.KeepRuns = 1 })
	c, stop := context.WithCancel(ctx)
	over := make(chan struct{})
	go func() { a.Work(c); close(over) }()
	r, err := a.Start(ctx, "shop", Request{Template: "ready-by-branch"})
	for i := 0; err == nil && !r.Status.Over() && i < 200; i++ {
		time.Sleep(20 * time.Millisecond)
		r, err = a.Run(ctx, "shop", r.ID)
	}
	stop()
	<-over
	if err != nil || r.Status != Done {
		t.Fatal(r.Status, err)
	}
	a.now = a.now.Add(time.Hour)
	r2, _ := a.result("ready-by-branch", Period{}, nil)
	if err := a.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := a.Runs(ctx, "shop", ""); len(list) != 1 || list[0].ID != r2.ID {
		t.Fatal(len(list))
	}
}

func TestSQLStaysOnTheServer(t *testing.T) {
	a := start(t)
	b, _ := json.Marshal(a.Sources())
	if strings.Contains(string(b), "JOIN") || strings.Contains(string(b), "s.amount") || strings.Contains(string(b), "SELECT") {
		t.Fatal(string(b))
	}
}
