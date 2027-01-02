package center

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Migrate creates the tables if they do not exist:
//
//   - <prefix>notification_types: every type, who it goes to and on which
//     channels. Sync fills it from Options.Types; what people change stays.
//   - <prefix>notification_choices: what owners and people chose themselves.
//   - <prefix>notifications: what each person was told, and read.
//   - <prefix>notification_sends: every message on the other channels.
func (c *Center) Migrate(ctx context.Context) error {
	k := c.o.Dialect.KeyType()
	t := c.tables
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS ` + t.types + ` (id ` + k + ` PRIMARY KEY, category ` + k + ` NOT NULL, name ` + k + ` NOT NULL, description TEXT NOT NULL,
			level VARCHAR(20) NOT NULL, title TEXT NOT NULL, routes TEXT NOT NULL, changed INTEGER NOT NULL DEFAULT 0, retired INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE IF NOT EXISTS ` + t.choices + ` (audience ` + k + ` NOT NULL, owner ` + k + ` NOT NULL, person ` + k + ` NOT NULL, type ` + k + ` NOT NULL,
			channels TEXT NOT NULL, PRIMARY KEY (audience, owner, person, type))`,
		`CREATE TABLE IF NOT EXISTS ` + t.notes + ` (id ` + k + ` PRIMARY KEY, audience ` + k + ` NOT NULL, owner ` + k + ` NOT NULL, person ` + k + ` NOT NULL,
			type ` + k + ` NOT NULL, level VARCHAR(20) NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, details TEXT NOT NULL, action TEXT NOT NULL,
			link TEXT NOT NULL, fill TEXT NOT NULL, in_app INTEGER NOT NULL, created_at BIGINT NOT NULL, read_at BIGINT NOT NULL DEFAULT 0)`,
		`CREATE TABLE IF NOT EXISTS ` + t.sends + ` (id ` + k + ` PRIMARY KEY, notification_id ` + k + ` NOT NULL, channel VARCHAR(40) NOT NULL, address TEXT NOT NULL,
			name TEXT NOT NULL, locale VARCHAR(20) NOT NULL, status VARCHAR(20) NOT NULL, tries INTEGER NOT NULL DEFAULT 0, next_at BIGINT NOT NULL,
			problem TEXT NOT NULL, created_at BIGINT NOT NULL, sent_at BIGINT NOT NULL DEFAULT 0)`,
	} {
		if _, err := c.o.DB.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	for _, i := range [][2]string{
		{t.notes, "audience, owner, person, created_at"}, {t.notes, "created_at"},
		{t.sends, "status, next_at"}, {t.sends, "notification_id"}, {t.sends, "created_at"},
	} {
		first, _, _ := strings.Cut(i[1], ",")
		exists := "IF NOT EXISTS "
		if c.o.Dialect == database.MySQL {
			exists = ""
		}
		_, err := c.o.DB.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s%s_%s_idx ON %s (%s)", exists, i[0], first, i[0], i[1]))
		if err != nil && !(c.o.Dialect == database.MySQL && strings.Contains(err.Error(), "Duplicate key name")) {
			return err
		}
	}
	return nil
}

func (c *Center) q(query string) string { return c.o.Dialect.Rebind(query) }

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Sync writes the types of Options into their table: new ones appear, wording
// is brought up to date, and types the app no longer has are marked retired.
// Routes that someone changed stay as they are.
func (c *Center) Sync(ctx context.Context) error {
	rows, err := c.o.DB.QueryContext(ctx, `SELECT id FROM `+c.tables.types)
	if err != nil {
		return err
	}
	var have []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		have = append(have, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, key := range c.order {
		t := c.types[key]
		routes := routesJSON(t.Routes)
		if !slices.Contains(have, key) {
			if _, err := c.o.DB.ExecContext(ctx, c.o.Dialect.InsertIgnore(c.tables.types, "id", "category", "name", "description", "level", "title", "routes"),
				key, t.Group, t.Name, t.Description, t.Level, t.Title, routes); err != nil {
				return err
			}
			continue
		}
		if _, err := c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.types+` SET category = ?, name = ?, description = ?, level = ?, title = ?, retired = 0,
			routes = CASE WHEN changed = 1 THEN routes ELSE ? END WHERE id = ?`),
			t.Group, t.Name, t.Description, t.Level, t.Title, routes, key); err != nil {
			return err
		}
	}
	for _, id := range have {
		if c.types[id] == nil {
			if _, err := c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.types+` SET retired = 1 WHERE id = ?`), id); err != nil {
				return err
			}
		}
	}
	return nil
}

func routesJSON(routes []Route) string {
	m := map[string]Route{}
	for _, r := range routes {
		if r.On == nil {
			r.On = []string{}
		}
		m[r.Audience] = r
	}
	out, _ := json.Marshal(m)
	return string(out)
}

// merge are t's routes with what the table says. The code keeps the last word
// on which audiences there are, on Permission and on Always.
func merge(t *Type, saved string) ([]Route, error) {
	out := slices.Clone(t.Routes)
	if saved == "" {
		return out, nil
	}
	m := map[string]Route{}
	if err := json.Unmarshal([]byte(saved), &m); err != nil {
		return nil, fmt.Errorf("center: the routes of %s: %w", t.Key, err)
	}
	for i := range out {
		if r, ok := m[out[i].Audience]; ok {
			out[i].On, out[i].Also, out[i].Off = r.On, r.Also, r.Off
		}
	}
	return out, nil
}

func (c *Center) routes(ctx context.Context, t *Type) ([]Route, error) {
	saved, _, err := c.saved(ctx, t.Key)
	if err != nil {
		return nil, err
	}
	return merge(t, saved)
}
