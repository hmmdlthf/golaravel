// Package saleskit keeps the messages people sell with. Some come with the
// app, others an owner (a partner, a branch, a salesperson) writes itself.
// Both have placeholders, such as {link} and {price}, which are filled in when
// a message is used: a new price reaches every message.
//
//	kit := saleskit.New(store)
//	m, err := kit.Save(ctx, owner, saleskit.Message{Title: "First hello", Text: "Hello! See {link}"})
//	saleskit.Fill(m.Text, map[string]string{"link": "https://example.com/?ref=NIMAL"})
//
// gofilament's pkg/saleskit has a ready-made screen for it.
package saleskit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Message is something to send to who may buy.
type Message struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Note says when to use it. Optional.
	Note string `json:"note,omitempty"`
	// Text may have placeholders.
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`

	version int64
}

const kind = "message"

// MaxMessages is how many messages one owner can keep.
const MaxMessages = 200

var (
	// ErrNotFound is returned when the owner has no such message.
	ErrNotFound = errors.New("saleskit: no such message")
	// ErrConflict is returned when someone else changed the message first.
	ErrConflict = records.ErrConflict
)

// FieldError is a mistake to show to the person who typed.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "saleskit: " + e.Field + ": " + e.Message }

// NewSQLStore keeps the messages in one table, <prefix>sales_messages.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"sales_messages")
}

// Kit is the messages of all owners.
type Kit struct {
	store records.Store
	now   func() time.Time
}

// New keeps the messages in store (records.MemoryStore in tests).
func New(store records.Store) *Kit { return &Kit{store: store, now: time.Now} }

// Messages are an owner's own messages, the oldest first.
func (k *Kit) Messages(ctx context.Context, owner string) ([]Message, error) {
	list, err := k.store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]Message, len(list))
	for i, r := range list {
		if out[i], err = decode(r); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b Message) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

// Message is one of them.
func (k *Kit) Message(ctx context.Context, owner, id string) (Message, error) {
	r, err := k.store.Get(ctx, owner, kind, id)
	if errors.Is(err, records.ErrNotFound) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	return decode(r)
}

func decode(r records.Record) (Message, error) {
	var m Message
	if err := json.Unmarshal(r.Body, &m); err != nil {
		return m, fmt.Errorf("saleskit: message %s: %w", r.ID, err)
	}
	m.ID, m.version = r.ID, r.Version
	return m, nil
}

// Save keeps a message: a new one without an ID, otherwise a change of the one
// that Message returned.
func (k *Kit) Save(ctx context.Context, owner string, m Message) (Message, error) {
	if owner == "" {
		return m, ErrNotFound
	}
	for _, f := range []struct {
		name, need string
		v          *string
		max        int
	}{{"title", "give it a name", &m.Title, 100}, {"note", "", &m.Note, 200}, {"text", "write the message", &m.Text, 4000}} {
		*f.v = strings.TrimSpace(strings.ReplaceAll(*f.v, "\r\n", "\n"))
		if *f.v == "" && f.need != "" {
			return m, &FieldError{f.name, f.need}
		}
		if len([]rune(*f.v)) > f.max {
			return m, &FieldError{f.name, fmt.Sprintf("keep it under %d letters", f.max)}
		}
	}
	if m.ID == "" {
		list, err := k.store.List(ctx, owner, kind)
		if err != nil {
			return m, err
		}
		if len(list) >= MaxMessages {
			return m, &FieldError{"title", "you have too many messages; delete one first"}
		}
		m.ID, m.version, m.CreatedAt = strings.ToLower(rand.Text()), 0, k.now()
	} else if m.version == 0 {
		return m, ErrNotFound
	}
	body, err := json.Marshal(m)
	if err != nil {
		return m, err
	}
	if err := k.store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: m.ID, Version: m.version, Body: body}); err != nil {
		return m, err
	}
	m.version++
	return m, nil
}

// Delete removes a message for good.
func (k *Kit) Delete(ctx context.Context, owner, id string) error {
	m, err := k.Message(ctx, owner, id)
	if err != nil {
		return err
	}
	return k.store.Delete(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: m.version})
}

var placeholder = regexp.MustCompile(`\{[a-z][a-z_]*\}`)

// Fill puts the values in place of {name}. A line with a placeholder whose
// value is empty is left out, so that nobody sends "See " without a link. A
// placeholder that isn't in values stays as it is.
func Fill(text string, values map[string]string) string {
	var out []string
	gone := false // the line before was left out
	for _, line := range strings.Split(text, "\n") {
		empty := false
		line = placeholder.ReplaceAllStringFunc(line, func(p string) string {
			v, ok := values[p[1:len(p)-1]]
			if !ok {
				return p
			}
			empty = empty || v == ""
			return v
		})
		if empty {
			gone = true
			continue
		}
		// a paragraph that is gone leaves one empty line, not two
		if gone && strings.TrimSpace(line) == "" && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			continue
		}
		gone = false
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// Unknown are the placeholders in text that values doesn't have, such as a
// misspelled one.
func Unknown(text string, values map[string]string) []string {
	var out []string
	for _, p := range placeholder.FindAllString(text, -1) {
		if _, ok := values[p[1:len(p)-1]]; !ok && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
