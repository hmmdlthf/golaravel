package center

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// fill is what goes into the wording of a saved notification.
type fill struct {
	Values map[string]string `json:"v,omitempty"`
	Words  map[string]string `json:"w,omitempty"`
}

// save keeps a notification and queues its messages, both or neither.
func (c *Center) save(ctx context.Context, t *Type, n Notice, at To, p Person, on []string) (queued bool, err error) {
	id := newID()
	if n.Key != "" {
		sum := sha256.Sum256([]byte(strings.Join([]string{t.Key, n.Key, at.Audience, at.Owner, p.ID}, "\x00")))
		id = hex.EncodeToString(sum[:16])
	}
	body, err := json.Marshal(fill{n.Values, n.Words})
	if err != nil {
		return false, err
	}
	type send struct{ channel, address string }
	var sends []send
	inApp := false
	for _, key := range on {
		if key == InApp {
			inApp = true
		} else if a := c.channel(key).Address(ctx, at, p); a != "" && c.Ready(ctx, at.Audience, at.Owner, key) {
			sends = append(sends, send{key, a})
		}
	}
	if !inApp && len(sends) == 0 {
		return false, nil
	}
	tx, err := c.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := c.o.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, c.o.Dialect.InsertIgnore(c.tables.notes, "id", "audience", "owner", "person", "type", "level", "title", "body", "details", "action", "link", "fill", "in_app", "created_at"),
		id, at.Audience, at.Owner, p.ID, t.Key, t.Level, t.Title, t.Body, n.Details, t.Action, n.Link, string(body), flag(inApp), now)
	if err != nil {
		return false, err
	}
	if rows, err := res.RowsAffected(); err != nil || rows == 0 {
		return false, err // told already
	}
	for _, s := range sends {
		if _, err := tx.ExecContext(ctx, c.q(`INSERT INTO `+c.tables.sends+` (id, notification_id, channel, address, name, locale, status, next_at, problem, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?)`),
			newID(), id, s.channel, s.address, p.Name, p.Locale, Queued, now, now); err != nil {
			return false, err
		}
	}
	return len(sends) > 0, tx.Commit()
}

// Item is a notification in someone's bell.
type Item struct {
	ID, Type, Level string
	Title, Body     string
	Details         string
	Action, Link    string
	CreatedAt       time.Time
	ReadAt          time.Time // zero: unread
}

// Read reports whether the person read it.
func (i *Item) Read() bool { return !i.ReadAt.IsZero() }

// Filter narrows List.
type Filter struct {
	Unread bool
	ID     string
	Limit  int // 50 when 0
}

// where is the condition for the bell of b.
func (b Box) where() (string, []any) {
	return ` WHERE audience = ? AND owner = ? AND person = ? AND in_app = 1`, []any{b.Audience, b.Owner, b.Person}
}

// List is what is in the bell of a person, newest first, in locale.
func (c *Center) List(ctx context.Context, b Box, locale string, f Filter) ([]*Item, error) {
	where, args := b.where()
	if f.Unread {
		where += ` AND read_at = 0`
	}
	if f.ID != "" {
		where += ` AND id = ?`
		args = append(args, f.ID)
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	rows, err := c.o.DB.QueryContext(ctx, c.q(`SELECT id, type, level, title, body, details, action, link, fill, created_at, read_at FROM `+c.tables.notes+where+` ORDER BY created_at DESC, id LIMIT ?`), append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Item{}
	for rows.Next() {
		var i Item
		var body string
		var created, read int64
		if err := rows.Scan(&i.ID, &i.Type, &i.Level, &i.Title, &i.Body, &i.Details, &i.Action, &i.Link, &body, &created, &read); err != nil {
			return nil, err
		}
		var v fill
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			return nil, err
		}
		if i.Type == "" { // Add's: no wording with {values}
			i.Title, i.Body, i.Action = c.o.Words(locale, i.Title), c.o.Words(locale, i.Body), c.o.Words(locale, i.Action)
		} else {
			i.Title, i.Body, i.Action = c.words(locale, i.Title, v.Values, v.Words), c.words(locale, i.Body, v.Values, v.Words), c.words(locale, i.Action, nil, nil)
		}
		i.CreatedAt = time.UnixMilli(created).UTC()
		if read > 0 {
			i.ReadAt = time.UnixMilli(read).UTC()
		}
		out = append(out, &i)
	}
	return out, rows.Err()
}

// Unread counts what a person hasn't read.
func (c *Center) Unread(ctx context.Context, b Box) (int, error) {
	where, args := b.where()
	n := 0
	err := c.o.DB.QueryRowContext(ctx, c.q(`SELECT COUNT(*) FROM `+c.tables.notes+where+` AND read_at = 0`), args...).Scan(&n)
	return n, err
}

// Mark marks one notification read or unread.
func (c *Center) Mark(ctx context.Context, b Box, id string, read bool) error {
	where, args := b.where()
	at := int64(0)
	if read {
		at = c.o.Now().UnixMilli()
	}
	return c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.notes+` SET read_at = ?`+where+` AND id = ?`), append(append([]any{at}, args...), id)...))
}

// MarkAll marks everything read.
func (c *Center) MarkAll(ctx context.Context, b Box) error {
	where, args := b.where()
	_, err := c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.notes+` SET read_at = ?`+where+` AND read_at = 0`), append([]any{c.o.Now().UnixMilli()}, args...)...)
	return err
}

// Clear empties the bell. Messages on other channels still go out.
func (c *Center) Clear(ctx context.Context, b Box) error {
	where, args := b.where()
	_, err := c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.notes+` SET in_app = 0`+where), args...)
	return err
}

// Add puts something into one person's bell that is no Type, such as "your
// export is ready". It goes nowhere else. Options.Words translates it when it
// knows the sentence.
func (c *Center) Add(ctx context.Context, b Box, i Item) error {
	if i.ID == "" {
		i.ID = newID()
	}
	if i.Level == "" {
		i.Level = Info
	}
	_, err := c.o.DB.ExecContext(ctx, c.q(`INSERT INTO `+c.tables.notes+` (id, audience, owner, person, type, level, title, body, details, action, link, fill, in_app, created_at) VALUES (?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, '{}', 1, ?)`),
		i.ID, b.Audience, b.Owner, b.Person, i.Level, i.Title, i.Body, i.Details, i.Action, i.Link, c.o.Now().UnixMilli())
	return err
}
