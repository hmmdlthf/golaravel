package payment

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Promo codes
//
// A promo code takes a percentage or an amount off. Put what the customer
// typed in CheckoutRequest.PromoCode or SubscriptionRequest.PromoCode: the
// manager checks the code and lowers the price, so one-off payments and
// saved-card subscriptions work with every gateway. A subscription the
// gateway runs needs Features.Discounts.

// ErrPromoCode wraps every reason a promo code can't be used. The message is
// fit to show to the customer.
var ErrPromoCode = errors.New("promo code")

// PromoCode is a discount customers get by typing a code.
type PromoCode struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	// Code is stored in capitals; customers may type it in any case.
	Code string `json:"code"`
	// Percent (1 to 99) or AmountOff (in Currency's minor units) is taken off.
	Percent   int    `json:"percent,omitempty"`
	AmountOff int64  `json:"amount_off,omitempty"`
	Currency  string `json:"currency,omitempty"`
	// Periods is how many periods of a subscription are discounted; 0 means
	// all of them.
	Periods int `json:"periods,omitempty"`
	// References limits the code to these orders or plans.
	References []string `json:"references,omitempty"`
	MinAmount  int64    `json:"min_amount,omitempty"` // in Currency, which it needs
	// MaxUses is how often the code can be used in all; 0 is without limit.
	MaxUses int `json:"max_uses,omitempty"`
	// OncePerCustomer and NewCustomersOnly go by the customer's email.
	OncePerCustomer  bool       `json:"once_per_customer,omitempty"`
	NewCustomersOnly bool       `json:"new_customers_only,omitempty"`
	StartsAt         *time.Time `json:"starts_at,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	// Disabled stops the code. Codes aren't deleted, because payments refer
	// to them.
	Disabled  bool              `json:"disabled,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
	Version   int               `json:"version"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Label describes the discount, for example "20% off" or "USD 5.00 off".
func (c *PromoCode) Label() string {
	if c.Percent > 0 {
		return fmt.Sprintf("%d%% off", c.Percent)
	}
	return FormatMoney(c.AmountOff, c.Currency) + " off"
}

func normCode(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func (c *PromoCode) validate() error {
	c.Code, c.Currency = normCode(c.Code), normCurrency(c.Currency)
	if n := len(c.Code); n < 2 || n > 50 || strings.Trim(c.Code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return errors.New("payment: a promo code has 2 to 50 letters, digits, - or _")
	}
	switch {
	case (c.Percent == 0) == (c.AmountOff == 0):
		return errors.New("payment: a promo code takes either a percentage or an amount off")
	case c.Percent < 0 || c.Percent > 99:
		return errors.New("payment: a promo code takes 1 to 99 percent off")
	case c.AmountOff < 0 || c.MinAmount < 0 || c.MaxUses < 0 || c.Periods < 0:
		return errors.New("payment: a promo code can't have negative numbers")
	case (c.AmountOff > 0 || c.MinAmount > 0) && len(c.Currency) != 3:
		return errors.New("payment: a promo code with an amount needs a 3-letter Currency")
	}
	return nil
}

func discount(amount int64, percent int, off int64) int64 {
	if percent > 0 {
		return amount/100*int64(percent) + amount%100*int64(percent)/100
	}
	return off
}

// SubscriptionDiscount is the promo code a subscription started with.
type SubscriptionDiscount struct {
	PromoCodeID string `json:"promo_code_id"`
	Code        string `json:"code"`
	Percent     int    `json:"percent,omitempty"`
	AmountOff   int64  `json:"amount_off,omitempty"`
	Periods     int    `json:"periods,omitempty"` // 0 = every period
}

// AmountFor is what a period costs (the first is 1), with the discount.
func (s *Subscription) AmountFor(period int) int64 {
	d := s.Discount
	if d == nil || d.Periods > 0 && period > d.Periods {
		return s.Amount
	}
	return s.Amount - discount(s.Amount, d.Percent, d.AmountOff)
}

// PromoUseStatus is where one use of a code stands.
type PromoUseStatus string

const (
	PromoHeld     PromoUseStatus = "held"     // at the checkout
	PromoUsed     PromoUseStatus = "used"     // paid, or subscribed
	PromoReleased PromoUseStatus = "released" // the checkout failed
)

// promoHold is how long a started checkout counts as a use. Someone who pays
// later still gets the discount.
const promoHold = time.Hour

// PromoUse is one use of a code.
type PromoUse struct {
	SubjectID   string         `json:"subject_id"` // the payment or subscription
	PromoCodeID string         `json:"promo_code_id"`
	TenantID    string         `json:"tenant_id,omitempty"`
	Customer    string         `json:"customer,omitempty"` // email, lower case
	Discount    int64          `json:"discount"`           // on the payment, or the first period
	Currency    string         `json:"currency"`
	Status      PromoUseStatus `json:"status"`
	Mode        Mode           `json:"mode"`
	CreatedAt   time.Time      `json:"created_at"`
}

// PromoCount selects the uses that count against a limit: the used ones, and
// those held since HeldSince.
type PromoCount struct {
	PromoCodeID string
	Customer    string // empty for all
	Mode        Mode
	HeldSince   time.Time
}

// PromoCodeQuery filters PromoCodes. TenantID and AllTenants are set by the
// manager from the call's scope.
type PromoCodeQuery struct {
	TenantID   string
	AllTenants bool
	Search     string
	Page       int
	PerPage    int
}

// PromoStore keeps promo codes and their uses. MemoryStore and SQLStore
// implement it.
type PromoStore interface {
	// CreatePromoCode fails when the tenant already has the code.
	CreatePromoCode(ctx context.Context, c *PromoCode) error
	// UpdatePromoCode saves c if its Version is still the stored one, and
	// raises it; otherwise it returns ErrVersionConflict.
	UpdatePromoCode(ctx context.Context, c *PromoCode) error
	PromoCode(ctx context.Context, id string) (*PromoCode, error)
	PromoCodeByCode(ctx context.Context, tenantID, code string) (*PromoCode, error)
	// PromoCodes lists newest first.
	PromoCodes(ctx context.Context, q PromoCodeQuery) ([]*PromoCode, int, error)
	CreatePromoUse(ctx context.Context, u *PromoUse) error
	SetPromoUse(ctx context.Context, subjectID string, status PromoUseStatus) error
	PromoUses(ctx context.Context, promoCodeID string, page, perPage int) ([]*PromoUse, int, error)
	CountPromoUses(ctx context.Context, q PromoCount) (int, error)
	ClearPromoTestData(ctx context.Context, tenantID string) error
}

// ---- memory store ---------------------------------------------------------------

type promoMem struct {
	mu    sync.RWMutex
	codes map[string]*PromoCode
	uses  map[string]*PromoUse
}

func (s *MemoryStore) CreatePromoCode(_ context.Context, c *PromoCode) error {
	m := &s.promos
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.codes {
		if x.ID == c.ID || x.TenantID == c.TenantID && x.Code == c.Code {
			return errors.New("payment: duplicate promo code")
		}
	}
	if m.codes == nil {
		m.codes = map[string]*PromoCode{}
	}
	m.codes[c.ID] = jsonClone(c)
	return nil
}

func (s *MemoryStore) UpdatePromoCode(_ context.Context, c *PromoCode) error {
	m := &s.promos
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.codes[c.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != c.Version {
		return ErrVersionConflict
	}
	for _, x := range m.codes {
		if x.ID != c.ID && x.TenantID == c.TenantID && x.Code == c.Code {
			return errors.New("payment: duplicate promo code")
		}
	}
	c.Version++
	m.codes[c.ID] = jsonClone(c)
	return nil
}

func (s *MemoryStore) PromoCode(_ context.Context, id string) (*PromoCode, error) {
	m := &s.promos
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c, ok := m.codes[id]; ok {
		return jsonClone(c), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PromoCodeByCode(_ context.Context, tenantID, code string) (*PromoCode, error) {
	m := &s.promos
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.codes {
		if c.TenantID == tenantID && c.Code == code {
			return jsonClone(c), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PromoCodes(_ context.Context, q PromoCodeQuery) ([]*PromoCode, int, error) {
	m := &s.promos
	m.mu.RLock()
	var out []*PromoCode
	for _, c := range m.codes {
		if (q.AllTenants || c.TenantID == q.TenantID) && matches(q.Search, c.ID, c.Code) {
			out = append(out, jsonClone(c))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return page(out, q.Page, q.PerPage), len(out), nil
}

func (s *MemoryStore) CreatePromoUse(_ context.Context, u *PromoUse) error {
	m := &s.promos
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uses == nil {
		m.uses = map[string]*PromoUse{}
	}
	if _, ok := m.uses[u.SubjectID]; ok {
		return errors.New("payment: duplicate promo code use")
	}
	m.uses[u.SubjectID] = jsonClone(u)
	return nil
}

func (s *MemoryStore) SetPromoUse(_ context.Context, subjectID string, status PromoUseStatus) error {
	m := &s.promos
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.uses[subjectID]; ok {
		u.Status = status
	}
	return nil
}

func (s *MemoryStore) PromoUses(_ context.Context, promoCodeID string, pageN, perPage int) ([]*PromoUse, int, error) {
	m := &s.promos
	m.mu.RLock()
	var out []*PromoUse
	for _, u := range m.uses {
		if u.PromoCodeID == promoCodeID {
			out = append(out, jsonClone(u))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].SubjectID > out[j].SubjectID
	})
	return page(out, pageN, perPage), len(out), nil
}

func (s *MemoryStore) CountPromoUses(_ context.Context, q PromoCount) (int, error) {
	m := &s.promos
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, u := range m.uses {
		if u.PromoCodeID == q.PromoCodeID && (q.Customer == "" || u.Customer == q.Customer) && u.Mode == q.Mode &&
			(u.Status == PromoUsed || u.Status == PromoHeld && !u.CreatedAt.Before(q.HeldSince)) {
			n++
		}
	}
	return n, nil
}

func (s *MemoryStore) ClearPromoTestData(_ context.Context, tenantID string) error {
	m := &s.promos
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, u := range m.uses {
		if u.TenantID == tenantID && u.Mode != ModeLive {
			delete(m.uses, id)
		}
	}
	return nil
}

// ---- manager --------------------------------------------------------------------

// SavePromoCode creates a promo code, or updates it when it has an ID.
// Payments and subscriptions that already have the discount keep it.
func (m *Manager) SavePromoCode(ctx context.Context, c *PromoCode) error {
	sc, err := m.scope(ctx)
	if err != nil {
		return err
	}
	if err := c.validate(); err != nil {
		return err
	}
	now := time.Now()
	c.UpdatedAt = now
	if c.ID != "" {
		old, err := m.PromoCode(ctx, c.ID)
		if err != nil {
			return err
		}
		if old.Code != c.Code {
			if x, err := m.promos.PromoCodeByCode(ctx, old.TenantID, c.Code); err == nil && x.ID != c.ID {
				return fmt.Errorf("payment: the promo code %s already exists", c.Code)
			}
		}
		c.TenantID, c.CreatedAt = old.TenantID, old.CreatedAt
		for attempt := 0; ; attempt++ { // someone using the code meanwhile raises the version too
			c.Version = old.Version
			err := m.promos.UpdatePromoCode(ctx, c)
			if !errors.Is(err, ErrVersionConflict) || attempt == 5 {
				return err
			}
			if old, err = m.PromoCode(ctx, c.ID); err != nil {
				return err
			}
		}
	}
	if sc.all && c.TenantID == "" || !sc.all {
		c.TenantID = sc.tenant
	}
	if _, err := m.promos.PromoCodeByCode(ctx, c.TenantID, c.Code); err == nil {
		return fmt.Errorf("payment: the promo code %s already exists", c.Code)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	c.ID, c.CreatedAt, c.Version = NewID("promo"), now, 0
	return m.promos.CreatePromoCode(ctx, c)
}

// PromoCode returns a promo code by its id.
func (m *Manager) PromoCode(ctx context.Context, id string) (*PromoCode, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	c, err := m.promos.PromoCode(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sc.owns(c.TenantID) {
		return nil, ErrNotFound
	}
	return c, nil
}

// PromoCodes lists the scope's promo codes, newest first.
func (m *Manager) PromoCodes(ctx context.Context, q PromoCodeQuery) ([]*PromoCode, int, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := m.promos.PromoCodes(ctx, q)
	return keepOwned(sc, list, func(c *PromoCode) string { return c.TenantID }), n, err
}

// PromoUses lists who used a code, newest first.
func (m *Manager) PromoUses(ctx context.Context, id string, page, perPage int) ([]*PromoUse, int, error) {
	if _, err := m.PromoCode(ctx, id); err != nil {
		return nil, 0, err
	}
	return m.promos.PromoUses(ctx, id, page, perPage)
}

// PromoCheck asks what a code would take off.
type PromoCheck struct {
	GatewayID string // where the customer will pay
	Code      string
	Reference string
	Amount    int64
	Currency  string
	Email     string // may be empty while it isn't known yet
}

// PromoQuote is the answer to CheckPromoCode.
type PromoQuote struct {
	Code     *PromoCode
	Discount int64
	Total    int64
}

// CheckPromoCode tells what a code takes off, to show in a cart. The code is
// checked again at the checkout. A code that can't be used gives an error
// that wraps ErrPromoCode.
func (m *Manager) CheckPromoCode(ctx context.Context, q PromoCheck) (*PromoQuote, error) {
	cfg, err := m.store.Gateway(ctx, q.GatewayID)
	if err != nil {
		return nil, err
	}
	return m.quotePromo(ctx, cfg, q, false)
}

func (m *Manager) quotePromo(ctx context.Context, cfg *GatewayConfig, q PromoCheck, paying bool) (*PromoQuote, error) {
	bad := func(msg string, args ...any) (*PromoQuote, error) {
		return nil, fmt.Errorf("%w: "+msg, append([]any{ErrPromoCode}, args...)...)
	}
	c, err := m.promos.PromoCodeByCode(ctx, cfg.TenantID, normCode(q.Code))
	if errors.Is(err, ErrNotFound) {
		return bad("this code doesn't exist")
	}
	if err != nil {
		return nil, err
	}
	now, cur, email := time.Now(), normCurrency(q.Currency), strings.ToLower(strings.TrimSpace(q.Email))
	switch {
	case c.Disabled || c.ExpiresAt != nil && !now.Before(*c.ExpiresAt):
		return bad("this code has expired")
	case c.StartsAt != nil && now.Before(*c.StartsAt):
		return bad("this code can't be used yet")
	case len(c.References) > 0 && !slices.Contains(c.References, q.Reference):
		return bad("this code isn't for this purchase")
	case c.Currency != "" && c.Currency != cur:
		return bad("this code only works for prices in %s", c.Currency)
	case q.Amount < c.MinAmount:
		return bad("this code needs a purchase of at least %s", FormatMoney(c.MinAmount, c.Currency))
	case paying && email == "" && (c.OncePerCustomer || c.NewCustomersOnly):
		return bad("this code needs your email address")
	}
	count := PromoCount{PromoCodeID: c.ID, Mode: cfg.Mode, HeldSince: now.Add(-promoHold)}
	if c.MaxUses > 0 {
		if n, err := m.promos.CountPromoUses(ctx, count); err != nil {
			return nil, err
		} else if n >= c.MaxUses {
			return bad("this code has been used up")
		}
	}
	if c.OncePerCustomer && email != "" {
		count.Customer = email
		if n, err := m.promos.CountPromoUses(ctx, count); err != nil {
			return nil, err
		} else if n > 0 {
			return bad("you have already used this code")
		}
	}
	if c.NewCustomersOnly && email != "" {
		pays, _, err := m.store.Payments(ctx, PaymentQuery{Search: email, Mode: cfg.Mode})
		if err != nil {
			return nil, err
		}
		for _, p := range pays {
			if p.Status.Successful() && strings.EqualFold(p.CustomerEmail, email) {
				return bad("this code is for new customers")
			}
		}
	}
	off := discount(q.Amount, c.Percent, c.AmountOff)
	if off >= q.Amount {
		return bad("this code is worth more than the purchase")
	}
	return &PromoQuote{Code: c, Discount: off, Total: q.Amount - off}, nil
}

// takePromo checks a code and holds one use of it for a payment or
// subscription. The use is stored before the code's version is raised, so of
// two servers giving out the last one, the second has to count again.
func (m *Manager) takePromo(ctx context.Context, cfg *GatewayConfig, q PromoCheck, subjectID string) (*PromoQuote, error) {
	defer m.lock("promo:" + cfg.TenantID + ":" + normCode(q.Code))()
	for attempt := 0; ; attempt++ {
		quote, err := m.quotePromo(ctx, cfg, q, true)
		if err != nil {
			return nil, err
		}
		if attempt == 0 {
			err = m.promos.CreatePromoUse(ctx, &PromoUse{SubjectID: subjectID, PromoCodeID: quote.Code.ID, TenantID: cfg.TenantID,
				Customer: strings.ToLower(strings.TrimSpace(q.Email)), Discount: quote.Discount, Currency: normCurrency(q.Currency),
				Status: PromoHeld, Mode: cfg.Mode, CreatedAt: time.Now()})
		} else {
			err = m.promos.SetPromoUse(ctx, subjectID, PromoHeld)
		}
		if err != nil {
			return nil, err
		}
		if err = m.promos.UpdatePromoCode(ctx, quote.Code); err == nil {
			return quote, nil
		}
		m.settlePromo(ctx, subjectID, PromoReleased)
		if !errors.Is(err, ErrVersionConflict) || attempt == 20 {
			return nil, err
		}
		time.Sleep(time.Duration(5+rand.IntN(20*(attempt+1))) * time.Millisecond)
	}
}

// settlePromo counts a use, or gives it back.
func (m *Manager) settlePromo(ctx context.Context, subjectID string, status PromoUseStatus) {
	if err := m.promos.SetPromoUse(ctx, subjectID, status); err != nil {
		m.log.Warn("payment: could not update a promo code's use", "subject", subjectID, "status", status, "error", err)
	}
}

func (m *Manager) paymentPromo(ctx context.Context, p *Payment) {
	switch {
	case p.PromoCodeID == "":
	case p.Status.Successful(), p.Status == StatusAuthorized:
		m.settlePromo(ctx, p.ID, PromoUsed)
	case p.Status.Final():
		m.settlePromo(ctx, p.ID, PromoReleased)
	}
}

func (m *Manager) subscriptionPromo(ctx context.Context, s *Subscription, from SubscriptionStatus) {
	switch {
	case s.Discount == nil || from != SubPending && from != SubFailed && from != "":
	case s.Status == SubActive || s.Status == SubPastDue:
		m.settlePromo(ctx, s.ID, PromoUsed)
	case s.Status.Final():
		m.settlePromo(ctx, s.ID, PromoReleased)
	}
}

func (q *PromoQuote) subscription() *SubscriptionDiscount {
	return &SubscriptionDiscount{PromoCodeID: q.Code.ID, Code: q.Code.Code, Percent: q.Code.Percent, AmountOff: q.Code.AmountOff, Periods: q.Code.Periods}
}
