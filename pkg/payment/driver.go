package payment

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Gateway is a configured, ready-to-use connection to one payment provider.
// Drivers build it from a Config. Only Checkout and ParseWebhook are
// required; the optional interfaces below add capabilities.
type Gateway interface {
	// Checkout starts a payment at the gateway.
	Checkout(ctx context.Context, req *GatewayCheckout) (*Session, error)
	// ParseWebhook authenticates a server-to-server notification and says
	// what it means. It must reject anything it cannot verify with
	// ErrInvalidSignature: the manager trusts what it returns.
	ParseWebhook(ctx context.Context, r *http.Request, body []byte) (*Update, error)
}

// StatusFetcher looks a payment up at the gateway. The manager uses it to
// confirm return visits (which anyone can forge) and to resync payments.
type StatusFetcher interface {
	FetchStatus(ctx context.Context, p *Payment) (*Update, error)
}

// Refunder refunds captured payments, in full or in part.
type Refunder interface {
	Refund(ctx context.Context, p *Payment, amount int64, reason string) (*RefundResult, error)
}

// Capturer captures authorized payments (buy-now-pay-later, manual capture).
type Capturer interface {
	Capture(ctx context.Context, p *Payment, amount int64) (*Update, error)
}

// Canceler voids an authorized payment before capture.
type Canceler interface {
	Cancel(ctx context.Context, p *Payment) (*Update, error)
}

// ConnectionTester checks the credentials, for the admin's "Test" button.
type ConnectionTester interface {
	TestConnection(ctx context.Context) error
}

// FieldType is how a driver setting is entered.
type FieldType string

const (
	FieldText     FieldType = "text"
	FieldSecret   FieldType = "secret" // stored encrypted, never shown back
	FieldSelect   FieldType = "select"
	FieldToggle   FieldType = "toggle"
	FieldTextarea FieldType = "textarea"
)

// Field describes one driver setting, so an admin panel can render the
// form without knowing the driver.
type Field struct {
	Name        string            `json:"name"`
	Label       string            `json:"label"`
	Type        FieldType         `json:"type"`
	Required    bool              `json:"required,omitempty"`
	Default     string            `json:"default,omitempty"`
	Help        string            `json:"help,omitempty"`
	Placeholder string            `json:"placeholder,omitempty"`
	Options     map[string]string `json:"options,omitempty"` // FieldSelect: value => label
}

// Secret reports whether the value is stored encrypted and hidden.
func (f Field) Secret() bool { return f.Type == FieldSecret }

// Features is what a driver can do, for admin screens and for the manager.
type Features struct {
	Refunds        bool `json:"refunds"`
	PartialRefunds bool `json:"partial_refunds"`
	Capture        bool `json:"capture"` // payments arrive authorized and need capturing
	Cancel         bool `json:"cancel"`
	StatusLookup   bool `json:"status_lookup"`
	Installments   bool `json:"installments"` // buy now, pay later
	// Preapproval: saves payment methods (Preapprover).
	Preapproval bool `json:"preapproval"`
	// Charging: charges saved methods without the customer (Charger).
	Charging bool `json:"charging"`
	// Subscriptions: runs recurring billing at the gateway (Subscriber).
	Subscriptions bool `json:"subscriptions"`
	// HoldCharges: a charge to a saved method can be authorized now and
	// captured later (ChargeRequest.CaptureLater).
	HoldCharges bool `json:"hold_charges,omitempty"`
	// Trials: gateway-run subscriptions can start with free days
	// (SubscriptionRequest.TrialDays).
	Trials bool `json:"trials,omitempty"`
	// PauseSubscriptions: pauses and resumes gateway-run subscriptions
	// (SubscriptionPauser).
	PauseSubscriptions bool `json:"pause_subscriptions,omitempty"`
	// ChangeSubscriptions: changes the price or period of gateway-run
	// subscriptions (SubscriptionChanger).
	ChangeSubscriptions bool `json:"change_subscriptions,omitempty"`
	// Discounts: gateway-run subscriptions can start with a promo code
	// (GatewaySubscription.Discount).
	Discounts bool `json:"discounts,omitempty"`
	// Disputes: reports disputes and takes the answers (Disputer).
	Disputes bool `json:"disputes,omitempty"`
	// Invoices: emails invoices with a payment page (Invoicer).
	Invoices bool `json:"invoices,omitempty"`
	// OnPage: shows its form on your own page (CheckoutRequest.OnPage).
	OnPage bool `json:"on_page,omitempty"`
	// Rules: takes payment rules (Ruler).
	Rules bool `json:"rules,omitempty"`
	// Splits: takes payments for a seller, less a fee
	// (CheckoutRequest.Split).
	Splits bool `json:"splits,omitempty"`
	// Payouts: pays money out (Payouter).
	Payouts bool `json:"payouts,omitempty"`
	// PayoutOnboarding: recipients finish a hosted onboarding before they
	// can be paid (PayoutOnboarder).
	PayoutOnboarding bool `json:"payout_onboarding,omitempty"`
	// ManualPayouts: staff make the transfer and mark the payout paid.
	ManualPayouts bool `json:"manual_payouts,omitempty"`
	// PayoutsOnly: the driver takes no payments; it never shows at
	// checkout.
	PayoutsOnly bool `json:"payouts_only,omitempty"`
	// NoWebhooks: the gateway sends no notifications (the go-live
	// checklist doesn't ask for one).
	NoWebhooks bool `json:"no_webhooks,omitempty"`
}

// Config is what a driver gets to build a Gateway.
type Config struct {
	GatewayID string
	// TenantID owns the gateway; empty is the platform.
	TenantID string
	Mode     Mode
	Settings map[string]string
	// HTTPClient is the client drivers must use for outbound calls, so
	// tests and proxies can stand in for the gateway.
	HTTPClient *http.Client
}

// Get returns a setting, or its default from the driver's schema.
func (c Config) Get(name string) string { return strings.TrimSpace(c.Settings[name]) }

// Test reports test (sandbox) mode.
func (c Config) Test() bool { return c.Mode != ModeLive }

// Client returns the HTTP client, never nil.
func (c Config) Client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

// Driver is a payment gateway plugin. Register it with RegisterDriver (or
// Manager.RegisterDriver) and it can be configured, as many times as
// needed, in the admin panel.
type Driver struct {
	Name        string   // unique key, "stripe"
	Label       string   // "Stripe"
	Description string   // one line for the admin's driver picker
	Website     string   // the provider's site
	Logo        string   // URL or data: URI, optional
	Countries   []string // ISO codes where it works; empty means anywhere
	Currencies  []string // currencies it accepts; empty means any
	Features    Features
	Fields      []Field
	// New builds a gateway from saved settings. It should check required
	// settings and fail early with a clear message.
	New func(cfg Config) (Gateway, error)
	// OnPage is the gateway's form for a page of the application.
	OnPage *OnPage
	// Sandbox tells developers how to test the driver before going live.
	Sandbox *Sandbox
	// PayoutFields are what a payout account at this driver needs (bank
	// details for manual payouts, a PayPal email). Secret ones are
	// encrypted at rest.
	PayoutFields []Field
	// PayoutMinimums is the smallest payout per currency (minor units).
	PayoutMinimums map[string]int64
	// CheckKeys, when set, refuses keys that belong to the other mode (a
	// live key in the sandbox set, or the reverse) before they are saved.
	// It sees one mode's settings, partly filled in or not.
	CheckKeys func(mode Mode, settings map[string]string) error
}

// Sandbox describes a provider's test environment, for admin screens to
// show while a gateway is in test mode.
type Sandbox struct {
	// KeysURL is where to get sandbox credentials.
	KeysURL string `json:"keys_url,omitempty"`
	// DocsURL is the provider's testing guide.
	DocsURL string `json:"docs_url,omitempty"`
	// Notes are short facts to know (one sentence each).
	Notes []string `json:"notes,omitempty"`
	// Cards are the provider's published test cards.
	Cards []TestCard `json:"cards,omitempty"`
	// Webhooks says how to get notifications to a development machine.
	Webhooks string `json:"webhooks,omitempty"`
}

// TestCard is a card number a sandbox accepts, and what it does.
type TestCard struct {
	Number string `json:"number"`
	Brand  string `json:"brand,omitempty"`
	Result string `json:"result"` // "Succeeds", "Declined", ...
}

// TunnelHelp is the advice for providers that only call public URLs.
const TunnelHelp = "The provider only calls public HTTPS addresses: expose your app with a tunnel (cloudflared, ngrok) and set BaseURL to the tunnel's URL while you test."

// PrefixKeys builds a CheckKeys for gateways whose keys say their mode by
// prefix (Stripe's sk_test_ and sk_live_). A key with the other mode's
// prefix is refused; keys with neither prefix pass.
func PrefixKeys(fields []string, testPrefixes, livePrefixes []string) func(Mode, map[string]string) error {
	has := func(v string, prefixes []string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(v, p) {
				return true
			}
		}
		return false
	}
	return func(mode Mode, settings map[string]string) error {
		for _, f := range fields {
			v := strings.TrimSpace(settings[f])
			if v == "" || v == MaskedValue {
				continue
			}
			if mode == ModeLive && has(v, testPrefixes) {
				return fmt.Errorf("%s is a test key; put it in the test set", f)
			}
			if mode != ModeLive && has(v, livePrefixes) {
				return fmt.Errorf("%s is a live key; put it in the live set", f)
			}
		}
		return nil
	}
}

// Field returns the schema of one setting.
func (d *Driver) Field(name string) (Field, bool) {
	for _, f := range d.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// SupportsCurrency reports whether the driver accepts a currency.
func (d *Driver) SupportsCurrency(currency string) bool {
	if len(d.Currencies) == 0 {
		return true
	}
	for _, c := range d.Currencies {
		if strings.EqualFold(c, currency) {
			return true
		}
	}
	return false
}

// Validate checks settings against the schema and fills defaults.
func (d *Driver) Validate(settings map[string]string) error {
	var missing []string
	for _, f := range d.Fields {
		v := strings.TrimSpace(settings[f.Name])
		if v == "" && f.Default != "" {
			settings[f.Name] = f.Default
			v = f.Default
		}
		if f.Required && v == "" {
			missing = append(missing, f.Label)
		}
		if v != "" && f.Type == FieldSelect && len(f.Options) > 0 {
			if _, ok := f.Options[v]; !ok {
				return fmt.Errorf("payment: %s: %q is not an option", f.Label, v)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("payment: %s needs %s", d.Label, strings.Join(missing, ", "))
	}
	return nil
}

// Registry holds the installed drivers.
type Registry struct {
	mu      sync.RWMutex
	drivers map[string]*Driver
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry { return &Registry{drivers: map[string]*Driver{}} }

var defaultRegistry = NewRegistry()

// DefaultRegistry is the process-wide registry RegisterDriver adds to.
func DefaultRegistry() *Registry { return defaultRegistry }

// RegisterDriver installs a driver in the default registry. Driver packages
// may call it from init, so a blank import is enough to install them.
func RegisterDriver(d *Driver) { defaultRegistry.Register(d) }

// Register installs or replaces a driver.
func (r *Registry) Register(d *Driver) {
	if d == nil || d.Name == "" || d.New == nil {
		panic("payment: a driver needs a Name and a New func")
	}
	if d.Label == "" {
		d.Label = d.Name
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drivers[d.Name] = d
}

// Driver looks a driver up by name.
func (r *Registry) Driver(name string) (*Driver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[name]
	return d, ok
}

// Drivers lists the installed drivers by label.
func (r *Registry) Drivers() []*Driver {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Driver, 0, len(r.drivers))
	for _, d := range r.drivers {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}
