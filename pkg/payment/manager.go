package payment

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/events"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// Encrypter protects secret settings at rest. session.Encrypter fits.
type Encrypter interface {
	Encrypt(plaintext []byte) (string, error)
	Decrypt(ciphertext string) ([]byte, error)
}

// MaskedValue stands in for a secret when settings are shown; saving it
// back (or leaving the field blank) keeps the stored secret.
const MaskedValue = "••••••••"

const encPrefix = "enc:"

// Events fired on the manager's dispatcher. Every status change fires
// EventUpdated and "payment." + the new status ("payment.paid", ...).
const (
	EventUpdated = "payment.updated"
	EventCreated = "payment.created"
)

// StatusEvent is the payload of payment events.
type StatusEvent struct {
	Payment *Payment
	From    Status
	Source  string // "checkout", "webhook", "return", "sync", "refund", "capture", "cancel"
}

// Options configure a Manager.
type Options struct {
	// Store persists gateways and payments; defaults to a MemoryStore.
	Store Store
	// Registry holds the drivers; defaults to DefaultRegistry().
	Registry *Registry
	// BaseURL is the application's public URL ("https://shop.example.com"),
	// used to build the return and webhook URLs handed to gateways.
	BaseURL string
	// Prefix is where Routes mounts the payment endpoints; default "/payments".
	Prefix string
	// Encrypter encrypts secret settings. Without one they are stored as
	// typed, which is fine only for tests.
	Encrypter Encrypter
	// HTTPClient is used by drivers for outbound calls.
	HTTPClient *http.Client
	// Events receives payment events; defaults to a private dispatcher.
	Events *events.Dispatcher
	// Logger reports background problems (auto-capture failures and such).
	Logger *slog.Logger
	// Tenancy keeps gateways, payments, saved methods and subscriptions per
	// tenant: each tenant configures its own gateways and sees only its own
	// records. See ForPlatform and ForTenant.
	Tenancy bool
	// BaseURLFor gives a tenant's public URL (its custom domain or
	// subdomain), used for the return and webhook URLs of its payments.
	// Empty answers, and the platform (""), use BaseURL.
	BaseURLFor func(ctx context.Context, tenantID string) string
	// Environment is where the app runs ("production", "staging", "local"),
	// default $APP_ENV. Outside "production" live mode is refused (saving a
	// live gateway, and using one, say from a copied database) unless
	// AllowLive or PAYMENT_ALLOW_LIVE=true. Empty means no guard.
	Environment string
	// AllowLive permits live mode outside production.
	AllowLive bool
	// SkipGoLiveChecklist lets a gateway switch to live mode without passing
	// ReadyForLive. Leave it off in apps; it is meant for tests and imports.
	SkipGoLiveChecklist bool
	// PayoutStore keeps payouts. Defaults to Store when it implements
	// PayoutStore (MemoryStore and SQLStore do).
	PayoutStore PayoutStore
	// DisputeStore keeps disputes. Defaults to Store when it implements
	// DisputeStore (MemoryStore and SQLStore do).
	DisputeStore DisputeStore
	// PromoStore keeps promo codes. Defaults to Store when it implements
	// PromoStore (MemoryStore and SQLStore do).
	PromoStore PromoStore
	// PayoutDailyLimit, when set, caps what one payout account may receive
	// per day in a currency (minor units; 0 means no cap), to limit the
	// damage of a bug or a compromised admin account.
	PayoutDailyLimit func(ctx context.Context, a *PayoutAccount, currency string) int64
}

// Manager runs payments through configured gateways.
type Manager struct {
	env       string
	allowLive bool
	skipCheck bool
	store     Store // scoped: every access is checked against the call's tenant
	raw       Store
	tenancy   bool
	registry  *Registry
	baseURL   string
	baseFor   func(ctx context.Context, tenantID string) string
	prefix    string
	enc       Encrypter
	client    *http.Client
	events    *events.Dispatcher
	log       *slog.Logger
	payouts   PayoutStore
	disputes  DisputeStore
	promos    PromoStore
	dailyCap  func(ctx context.Context, a *PayoutAccount, currency string) int64

	mu    sync.Mutex
	cache map[string]cachedGateway
	locks map[string]*sync.Mutex
	hooks []func(ctx context.Context, e StatusEvent)
}

type cachedGateway struct {
	stamp time.Time
	gw    Gateway
}

// NewManager creates a manager.
func NewManager(opts Options) *Manager {
	m := &Manager{
		raw:       opts.Store,
		env:       Pick(opts.Environment, os.Getenv("APP_ENV")),
		allowLive: opts.AllowLive || envTrue("PAYMENT_ALLOW_LIVE"),
		skipCheck: opts.SkipGoLiveChecklist,
		tenancy:   opts.Tenancy,
		baseFor:   opts.BaseURLFor,
		registry:  opts.Registry,
		baseURL:   strings.TrimRight(opts.BaseURL, "/"),
		prefix:    "/" + strings.Trim(opts.Prefix, "/"),
		enc:       opts.Encrypter,
		client:    opts.HTTPClient,
		events:    opts.Events,
		log:       opts.Logger,
		cache:     map[string]cachedGateway{},
		locks:     map[string]*sync.Mutex{},
	}
	if m.raw == nil {
		m.raw = NewMemoryStore()
	}
	m.payouts, m.dailyCap = opts.PayoutStore, opts.PayoutDailyLimit
	if m.payouts == nil {
		if ps, ok := m.raw.(PayoutStore); ok {
			m.payouts = ps
		} else {
			m.payouts = NewMemoryStore()
		}
	}
	if m.disputes = opts.DisputeStore; m.disputes == nil {
		if ds, ok := m.raw.(DisputeStore); ok {
			m.disputes = ds
		} else {
			m.disputes = NewMemoryStore()
		}
	}
	if m.promos = opts.PromoStore; m.promos == nil {
		if ps, ok := m.raw.(PromoStore); ok {
			m.promos = ps
		} else {
			m.promos = NewMemoryStore()
		}
	}
	m.store = &scopedStore{m: m, raw: m.raw}
	if m.registry == nil {
		m.registry = DefaultRegistry()
	}
	if opts.Prefix == "" {
		m.prefix = "/payments"
	}
	if m.client == nil {
		m.client = &http.Client{Timeout: 30 * time.Second}
	}
	if m.events == nil {
		m.events = events.NewDispatcher()
	}
	if m.log == nil {
		m.log = slog.Default()
	}
	return m
}

// Environment is where the app runs, from Options.Environment or $APP_ENV.
func (m *Manager) Environment() string { return m.env }

// LiveAllowed reports whether gateways may run in live mode here: in
// production, when no environment is set, or when explicitly allowed.
func (m *Manager) LiveAllowed() bool {
	return m.allowLive || m.env == "" || strings.EqualFold(m.env, "production")
}

func envTrue(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Store returns the store, scoped like the manager's own calls: with
// Tenancy on, it only reaches the records of the context's tenant.
func (m *Manager) Store() Store { return m.store }

// Registry returns the driver registry.
func (m *Manager) Registry() *Registry { return m.registry }

// Prefix returns the route prefix ("/payments").
func (m *Manager) Prefix() string { return m.prefix }

// Events returns the dispatcher payment events go to.
func (m *Manager) Events() *events.Dispatcher { return m.events }

// RegisterDriver installs a driver in this manager's registry.
func (m *Manager) RegisterDriver(d *Driver) { m.registry.Register(d) }

// Drivers lists the installed drivers.
func (m *Manager) Drivers() []*Driver { return m.registry.Drivers() }

// OnStatusChange runs fn after every status change, in the request that
// caused it. Use it (or the events) to fulfil orders.
func (m *Manager) OnStatusChange(fn func(ctx context.Context, e StatusEvent)) {
	m.mu.Lock()
	m.hooks = append(m.hooks, fn)
	m.mu.Unlock()
}

// ---- gateways ---------------------------------------------------------------

var gatewayID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// SaveGateway creates or updates a configured gateway. Secret settings left
// blank (or sent back as MaskedValue) keep their stored value.
func (m *Manager) SaveGateway(ctx context.Context, g *GatewayConfig) error {
	return m.saveGateway(ctx, g, nil, nil)
}

// saveGateway is SaveGateway; state may add to the gateway's state before
// the go-live checklist runs, and saved runs once it is stored.
func (m *Manager) saveGateway(ctx context.Context, g *GatewayConfig, state func(*GatewayConfig), saved func()) error {
	sc, err := m.scope(ctx)
	if err != nil {
		return err
	}
	if m.tenancy {
		if err := m.gatewayOwner(ctx, sc, g); err != nil {
			return err
		}
	} else if g.ID == "" {
		g.ID = NewID("gw")
	}
	if !gatewayID.MatchString(g.ID) {
		return fmt.Errorf("payment: gateway id %q must be lowercase letters, digits, - or _", g.ID)
	}
	d, ok := m.registry.Driver(g.Driver)
	if !ok {
		return fmt.Errorf("payment: no %q driver is installed", g.Driver)
	}
	if g.Mode == "" {
		g.Mode = ModeTest
	}
	if g.Mode != ModeTest && g.Mode != ModeLive {
		return fmt.Errorf("payment: mode must be test or live")
	}
	if g.Mode == ModeLive && !m.LiveAllowed() {
		return ErrLiveNotAllowed
	}
	if g.Name == "" {
		g.Name = d.Label
	}
	old, err := m.store.Gateway(ctx, g.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		old = nil
		g.CreatedAt = time.Now()
	case err != nil:
		return err
	default:
		g.CreatedAt = old.CreatedAt
		if old.Driver != g.Driver {
			old = nil // a different driver's secrets do not carry over
		}
	}
	// the submitted sets: ModeSettings for any mode, Settings for g.Mode
	submitted := map[Mode]map[string]string{}
	for mode, set := range g.ModeSettings {
		submitted[mode] = set
	}
	if g.Settings != nil {
		submitted[g.Mode] = g.Settings
	}
	stored := map[Mode]map[string]string{}
	for _, mode := range []Mode{ModeTest, ModeLive} {
		var prev map[string]string
		if old != nil {
			prev = old.ModeSettings[mode]
		}
		in, given := submitted[mode]
		if !given {
			if prev != nil {
				stored[mode] = cloneMap(prev) // untouched: kept as stored
			}
			continue
		}
		plain := map[string]string{}
		for _, f := range d.Fields { // only known fields are kept
			if v, ok := in[f.Name]; ok {
				plain[f.Name] = strings.TrimSpace(v)
			}
		}
		for _, f := range d.Fields {
			if !f.Secret() {
				continue
			}
			if v := plain[f.Name]; v == "" || v == MaskedValue {
				plain[f.Name] = ""
				if prev[f.Name] != "" {
					dec, err := m.decrypt(prev[f.Name])
					if err != nil {
						return err
					}
					plain[f.Name] = dec
				}
			}
		}
		if err := m.checkSet(d, mode, plain, mode == g.Mode); err != nil {
			return err
		}
		enc := map[string]string{}
		for k, v := range plain {
			if f, ok := d.Field(k); ok && f.Secret() && v != "" {
				if v, err = m.encrypt(v); err != nil {
					return err
				}
			}
			enc[k] = v
		}
		stored[mode] = enc
	}
	// the mode it runs in must be complete and build
	active := map[string]string{}
	for k, v := range stored[g.Mode] {
		if active[k], err = m.decrypt(v); err != nil {
			return err
		}
	}
	if _, given := submitted[g.Mode]; !given {
		if err := m.checkSet(d, g.Mode, active, true); err != nil {
			return err
		}
	}
	if _, err := d.New(Config{GatewayID: g.ID, TenantID: g.TenantID, Mode: g.Mode, Settings: active, HTTPClient: m.client}); err != nil {
		return err
	}
	g.State = nil
	if old != nil {
		g.State = cloneMap(old.State)
	}
	if state != nil {
		state(g)
	}
	if g.Mode == ModeLive && (old == nil || old.Mode != ModeLive) && !m.skipCheck {
		cand := g.clone()
		cand.ModeSettings = stored
		cl, err := m.checklist(ctx, cand, d, stored[ModeLive])
		if err != nil {
			return err
		}
		if !cl.Ready {
			return fmt.Errorf("%w: %s", ErrNotReadyForLive, strings.Join(cl.Missing(), "; "))
		}
	}
	g.ModeSettings = stored
	g.Settings = cloneMap(stored[g.Mode])
	if g.Settings == nil {
		g.Settings = map[string]string{}
	}
	g.UpdatedAt = time.Now()
	if err := m.store.SaveGateway(ctx, g); err != nil {
		return err
	}
	if saved != nil {
		saved()
	}
	m.mu.Lock()
	delete(m.cache, g.ID)
	m.mu.Unlock()
	m.maskConfig(d, g)
	return nil
}

// checkSet validates one mode's settings. The mode the gateway runs in must
// be complete; the other set may be partly filled in (it is checked again
// before the gateway switches to it), but its keys must belong to its mode.
func (m *Manager) checkSet(d *Driver, mode Mode, plain map[string]string, active bool) error {
	if active {
		if err := d.Validate(plain); err != nil {
			if mode == ModeLive {
				return fmt.Errorf("%w (live keys)", err)
			}
			return err
		}
	} else {
		for _, f := range d.Fields {
			v := plain[f.Name]
			if v != "" && f.Type == FieldSelect && len(f.Options) > 0 {
				if _, ok := f.Options[v]; !ok {
					return fmt.Errorf("payment: %s: %q is not an option", f.Label, v)
				}
			}
		}
	}
	if d.CheckKeys != nil {
		if err := d.CheckKeys(mode, plain); err != nil {
			return fmt.Errorf("payment: %s (%s keys): %w", d.Label, mode, err)
		}
	}
	return nil
}

// DeleteGateway removes a configured gateway. Its payments stay.
func (m *Manager) DeleteGateway(ctx context.Context, id string) error {
	m.mu.Lock()
	delete(m.cache, id)
	m.mu.Unlock()
	return m.store.DeleteGateway(ctx, id)
}

// GatewayConfig returns a configured gateway with secrets masked.
func (m *Manager) GatewayConfig(ctx context.Context, id string) (*GatewayConfig, error) {
	g, err := m.store.Gateway(ctx, id)
	if err != nil {
		return nil, err
	}
	if d, ok := m.registry.Driver(g.Driver); ok {
		m.maskConfig(d, g)
	}
	return g, nil
}

// GatewayConfigs lists configured gateways with secrets masked.
func (m *Manager) GatewayConfigs(ctx context.Context) ([]*GatewayConfig, error) {
	gs, err := m.store.Gateways(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range gs {
		if d, ok := m.registry.Driver(g.Driver); ok {
			m.maskConfig(d, g)
		}
	}
	return gs, nil
}

// Option is a gateway a customer can choose at checkout.
type Option struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Driver      string `json:"driver"`
	Logo        string `json:"logo,omitempty"`
	Installment bool   `json:"installments"`
	// Test: the gateway runs in test mode; show "Test mode" at checkout.
	Test bool `json:"test,omitempty"`
}

// Options lists the enabled gateways that accept a currency, for a
// checkout page's payment method picker.
func (m *Manager) Options(ctx context.Context, currency string) ([]Option, error) {
	gs, err := m.store.Gateways(ctx)
	if err != nil {
		return nil, err
	}
	var out []Option
	for _, g := range gs {
		d, ok := m.registry.Driver(g.Driver)
		if !ok || !g.Enabled || d.Features.PayoutsOnly || (currency != "" && !d.SupportsCurrency(currency)) {
			continue
		}
		out = append(out, Option{ID: g.ID, Name: g.Name, Driver: d.Name, Logo: d.Logo, Installment: d.Features.Installments,
			Test: g.Mode != ModeLive})
	}
	return out, nil
}

// TestGateway checks a gateway's credentials when its driver can.
func (m *Manager) TestGateway(ctx context.Context, id string) error {
	gw, _, _, err := m.gateway(ctx, id, false)
	if err != nil {
		return err
	}
	t, ok := gw.(ConnectionTester)
	if !ok {
		return ErrNotSupported
	}
	return t.TestConnection(ctx)
}

// maskConfig hides the secrets of every key set.
func (m *Manager) maskConfig(d *Driver, g *GatewayConfig) {
	g.Settings = m.mask(d, g.Settings)
	for mode, set := range g.ModeSettings {
		g.ModeSettings[mode] = m.mask(d, set)
	}
}

func (m *Manager) mask(d *Driver, settings map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range settings {
		if f, ok := d.Field(k); ok && f.Secret() {
			if v != "" {
				v = MaskedValue
			}
		}
		out[k] = v
	}
	return out
}

func (m *Manager) encrypt(v string) (string, error) {
	if m.enc == nil {
		return v, nil
	}
	s, err := m.enc.Encrypt([]byte(v))
	if err != nil {
		return "", err
	}
	return encPrefix + s, nil
}

func (m *Manager) decrypt(v string) (string, error) {
	if !strings.HasPrefix(v, encPrefix) {
		return v, nil
	}
	if m.enc == nil {
		return "", errors.New("payment: gateway secrets are encrypted but the manager has no Encrypter")
	}
	b, err := m.enc.Decrypt(strings.TrimPrefix(v, encPrefix))
	if err != nil {
		return "", fmt.Errorf("payment: cannot decrypt gateway secret (was the app key changed?): %w", err)
	}
	return string(b), nil
}

// gateway builds (or reuses) the driver instance for a configured gateway.
func (m *Manager) gateway(ctx context.Context, id string, mustBeEnabled bool) (Gateway, *GatewayConfig, *Driver, error) {
	cfg, err := m.store.Gateway(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if mustBeEnabled && !cfg.Enabled {
		return nil, nil, nil, ErrGatewayDisabled
	}
	if cfg.Mode == ModeLive && !m.LiveAllowed() {
		return nil, nil, nil, ErrLiveNotAllowed
	}
	d, ok := m.registry.Driver(cfg.Driver)
	if !ok {
		return nil, nil, nil, fmt.Errorf("payment: gateway %q uses the %q driver, which is not installed", id, cfg.Driver)
	}
	m.mu.Lock()
	c, hit := m.cache[id]
	m.mu.Unlock()
	if hit && c.stamp.Equal(cfg.UpdatedAt) {
		return c.gw, cfg, d, nil
	}
	settings := map[string]string{}
	for k, v := range cfg.Settings {
		if settings[k], err = m.decrypt(v); err != nil {
			return nil, nil, nil, err
		}
	}
	gw, err := d.New(Config{GatewayID: id, TenantID: cfg.TenantID, Mode: cfg.Mode, Settings: settings, HTTPClient: m.client})
	if err != nil {
		return nil, nil, nil, err
	}
	m.mu.Lock()
	m.cache[id] = cachedGateway{stamp: cfg.UpdatedAt, gw: gw}
	m.mu.Unlock()
	return gw, cfg, d, nil
}

// ---- payments ---------------------------------------------------------------

// Payment returns one payment.
func (m *Manager) Payment(ctx context.Context, id string) (*Payment, error) {
	return m.store.Payment(ctx, id)
}

// Payments lists payments.
func (m *Manager) Payments(ctx context.Context, q PaymentQuery) ([]*Payment, int, error) {
	return m.store.Payments(ctx, q)
}

// Logs returns a payment's history, oldest first.
func (m *Manager) Logs(ctx context.Context, id string) ([]*Log, error) {
	return m.store.Logs(ctx, id)
}

// URL builds an absolute URL under the payment routes, on the platform's
// BaseURL.
func (m *Manager) URL(path string, query ...url.Values) string {
	return m.URLFor(context.Background(), "", path, query...)
}

// URLFor builds an absolute URL under the payment routes on a tenant's
// own base URL (Options.BaseURLFor), so its customers stay on its domain.
func (m *Manager) URLFor(ctx context.Context, tenantID, path string, query ...url.Values) string {
	base := m.baseURL
	if tenantID != "" && m.baseFor != nil {
		if b := strings.TrimRight(m.baseFor(ctx, tenantID), "/"); b != "" {
			base = b
		}
	}
	u := base + m.prefix + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 && len(query[0]) > 0 {
		u += "?" + query[0].Encode()
	}
	return u
}

// PayURL is where to send the customer to (re)start a pending payment.
func (m *Manager) PayURL(p *Payment) string {
	return m.URLFor(context.Background(), p.TenantID, p.ID+"/pay")
}

// Checkout creates a payment and starts it at the gateway. Send the
// customer to PayURL(payment) (or use payment.Action directly).
func (m *Manager) Checkout(ctx context.Context, gatewayID string, req CheckoutRequest) (*Payment, error) {
	return m.checkout(ctx, gatewayID, req, nil)
}

func (m *Manager) checkout(ctx context.Context, gatewayID string, req CheckoutRequest, inv *InvoiceRequest) (*Payment, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}
	gw, cfg, d, err := m.gateway(ctx, gatewayID, true)
	if err != nil {
		return nil, err
	}
	if d.Features.PayoutsOnly {
		return nil, fmt.Errorf("%w: %s only pays out", ErrNotSupported, d.Label)
	}
	if !d.SupportsCurrency(req.Currency) {
		return nil, fmt.Errorf("payment: %s does not accept %s", d.Label, req.Currency)
	}
	if req.OnPage && !d.Features.OnPage {
		return nil, onPageNotSupported(d)
	}
	invoicer, ok := gw.(Invoicer)
	if inv != nil && !ok {
		return nil, fmt.Errorf("%w: %s doesn't send invoices", ErrNotSupported, d.Label)
	}
	seller, err := m.splitSeller(ctx, cfg, d, &req, inv != nil)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	p := &Payment{
		ID: NewID("pay"), TenantID: cfg.TenantID, Reference: req.Reference, GatewayID: cfg.ID, Driver: d.Name,
		Status: StatusPending, Amount: req.Amount, Currency: req.Currency,
		Description: req.Description, CustomerName: req.Customer.Name(),
		CustomerEmail: req.Customer.Email, CustomerPhone: req.Customer.Phone,
		SuccessURL: req.SuccessURL, CancelURL: req.CancelURL,
		Metadata: cloneMap(req.Metadata), Data: map[string]string{}, Mode: cfg.Mode,
		CreatedAt: now, UpdatedAt: now,
	}
	msg := "Checkout for %s via " + cfg.Name
	if inv != nil {
		due := inv.DueAt
		if due.IsZero() {
			due = now
		}
		p.DueAt, msg = &due, "Invoice for %s via "+cfg.Name
	}
	if seller != nil {
		p.PayoutAccountID, p.PlatformFee = seller.ID, req.Split.Fee
		msg += ", for " + Pick(seller.Recipient.Name, seller.ID)
	}
	if req.PromoCode != "" {
		q, err := m.takePromo(ctx, cfg, PromoCheck{Code: req.PromoCode, Reference: req.Reference, Amount: req.Amount,
			Currency: req.Currency, Email: req.Customer.Email}, p.ID)
		if err != nil {
			return nil, err
		}
		req.Amount, req.DiscountAmount = q.Total, req.DiscountAmount+q.Discount
		p.Amount, p.Discount, p.PromoCodeID = q.Total, q.Discount, q.Code.ID
		msg += ", with " + q.Code.Label() + " (" + q.Code.Code + ")"
		if seller != nil && req.Split.Fee >= p.Amount {
			m.settlePromo(ctx, p.ID, PromoReleased)
			return nil, errSplitFee(req.Split.Fee, p)
		}
	}
	if err := m.store.CreatePayment(ctx, p); err != nil {
		if p.PromoCodeID != "" {
			m.settlePromo(ctx, p.ID, PromoReleased)
		}
		return nil, err
	}
	_ = m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "created", To: StatusPending,
		Message: strings.Replace(msg, "%s", p.Money(), 1), CreatedAt: now})

	ret := func(result string) string {
		return m.URLFor(ctx, cfg.TenantID, p.ID+"/return", url.Values{"result": {result}})
	}
	gc := &GatewayCheckout{
		CheckoutRequest: req, PaymentID: p.ID,
		ReturnURL: ret("success"), CancelReturnURL: ret("cancel"), FailureReturnURL: ret("failure"),
		NotifyURL: m.URLFor(ctx, cfg.TenantID, "webhooks/"+cfg.ID), Seller: seller,
	}
	var sess *Session
	if inv != nil {
		sess, err = invoicer.SendInvoice(ctx, &GatewayInvoice{GatewayCheckout: *gc, DueAt: inv.DueAt, Memo: inv.Memo})
	} else {
		sess, err = gw.Checkout(ctx, gc)
	}
	if err != nil {
		p.Status, p.FailureReason = StatusFailed, err.Error()
		p.UpdatedAt = time.Now()
		_ = m.store.UpdatePayment(ctx, p)
		_ = m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "checkout", From: StatusPending,
			To: StatusFailed, Message: err.Error(), CreatedAt: time.Now()})
		m.paymentPromo(ctx, p)
		m.fire(ctx, StatusEvent{Payment: p, From: StatusPending, Source: "checkout"})
		return p, err
	}
	p.GatewayRef = sess.GatewayRef
	act := sess.Action
	p.Action = &act
	for k, v := range sess.Data {
		p.Data[k] = v
	}
	if sess.Status != "" && sess.Status != StatusPending {
		p.Status, p.FailureReason = sess.Status, sess.FailureReason
	}
	p.UpdatedAt = time.Now()
	if err := m.store.UpdatePayment(ctx, p); err != nil {
		return nil, err
	}
	_ = m.events.Dispatch(EventCreated, StatusEvent{Payment: p, Source: "checkout"})
	if p.Status != StatusPending {
		_ = m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "checkout", From: StatusPending,
			To: p.Status, Message: p.FailureReason, CreatedAt: time.Now()})
		m.paymentPromo(ctx, p)
		m.fire(ctx, StatusEvent{Payment: p, From: StatusPending, Source: "checkout"})
	}
	return p, nil
}

// HandleWebhook verifies and applies a gateway notification.
func (m *Manager) HandleWebhook(ctx context.Context, gatewayID string, r *http.Request, body []byte) (*Payment, error) {
	// the gateway's tenant, not the request's: its secret verifies the call
	ctx, err := m.scopeOfGateway(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	gw, cfg, _, err := m.gateway(ctx, gatewayID, false)
	if err != nil {
		return nil, err
	}
	upd, err := gw.ParseWebhook(ctx, r, body)
	if err != nil {
		return nil, err
	}
	m.webhookVerified(ctx, cfg)
	if upd == nil || upd.Ignore {
		return nil, nil
	}
	if len(upd.Payouts) > 0 || upd.PayoutAccount != nil {
		return nil, m.applyPayoutWebhook(ctx, cfg, upd)
	}
	if upd.SellerRef != "" {
		if upd, err = m.sellerUpdate(ctx, gw, cfg, upd); err != nil || upd == nil || upd.Ignore {
			return nil, err
		}
	}
	if upd.Dispute != nil {
		d, err := m.applyDispute(ctx, cfg, upd.Dispute, "webhook", nil)
		if err != nil || d == nil {
			return nil, err
		}
		return m.store.Payment(ctx, d.PaymentID)
	}
	if upd.DisputeAlert != nil {
		return m.applyDisputeAlert(ctx, cfg, upd)
	}
	if upd.Method == nil && upd.Subscription == nil {
		p, err := m.find(ctx, gatewayID, upd)
		if err != nil {
			return nil, err
		}
		return m.apply(ctx, p.ID, upd, "webhook")
	}
	if err := m.applyUpdate(ctx, gatewayID, upd, "webhook"); err != nil {
		return nil, err
	}
	if upd.hasPayment() {
		p, _ := m.find(ctx, gatewayID, upd)
		return p, nil
	}
	return nil, nil
}

// HandleReturn runs when the customer comes back from the gateway. The
// result in the URL is only a hint: when the driver can look the payment
// up, the manager asks the gateway. It returns where to send the customer.
func (m *Manager) HandleReturn(ctx context.Context, paymentID, result string, r *http.Request) (*Payment, string, error) {
	ctx, err := m.scopeOfID(ctx, paymentID)
	if err != nil {
		return nil, "", err
	}
	p, err := m.store.Payment(ctx, paymentID)
	if err != nil {
		return nil, "", err
	}
	if p.Status == StatusPending || p.Status == StatusAuthorized {
		if gw, _, _, err := m.gateway(ctx, p.GatewayID, false); err == nil {
			if rh, ok := gw.(ReturnHandler); ok {
				if upd, err := rh.ParseReturn(ctx, p, r); err == nil && upd != nil && !upd.Ignore {
					if np, err := m.apply(ctx, p.ID, upd, "return"); err == nil && np != nil {
						p = np
					}
				}
			} else if f, ok := gw.(StatusFetcher); ok {
				if upd, err := f.FetchStatus(ctx, p); err == nil && upd != nil && !upd.Ignore {
					if np, err := m.apply(ctx, p.ID, upd, "return"); err == nil && np != nil {
						p = np
					}
				}
			}
		}
	}
	dest := p.CancelURL
	switch {
	case p.Status.Successful(), p.Status == StatusAuthorized:
		dest = p.SuccessURL
	case p.Status == StatusPending && result == "success":
		dest = p.SuccessURL // not confirmed yet: the app shows "processing"
	}
	if dest == "" {
		dest = p.SuccessURL
	}
	if dest == "" {
		dest = "/"
	}
	return p, withQuery(dest, "payment", p.ID), nil
}

// ReturnHandler verifies a customer's return visit from data the gateway
// signs into the return URL (PayHere and some others).
type ReturnHandler interface {
	ParseReturn(ctx context.Context, p *Payment, r *http.Request) (*Update, error)
}

// Sync asks the gateway for the payment's current status.
func (m *Manager) Sync(ctx context.Context, paymentID string) (*Payment, error) {
	p, err := m.store.Payment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	gw, _, _, err := m.gateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	f, ok := gw.(StatusFetcher)
	if !ok {
		return nil, ErrNotSupported
	}
	upd, err := f.FetchStatus(ctx, p)
	if err != nil {
		return nil, err
	}
	if upd == nil || upd.Ignore {
		return p, nil
	}
	return m.apply(ctx, p.ID, upd, "sync")
}

// Refund refunds amount (minor units; 0 means everything left).
func (m *Manager) Refund(ctx context.Context, paymentID string, amount int64, reason string) (*Payment, error) {
	unlock := m.lock(paymentID)
	defer unlock()
	p, err := m.store.Payment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	left := p.Refundable()
	if left <= 0 {
		return nil, fmt.Errorf("payment: %s has nothing left to refund", p.ID)
	}
	if amount <= 0 {
		amount = left
	}
	if amount > left {
		return nil, fmt.Errorf("payment: at most %s can be refunded", FormatMoney(left, p.Currency))
	}
	gw, _, d, err := m.gateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	rf, ok := gw.(Refunder)
	if !ok {
		return nil, ErrNotSupported
	}
	if amount < left && !d.Features.PartialRefunds {
		return nil, fmt.Errorf("payment: %s only refunds in full", d.Label)
	}
	if err := m.checkDisputes(ctx, p, amount); err != nil {
		return nil, err
	}
	res, err := rf.Refund(ctx, p, amount, reason)
	if err != nil {
		_ = m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "refund",
			Message: "Refund failed: " + err.Error(), CreatedAt: time.Now()})
		return nil, err
	}
	total := p.Refunded + amount
	if res != nil && res.Refunded > 0 {
		total = res.Refunded
	}
	upd := &Update{Status: StatusPartiallyRefunded, Refunded: total, Event: "refund"}
	if total >= p.Amount {
		upd.Status = StatusRefunded
	}
	msg := fmt.Sprintf("Refunded %s", FormatMoney(amount, p.Currency))
	if reason != "" {
		msg += ": " + reason
	}
	if res != nil && res.RefundRef != "" {
		msg += " (" + res.RefundRef + ")"
	}
	return m.applyLocked(ctx, p.ID, upd, "refund", msg)
}

// Capture captures an authorized payment (amount 0 = all of it).
func (m *Manager) Capture(ctx context.Context, paymentID string, amount int64) (*Payment, error) {
	unlock := m.lock(paymentID)
	defer unlock()
	p, err := m.store.Payment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if p.Status != StatusAuthorized {
		return nil, fmt.Errorf("payment: only authorized payments can be captured (this one is %s)", p.Status)
	}
	gw, _, _, err := m.gateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	c, ok := gw.(Capturer)
	if !ok {
		return nil, ErrNotSupported
	}
	if amount <= 0 || amount > p.Amount {
		amount = p.Amount
	}
	upd, err := c.Capture(ctx, p, amount)
	if err != nil {
		_ = m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "capture",
			Message: "Capture failed: " + err.Error(), CreatedAt: time.Now()})
		return nil, err
	}
	if upd == nil {
		upd = &Update{Status: StatusPaid}
	}
	return m.applyLocked(ctx, p.ID, upd, "capture", "Captured "+FormatMoney(amount, p.Currency))
}

// Cancel voids an authorized payment or an unpaid invoice, or abandons a
// pending checkout locally.
func (m *Manager) Cancel(ctx context.Context, paymentID string) (*Payment, error) {
	unlock := m.lock(paymentID)
	defer unlock()
	p, err := m.store.Payment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	switch p.Status {
	case StatusPending:
		if p.IsInvoice() {
			return m.voidInvoice(ctx, p)
		}
		return m.applyLocked(ctx, p.ID, &Update{Status: StatusCanceled}, "cancel", "Canceled")
	case StatusAuthorized:
	default:
		return nil, fmt.Errorf("payment: a %s payment cannot be canceled", p.Status)
	}
	gw, _, _, err := m.gateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	c, ok := gw.(Canceler)
	if !ok {
		return nil, ErrNotSupported
	}
	upd, err := c.Cancel(ctx, p)
	if err != nil {
		return nil, err
	}
	if upd == nil {
		upd = &Update{Status: StatusCanceled}
	}
	return m.applyLocked(ctx, p.ID, upd, "cancel", "Authorization voided")
}

func (m *Manager) find(ctx context.Context, gatewayID string, upd *Update) (*Payment, error) {
	if upd.PaymentID != "" {
		p, err := m.store.Payment(ctx, upd.PaymentID)
		if err == nil && p.GatewayID == gatewayID {
			return p, nil
		}
	}
	if upd.GatewayRef != "" {
		return m.store.PaymentByGatewayRef(ctx, gatewayID, upd.GatewayRef)
	}
	return nil, ErrNotFound
}

func (m *Manager) lock(id string) func() {
	m.mu.Lock()
	l, ok := m.locks[id]
	if !ok {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (m *Manager) apply(ctx context.Context, id string, upd *Update, source string) (*Payment, error) {
	unlock := m.lock(id)
	defer unlock()
	return m.applyLocked(ctx, id, upd, source, "")
}

// applyLocked moves a payment to the update's status if the state machine
// allows it, logs it and fires events. It retries on version conflicts
// with other processes.
func (m *Manager) applyLocked(ctx context.Context, id string, upd *Update, source, msg string) (*Payment, error) {
	for attempt := 0; ; attempt++ {
		p, err := m.store.Payment(ctx, id)
		if err != nil {
			return nil, err
		}
		if upd.EventID != "" {
			if seen, _ := m.store.SeenEvent(ctx, id, upd.EventID); seen {
				return p, nil
			}
		}
		from := p.Status
		changed := upd.Status != "" && CanTransition(from, upd.Status)
		if upd.Status == from && from != StatusPartiallyRefunded || staysOpen(p, upd, source) {
			changed = false
		}
		if upd.GatewayRef != "" && p.GatewayRef == "" {
			p.GatewayRef = upd.GatewayRef
		}
		for k, v := range upd.Data {
			if p.Data == nil {
				p.Data = map[string]string{}
			}
			p.Data[k] = v
		}
		if changed {
			p.Status = upd.Status
			if upd.FailureReason != "" {
				p.FailureReason = upd.FailureReason
			}
			if upd.Status == StatusPaid && p.PaidAt == nil {
				t := time.Now()
				p.PaidAt = &t
			}
		}
		if upd.Refunded > p.Refunded {
			p.Refunded = upd.Refunded
		}
		p.UpdatedAt = time.Now()
		if err := m.store.UpdatePayment(ctx, p); err != nil {
			if errors.Is(err, ErrVersionConflict) && attempt < 5 {
				continue
			}
			return nil, err
		}
		entry := &Log{ID: logID(), PaymentID: p.ID, Event: source, EventID: upd.EventID,
			Message: msg, CreatedAt: time.Now()}
		if entry.Message == "" {
			entry.Message = upd.Event
			if upd.FailureReason != "" {
				entry.Message = strings.TrimSpace(entry.Message + " " + upd.FailureReason)
			}
		}
		if changed {
			entry.From, entry.To = from, p.Status
		} else if upd.Status != "" && upd.Status != from {
			entry.Message = strings.TrimSpace(entry.Message + fmt.Sprintf(" (ignored: %s after %s)", upd.Status, from))
		}
		_ = m.store.AddLog(ctx, entry)
		if changed {
			m.paymentPromo(ctx, p)
			m.fire(ctx, StatusEvent{Payment: p, From: from, Source: source})
			if p.Status == StatusAuthorized {
				m.autoCapture(ctx, p)
			}
		}
		return p, nil
	}
}

func (m *Manager) autoCapture(ctx context.Context, p *Payment) {
	cfg, err := m.store.Gateway(ctx, p.GatewayID)
	if err != nil || !cfg.AutoCapture || p.CaptureLater() {
		return
	}
	go func() {
		// a fresh context: the webhook request may finish first
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if _, err := m.Capture(c, p.ID, 0); err != nil {
			m.log.Error("payment: auto-capture failed", "payment", p.ID, "error", err)
		}
	}()
}

func (m *Manager) fire(ctx context.Context, e StatusEvent) {
	m.mu.Lock()
	hooks := append([]func(context.Context, StatusEvent){}, m.hooks...)
	m.mu.Unlock()
	for _, h := range hooks {
		h(ctx, e)
	}
	_ = m.events.Dispatch(EventUpdated, e)
	_ = m.events.Dispatch("payment."+string(e.Payment.Status), e)
}

func withQuery(dest, key, value string) string {
	u, err := url.Parse(dest)
	if err != nil {
		return dest
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

var logSeq atomic.Uint64

// logID sorts by creation, so logs read back in order from any store.
func logID() string {
	return fmt.Sprintf("log_%016x%06x", time.Now().UnixNano(), logSeq.Add(1)&0xffffff)
}

// gatewayOwner sets a gateway's tenant from the call's scope. A tenant's new
// gateways get a generated, unguessable id (it appears in webhook URLs and
// must not collide with another tenant's); the platform may pick a slug.
func (m *Manager) gatewayOwner(ctx context.Context, sc scope, g *GatewayConfig) error {
	if g.ID != "" {
		if old, err := m.raw.Gateway(ctx, g.ID); err == nil {
			if !sc.owns(old.TenantID) {
				if sc.tenant != "" {
					g.ID = "" // another tenant's: this is a new gateway
				} else {
					return fmt.Errorf("payment: gateway id %q is taken", g.ID)
				}
			} else {
				g.TenantID = old.TenantID // an update keeps its owner
				return nil
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	if sc.all {
		return fmt.Errorf("payment: choose a tenant (or ForPlatform) to add a gateway: %w", privacy.ErrTenantMissing)
	}
	g.TenantID = sc.tenant
	if g.ID == "" || sc.tenant != "" {
		g.ID = NewID("gw")
	}
	return nil
}
