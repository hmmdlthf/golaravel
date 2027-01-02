package reporting

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Status of a Run.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Done      Status = "done"
	Failed    Status = "failed"
	Cancelled Status = "cancelled"
)

// Over reports whether nothing will happen to the run any more.
func (s Status) Over() bool { return s == Done || s == Failed || s == Cancelled }

// Run is a report being made, or made.
type Run struct {
	ID       string `json:"id"`
	Owner    string `json:"-"`
	Template string `json:"template"` // its id
	// Made is the template as it was when the report was started.
	Made    Template `json:"made"`
	Period  Period   `json:"period"`
	Answers Answers  `json:"answers,omitempty"`
	From    string   `json:"from,omitempty"` // first and last day
	To      string   `json:"to,omitempty"`
	By      string   `json:"by,omitempty"`
	ByName  string   `json:"by_name,omitempty"`

	Status   Status    `json:"status"`
	Error    string    `json:"error,omitempty"` // in words for the user
	Created  time.Time `json:"created"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	Expires  time.Time `json:"expires,omitzero"`
	Tries    int       `json:"-"`

	Columns []ResultColumn `json:"columns,omitempty"`
	Total   []any          `json:"total,omitempty"`
	// Rows is how many lines the result has, Count how many rows of the
	// source they are made of.
	Rows  int `json:"rows"`
	Count int `json:"count"`
	// Cropped: there were more rows than a report may have. The totals are
	// still over all of them.
	Cropped bool `json:"cropped,omitempty"`
	// Ahead is how many runs are before this one in the queue.
	Ahead int `json:"ahead,omitempty"`
}

// PageRows is how many lines a page of a result has.
const PageRows = 100

// Pages is how many pages the result has.
func (r *Run) Pages() int { return (r.Rows + PageRows - 1) / PageRows }

var (
	// ErrNotFound is returned when there is no such template or run.
	ErrNotFound = errors.New("reporting: not found")
	// ErrChanged is returned by Save when someone else saved first.
	ErrChanged = Problem("Someone else changed this report. Open it again, then make your change.")
)

// Busy is returned by Start when the owner asked for too much.
type Busy struct {
	Text       string
	RetryAfter time.Duration // 0: when a run is finished
}

func (b *Busy) Error() string { return b.Text }

// Limits are what one owner may ask for. 0 takes the usual; below 0 is no
// limit.
type Limits struct {
	PerHour int // reports started in an hour (30)
	PerDay  int // and in a day (150)
	Waiting int // in the queue or being made at one time (5)
}

// Options of Reports. DB, Dialect and Sources are required.
type Options struct {
	// DB keeps the templates, the queue and the results.
	DB      *sql.DB
	Dialect database.Dialect
	// Prefix of the three tables: <prefix>report_templates, <prefix>report_runs
	// and <prefix>report_pages.
	Prefix string

	Sources []Source
	// Ready are the app's own templates, with an ID and Ready set by New.
	// Users run or copy them, and can't change them.
	Ready []Template

	// Read gives the connection an owner's rows are read on, such as a
	// transaction that only sees that tenant. Nil: DB.
	Read func(ctx context.Context, owner string, fn func(ctx context.Context, db Queryer) error) error
	// Zone is the owner's time zone, which says what today is. Nil: UTC.
	Zone func(ctx context.Context, owner string) *time.Location
	// WeekStart is the first day of a week in periods. Weeks a report is
	// grouped by always start on Monday.
	WeekStart time.Weekday
	// Limits of an owner. Nil: the usual ones.
	Limits func(ctx context.Context, owner string) Limits

	// Workers is how many reports are made at a time in this process (2),
	// PerOwner how many of them for one owner (1).
	Workers, PerOwner int
	// Timeout is how long one report may take (2 minutes), MaxRows how many
	// lines it may read (20,000).
	Timeout time.Duration
	MaxRows int
	// Keep is how long a result is kept (30 days), KeepRuns how many of them
	// for one owner (200).
	Keep     time.Duration
	KeepRuns int

	// Done is told when a run is done or failed, such as to notify who
	// asked for it.
	Done func(ctx context.Context, r Run)
	Now  func() time.Time
}

// Reports are the templates, the queue and the results of all owners.
type Reports struct {
	o         Options
	templates *records.SQLStore
	wake      chan struct{}

	mu     sync.Mutex
	making map[string]context.CancelFunc
}

const (
	kindTemplate = "template"
	maxTemplates = 300
	readyPrefix  = "ready-"
	beatEvery    = 15 * time.Second
	deadAfter    = 75 * time.Second
	maxTries     = 2
)

// New checks the options, the sources and the ready-made templates.
func New(o Options) (*Reports, error) {
	if o.DB == nil || o.Dialect == "" || len(o.Sources) == 0 {
		return nil, errors.New("reporting: Options.DB, Dialect and Sources are required")
	}
	o.Workers, o.PerOwner = cmp.Or(o.Workers, 2), cmp.Or(o.PerOwner, 1)
	o.Timeout, o.MaxRows = cmp.Or(o.Timeout, 2*time.Minute), cmp.Or(o.MaxRows, 20_000)
	o.Keep, o.KeepRuns = cmp.Or(o.Keep, 30*24*time.Hour), cmp.Or(o.KeepRuns, 200)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Read == nil {
		db := o.DB
		o.Read = func(ctx context.Context, _ string, fn func(context.Context, Queryer) error) error { return fn(ctx, db) }
	}
	if !database.ValidIdentifier(o.Prefix + "report_templates") {
		return nil, fmt.Errorf("reporting: invalid prefix %q", o.Prefix)
	}
	st, err := records.NewSQLStore(o.DB, o.Dialect, o.Prefix+"report_templates")
	if err != nil {
		return nil, err
	}
	r := &Reports{o: o, templates: st, wake: make(chan struct{}, 1), making: map[string]context.CancelFunc{}}
	seen := map[string]bool{}
	for i := range o.Sources {
		s := &o.Sources[i]
		if s.Key == "" || s.From == "" || s.Rows == "" || seen[s.Key] {
			return nil, fmt.Errorf("reporting: source %q needs a key of its own, From and Rows", s.Key)
		}
		seen[s.Key] = true
		keys := map[string]bool{RowCount: true}
		for _, f := range s.Fields {
			if f.Key == "" || f.Label == "" || f.SQL == "" || keys[f.Key] || len(Ops(f.Type)) == 0 || f.Type == "" {
				return nil, fmt.Errorf("reporting: field %q of %s needs a key of its own, Label, Type and SQL", f.Key, s.Key)
			}
			keys[f.Key] = true
		}
		for _, d := range s.Dates {
			if f, ok := s.Field(d); !ok || !f.Type.dated() {
				return nil, fmt.Errorf("reporting: %q of %s is not a date", d, s.Key)
			}
		}
	}
	r.o.Ready = slices.Clone(o.Ready)
	for i := range r.o.Ready {
		t := &r.o.Ready[i]
		s, ok := r.Source(t.Source)
		if !ok {
			return nil, fmt.Errorf("reporting: ready-made %q is about %q, which isn't there", t.Name, t.Source)
		}
		if t.ID == "" || seen[readyPrefix+t.ID] {
			return nil, fmt.Errorf("reporting: ready-made %q needs an ID of its own", t.Name)
		}
		seen[readyPrefix+t.ID] = true
		t.ID, t.Ready = readyPrefix+t.ID, true
		if err := Check(s, t); err != nil {
			return nil, fmt.Errorf("reporting: ready-made %q: %w", t.Name, err)
		}
	}
	return r, nil
}

// Migrate creates the tables if they do not exist.
func (r *Reports) Migrate(ctx context.Context) error {
	if err := r.templates.Migrate(ctx); err != nil {
		return err
	}
	for _, q := range r.schema() {
		if _, err := r.o.DB.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reports) schema() []string {
	k := r.o.Dialect.KeyType()
	p := r.o.Prefix
	index := "CREATE INDEX IF NOT EXISTS"
	if r.o.Dialect == database.MySQL {
		index = "CREATE INDEX"
	}
	return []string{
		// times are in milliseconds
		`CREATE TABLE IF NOT EXISTS ` + p + `report_runs (id ` + k + ` PRIMARY KEY, owner ` + k + ` NOT NULL, template ` + k + ` NOT NULL,
		status VARCHAR(20) NOT NULL, tries INTEGER NOT NULL, created_at BIGINT NOT NULL, started_at BIGINT NOT NULL,
		beat_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, body TEXT NOT NULL)`,
		index + ` ` + p + `report_runs_owner ON ` + p + `report_runs (owner, created_at)`,
		index + ` ` + p + `report_runs_status ON ` + p + `report_runs (status, created_at)`,
		index + ` ` + p + `report_runs_expires ON ` + p + `report_runs (expires_at)`,
		`CREATE TABLE IF NOT EXISTS ` + p + `report_pages (run ` + k + ` NOT NULL, page INTEGER NOT NULL, body ` + r.o.Dialect.BlobType() + ` NOT NULL,
		PRIMARY KEY (run, page))`,
	}
}

// ------------------------------------------------------------------ templates

// Sources are what reports can be about.
func (r *Reports) Sources() []Source { return r.o.Sources }

// Source finds a source by its key.
func (r *Reports) Source(key string) (*Source, bool) {
	i := slices.IndexFunc(r.o.Sources, func(s Source) bool { return s.Key == key })
	if i < 0 {
		return nil, false
	}
	return &r.o.Sources[i], true
}

// Ready are the app's own templates.
func (r *Reports) Ready() []Template { return r.o.Ready }

// Templates are those the owner's people made, by name.
func (r *Reports) Templates(ctx context.Context, owner string) ([]Template, error) {
	list, err := r.templates.List(ctx, owner, kindTemplate)
	if err != nil {
		return nil, err
	}
	out := make([]Template, 0, len(list))
	for _, rec := range list {
		t, err := template(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Template) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func template(rec records.Record) (Template, error) {
	var t Template
	err := json.Unmarshal(rec.Body, &t)
	t.ID, t.Version, t.Ready = rec.ID, rec.Version, false
	return t, err
}

// Template finds a ready-made template or one of the owner's.
func (r *Reports) Template(ctx context.Context, owner, id string) (Template, error) {
	if strings.HasPrefix(id, readyPrefix) {
		if i := slices.IndexFunc(r.o.Ready, func(t Template) bool { return t.ID == id }); i >= 0 {
			return r.o.Ready[i], nil
		}
		return Template{}, ErrNotFound
	}
	rec, err := r.templates.Get(ctx, owner, kindTemplate, id)
	if errors.Is(err, records.ErrNotFound) {
		return Template{}, ErrNotFound
	}
	if err != nil {
		return Template{}, err
	}
	return template(rec)
}

// Save keeps a template, a new one when it has no ID. Version is the one
// that was read.
func (r *Reports) Save(ctx context.Context, owner string, t *Template) error {
	s, ok := r.Source(t.Source)
	if !ok {
		return Problem("Choose what the report is about.")
	}
	if strings.HasPrefix(t.ID, readyPrefix) {
		return Problem("Ready-made reports can't be changed. Copy it first.")
	}
	if err := Check(s, t); err != nil {
		return err
	}
	if t.ID == "" {
		all, err := r.templates.List(ctx, owner, kindTemplate)
		if err != nil {
			return err
		}
		if len(all) >= maxTemplates {
			return Problem("There are too many reports. Delete some you don't use.")
		}
		t.ID, t.Version = newID(), 0
	} else if t.Version == 0 {
		return ErrChanged
	}
	t.Ready, t.UpdatedAt = false, r.o.Now().UTC().Truncate(time.Second)
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	err = r.templates.Put(ctx, records.Record{Owner: owner, Kind: kindTemplate, ID: t.ID, Version: t.Version, Body: body})
	if errors.Is(err, records.ErrConflict) {
		return ErrChanged
	}
	t.Version++
	return err
}

// Delete removes a template. Its results stay until they expire.
func (r *Reports) Delete(ctx context.Context, owner, id string) error {
	rec, err := r.templates.Get(ctx, owner, kindTemplate, id)
	if errors.Is(err, records.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return r.templates.Delete(ctx, rec)
}

// Values are what a filter on a field can be, those with search in them
// first 50. Nil when the field has no list.
func (r *Reports) Values(ctx context.Context, owner, source, field, search string) ([]string, error) {
	s, ok := r.Source(source)
	if !ok {
		return nil, ErrNotFound
	}
	f, ok := s.Field(field)
	if !ok {
		return nil, ErrNotFound
	}
	if f.Values == "" {
		return nil, nil
	}
	q := &query{d: r.o.Dialect}
	sql := "SELECT DISTINCT v FROM (" + f.Values + ") x WHERE v IS NOT NULL"
	if search = strings.ToLower(strings.TrimSpace(search)); search != "" {
		sql += " AND LOWER(" + q.asText("v") + ") LIKE " + q.arg("%"+likeEscaper.Replace(search)+"%") + " ESCAPE '!'"
	}
	out := []string{}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := r.o.Read(ctx, owner, func(ctx context.Context, db Queryer) error {
		rows, err := db.QueryContext(ctx, sql+" ORDER BY v LIMIT 50", q.args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

// ------------------------------------------------------------------ queue

// Request asks for a report.
type Request struct {
	Template string // its id
	// Period of the report; zero takes the template's.
	Period  Period
	Answers Answers
	By      string // who asks: an id
	ByName  string
}

func (r *Reports) today(ctx context.Context, owner string) time.Time {
	loc := time.UTC
	if r.o.Zone != nil {
		if z := r.o.Zone(ctx, owner); z != nil {
			loc = z
		}
	}
	return r.o.Now().In(loc)
}

// Start puts a report in the queue. The same report that is still waiting
// or being made is given back instead of made twice. Errors for the user are
// a Problem or a *Busy.
func (r *Reports) Start(ctx context.Context, owner string, req Request) (Run, error) {
	t, err := r.Template(ctx, owner, req.Template)
	if err != nil {
		return Run{}, err
	}
	s, ok := r.Source(t.Source)
	if !ok {
		return Run{}, Problem("What this report is about isn't there any more.")
	}
	if err := Check(s, &t); err != nil { // the source may have changed
		return Run{}, err
	}
	run := Run{ID: newID(), Owner: owner, Template: t.ID, Made: t, Answers: req.Answers, By: req.By, ByName: req.ByName,
		Status: Queued, Created: r.o.Now().UTC()}
	if t.Date != "" {
		run.Period = req.Period
		if run.Period.Preset == "" {
			run.Period = t.Period
		}
		if run.From, run.To, err = run.Period.Days(r.today(ctx, owner), r.o.WeekStart); err != nil {
			return Run{}, err
		}
	}
	if _, err := answered(s, t, req.Answers); err != nil {
		return Run{}, err
	}
	for i := range run.Answers {
		if i < 0 || i >= len(t.Filters) || !t.Filters[i].Ask {
			delete(run.Answers, i)
		}
	}

	active, err := r.runs(ctx, "owner = ? AND status IN ('queued', 'running') ORDER BY created_at", owner)
	if err != nil {
		return Run{}, err
	}
	for _, a := range active {
		if a.Template == run.Template && a.Made.Version == run.Made.Version && a.From == run.From && a.To == run.To &&
			(len(a.Answers) == 0 && len(run.Answers) == 0 || reflect.DeepEqual(a.Answers, run.Answers)) {
			return r.ahead(ctx, a)
		}
	}
	var lim Limits
	if r.o.Limits != nil {
		lim = r.o.Limits(ctx, owner)
	}
	if w := cmp.Or(lim.Waiting, 5); w > 0 && len(active) >= w {
		return Run{}, &Busy{Text: fmt.Sprintf("%d reports are being made already. Wait until one is ready.", len(active))}
	}
	for _, l := range []struct {
		max    int
		window time.Duration
		name   string
	}{{cmp.Or(lim.PerHour, 30), time.Hour, "an hour"}, {cmp.Or(lim.PerDay, 150), 24 * time.Hour, "a day"}} {
		if l.max < 0 {
			continue
		}
		res, err := ratelimit.Hit("reporting:"+r.o.Prefix+l.window.String()+":"+owner, l.max, l.window)
		if err != nil { // the report matters more than the count
			slog.Warn("reporting: rate limit", "error", err)
		} else if !res.Allowed {
			return Run{}, &Busy{RetryAfter: res.RetryAfter,
				Text: fmt.Sprintf("You can make %d reports in %s. Try again in %s, or open one that is ready.", l.max, l.name, inWords(res.RetryAfter))}
		}
	}
	body, err := json.Marshal(run)
	if err != nil {
		return Run{}, err
	}
	if _, err := r.exec(ctx, `INSERT INTO %sreport_runs (id, owner, template, status, tries, created_at, started_at, beat_at, expires_at, body)
		VALUES (?, ?, ?, 'queued', 0, ?, 0, 0, ?, ?)`, run.ID, owner, run.Template, run.Created.UnixMilli(),
		run.Created.Add(r.o.Keep).UnixMilli(), string(body)); err != nil {
		return Run{}, err
	}
	r.nudge()
	return r.ahead(ctx, run)
}

func inWords(d time.Duration) string {
	m := int((d + time.Minute - 1) / time.Minute)
	switch {
	case m <= 1:
		return "a minute"
	case m < 90:
		return fmt.Sprintf("%d minutes", m)
	}
	return fmt.Sprintf("%d hours", (m+30)/60)
}

func (r *Reports) nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Reports) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := r.o.DB.ExecContext(ctx, r.q(query), args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *Reports) q(query string) string {
	return r.o.Dialect.Rebind(strings.ReplaceAll(query, "%s", r.o.Prefix))
}

// runs reads the runs that fit a condition.
func (r *Reports) runs(ctx context.Context, where string, args ...any) ([]Run, error) {
	rows, err := r.o.DB.QueryContext(ctx, r.q(`SELECT owner, status, tries, started_at, body FROM %sreport_runs WHERE `+where), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Run{}
	for rows.Next() {
		var run Run
		var owner, status string
		var tries int
		var started int64
		var body []byte
		if err := rows.Scan(&owner, &status, &tries, &started, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &run); err != nil {
			return nil, err
		}
		run.Owner, run.Status, run.Tries = owner, Status(status), tries
		if started > 0 {
			run.Started = time.UnixMilli(started).UTC()
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (r *Reports) ahead(ctx context.Context, run Run) (Run, error) {
	if run.Status != Queued {
		return run, nil
	}
	err := r.o.DB.QueryRowContext(ctx, r.q(`SELECT COUNT(*) FROM %sreport_runs WHERE status = 'queued' AND created_at < ?`),
		run.Created.UnixMilli()).Scan(&run.Ahead)
	return run, err
}

// Runs are an owner's newest runs, 100 at most, of one template or ("") all.
func (r *Reports) Runs(ctx context.Context, owner, template string) ([]Run, error) {
	now := r.o.Now().UnixMilli()
	if template != "" {
		return r.runs(ctx, "owner = ? AND template = ? AND expires_at > ? ORDER BY created_at DESC LIMIT 100", owner, template, now)
	}
	return r.runs(ctx, "owner = ? AND expires_at > ? ORDER BY created_at DESC LIMIT 100", owner, now)
}

// Run is one run of an owner.
func (r *Reports) Run(ctx context.Context, owner, id string) (Run, error) {
	list, err := r.runs(ctx, "id = ? AND owner = ? AND expires_at > ?", id, owner, r.o.Now().UnixMilli())
	if err != nil {
		return Run{}, err
	}
	if len(list) == 0 {
		return Run{}, ErrNotFound
	}
	return r.ahead(ctx, list[0])
}

// Page reads lines of a made report, page 1 being the first PageRows.
func (r *Reports) Page(ctx context.Context, run Run, page int) ([]Row, error) {
	if run.Status != Done || page < 1 || page > run.Pages() {
		return []Row{}, nil
	}
	var packed []byte
	err := r.o.DB.QueryRowContext(ctx, r.q(`SELECT body FROM %sreport_pages WHERE run = ? AND page = ?`), run.ID, page).Scan(&packed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		return nil, err
	}
	var out []Row
	return out, json.Unmarshal(raw, &out)
}

// Remove cancels a run that isn't over, and deletes one that is.
func (r *Reports) Remove(ctx context.Context, owner, id string) error {
	run, err := r.Run(ctx, owner, id)
	if err != nil {
		return err
	}
	if !run.Status.Over() {
		if _, err := r.exec(ctx, `UPDATE %sreport_runs SET status = 'cancelled' WHERE id = ? AND status IN ('queued', 'running')`, id); err != nil {
			return err
		}
		r.mu.Lock()
		if stop := r.making[id]; stop != nil {
			stop()
		}
		r.mu.Unlock()
		return nil
	}
	return r.drop(ctx, id)
}

func (r *Reports) drop(ctx context.Context, id string) error {
	if _, err := r.exec(ctx, `DELETE FROM %sreport_pages WHERE run = ?`, id); err != nil {
		return err
	}
	_, err := r.exec(ctx, `DELETE FROM %sreport_runs WHERE id = ?`, id)
	return err
}

// ------------------------------------------------------------------ making

// Work makes the reports in the queue until ctx ends. Run it once in each
// process; several processes share the queue.
func (r *Reports) Work(ctx context.Context) {
	var wg sync.WaitGroup
	for range r.o.Workers {
		wg.Go(func() {
			for ctx.Err() == nil {
				if did, err := r.Next(ctx); err != nil && ctx.Err() == nil {
					slog.Error("reporting: queue", "error", err)
				} else if did {
					r.nudge() // there may be more, for the others too
					continue
				}
				select {
				case <-ctx.Done():
				case <-r.wake:
				case <-time.After(5 * time.Second):
				}
			}
		})
	}
	wg.Go(func() {
		for {
			if err := r.Prune(ctx); err != nil && ctx.Err() == nil {
				slog.Error("reporting: old results", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Hour):
			}
		}
	})
	wg.Wait()
}

// Next makes one report of the queue, and says whether there was one. Work
// calls it; tests can too.
func (r *Reports) Next(ctx context.Context) (bool, error) {
	if err := r.revive(ctx); err != nil {
		return false, err
	}
	// the owner that waited longest for a turn goes first
	rows, err := r.runs(ctx, `status = 'queued'
		AND (SELECT COUNT(*) FROM %sreport_runs x WHERE x.owner = %sreport_runs.owner AND x.status = 'running') < ?
		ORDER BY (SELECT MAX(y.started_at) FROM %sreport_runs y WHERE y.owner = %sreport_runs.owner), created_at LIMIT 5`, r.o.PerOwner)
	if err != nil {
		return false, err
	}
	for _, run := range rows {
		now := r.o.Now()
		n, err := r.exec(ctx, `UPDATE %sreport_runs SET status = 'running', tries = tries + 1, started_at = ?, beat_at = ?
			WHERE id = ? AND status = 'queued'`, now.UnixMilli(), now.UnixMilli(), run.ID)
		if err != nil {
			return false, err
		}
		if n == 1 {
			run.Tries++
			run.Started = now.UTC()
			return true, r.do(ctx, run)
		}
	}
	return false, nil
}

// revive puts back what a process that stopped was making.
func (r *Reports) revive(ctx context.Context) error {
	dead := r.o.Now().Add(-deadAfter).UnixMilli()
	list, err := r.runs(ctx, "status = 'running' AND beat_at < ?", dead)
	if err != nil {
		return err
	}
	for _, run := range list {
		if run.Tries < maxTries {
			if _, err := r.exec(ctx, `UPDATE %sreport_runs SET status = 'queued' WHERE id = ? AND status = 'running' AND beat_at < ?`, run.ID, dead); err != nil {
				return err
			}
			continue
		}
		if err := r.finish(ctx, run, Problem("The report was interrupted. Run it again.")); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reports) do(parent context.Context, run Run) error {
	ctx, cancel := context.WithTimeout(parent, r.o.Timeout)
	defer cancel()
	r.mu.Lock()
	r.making[run.ID] = cancel
	r.mu.Unlock()
	beat := make(chan struct{})
	go func() {
		defer close(beat)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(beatEvery):
				n, err := r.exec(ctx, `UPDATE %sreport_runs SET beat_at = ? WHERE id = ? AND status = 'running'`, r.o.Now().UnixMilli(), run.ID)
				if err == nil && n == 0 { // cancelled in another process
					cancel()
				}
			}
		}
	}()
	err := r.fill(ctx, &run)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	<-beat
	r.mu.Lock()
	delete(r.making, run.ID)
	r.mu.Unlock()

	after := context.WithoutCancel(parent)
	if err != nil && parent.Err() != nil { // shutting down: someone else makes it
		_, e := r.exec(after, `UPDATE %sreport_runs SET status = 'queued', tries = tries - 1 WHERE id = ? AND status = 'running'`, run.ID)
		return e
	}
	if err != nil && timedOut {
		err = Problem("The report took too long. Choose a shorter period, or add a filter.")
	}
	return r.finish(after, run, err)
}

func (r *Reports) fill(ctx context.Context, run *Run) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("reporting: %v", p)
		}
	}()
	s, ok := r.Source(run.Made.Source)
	if !ok {
		return Problem("What this report is about isn't there any more.")
	}
	t, err := answered(s, run.Made, run.Answers)
	if err != nil {
		return err
	}
	q, err := newQuery(r.o.Dialect, s, t, run.From, run.To, r.today(ctx, run.Owner), r.o.MaxRows)
	if err != nil {
		return err
	}
	if _, err := r.exec(ctx, `DELETE FROM %sreport_pages WHERE run = ?`, run.ID); err != nil {
		return err
	}
	var page []Row
	n := 0
	flush := func() error {
		if len(page) == 0 {
			return nil
		}
		n++
		raw, err := json.Marshal(page)
		if err != nil {
			return err
		}
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		if _, err := z.Write(raw); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		page = page[:0]
		_, err = r.exec(ctx, `INSERT INTO %sreport_pages (run, page, body) VALUES (?, ?, ?)`, run.ID, n, b.Bytes())
		return err
	}
	var lines []Row // written after reading: both may need the same connection
	var res result
	if err := r.o.Read(ctx, run.Owner, func(ctx context.Context, db Queryer) error {
		res, err = q.make(ctx, db, func(row Row) error { lines = append(lines, row); return nil })
		return err
	}); err != nil {
		return err
	}
	for _, l := range lines {
		if page = append(page, l); len(page) == PageRows {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	run.Columns, run.Total, run.Rows, run.Count, run.Cropped = q.header(), res.total, res.rows, res.count, res.cropped
	return nil
}

// finish writes how a run ended, unless it was cancelled meanwhile.
func (r *Reports) finish(ctx context.Context, run Run, failure error) error {
	now := r.o.Now().UTC()
	run.Status, run.Finished, run.Expires, run.Error = Done, now, now.Add(r.o.Keep), ""
	if failure != nil {
		run.Status = Failed
		var p Problem
		if errors.As(failure, &p) {
			run.Error = string(p)
		} else {
			run.Error = "The report couldn't be made. Try again later."
		}
	}
	body, err := json.Marshal(run)
	if err != nil {
		return err
	}
	n, err := r.exec(ctx, `UPDATE %sreport_runs SET status = ?, expires_at = ?, body = ? WHERE id = ? AND status = 'running'`,
		string(run.Status), run.Expires.UnixMilli(), string(body), run.ID)
	if err != nil {
		return err
	}
	if n == 0 || run.Status == Failed {
		if _, err := r.exec(ctx, `DELETE FROM %sreport_pages WHERE run = ?`, run.ID); err != nil {
			return err
		}
	}
	if n == 1 && run.Status == Failed {
		slog.Error("reporting: a report failed", "run", run.ID, "owner", run.Owner, "source", run.Made.Source, "error", failure)
	}
	if n == 1 && r.o.Done != nil {
		r.o.Done(ctx, run)
	}
	return nil
}

// Prune deletes the results that expired, and the oldest of owners that have
// too many. Work does it every hour.
func (r *Reports) Prune(ctx context.Context) error {
	ids := map[string]bool{}
	read := func(query string, args ...any) error {
		rows, err := r.o.DB.QueryContext(ctx, r.q(query), args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids[id] = true
		}
		return rows.Err()
	}
	if err := read(`SELECT id FROM %sreport_runs WHERE expires_at <= ? AND status <> 'running'`, r.o.Now().UnixMilli()); err != nil {
		return err
	}
	if err := read(`SELECT id FROM (SELECT id, status, ROW_NUMBER() OVER (PARTITION BY owner ORDER BY created_at DESC) AS n FROM %sreport_runs) x
		WHERE n > ? AND status NOT IN ('queued', 'running')`, r.o.KeepRuns); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		if err := r.drop(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func newID() string { return strings.ToLower(rand.Text()) }
