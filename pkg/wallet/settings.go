package wallet

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// Schedule says when an owner's money is sent on without anyone asking.
type Schedule string

const (
	// Manual: only when the owner or staff ask.
	Manual Schedule = "manual"
	Daily  Schedule = "daily"
	// Weekly: on Settings.Weekday.
	Weekly Schedule = "weekly"
	// Monthly: on the first of the month.
	Monthly Schedule = "monthly"
)

func (s Schedule) valid() bool {
	switch s {
	case Manual, Daily, Weekly, Monthly:
		return true
	}
	return false
}

// Settings are the platform's rules for every wallet.
type Settings struct {
	// Everyone gives every owner a wallet, except those switched off. When
	// false only the owners switched on have one.
	Everyone bool `json:"everyone"`
	// GatewayID is the platform's gateway customers pay into, and
	// PayoutGatewayID the one that pays owners. Empty: the first that fits.
	GatewayID       string `json:"gateway_id,omitempty"`
	PayoutGatewayID string `json:"payout_gateway_id,omitempty"`
	// Schedule, and the day for Weekly.
	Schedule Schedule     `json:"schedule"`
	Weekday  time.Weekday `json:"weekday"`
	// Minimum is the least a scheduled payout sends, in whole units of the
	// currency. Asking for money by hand has no minimum.
	Minimum float64 `json:"minimum,omitempty"`
	// HoldDays keeps a sale's money back for that long: gateways settle some
	// days later, and a refund may come.
	HoldDays int `json:"hold_days"`
	// FeePercent and FeeFixed (whole units) are what the platform keeps of
	// each sale. Zero keeps nothing: the platform then also bears what the
	// gateway charges it.
	FeePercent float64 `json:"fee_percent,omitempty"`
	FeeFixed   float64 `json:"fee_fixed,omitempty"`
	// LiveApproval records who confirmed that the platform may hold other
	// businesses' money. Without it no live payment is taken into a wallet.
	LiveApproval *Approval `json:"live_approval,omitempty"`
}

// Approval is who confirmed something, when, and on what ground.
type Approval struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

// DefaultSettings start with no wallet for anyone.
func DefaultSettings() Settings {
	return Settings{Schedule: Weekly, Weekday: time.Monday, HoldDays: 3}
}

// Access says whether an owner has a wallet.
type Access string

const (
	AccessDefault Access = ""    // as Settings.Everyone says
	AccessOn      Access = "on"  // whatever the default
	AccessOff     Access = "off" // whatever the default
)

// OwnerSettings are one owner's exceptions. Empty fields follow Settings.
type OwnerSettings struct {
	Access Access `json:"access,omitempty"`
	// Schedule is the owner's own choice of when to be paid.
	Schedule   Schedule     `json:"schedule,omitempty"`
	Weekday    time.Weekday `json:"weekday,omitempty"`
	HoldDays   *int         `json:"hold_days,omitempty"`
	FeePercent *float64     `json:"fee_percent,omitempty"`
	FeeFixed   *float64     `json:"fee_fixed,omitempty"`
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func checkTerms(hold int, percent, fixed float64) error {
	switch {
	case hold < 0 || hold > 365:
		return invalid("money is held from 0 to 365 days")
	case !finite(percent) || percent < 0 || percent > 100:
		return invalid("the fee is from 0 to 100 percent")
	case !finite(fixed) || fixed < 0 || fixed > 1e9:
		return invalid("the fixed fee can't be below zero")
	}
	return nil
}

func checkSchedule(s Schedule, d time.Weekday) error {
	if !s.valid() {
		return invalid("schedule %q", s)
	}
	if d < time.Sunday || d > time.Saturday {
		return invalid("weekday %d", d)
	}
	return nil
}

func (s *Settings) check() error {
	if err := checkSchedule(s.Schedule, s.Weekday); err != nil {
		return err
	}
	if !finite(s.Minimum) || s.Minimum < 0 || s.Minimum > 1e12 {
		return invalid("the minimum can't be below zero")
	}
	if a := s.LiveApproval; a != nil && (strings.TrimSpace(a.By) == "" || strings.TrimSpace(a.Note) == "") {
		return invalid("the approval for real money needs who and on what ground")
	}
	return checkTerms(s.HoldDays, s.FeePercent, s.FeeFixed)
}

func (o *OwnerSettings) check() error {
	if o.Access != AccessDefault && o.Access != AccessOn && o.Access != AccessOff {
		return invalid("access %q", o.Access)
	}
	if o.Schedule != "" {
		if err := checkSchedule(o.Schedule, o.Weekday); err != nil {
			return err
		}
	}
	t := Settings{}.with(*o)
	return checkTerms(t.HoldDays, t.FeePercent, t.FeeFixed)
}

// Terms are the rules that count for one owner.
type Terms struct {
	Settings
	// On: the owner has a wallet. Chosen: it was switched on for this owner,
	// not for everyone.
	On, Chosen bool
}

func (s Settings) with(o OwnerSettings) Terms {
	t := Terms{Settings: s, On: o.Access == AccessOn || (s.Everyone && o.Access != AccessOff), Chosen: o.Access == AccessOn}
	if o.Schedule != "" {
		t.Schedule, t.Weekday = o.Schedule, o.Weekday
	}
	if o.HoldDays != nil {
		t.HoldDays = *o.HoldDays
	}
	if o.FeePercent != nil {
		t.FeePercent = *o.FeePercent
	}
	if o.FeeFixed != nil {
		t.FeeFixed = *o.FeeFixed
	}
	return t
}

// Fee is what the platform keeps of a sale, never more than the sale.
func (s Settings) Fee(amount int64, currency string) int64 {
	fee := int64(math.Round(float64(amount)*s.FeePercent/100)) + minor(s.FeeFixed, currency)
	return min(max(fee, 0), amount)
}

// due reports whether the schedule pays on t's day.
func (s Settings) due(t time.Time) bool {
	switch s.Schedule {
	case Daily:
		return true
	case Weekly:
		return t.Weekday() == s.Weekday
	case Monthly:
		return t.Day() == 1
	}
	return false
}

func minor(units float64, currency string) int64 {
	return int64(math.Round(units * math.Pow10(payment.Exponent(currency))))
}

// Store keeps the settings: one JSON value per owner, the platform's under "".
type Store interface {
	// Load returns a value, nil when there is none.
	Load(ctx context.Context, owner string) ([]byte, error)
	// Update changes a value in one step. fn gets nil when there is none;
	// an error from it changes nothing.
	Update(ctx context.Context, owner string, fn func([]byte) ([]byte, error)) error
	// All returns every value by owner.
	All(ctx context.Context) (map[string][]byte, error)
}

// MemoryStore keeps settings in memory, for tests.
type MemoryStore struct {
	mu sync.Mutex
	m  map[string][]byte
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{m: map[string][]byte{}} }

// Load implements Store.
func (s *MemoryStore) Load(_ context.Context, owner string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[owner], nil
}

// Update implements Store.
func (s *MemoryStore) Update(_ context.Context, owner string, fn func([]byte) ([]byte, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := fn(s.m[owner])
	if err == nil {
		s.m[owner] = b
	}
	return err
}

// All implements Store.
func (s *MemoryStore) All(context.Context) (map[string][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]byte{}
	for k, v := range s.m {
		out[k] = v
	}
	return out, nil
}

// SQLStore keeps settings in one table, wallet_settings by default, on
// SQLite, MySQL or Postgres.
type SQLStore struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

// NewSQLStore returns the store. prefix goes in front of the table name.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	t := strings.Join(prefix, "") + "wallet_settings"
	if !database.ValidIdentifier(t) {
		return nil, fmt.Errorf("wallet: invalid table name %q", t)
	}
	return &SQLStore{db: db, d: dialect, table: t}, nil
}

// Migrate creates the table if it does not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (owner %s PRIMARY KEY, value %s NOT NULL)`,
		s.table, s.d.KeyType(), text))
	return err
}

func value(raw string) []byte {
	if raw == "" {
		return nil
	}
	return []byte(raw)
}

// Load implements Store.
func (s *SQLStore) Load(ctx context.Context, owner string) ([]byte, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, s.d.Rebind("SELECT value FROM "+s.table+" WHERE owner = ?"), owner).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return value(raw), err
}

// Update implements Store.
func (s *SQLStore) Update(ctx context.Context, owner string, fn func([]byte) ([]byte, error)) error {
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
	b, err := fn(value(raw))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.d.Rebind("UPDATE "+s.table+" SET value = ? WHERE owner = ?"), string(b), owner); err != nil {
		return err
	}
	return tx.Commit()
}

// All implements Store.
func (s *SQLStore) All(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT owner, value FROM "+s.table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var owner, raw string
		if err := rows.Scan(&owner, &raw); err != nil {
			return nil, err
		}
		if raw != "" {
			out[owner] = []byte(raw)
		}
	}
	return out, rows.Err()
}

func parse[T any](b []byte, def T) (T, error) {
	if b == nil {
		return def, nil
	}
	err := json.Unmarshal(b, &def)
	return def, err
}

// Settings returns the platform's rules.
func (w *Wallets) Settings(ctx context.Context) (Settings, error) {
	b, err := w.store.Load(ctx, "")
	if err != nil {
		return Settings{}, err
	}
	return parse(b, DefaultSettings())
}

// UpdateSettings changes the platform's rules. LiveApproval is not changed
// here: see ApproveLive.
func (w *Wallets) UpdateSettings(ctx context.Context, fn func(*Settings) error) error {
	return w.updateSettings(ctx, func(s *Settings) error {
		was := s.LiveApproval
		err := fn(s)
		s.LiveApproval = was
		return err
	})
}

func (w *Wallets) updateSettings(ctx context.Context, fn func(*Settings) error) error {
	return w.store.Update(ctx, "", func(b []byte) ([]byte, error) {
		s, err := parse(b, DefaultSettings())
		if err != nil {
			return nil, err
		}
		if err := fn(&s); err != nil {
			return nil, err
		}
		if err := s.check(); err != nil {
			return nil, err
		}
		return json.Marshal(s)
	})
}

// ApproveLive records that by confirmed the platform may hold other
// businesses' money, and on what ground (a licence, the gateway's written
// agreement). From then on live payments go into wallets.
func (w *Wallets) ApproveLive(ctx context.Context, by, note string) error {
	return w.updateSettings(ctx, func(s *Settings) error {
		s.LiveApproval = &Approval{By: strings.TrimSpace(by), At: w.now(), Note: strings.TrimSpace(note)}
		return nil
	})
}

// RevokeLive stops new live payments into wallets. Money already there can
// still be refunded and paid out.
func (w *Wallets) RevokeLive(ctx context.Context) error {
	return w.updateSettings(ctx, func(s *Settings) error { s.LiveApproval = nil; return nil })
}

// OwnerSettings returns an owner's exceptions.
func (w *Wallets) OwnerSettings(ctx context.Context, owner string) (OwnerSettings, error) {
	if err := checkOwner(owner); err != nil {
		return OwnerSettings{}, err
	}
	b, err := w.store.Load(ctx, owner)
	if err != nil {
		return OwnerSettings{}, err
	}
	return parse(b, OwnerSettings{})
}

// UpdateOwner changes an owner's exceptions.
func (w *Wallets) UpdateOwner(ctx context.Context, owner string, fn func(*OwnerSettings) error) error {
	if err := checkOwner(owner); err != nil {
		return err
	}
	return w.store.Update(ctx, owner, func(b []byte) ([]byte, error) {
		s, err := parse(b, OwnerSettings{})
		if err != nil {
			return nil, err
		}
		if err := fn(&s); err != nil {
			return nil, err
		}
		if err := s.check(); err != nil {
			return nil, err
		}
		return json.Marshal(s)
	})
}

// Terms returns the rules that count for an owner.
func (w *Wallets) Terms(ctx context.Context, owner string) (Terms, error) {
	s, err := w.Settings(ctx)
	if err != nil {
		return Terms{}, err
	}
	o, err := w.OwnerSettings(ctx, owner)
	if err != nil {
		return Terms{}, err
	}
	return s.with(o), nil
}

// Owners returns every owner with exceptions of their own.
func (w *Wallets) Owners(ctx context.Context) (map[string]OwnerSettings, error) {
	_, owners, err := w.allTerms(ctx)
	return owners, err
}

// allTerms returns the terms of any owner with two queries.
func (w *Wallets) allTerms(ctx context.Context) (func(owner string) Terms, map[string]OwnerSettings, error) {
	all, err := w.store.All(ctx)
	if err != nil {
		return nil, nil, err
	}
	s, err := parse(all[""], DefaultSettings())
	if err != nil {
		return nil, nil, err
	}
	owners := map[string]OwnerSettings{}
	for id, b := range all {
		if id == "" {
			continue
		}
		if owners[id], err = parse(b, OwnerSettings{}); err != nil {
			return nil, nil, fmt.Errorf("wallet: settings of %s: %w", id, err)
		}
	}
	return func(owner string) Terms { return s.with(owners[owner]) }, owners, nil
}
