// Package credits sells AI use to an app's customers. It records what every
// AI call really cost, adds the app's profit, and takes the result from the
// account's credits: first the free ones of the month, then those it bought.
//
//	m, _ := credits.New(credits.Config{Store: store, Prices: credits.Claude(), Free: freeOfPlan})
//	chat.SetBudget(m.Budget("chat", model))              // code that takes an ai.Budget
//	sorter := m.Provider(claude, "sort-products", model) // or a provider that charges by itself
//	res, err := sorter.Complete(credits.For(ctx, tenantID), req) // ai.ErrOverBudget without credits
//
// Credits have a fixed value in the AI's currency (Config.CreditValue), so
// changing the profit changes how fast they are used and never what an
// account owns. A call is charged after it ends, at its real token count, so
// the call that uses up the credits still finishes: the account then goes
// slightly below zero, which the next free or bought credits cover.
//
// See docs/ai-credits.md.
package credits

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

var (
	// ErrNoPrice is returned for a model that is not in Config.Prices.
	ErrNoPrice = errors.New("credits: the model has no price")
	// ErrInvalid is returned for values that cannot be used.
	ErrInvalid = errors.New("credits: invalid")
	// ErrNoAccount is returned by a Provider called without For.
	ErrNoAccount = errors.New("credits: no account in the context")
)

// Amount is a number of credits in millionths.
type Amount int64

// Credit is one whole credit.
const Credit Amount = 1_000_000

// Credits is n whole credits.
func Credits(n int64) Amount { return Amount(n) * Credit }

// Float is the amount in credits.
func (a Amount) Float() float64 { return float64(a) / float64(Credit) }

// Unlimited, returned by Config.Free, gives an account AI without a limit.
// Its use is still recorded.
const Unlimited Amount = -1

// DefaultCreditValue makes a credit worth a tenth of a US cent of AI at its
// selling price: 1,000 credits are one dollar.
const DefaultCreditValue Nano = 1_000_000

// Config configures a Meter. Store and Prices are required.
type Config struct {
	Store  Store
	Prices Prices
	// CreditValue is what one credit buys at the selling price. Never change
	// it once credits were sold: it changes what people already own.
	CreditValue Nano
	// Profit is used until SaveSettings stores another.
	Profit Profit
	// Free is how many credits an account gets every calendar month
	// (Unlimited: no limit). Unused ones end with the month. nil: none.
	Free func(ctx context.Context, account string) (Amount, error)
	// Pays reports whether an account pays with credits. The use of others,
	// such as the app's own staff, is recorded and never charged or refused.
	// nil: every account pays.
	Pays func(ctx context.Context, account string) (bool, error)
	// Unpaid holds the accounts that don't pay to a limit of their own, such
	// as an ai.SQLBudget's tokens a day. nil: they have none.
	Unpaid ai.Budget
	// Location decides when a month starts (nil: UTC).
	Location *time.Location
	// OnError hears of use that could not be recorded after a call ended.
	OnError func(account, feature string, err error)
	Now     func() time.Time
}

// Meter prices, charges and records AI use.
type Meter struct{ cfg Config }

// New returns a Meter.
func New(cfg Config) (*Meter, error) {
	if cfg.Store == nil || len(cfg.Prices) == 0 {
		return nil, fmt.Errorf("%w: Store and Prices are required", ErrInvalid)
	}
	if cfg.CreditValue < 0 {
		return nil, fmt.Errorf("%w: CreditValue is below zero", ErrInvalid)
	}
	if err := cfg.Profit.Check(); err != nil {
		return nil, err
	}
	if cfg.CreditValue == 0 {
		cfg.CreditValue = DefaultCreditValue
	}
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.OnError == nil {
		cfg.OnError = func(string, string, error) {}
	}
	return &Meter{cfg: cfg}, nil
}

// Settings are what the people who run the app change while it runs.
type Settings struct {
	Profit Profit `json:"profit"`
	Packs  []Pack `json:"packs"`
}

// Pack is an amount of credits for sale.
type Pack struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Credits int64  `json:"credits"`
	// Prices are in minor units (cents) by currency code.
	Prices map[string]int64 `json:"prices"`
	Hidden bool             `json:"hidden,omitempty"`
}

// Pack returns the pack with key, or nil.
func (s Settings) Pack(key string) *Pack {
	for i := range s.Packs {
		if s.Packs[i].Key == key {
			return &s.Packs[i]
		}
	}
	return nil
}

func (s Settings) check() error {
	if err := s.Profit.Check(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range s.Packs {
		if p.Key == "" || strings.ContainsAny(p.Key, ": ") || seen[p.Key] {
			return fmt.Errorf("%w: pack key %q", ErrInvalid, p.Key)
		}
		seen[p.Key] = true
		if p.Credits <= 0 || p.Credits > 1_000_000_000 {
			return fmt.Errorf("%w: a pack needs 1 to 1,000,000,000 credits", ErrInvalid)
		}
		for cur, v := range p.Prices {
			if cur == "" || v <= 0 {
				return fmt.Errorf("%w: a pack's price must be above zero", ErrInvalid)
			}
		}
	}
	return nil
}

// Settings returns the stored settings, or Config.Profit and no packs before
// any were saved.
func (m *Meter) Settings(ctx context.Context) (Settings, error) {
	s, ok, err := m.cfg.Store.Settings(ctx)
	if err != nil {
		return Settings{}, err
	}
	if !ok {
		s = Settings{Profit: m.cfg.Profit}
	}
	return s, nil
}

// UpdateSettings changes the settings with fn, which gets the current ones.
// A new profit applies to calls that end from now on.
func (m *Meter) UpdateSettings(ctx context.Context, fn func(*Settings) error) error {
	return m.cfg.Store.UpdateSettings(ctx, Settings{Profit: m.cfg.Profit}, func(s *Settings) error {
		if err := fn(s); err != nil {
			return err
		}
		return s.check()
	})
}

// PackValue is what a pack's credits buy at the selling price, and what the
// AI behind them costs at the current profit. Compare a pack's price with it.
func (m *Meter) PackValue(credits int64, p Profit) (sells, costs Nano) {
	sells = Nano(credits) * m.cfg.CreditValue
	whole := p.Sell(1_000_000_000)
	c := new(big.Int).Mul(big.NewInt(int64(sells)), big.NewInt(1_000_000_000))
	return sells, Nano(c.Div(c, big.NewInt(int64(whole))).Int64())
}

// Balance is what an account can use now.
type Balance struct {
	Pays      bool   // false: use is free for this account
	Unlimited bool   // no limit this month
	Free      Amount // free credits of this month
	FreeUsed  Amount
	Bought    Amount // below zero after a call that used more than was left
	Renews    time.Time
}

// FreeLeft is what is left of the month's free credits.
func (b Balance) FreeLeft() Amount { return max(b.Free-b.FreeUsed, 0) }

// Left is every credit the account can still use, never below zero.
func (b Balance) Left() Amount { return max(b.FreeLeft()+b.Bought, 0) }

// Empty reports whether the account has to buy before it can use AI.
func (b Balance) Empty() bool { return b.Pays && !b.Unlimited && b.Left() == 0 }

func (m *Meter) month() (key string, from, to time.Time) {
	now := m.cfg.Now().In(m.cfg.Location)
	from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, m.cfg.Location)
	return from.Format("2006-01"), from, from.AddDate(0, 1, 0)
}

// Month is the current month: its first moment and the next one's.
func (m *Meter) Month() (from, to time.Time) { _, from, to = m.month(); return from, to }

func (m *Meter) terms(ctx context.Context, account string) (pays bool, free Amount, err error) {
	if account == "" {
		return false, 0, ErrNoAccount
	}
	pays = true
	if m.cfg.Pays != nil {
		if pays, err = m.cfg.Pays(ctx, account); err != nil || !pays {
			return pays, 0, err
		}
	}
	if m.cfg.Free != nil {
		if free, err = m.cfg.Free(ctx, account); err != nil {
			return pays, 0, err
		}
	}
	if free < 0 {
		free = Unlimited
	}
	return pays, free, nil
}

// Balance returns an account's credits.
func (m *Meter) Balance(ctx context.Context, account string) (Balance, error) {
	pays, free, err := m.terms(ctx, account)
	if err != nil {
		return Balance{}, err
	}
	month, _, renews := m.month()
	b := Balance{Pays: pays, Renews: renews}
	if b.Bought, b.FreeUsed, err = m.cfg.Store.Balance(ctx, account, month); err != nil {
		return Balance{}, err
	}
	if free == Unlimited {
		b.Unlimited = true
	} else {
		b.Free = free
	}
	return b, nil
}

// Allow returns ai.ErrOverBudget when the account has no credits left, or,
// for one that doesn't pay, when Config.Unpaid says so.
func (m *Meter) Allow(ctx context.Context, account string) error {
	b, err := m.Balance(ctx, account)
	if err != nil {
		return err
	}
	if !b.Pays && m.cfg.Unpaid != nil {
		return m.cfg.Unpaid.Allow(ctx, account)
	}
	if b.Empty() {
		return ai.ErrOverBudget
	}
	return nil
}

// Use is one recorded AI call.
type Use struct {
	ID       string
	Account  string
	Feature  string
	Model    string
	Tokens   ai.Usage
	Cost     Nano   // what the provider bills
	Charged  Amount // credits taken, 0 for accounts that don't pay
	FromFree Amount // the part taken from the month's free credits
	At       time.Time
}

// Charge records a finished call and takes its price from the account.
func (m *Meter) Charge(ctx context.Context, account, feature, model string, u ai.Usage) (Use, error) {
	use, err := m.record(ctx, account, feature, model, u, false)
	if err != nil || use.pays || m.cfg.Unpaid == nil {
		return use.Use, err
	}
	return use.Use, m.cfg.Unpaid.Spend(ctx, account, u)
}

type recorded struct {
	Use
	pays bool
}

// record is Charge without the limit of those who don't pay. bought leaves the
// month's free credits alone.
func (m *Meter) record(ctx context.Context, account, feature, model string, u ai.Usage, bought bool) (recorded, error) {
	price, err := m.cfg.Prices.Of(model)
	if err != nil {
		return recorded{}, err
	}
	pays, free, err := m.terms(ctx, account)
	if err != nil {
		return recorded{}, err
	}
	if bought {
		free = 0
	}
	month, _, _ := m.month()
	use := Use{ID: newID(), Account: account, Feature: feature, Model: model, Tokens: u, Cost: price.Cost(u), At: m.cfg.Now()}
	if pays {
		set, err := m.Settings(ctx)
		if err != nil {
			return recorded{}, err
		}
		use.Charged = m.credits(set.Profit.Sell(use.Cost))
	}
	use, err = m.cfg.Store.Record(ctx, use, month, free)
	return recorded{use, pays}, err
}

// Estimate is what a call that uses u would take from an account that pays,
// at the current profit. Show it before a call that costs a lot, such as a
// picture.
func (m *Meter) Estimate(ctx context.Context, model string, u ai.Usage) (Amount, error) {
	price, err := m.cfg.Prices.Of(model)
	if err != nil {
		return 0, err
	}
	set, err := m.Settings(ctx)
	if err != nil {
		return 0, err
	}
	return m.credits(set.Profit.Sell(price.Cost(u))), nil
}

// credits turns a selling price into credits, rounded up.
func (m *Meter) credits(sell Nano) Amount {
	n := new(big.Int).Mul(big.NewInt(int64(sell)), big.NewInt(int64(Credit)))
	n.Add(n, big.NewInt(int64(m.cfg.CreditValue)-1))
	return Amount(n.Div(n, big.NewInt(int64(m.cfg.CreditValue))).Int64())
}

// Kinds of Entry.
const (
	Bought   = "bought"
	Given    = "given"
	Adjusted = "adjusted"
)

// Entry adds credits to an account, or takes them away.
type Entry struct {
	// ID makes adding idempotent: "invoice:<id>" adds a paid invoice's
	// credits once however often it is reported. Empty: a new one.
	ID      string
	Account string
	Kind    string
	Amount  Amount
	Note    string
	By      string
	At      time.Time
}

// Add adds credits. added is false when the entry's ID was used before.
func (m *Meter) Add(ctx context.Context, e Entry) (added bool, err error) {
	if e.Account == "" {
		return false, ErrNoAccount
	}
	if e.Amount == 0 || (e.Kind != Adjusted && e.Amount < 0) {
		return false, fmt.Errorf("%w: amount", ErrInvalid)
	}
	switch e.Kind {
	case Bought, Given, Adjusted:
	default:
		return false, fmt.Errorf("%w: kind %q", ErrInvalid, e.Kind)
	}
	if e.ID == "" {
		e.ID = newID()
	}
	if e.At.IsZero() {
		e.At = m.cfg.Now()
	}
	return m.cfg.Store.Add(ctx, e)
}

// Entries lists an account's added credits, newest first ("" for every
// account).
func (m *Meter) Entries(ctx context.Context, account string, limit, offset int) ([]Entry, int, error) {
	return m.cfg.Store.Entries(ctx, account, limit, offset)
}

// Total sums recorded calls.
type Total struct {
	Key      string // the account, feature or model, as asked
	Calls    int
	Tokens   ai.Usage
	Cost     Nano
	Charged  Amount
	FromFree Amount
}

// Income is what the charged credits are worth at the selling price. Free
// credits brought no money in: see Total.FromFree.
func (m *Meter) Income(a Amount) Nano {
	n := new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(m.cfg.CreditValue)))
	return Nano(n.Div(n, big.NewInt(int64(Credit))).Int64())
}

// Ways to group Totals.
const (
	ByAccount = "account"
	ByFeature = "feature"
	ByModel   = "model"
)

// Query selects recorded calls. Zero values select everything.
type Query struct {
	Account, Feature string
	From, To         time.Time // To is not included
	Limit, Offset    int
}

// Totals sums the calls by account, feature or model, the most expensive
// first.
func (m *Meter) Totals(ctx context.Context, by string, q Query) ([]Total, error) {
	switch by {
	case ByAccount, ByFeature, ByModel:
		return m.cfg.Store.Totals(ctx, by, q)
	}
	return nil, fmt.Errorf("%w: totals by %q", ErrInvalid, by)
}

// Uses lists the calls, newest first, and how many there are.
func (m *Meter) Uses(ctx context.Context, q Query) ([]Use, int, error) {
	return m.cfg.Store.Uses(ctx, q)
}

// Budget is an ai.Budget that spends credits. The budget key is the account.
// It fails when the model has no price, so a wrong model is found at start.
func (m *Meter) Budget(feature, model string) (ai.Budget, error) {
	if _, err := m.cfg.Prices.Of(model); err != nil {
		return nil, err
	}
	return budget{m, feature, model}, nil
}

type budget struct {
	m              *Meter
	feature, model string
}

func (b budget) Allow(ctx context.Context, key string) error { return b.m.Allow(ctx, key) }

func (b budget) Spend(ctx context.Context, key string, u ai.Usage) error {
	// the tokens are spent also when the person has closed the page
	_, err := b.m.Charge(context.WithoutCancel(ctx), key, b.feature, b.model, u)
	return err
}

// BoughtBudget is a Budget for costly work, such as pictures, that nobody
// gets for free: it takes only credits that were bought or given, never the
// month's free ones, and refuses accounts that don't pay. typical is what one
// call uses, such as gemini.Typical: an account needs enough for it before
// the call, so that it can't use much more than it has.
func (m *Meter) BoughtBudget(feature, model string, typical ai.Usage) (ai.Budget, error) {
	if _, err := m.cfg.Prices.Of(model); err != nil {
		return nil, err
	}
	return boughtBudget{m, feature, model, typical}, nil
}

type boughtBudget struct {
	m              *Meter
	feature, model string
	typical        ai.Usage
}

func (b boughtBudget) Allow(ctx context.Context, key string) error {
	have, err := b.m.Balance(ctx, key)
	if err != nil {
		return err
	}
	need, err := b.m.Estimate(ctx, b.model, b.typical)
	if err != nil {
		return err
	}
	if !have.Pays || have.Bought < need {
		return ai.ErrOverBudget
	}
	return nil
}

func (b boughtBudget) Spend(ctx context.Context, key string, u ai.Usage) error {
	_, err := b.m.record(context.WithoutCancel(ctx), key, b.feature, b.model, u, true)
	return err
}

// PaidBy is an ai.Budget for work the app does for its customers at its own
// expense: the calls are recorded on payer, which should not be an account
// that pays, and cost the customer nothing. The budget key is the customer.
// Config.Unpaid holds each one to its limit, apart from its other use, so
// one customer can't use it all up.
func (m *Meter) PaidBy(payer, feature, model string) (ai.Budget, error) {
	if payer == "" {
		return nil, ErrNoAccount
	}
	if _, err := m.cfg.Prices.Of(model); err != nil {
		return nil, err
	}
	return paidBy{m, payer, feature, model}, nil
}

type paidBy struct {
	m                     *Meter
	payer, feature, model string
}

func (b paidBy) Allow(ctx context.Context, key string) error {
	if b.m.cfg.Unpaid == nil {
		return nil
	}
	return b.m.cfg.Unpaid.Allow(ctx, b.feature+":"+key)
}

func (b paidBy) Spend(ctx context.Context, key string, u ai.Usage) error {
	ctx = context.WithoutCancel(ctx)
	_, err := b.m.record(ctx, b.payer, b.feature, b.model, u, false)
	if b.m.cfg.Unpaid != nil {
		err = errors.Join(err, b.m.cfg.Unpaid.Spend(ctx, b.feature+":"+key, u))
	}
	return err
}

type accountKey struct{}

// For returns ctx in which Provider calls are paid by account.
func For(ctx context.Context, account string) context.Context {
	return context.WithValue(ctx, accountKey{}, account)
}

// Account returns the account set with For, or "".
func Account(ctx context.Context) string {
	a, _ := ctx.Value(accountKey{}).(string)
	return a
}

// Provider returns p for one feature, charging each call to the account set
// with For. Without credits a call returns ai.ErrOverBudget and never
// reaches p. model must be the one p uses.
func (m *Meter) Provider(p ai.Provider, feature, model string) (ai.Provider, error) {
	if _, err := m.cfg.Prices.Of(model); err != nil {
		return nil, err
	}
	return &provider{m: m, next: p, feature: feature, model: model}, nil
}

// ProviderFor is Provider for one account, whatever For says.
func (m *Meter) ProviderFor(p ai.Provider, feature, model, account string) (ai.Provider, error) {
	if account == "" {
		return nil, ErrNoAccount
	}
	if _, err := m.cfg.Prices.Of(model); err != nil {
		return nil, err
	}
	return &provider{m: m, next: p, feature: feature, model: model, account: account}, nil
}

type provider struct {
	m              *Meter
	next           ai.Provider
	feature, model string
	account        string // "": the one set with For
}

func (p *provider) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	return p.charged(ctx, func() (*ai.Response, error) { return p.next.Complete(ctx, req) })
}

// Stream makes the provider an ai.Streamer. A reply that broke off is charged
// for what it is known to have used.
func (p *provider) Stream(ctx context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	return p.charged(ctx, func() (*ai.Response, error) { return ai.Stream(ctx, p.next, req, onText) })
}

func (p *provider) charged(ctx context.Context, call func() (*ai.Response, error)) (*ai.Response, error) {
	account := p.account
	if account == "" {
		account = Account(ctx)
	}
	if err := p.m.Allow(ctx, account); err != nil {
		return nil, err
	}
	res, err := call()
	if res == nil || (err != nil && res.Usage.Total() == 0) {
		return res, err
	}
	// the answer is paid for by the app either way: hand it over
	if _, cerr := p.m.Charge(context.WithoutCancel(ctx), account, p.feature, p.model, res.Usage); cerr != nil {
		p.m.cfg.OnError(account, p.feature, cerr)
	}
	return res, err
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
