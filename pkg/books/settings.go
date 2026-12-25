package books

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

const day = "2006-01-02"

// Settings are what the owner of a set of books decides.
type Settings struct {
	// Base is the currency reports are shown in.
	Base string `json:"base,omitempty"`
	// YearStart is the first month of the financial year (1 to 12).
	YearStart int `json:"year_start,omitempty"`
	// LockedThrough closes the books up to and including this day
	// ("2026-12-31"): nothing new can be dated in them.
	LockedThrough string `json:"locked_through,omitempty"`
	// Rates turn other currencies into Base.
	Rates []Rate `json:"rates,omitempty"`
	// Names are the owner's names for accounts of the chart, by code.
	Names map[string]string `json:"names,omitempty"`
	// Hidden lists the codes of accounts no longer in use.
	Hidden []string `json:"hidden,omitempty"`
	// Accounts are the owner's own accounts.
	Accounts []Account `json:"accounts,omitempty"`
}

// Rate is what one unit of Currency is worth in the base currency from a
// day on.
type Rate struct {
	Currency string  `json:"currency"`
	From     string  `json:"from"` // "2026-12-01"
	Rate     float64 `json:"rate"`
}

func (s *Settings) check(chart []Account, before Settings) error {
	s.Base = strings.ToUpper(strings.TrimSpace(s.Base))
	if !validCurrency(s.Base) {
		return invalid("%q is not a currency code", s.Base)
	}
	if s.YearStart < 1 || s.YearStart > 12 {
		return invalid("the year starts in a month from 1 to 12")
	}
	if s.LockedThrough != "" {
		if _, err := time.Parse(day, s.LockedThrough); err != nil {
			return invalid("%q is not a date", s.LockedThrough)
		}
	}
	for i := range s.Rates {
		r := &s.Rates[i]
		r.Currency = strings.ToUpper(strings.TrimSpace(r.Currency))
		if _, err := time.Parse(day, r.From); err != nil {
			return invalid("%q is not a date", r.From)
		}
		if !validCurrency(r.Currency) || r.Currency == s.Base || r.Rate <= 0 {
			return invalid("a rate needs another currency than %s and a value above zero", s.Base)
		}
	}
	codes := map[string]bool{}
	for _, a := range chart {
		codes[a.Code] = true
	}
	was := map[string]Account{}
	for _, a := range before.Accounts {
		was[a.Code] = a
	}
	for i := range s.Accounts {
		a := &s.Accounts[i]
		a.Code, a.Name = strings.TrimSpace(a.Code), strings.TrimSpace(a.Name)
		a.Custom, a.Auto, a.Hidden = true, false, false
		switch {
		case a.Code == "" || len(a.Code) > 40 || a.Name == "":
			return invalid("an account needs a code and a name")
		case codes[a.Code]:
			return invalid("the code %s is taken", a.Code)
		case !validType(a.Type):
			return invalid("account %s has no type", a.Code)
		}
		if w, ok := was[a.Code]; ok && w.Type != a.Type {
			return invalid("the type of account %s can't change", a.Code)
		}
		codes[a.Code] = true
	}
	for code := range was {
		if !codes[code] {
			return invalid("account %s can't be removed; hide it instead", code)
		}
	}
	return nil
}

// SettingsStore keeps the settings of each owner ("" is the platform).
type SettingsStore interface {
	// Settings returns the stored settings; ok is false when there are none.
	Settings(ctx context.Context, owner string) (s Settings, ok bool, err error)
	// UpdateSettings changes them in one step, starting from def when there
	// are none. An error from fn changes nothing.
	UpdateSettings(ctx context.Context, owner string, def Settings, fn func(*Settings) error) error
}

// MemorySettings keeps settings in memory, for tests.
type MemorySettings struct {
	mu sync.Mutex
	m  map[string][]byte
}

// Settings implements SettingsStore.
func (m *MemorySettings) Settings(_ context.Context, owner string) (Settings, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.m[owner]
	if !ok {
		return Settings{}, false, nil
	}
	var s Settings
	return s, true, json.Unmarshal(b, &s)
}

// UpdateSettings implements SettingsStore.
func (m *MemorySettings) UpdateSettings(_ context.Context, owner string, def Settings, fn func(*Settings) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := def
	if b, ok := m.m[owner]; ok {
		cur = Settings{}
		if err := json.Unmarshal(b, &cur); err != nil {
			return err
		}
	}
	if err := fn(&cur); err != nil {
		return err
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	if m.m == nil {
		m.m = map[string][]byte{}
	}
	m.m[owner] = b
	return nil
}

// SQLSettings keeps settings in one table, books_settings by default, on
// SQLite, MySQL or Postgres.
type SQLSettings struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

// NewSQLSettings returns the store. prefix goes in front of the table name.
func NewSQLSettings(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLSettings, error) {
	t := "books_settings"
	if len(prefix) > 0 {
		t = prefix[0] + t
	}
	if !database.ValidIdentifier(t) {
		return nil, fmt.Errorf("books: invalid table name %q", t)
	}
	return &SQLSettings{db: db, d: dialect, table: t}, nil
}

// Migrate creates the table if it does not exist.
func (s *SQLSettings) Migrate(ctx context.Context) error {
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (owner %s PRIMARY KEY, value %s NOT NULL)`,
		s.table, s.d.KeyType(), text))
	return err
}

// Settings implements SettingsStore.
func (s *SQLSettings) Settings(ctx context.Context, owner string) (Settings, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, s.d.Rebind("SELECT value FROM "+s.table+" WHERE owner = ?"), owner).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, err
	}
	var out Settings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return Settings{}, false, fmt.Errorf("books: stored settings of %q: %w", owner, err)
	}
	return out, true, nil
}

// UpdateSettings implements SettingsStore.
func (s *SQLSettings) UpdateSettings(ctx context.Context, owner string, def Settings, fn func(*Settings) error) error {
	if _, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.table, "owner", "value"), owner, ""); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	var raw string
	if err := tx.QueryRowContext(ctx, s.d.Rebind("SELECT value FROM "+s.table+" WHERE owner = ?"+s.d.ForUpdate()), owner).Scan(&raw); err != nil {
		return err
	}
	cur := def
	if raw != "" {
		cur = Settings{}
		if err := json.Unmarshal([]byte(raw), &cur); err != nil {
			return err
		}
	}
	if err := fn(&cur); err != nil {
		return err
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.d.Rebind("UPDATE "+s.table+" SET value = ? WHERE owner = ?"), string(b), owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Settings) hidden(code string) bool { return slices.Contains(s.Hidden, code) }

func (s Settings) clone() Settings {
	b, _ := json.Marshal(s)
	var out Settings
	_ = json.Unmarshal(b, &out)
	return out
}
