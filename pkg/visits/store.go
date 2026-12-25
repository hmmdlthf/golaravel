package visits

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// maxEvents is the most events kept of one visitor from the browser, so
// nobody can fill the database.
const maxEvents = 3000

// SQLStore keeps visits in SQL (SQLite, MySQL, Postgres). Tables:
// <prefix>visitors and <prefix>visit_events. Create them with Migrate, or with
// the app's own migration of the same shape. Times are Unix microseconds.
type SQLStore struct {
	db               *sql.DB
	d                database.Dialect
	visitorsT, evenT string
}

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: d, visitorsT: p + "visitors", evenT: p + "visit_events"}
	for _, n := range []string{s.visitorsT, s.evenT} {
		if !database.ValidIdentifier(n) {
			return nil, fmt.Errorf("visits: invalid table name %q", n)
		}
	}
	return s, nil
}

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	for _, q := range []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %[2]s PRIMARY KEY, first_at BIGINT NOT NULL, last_at BIGINT NOT NULL,
			source %[2]s NOT NULL, medium %[2]s NOT NULL, campaign %[2]s NOT NULL, landing %[2]s NOT NULL, device %[2]s NOT NULL,
			who_kind %[2]s NOT NULL, who_id %[2]s NOT NULL, who_name %[2]s NOT NULL, events BIGINT NOT NULL)`, s.visitorsT, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %[2]s PRIMARY KEY, visitor_id %[2]s NOT NULL, happened_at BIGINT NOT NULL,
			kind %[2]s NOT NULL, name %[2]s NOT NULL, value %[2]s NOT NULL, seconds BIGINT NOT NULL)`, s.evenT, k),
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	for _, i := range [][3]string{
		{s.visitorsT, "first", "first_at"}, {s.visitorsT, "last", "last_at"},
		{s.evenT, "visitor", "visitor_id, happened_at"}, {s.evenT, "value", "value"},
	} {
		name := i[0] + "_" + i[1] + "_idx"
		if s.d != database.MySQL {
			if _, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, i[0], i[2])); err != nil {
				return err
			}
			continue
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
			WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`, i[0], name).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", name, i[0], i[2])); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SQLStore) query(ctx context.Context, q string, args []any, scan func(*sql.Rows) error) error {
	rows, err := s.db.QueryContext(ctx, s.d.Rebind(q), args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *SQLStore) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.d.Rebind(q), args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// arrive creates the visitor on its first visit. A source found later
// replaces "direct".
func (s *SQLStore) arrive(ctx context.Context, v Visitor) error {
	n, err := s.exec(ctx, s.d.InsertIgnore(s.visitorsT, "id", "first_at", "last_at", "source", "medium", "campaign",
		"landing", "device", "who_kind", "who_id", "who_name", "events"),
		v.ID, v.FirstAt.UnixMicro(), v.FirstAt.UnixMicro(), v.Source, v.Medium, v.Campaign, v.Landing, v.Device, "", "", "", 0)
	if err != nil || n > 0 || v.Source == Direct {
		return err
	}
	_, err = s.exec(ctx, `UPDATE `+s.visitorsT+` SET source = ?, medium = ?, campaign = ? WHERE id = ? AND source = ?`,
		v.Source, v.Medium, v.Campaign, v.ID, Direct)
	return err
}

// add records events of a visitor there is; unknown ones are left out.
// limited holds the visitor to maxEvents.
func (s *SQLStore) add(ctx context.Context, id string, list []Event, limited bool) error {
	if len(list) == 0 {
		return nil
	}
	last := list[0].At
	for _, e := range list {
		if e.At.After(last) {
			last = e.At
		}
	}
	q, args := `UPDATE `+s.visitorsT+` SET events = events + ?, last_at = CASE WHEN last_at < ? THEN ? ELSE last_at END WHERE id = ?`,
		[]any{len(list), last.UnixMicro(), last.UnixMicro(), id}
	if limited {
		q, args = q+` AND events < ?`, append(args, maxEvents)
	}
	if n, err := s.exec(ctx, q, args...); err != nil || n == 0 {
		return err
	}
	vals := strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?, ?), ", len(list)), ", ")
	args = args[:0]
	for _, e := range list {
		args = append(args, rand.Text(), id, e.At.UnixMicro(), e.Kind, e.Name, e.Value, e.Seconds)
	}
	_, err := s.exec(ctx, `INSERT INTO `+s.evenT+` (id, visitor_id, happened_at, kind, name, value, seconds) VALUES `+vals, args...)
	return err
}

func (s *SQLStore) name(ctx context.Context, id string, w Who) error {
	_, err := s.exec(ctx, `UPDATE `+s.visitorsT+` SET who_kind = ?, who_id = ?, who_name = ? WHERE id = ?`, w.Kind, w.ID, w.Name, id)
	return err
}

func (s *SQLStore) whoVisitor(ctx context.Context, w Who) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, s.d.Rebind(`SELECT visitor_id FROM `+s.evenT+` WHERE value = ? AND kind = ? ORDER BY happened_at DESC LIMIT 1`),
		w.key(), Goal).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *SQLStore) forget(ctx context.Context, id string) error {
	if _, err := s.exec(ctx, `DELETE FROM `+s.evenT+` WHERE visitor_id = ?`, id); err != nil {
		return err
	}
	n, err := s.exec(ctx, `DELETE FROM `+s.visitorsT+` WHERE id = ?`, id)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (s *SQLStore) prune(ctx context.Context, before time.Time) error {
	if _, err := s.exec(ctx, `DELETE FROM `+s.evenT+` WHERE visitor_id IN (SELECT id FROM `+s.visitorsT+` WHERE last_at < ?)`, before.UnixMicro()); err != nil {
		return err
	}
	_, err := s.exec(ctx, `DELETE FROM `+s.visitorsT+` WHERE last_at < ?`, before.UnixMicro())
	return err
}

// likeEscaper escapes LIKE's wildcards, with ESCAPE '!'.
var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// reached is a subquery with the furthest step of each visitor that reached
// any: visitor_id, n.
func (s *SQLStore) reached(f *Funnel) (string, []any) {
	var b strings.Builder
	var args []any
	b.WriteString(`SELECT visitor_id, n FROM (SELECT visitor_id, MAX(CASE`)
	for i := len(f.Steps) - 1; i >= 0; i-- {
		b.WriteString(" WHEN ")
		for j, m := range f.Steps[i].Any {
			if j > 0 {
				b.WriteString(" OR ")
			}
			if p, ok := strings.CutSuffix(m.Name, "*"); ok {
				b.WriteString("(kind = ? AND name LIKE ? ESCAPE '!')")
				args = append(args, m.Kind, likeEscaper.Replace(p)+"%")
			} else {
				b.WriteString("(kind = ? AND name = ?)")
				args = append(args, m.Kind, m.Name)
			}
		}
		fmt.Fprintf(&b, " THEN %d", i+1)
	}
	b.WriteString(` ELSE 0 END) AS n FROM ` + s.evenT + ` GROUP BY visitor_id) r WHERE n > 0`)
	return b.String(), args
}

// where is a Query's conditions on the visitors v.
func where(q Query) (string, []any) {
	cond, args := "1 = 1", []any{}
	if !q.From.IsZero() {
		cond, args = cond+" AND v.first_at >= ?", append(args, q.From.UnixMicro())
	}
	if !q.To.IsZero() {
		cond, args = cond+" AND v.first_at < ?", append(args, q.To.UnixMicro())
	}
	if q.Source != "" {
		cond, args = cond+" AND v.source = ?", append(args, q.Source)
	}
	if q.Campaign != "" {
		cond, args = cond+" AND v.campaign = ?", append(args, q.Campaign)
	}
	return cond, args
}

type sourceGroup struct {
	source, medium, campaign string
	reached, count           int
}

func (s *SQLStore) sources(ctx context.Context, f *Funnel, q Query) ([]sourceGroup, error) {
	sub, args := s.reached(f)
	cond, more := where(q)
	var out []sourceGroup
	err := s.query(ctx, `SELECT v.source, v.medium, v.campaign, f.n, COUNT(*) FROM `+s.visitorsT+` v
		JOIN (`+sub+`) f ON f.visitor_id = v.id WHERE `+cond+` GROUP BY v.source, v.medium, v.campaign, f.n`, append(args, more...),
		func(r *sql.Rows) error {
			var g sourceGroup
			err := r.Scan(&g.source, &g.medium, &g.campaign, &g.reached, &g.count)
			out = append(out, g)
			return err
		})
	return out, err
}

func sortSources(list []SourceCount) {
	slices.SortFunc(list, func(a, b SourceCount) int {
		return cmp.Or(cmp.Compare(b.Reached[0], a.Reached[0]), strings.Compare(a.Source, b.Source),
			strings.Compare(a.Campaign, b.Campaign), strings.Compare(a.Medium, b.Medium))
	})
}

func (s *SQLStore) pages(ctx context.Context, q Query) ([]PageCount, error) {
	cond, args := where(q)
	at := map[string]*PageCount{}
	page := func(path string) *PageCount {
		if at[path] == nil {
			at[path] = &PageCount{Path: path}
		}
		return at[path]
	}
	if err := s.query(ctx, `SELECT e.name, e.kind, COUNT(DISTINCT e.visitor_id), COUNT(*), SUM(e.seconds) FROM `+s.evenT+` e
		JOIN `+s.visitorsT+` v ON v.id = e.visitor_id WHERE e.kind IN ('`+Page+`', '`+Leave+`') AND `+cond+` GROUP BY e.name, e.kind`, args,
		func(r *sql.Rows) error {
			var name, kind string
			var people, n, secs int
			if err := r.Scan(&name, &kind, &people, &n, &secs); err != nil {
				return err
			}
			if kind == Page {
				page(name).Visitors, page(name).Views = people, n
			} else {
				page(name).Seconds = secs
			}
			return nil
		}); err != nil {
		return nil, err
	}
	if err := s.query(ctx, `SELECT e.name, COUNT(DISTINCT e.visitor_id) FROM `+s.evenT+` e
		JOIN (SELECT visitor_id, MAX(happened_at) AS last FROM `+s.evenT+` WHERE kind = '`+Page+`' GROUP BY visitor_id) l
			ON l.visitor_id = e.visitor_id AND l.last = e.happened_at
		JOIN `+s.visitorsT+` v ON v.id = e.visitor_id WHERE e.kind = '`+Page+`' AND `+cond+` GROUP BY e.name`, args,
		func(r *sql.Rows) error {
			var name string
			var n int
			err := r.Scan(&name, &n)
			page(name).Last = n
			return err
		}); err != nil {
		return nil, err
	}
	out := make([]PageCount, 0, len(at))
	for _, p := range at {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b PageCount) int {
		return cmp.Or(cmp.Compare(b.Visitors, a.Visitors), strings.Compare(a.Path, b.Path))
	})
	return out, nil
}

const visitorCols = `v.id, v.first_at, v.last_at, v.source, v.medium, v.campaign, v.landing, v.device, v.who_kind, v.who_id, v.who_name`

func scanVisitor(r interface{ Scan(...any) error }) (Visitor, error) {
	var v Visitor
	var first, last int64
	err := r.Scan(&v.ID, &first, &last, &v.Source, &v.Medium, &v.Campaign, &v.Landing, &v.Device, &v.Who.Kind, &v.Who.ID, &v.Who.Name, &v.Reached)
	v.FirstAt, v.LastAt = time.UnixMicro(first), time.UnixMicro(last)
	return v, err
}

func (s *SQLStore) visitors(ctx context.Context, f *Funnel, q VisitorQuery) ([]Visitor, int, error) {
	from, n, args := s.visitorsT+" v", "0", []any{}
	if f != nil {
		sub, a := s.reached(f)
		from, n, args = from+` JOIN (`+sub+`) f ON f.visitor_id = v.id`, "f.n", a
	}
	cond, more := where(q.Query)
	args = append(args, more...)
	if f != nil && q.StoppedAt != "" {
		cond, args = cond+" AND f.n = ?", append(args, f.step(q.StoppedAt))
	}
	if q.Known {
		cond += " AND v.who_id <> ''"
	}
	if t := strings.ToLower(strings.TrimSpace(q.Search)); t != "" {
		like := "%" + likeEscaper.Replace(t) + "%"
		cond += " AND (LOWER(v.who_name) LIKE ? ESCAPE '!' OR LOWER(v.source) LIKE ? ESCAPE '!' OR LOWER(v.campaign) LIKE ? ESCAPE '!')"
		args = append(args, like, like, like)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, s.d.Rebind(`SELECT COUNT(*) FROM `+from+` WHERE `+cond), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	var out []Visitor
	err := s.query(ctx, `SELECT `+visitorCols+`, `+n+` FROM `+from+` WHERE `+cond+` ORDER BY v.last_at DESC, v.id LIMIT ? OFFSET ?`,
		append(args, q.Limit, max(q.Offset, 0)), func(r *sql.Rows) error {
			v, err := scanVisitor(r)
			out = append(out, v)
			return err
		})
	return out, total, err
}

func (s *SQLStore) visitor(ctx context.Context, f *Funnel, id string) (*Visitor, []Event, error) {
	join, n, args := "", "0", []any{}
	if f != nil {
		sub, a := s.reached(f)
		join, n, args = ` LEFT JOIN (`+sub+`) f ON f.visitor_id = v.id`, "COALESCE(f.n, 0)", a
	}
	v, err := scanVisitor(s.db.QueryRowContext(ctx, s.d.Rebind(`SELECT `+visitorCols+`, `+n+` FROM `+s.visitorsT+` v`+join+` WHERE v.id = ?`), append(args, id)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	var out []Event
	err = s.query(ctx, `SELECT happened_at, kind, name, value, seconds FROM `+s.evenT+` WHERE visitor_id = ? ORDER BY happened_at, id`, []any{id},
		func(r *sql.Rows) error {
			var e Event
			var at int64
			err := r.Scan(&at, &e.Kind, &e.Name, &e.Value, &e.Seconds)
			e.At = time.UnixMicro(at)
			out = append(out, e)
			return err
		})
	return &v, out, err
}
