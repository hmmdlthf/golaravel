package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// saved is a type's routes in the table, and whether someone changed them.
func (c *Center) saved(ctx context.Context, key string) (routes string, changed bool, err error) {
	var n int
	err = c.o.DB.QueryRowContext(ctx, c.q(`SELECT routes, changed FROM `+c.tables.types+` WHERE id = ?`), key).Scan(&routes, &n)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil // before Sync
	}
	return routes, n == 1, err
}

// TypeState is a type with the routes it has now.
type TypeState struct {
	Type
	// Changed: someone changed the routes. Reset brings back the app's own.
	Changed bool
}

// Route is the route to an audience, or nil.
func (t TypeState) Route(audience string) *Route {
	for i := range t.Routes {
		if t.Routes[i].Audience == audience {
			return &t.Routes[i]
		}
	}
	return nil
}

// Types are all types, in the order of the options.
func (c *Center) Types(ctx context.Context) ([]TypeState, error) {
	type row struct {
		routes  string
		changed bool
	}
	rows, err := c.o.DB.QueryContext(ctx, `SELECT id, routes, changed FROM `+c.tables.types)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	have := map[string]row{}
	for rows.Next() {
		var id, routes string
		var n int
		if err := rows.Scan(&id, &routes, &n); err != nil {
			return nil, err
		}
		have[id] = row{routes, n == 1}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []TypeState
	for _, key := range c.order {
		t := *c.types[key]
		if t.Routes, err = merge(c.types[key], have[key].routes); err != nil {
			return nil, err
		}
		out = append(out, TypeState{Type: t, Changed: have[key].changed})
	}
	return out, nil
}

// Type is one type with the routes it has now.
func (c *Center) Type(ctx context.Context, key string) (*TypeState, error) {
	list, err := c.Types(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Key == key {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

// SetRoutes changes where a type goes, for the audiences named; the others
// stay. An audience the type has no route for is an error.
func (c *Center) SetRoutes(ctx context.Context, key string, routes ...Route) error {
	t, err := c.Type(ctx, key)
	if err != nil {
		return err
	}
	for _, r := range routes {
		cur := t.Route(r.Audience)
		if cur == nil {
			return fmt.Errorf("center: %s has no route to %q", key, r.Audience)
		}
		for _, ch := range slices.Concat(r.On, r.Also) {
			if ch != InApp && c.channel(ch) == nil && !slices.Contains(slices.Concat(cur.On, cur.Also), ch) {
				return fmt.Errorf("center: unknown channel %q", ch)
			}
		}
		// what isn't connected isn't on the screen, so it stays
		for _, ch := range cur.On {
			if ch != InApp && c.channel(ch) == nil && !slices.Contains(r.On, ch) {
				r.On = append(slices.Clone(r.On), ch)
			}
		}
		for _, ch := range cur.Also {
			if ch != InApp && c.channel(ch) == nil && !slices.Contains(slices.Concat(r.On, r.Also), ch) {
				r.Also = append(slices.Clone(r.Also), ch)
			}
		}
		r.Also = slices.DeleteFunc(slices.Clone(r.Also), func(ch string) bool { return slices.Contains(r.On, ch) })
		cur.On, cur.Also, cur.Off = r.On, r.Also, r.Off
	}
	return c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.types+` SET routes = ?, changed = 1 WHERE id = ?`), routesJSON(t.Routes), key))
}

// Reset brings back the app's own routes of a type.
func (c *Center) Reset(ctx context.Context, key string) error {
	t := c.types[key]
	if t == nil {
		return ErrNotFound
	}
	return c.found(c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.types+` SET routes = ?, changed = 0 WHERE id = ?`), routesJSON(t.Routes), key))
}

func (c *Center) found(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// Box is whose notifications or choices are meant. Person "" is the owner
// itself: what it chooses holds for all its people who chose nothing.
type Box struct{ Audience, Owner, Person string }

// Choice is where a Box gets one type.
type Choice struct {
	Type Type
	// Offered are the channels to choose from, On those in use. Always are
	// in use whatever is chosen.
	Offered, On, Always []string
	// Own: the box chose something itself.
	Own bool
}

// choicesOf are the choices of an owner ("") and its people about a type.
func (c *Center) choicesOf(ctx context.Context, audience, owner, key string) (map[string]map[string]bool, error) {
	rows, err := c.o.DB.QueryContext(ctx, c.q(`SELECT person, channels FROM `+c.tables.choices+` WHERE audience = ? AND owner = ? AND type = ?`), audience, owner, key)
	if err != nil {
		return nil, err
	}
	return scanChoices(rows)
}

func scanChoices(rows *sql.Rows) (map[string]map[string]bool, error) {
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		m := map[string]bool{}
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}

func (c *Center) boxChoices(ctx context.Context, b Box) (map[string]map[string]bool, error) {
	rows, err := c.o.DB.QueryContext(ctx, c.q(`SELECT type, channels FROM `+c.tables.choices+` WHERE audience = ? AND owner = ? AND person = ?`), b.Audience, b.Owner, b.Person)
	if err != nil {
		return nil, err
	}
	return scanChoices(rows)
}

// Choices are the types a box can be told about, and where. A person only
// sees what they have the permission for.
func (c *Center) Choices(ctx context.Context, b Box) ([]Choice, error) {
	a := c.audiences[b.Audience]
	if a == nil {
		return nil, fmt.Errorf("center: unknown audience %q", b.Audience)
	}
	types, err := c.Types(ctx)
	if err != nil {
		return nil, err
	}
	owner, err := c.boxChoices(ctx, Box{b.Audience, b.Owner, ""})
	if err != nil {
		return nil, err
	}
	person := map[string]map[string]bool{}
	if b.Person != "" {
		if person, err = c.boxChoices(ctx, b); err != nil {
			return nil, err
		}
	}
	ready := map[string]bool{}
	for _, ch := range c.channels {
		key := ch.Info().Key
		ready[key] = c.Ready(ctx, b.Audience, b.Owner, key)
	}
	allowed := map[string]bool{}
	var out []Choice
	for _, t := range types {
		r := t.Route(b.Audience)
		if r == nil || r.Off && len(r.Always) == 0 {
			continue
		}
		if b.Person != "" {
			ok, known := allowed[r.Permission]
			if !known {
				people, err := a.People(ctx, To{Audience: b.Audience, Owner: b.Owner, People: []string{b.Person}, Permission: r.Permission})
				if err != nil {
					return nil, err
				}
				ok = slices.ContainsFunc(people, func(p Person) bool { return p.ID == b.Person })
				allowed[r.Permission] = ok
			}
			if !ok {
				continue
			}
		}
		x := Choice{Type: t.Type, On: c.on(*r, owner[t.Key], person[t.Key])}
		ownerOn := c.on(*r, owner[t.Key], nil)
		for _, ch := range c.Channels() {
			switch {
			case slices.Contains(r.Always, ch.Key):
				x.Always = append(x.Always, ch.Key)
			case !r.offers(ch.Key) || ch.Key != InApp && !ready[ch.Key]:
				continue
			case b.Person != "" && ch.Paid && !slices.Contains(ownerOn, ch.Key):
				continue // only the owner switches it on
			}
			x.Offered = append(x.Offered, ch.Key)
		}
		if b.Person == "" {
			_, x.Own = owner[t.Key]
		} else {
			_, x.Own = person[t.Key]
		}
		if len(x.Offered) > 0 {
			out = append(out, x)
		}
	}
	return out, nil
}

// Choose sets the channels a box gets a type on, out of those it is offered.
// What is as it would be anyway isn't kept, so it follows later changes.
func (c *Center) Choose(ctx context.Context, b Box, key string, on []string) error {
	list, err := c.Choices(ctx, b)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x Choice) bool { return x.Type.Key == key })
	if i < 0 {
		return ErrNotFound
	}
	t, err := c.Type(ctx, key)
	if err != nil {
		return err
	}
	var owner map[string]bool
	if b.Person != "" {
		all, err := c.boxChoices(ctx, Box{b.Audience, b.Owner, ""})
		if err != nil {
			return err
		}
		owner = all[key]
	}
	without := c.on(*t.Route(b.Audience), owner, nil)
	set := map[string]bool{}
	for _, ch := range list[i].Offered {
		if slices.Contains(list[i].Always, ch) {
			continue
		}
		if want := slices.Contains(on, ch); want != slices.Contains(without, ch) {
			set[ch] = want
		}
	}
	if len(set) == 0 {
		return c.Unchoose(ctx, b, key)
	}
	body, err := json.Marshal(set)
	if err != nil {
		return err
	}
	res, err := c.o.DB.ExecContext(ctx, c.o.Dialect.InsertIgnore(c.tables.choices, "audience", "owner", "person", "type", "channels"), b.Audience, b.Owner, b.Person, key, string(body))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	_, err = c.o.DB.ExecContext(ctx, c.q(`UPDATE `+c.tables.choices+` SET channels = ? WHERE audience = ? AND owner = ? AND person = ? AND type = ?`),
		string(body), b.Audience, b.Owner, b.Person, key)
	return err
}

// Unchoose forgets what a box chose about a type.
func (c *Center) Unchoose(ctx context.Context, b Box, key string) error {
	_, err := c.o.DB.ExecContext(ctx, c.q(`DELETE FROM `+c.tables.choices+` WHERE audience = ? AND owner = ? AND person = ? AND type = ?`), b.Audience, b.Owner, b.Person, key)
	return err
}
