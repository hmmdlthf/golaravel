package center

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// States of a message.
const (
	Queued  = "queued"
	sending = "sending"
	Sent    = "sent"
	Failed  = "failed"
)

// waits are how long after a failed try the next one comes.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// lease is how long a try may take before another process takes it over.
const lease = 5 * time.Minute

// Start sends messages until ctx ends: new ones right away, others when it is
// their turn. It also deletes what is older than Options.Keep. Several
// processes may run it.
func (c *Center) Start(ctx context.Context) {
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		var pruned time.Time
		for {
			if _, err := c.Deliver(ctx); err != nil && ctx.Err() == nil {
				c.o.Logger.Error("center: sending", "error", err)
			}
			if time.Since(pruned) > 24*time.Hour {
				pruned = time.Now()
				if err := c.Prune(ctx); err != nil && ctx.Err() == nil {
					c.o.Logger.Error("center: deleting old notifications", "error", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-c.kick:
			}
		}
	}()
}

type due struct {
	id, note, channel, address, name, locale string
	tries                                    int
	next                                     int64
}

// Deliver sends every message whose turn it is, and returns how many went
// out.
func (c *Center) Deliver(ctx context.Context) (int, error) {
	sent := 0
	for ctx.Err() == nil {
		list, err := c.due(ctx)
		if err != nil || len(list) == 0 {
			return sent, err
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		var errs []error
		taken := 0
		slots := make(chan struct{}, 4)
		for _, d := range list {
			ok, err := c.take(ctx, &d)
			if err != nil {
				wg.Wait()
				return sent, err
			}
			if !ok {
				continue
			}
			taken++
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				ok, err := c.deliver(ctx, d)
				mu.Lock()
				defer mu.Unlock()
				if ok {
					sent++
				}
				if err != nil {
					errs = append(errs, err)
				}
			}()
		}
		wg.Wait()
		if len(errs) > 0 || taken == 0 {
			return sent, errors.Join(errs...)
		}
	}
	return sent, nil
}

func (c *Center) due(ctx context.Context) ([]due, error) {
	rows, err := c.o.DB.QueryContext(ctx, c.q(`SELECT id, notification_id, channel, address, name, locale, tries, next_at FROM `+c.tables.sends+`
		WHERE status IN ('queued', 'sending') AND next_at <= ? ORDER BY next_at, id LIMIT 50`), c.o.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.note, &d.channel, &d.address, &d.name, &d.locale, &d.tries, &d.next); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// take claims a message, so that only one process sends it.
func (c *Center) take(ctx context.Context, d *due) (bool, error) {
	err := c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.sends+` SET status = 'sending', tries = tries + 1, next_at = ? WHERE id = ? AND tries = ? AND next_at = ? AND status IN ('queued', 'sending')`),
		c.o.Now().Add(lease).UnixMilli(), d.id, d.tries, d.next))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	d.tries++
	return err == nil, err
}

func (c *Center) deliver(ctx context.Context, d due) (bool, error) {
	m, err := c.message(ctx, d)
	if err == nil {
		err = c.sendOne(ctx, d.channel, m)
	}
	// what happened is written down even when the app is stopping
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := c.o.Now()
	if err == nil {
		return true, c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.sends+` SET status = ?, problem = '', sent_at = ? WHERE id = ?`), Sent, now.UnixMilli(), d.id))
	}
	status, next := Queued, now.Add(waits[min(d.tries, len(waits))-1])
	var p permanent
	if errors.As(err, &p) || d.tries >= c.o.Tries {
		status = Failed
		c.o.Logger.Warn("center: a message wasn't sent", "channel", d.channel, "type", m.Type, "tries", d.tries, "error", err)
	}
	return false, c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.sends+` SET status = ?, problem = ?, next_at = ? WHERE id = ?`), status, cut(err.Error(), 500), next.UnixMilli(), d.id))
}

func (c *Center) sendOne(ctx context.Context, channel string, m Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("center: %s crashed: %v", channel, r)
		}
	}()
	ch := c.channel(channel)
	if ch == nil {
		return Permanent(fmt.Errorf("center: %s isn't connected", channel))
	}
	ctx, cancel := context.WithTimeout(ctx, lease/2)
	defer cancel()
	return ch.Send(ctx, m)
}

// message is a queued message in its receiver's language.
func (c *Center) message(ctx context.Context, d due) (Message, error) {
	m := Message{ID: d.note, Address: d.address}
	var title, body, action, link, raw string
	err := c.o.DB.QueryRowContext(ctx, c.q(`SELECT audience, owner, person, type, level, title, body, details, action, link, fill FROM `+c.tables.notes+` WHERE id = ?`), d.note).
		Scan(&m.To.Audience, &m.To.Owner, &m.Person.ID, &m.Type, &m.Level, &title, &body, &m.Details, &action, &link, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return m, Permanent(ErrNotFound)
	}
	if err != nil {
		return m, err
	}
	var v fill
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return m, Permanent(err)
	}
	m.Person.Name, m.Person.Locale = d.name, d.locale
	m.Title, m.Body = c.words(d.locale, title, v.Values, v.Words), c.words(d.locale, body, v.Values, v.Words)
	if name := strings.TrimSpace(d.name); name != "" {
		m.Greeting = c.words(d.locale, c.o.Greeting, map[string]string{"name": name}, nil)
	}
	a := c.audiences[m.To.Audience]
	if a == nil {
		return m, Permanent(fmt.Errorf("center: unknown audience %q", m.To.Audience))
	}
	if a.Sender != nil {
		m.Sender = a.Sender(ctx, m.To)
	}
	if link != "" && a.URL != nil {
		if m.URL = a.URL(ctx, m.To, link); m.URL != "" {
			m.Action = c.words(d.locale, action, nil, nil)
		}
	}
	return m, nil
}

// Prune deletes notifications and messages older than Options.Keep.
func (c *Center) Prune(ctx context.Context) error {
	before := c.o.Now().Add(-c.o.Keep).UnixMilli()
	for _, table := range []string{c.tables.sends, c.tables.notes} {
		if _, err := c.o.DB.ExecContext(ctx, c.q(`DELETE FROM `+table+` WHERE created_at < ?`), before); err != nil {
			return err
		}
	}
	return nil
}

// Delivery is a message on a channel, for the people who run the app.
type Delivery struct {
	ID, Type, Title         string
	Audience, Owner, Person string
	Name, Channel, Address  string
	Status                  string // Queued, Sent or Failed
	Tries                   int
	Problem                 string
	CreatedAt, SentAt       time.Time // SentAt zero: not sent
}

// DeliveryFilter narrows Deliveries.
type DeliveryFilter struct {
	ID, Status, Channel, Type string
	// Owner limits it to one owner's people, together with Audience.
	Audience, Owner string
	Search          string // in the address or the name
	Limit, Offset   int
}

// Deliveries are the messages sent or to send, newest first, and how many
// there are.
func (c *Center) Deliveries(ctx context.Context, f DeliveryFilter) ([]Delivery, int, error) {
	where, args := "", []any{}
	and := func(cond string, v ...any) {
		where += " AND " + cond
		args = append(args, v...)
	}
	for _, x := range [][2]string{{"s.id", f.ID}, {"s.channel", f.Channel}, {"n.type", f.Type}, {"n.audience", f.Audience}, {"n.owner", f.Owner}} {
		if x[1] != "" {
			and(x[0]+" = ?", x[1])
		}
	}
	switch f.Status {
	case "":
	case Queued:
		and("s.status IN ('queued', 'sending')")
	default:
		and("s.status = ?", f.Status)
	}
	if s := strings.ToLower(strings.TrimSpace(f.Search)); s != "" {
		s = "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s) + "%"
		and("(LOWER(s.address) LIKE ? ESCAPE '!' OR LOWER(s.name) LIKE ? ESCAPE '!')", s, s)
	}
	from := ` FROM ` + c.tables.sends + ` s JOIN ` + c.tables.notes + ` n ON n.id = s.notification_id WHERE 1 = 1` + where
	total := 0
	if err := c.o.DB.QueryRowContext(ctx, c.q(`SELECT COUNT(*)`+from), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := c.o.DB.QueryContext(ctx, c.q(`SELECT s.id, n.type, n.title, n.fill, n.audience, n.owner, n.person, s.name, s.channel, s.address, s.status, s.tries, s.problem, s.created_at, s.sent_at`+
		from+` ORDER BY s.created_at DESC, s.id LIMIT ? OFFSET ?`), append(args, cmp.Or(f.Limit, 50), f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		var raw string
		var created, sent int64
		if err := rows.Scan(&d.ID, &d.Type, &d.Title, &raw, &d.Audience, &d.Owner, &d.Person, &d.Name, &d.Channel, &d.Address, &d.Status, &d.Tries, &d.Problem, &created, &sent); err != nil {
			return nil, 0, err
		}
		var v fill
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, 0, err
		}
		d.Title = c.words("", d.Title, v.Values, v.Words)
		if d.Status == sending {
			d.Status = Queued
		}
		d.CreatedAt = time.UnixMilli(created).UTC()
		if sent > 0 {
			d.SentAt = time.UnixMilli(sent).UTC()
		}
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// Retry sends a failed message again.
func (c *Center) Retry(ctx context.Context, id string) error {
	err := c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.sends+` SET status = ?, tries = 0, next_at = ? WHERE id = ? AND status = ?`), Queued, c.o.Now().UnixMilli(), id, Failed))
	if err == nil {
		select {
		case c.kick <- struct{}{}:
		default:
		}
	}
	return err
}
