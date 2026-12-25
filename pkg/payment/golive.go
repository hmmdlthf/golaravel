package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Going live
//
// A gateway starts in test mode against the provider's sandbox. Before it
// switches to live, ReadyForLive checks the steps that catch most launch
// problems: complete live keys that the provider accepts, a verified
// webhook, a sandbox payment that went through and was refunded, and a
// public HTTPS URL. SaveGateway refuses the switch until the required items
// pass (Options.SkipGoLiveChecklist turns this off). Someone allowed to can
// override an item with a reason; the override is kept on the gateway and
// fires EventCheckOverridden for the audit log.

// Checklist item keys.
const (
	CheckLiveKeys         = "live_keys"
	CheckLiveConnection   = "live_connection"
	CheckWebhook          = "webhook"
	CheckSandboxPayment   = "sandbox_payment"
	CheckSandboxRefund    = "sandbox_refund"
	CheckSandboxRecurring = "sandbox_recurring"
	CheckSandboxPayout    = "sandbox_payout"
	CheckHTTPS            = "https"
)

// EventCheckOverridden fires when a checklist item is overridden
// (payload: CheckOverride).
const EventCheckOverridden = "payment.gateway.check_overridden"

// CheckItem is one step of the go-live checklist.
type CheckItem struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	Done     bool   `json:"done"`
	// Detail says what is missing, or how it was checked.
	Detail string `json:"detail,omitempty"`
	// Override is set when someone marked the item done by hand.
	Override *CheckOverride `json:"override,omitempty"`
}

// CheckOverride records who skipped a checklist item and why.
type CheckOverride struct {
	GatewayID string    `json:"gateway_id"`
	Key       string    `json:"key"`
	By        string    `json:"by"`
	Reason    string    `json:"reason"`
	At        time.Time `json:"at"`
}

// Checklist is a gateway's readiness for live mode.
type Checklist struct {
	GatewayID string      `json:"gateway_id"`
	Ready     bool        `json:"ready"`
	Items     []CheckItem `json:"items"`
}

// Missing lists the labels of required items not done.
func (c *Checklist) Missing() []string {
	var out []string
	for _, it := range c.Items {
		if it.Required && !it.Done {
			out = append(out, it.Label)
		}
	}
	return out
}

// ErrNotReadyForLive: the go-live checklist has required items left.
var ErrNotReadyForLive = errors.New("payment: the gateway is not ready for live mode")

// gateway state keys (GatewayConfig.State)
const (
	stateWebhookPrefix  = "webhook_at." // + mode
	stateOverridePrefix = "override."   // + check key
)

// ReadyForLive runs the go-live checklist for a gateway. It calls the
// provider once (Test connection with the live keys) when the driver can.
func (m *Manager) ReadyForLive(ctx context.Context, gatewayID string) (*Checklist, error) {
	cfg, err := m.store.Gateway(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	d, ok := m.registry.Driver(cfg.Driver)
	if !ok {
		return nil, fmt.Errorf("payment: the %q driver is not installed", cfg.Driver)
	}
	return m.checklist(ctx, cfg, d, cfg.ModeSettings[ModeLive])
}

func (m *Manager) checklist(ctx context.Context, cfg *GatewayConfig, d *Driver, liveStored map[string]string) (*Checklist, error) {
	cl := &Checklist{GatewayID: cfg.ID}
	add := func(it CheckItem) {
		if o := cfg.override(it.Key); o != nil && !it.Done {
			it.Done, it.Override = true, o
		}
		cl.Items = append(cl.Items, it)
	}

	// 1-2. live keys, and the provider accepting them
	live := map[string]string{}
	var keyErr error
	for k, v := range liveStored {
		if live[k], keyErr = m.decrypt(v); keyErr != nil {
			break
		}
	}
	if keyErr == nil {
		keyErr = m.checkSet(d, ModeLive, cloneMap(live), true)
	}
	keys := CheckItem{Key: CheckLiveKeys, Label: "Live keys filled in", Required: true, Done: keyErr == nil}
	if keyErr != nil {
		keys.Detail = strings.TrimPrefix(keyErr.Error(), "payment: ")
	}
	add(keys)
	conn := CheckItem{Key: CheckLiveConnection, Label: "Live keys accepted by " + d.Label, Required: true}
	if keyErr != nil {
		conn.Detail = "Fill in the live keys first."
	} else if gw, err := d.New(Config{GatewayID: cfg.ID, TenantID: cfg.TenantID, Mode: ModeLive, Settings: live, HTTPClient: m.client}); err != nil {
		conn.Detail = err.Error()
	} else if t, ok := gw.(ConnectionTester); !ok {
		conn.Done, conn.Required = true, false
		conn.Detail = d.Label + " has no connection test; check the keys in its dashboard."
	} else if err := t.TestConnection(ctx); errors.Is(err, ErrNotSupported) {
		// PayHere without a business app: nothing to call
		conn.Done, conn.Required = true, false
		conn.Detail = strings.TrimPrefix(err.Error(), ErrNotSupported.Error()+": ")
	} else if err != nil {
		conn.Detail = err.Error()
	} else {
		conn.Done, conn.Detail = true, "Test connection succeeded."
	}
	add(conn)

	// 3. a verified webhook
	wh := CheckItem{Key: CheckWebhook, Label: "Webhook received and verified", Required: true,
		Detail: "Register " + m.URLFor(ctx, cfg.TenantID, "webhooks/"+cfg.ID) + " at " + d.Label +
			" and send a test event (or make a sandbox payment)."}
	if d.Features.NoWebhooks {
		wh.Required, wh.Done, wh.Detail = false, true, d.Label+" sends no webhooks."
	} else if at := cfg.State[stateWebhookPrefix+string(ModeTest)]; at != "" {
		wh.Done, wh.Detail = true, "Last verified sandbox webhook: "+at
	} else if at := cfg.State[stateWebhookPrefix+string(ModeLive)]; at != "" {
		wh.Done, wh.Detail = true, "Last verified live webhook: "+at
	}
	add(wh)

	// 4-6. the sandbox flows
	if !d.Features.PayoutsOnly {
		paid, refunded, err := m.sandboxPayments(ctx, cfg.ID)
		if err != nil {
			return nil, err
		}
		sp := CheckItem{Key: CheckSandboxPayment, Label: "A sandbox payment went through", Required: true, Done: paid,
			Detail: "Pay once in test mode with one of " + d.Label + "'s test cards."}
		if paid {
			sp.Detail = ""
		}
		add(sp)
		if d.Features.Refunds {
			rf := CheckItem{Key: CheckSandboxRefund, Label: "A sandbox payment was refunded", Required: true, Done: refunded,
				Detail: "Refund a sandbox payment from the payments screen."}
			if refunded {
				rf.Detail = ""
			}
			add(rf)
		}
		if d.Features.Subscriptions || d.Features.Charging {
			ok, err := m.sandboxRecurring(ctx, cfg.ID)
			if err != nil {
				return nil, err
			}
			add(CheckItem{Key: CheckSandboxRecurring, Label: "A sandbox subscription or saved-card charge went through",
				Done: ok, Detail: "Only needed if you bill subscriptions or saved cards with this gateway."})
		}
	}
	if d.Features.Payouts {
		ok, err := m.sandboxPayout(ctx, cfg.ID)
		if err != nil {
			return nil, err
		}
		po := CheckItem{Key: CheckSandboxPayout, Label: "A sandbox payout was paid", Required: d.Features.PayoutsOnly, Done: ok,
			Detail: "Send a payout in test mode and see it reach paid."}
		if !d.Features.PayoutsOnly {
			po.Detail = "Only needed if you pay out with this gateway. " + po.Detail
		}
		if ok {
			po.Detail = ""
		}
		add(po)
	}

	// 7. HTTPS
	base := m.URLFor(ctx, cfg.TenantID, "")
	https := CheckItem{Key: CheckHTTPS, Label: "The app is served over HTTPS",
		Required: !d.Features.NoWebhooks || d.Features.PayoutOnboarding, Done: strings.HasPrefix(base, "https://")}
	if !https.Done {
		https.Detail = "Payment return and webhook URLs start with " + strings.TrimSuffix(base, m.prefix+"/") +
			"; gateways need a public https:// address (set BaseURL)."
	}
	add(https)

	cl.Ready = len(cl.Missing()) == 0
	return cl, nil
}

func (m *Manager) sandboxPayments(ctx context.Context, gatewayID string) (paid, refunded bool, err error) {
	for _, st := range []Status{StatusRefunded, StatusPartiallyRefunded, StatusPaid} {
		_, n, err := m.store.Payments(ctx, PaymentQuery{GatewayID: gatewayID, Mode: ModeTest, Status: st, PerPage: 1})
		if err != nil {
			return false, false, err
		}
		if n > 0 {
			paid = true
			if st != StatusPaid {
				refunded = true
			}
		}
	}
	return paid, refunded, nil
}

func (m *Manager) sandboxPayout(ctx context.Context, gatewayID string) (bool, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return false, err
	}
	for _, st := range []PayoutStatus{PayoutPaid, PayoutReturned} { // returned ones were paid first
		_, n, err := m.payouts.Payouts(ctx, PayoutQuery{GatewayID: gatewayID, Mode: ModeTest, Status: st, PerPage: 1,
			TenantID: sc.tenant, AllTenants: sc.all})
		if err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}

func (m *Manager) sandboxRecurring(ctx context.Context, gatewayID string) (bool, error) {
	list, _, err := m.store.Payments(ctx, PaymentQuery{GatewayID: gatewayID, Mode: ModeTest, PerPage: 200})
	if err != nil {
		return false, err
	}
	for _, p := range list {
		if p.Status.Successful() && (p.SubscriptionID != "" || p.PaymentMethodID != "") {
			return true, nil
		}
	}
	return false, nil
}

// OverrideCheck marks a checklist item done by hand. by names who did it
// (a user id or email) and reason says why; both are required and are kept
// with the gateway.
func (m *Manager) OverrideCheck(ctx context.Context, gatewayID, key, by, reason string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("payment: an override needs who and why")
	}
	switch key {
	case CheckLiveKeys:
		return errors.New("payment: live keys cannot be skipped")
	case CheckLiveConnection, CheckWebhook, CheckSandboxPayment, CheckSandboxRefund, CheckSandboxRecurring, CheckSandboxPayout, CheckHTTPS:
	default:
		return fmt.Errorf("payment: unknown checklist item %q", key)
	}
	o := CheckOverride{GatewayID: gatewayID, Key: key, By: by, Reason: reason, At: time.Now()}
	b, _ := json.Marshal(o)
	if err := m.setState(ctx, gatewayID, stateOverridePrefix+key, string(b)); err != nil {
		return err
	}
	_ = m.events.Dispatch(EventCheckOverridden, o)
	return nil
}

// IssueGateway saves a gateway whose keys the provider handed out for this
// owner, in ctx's scope: a shop's own account that the platform opened for
// it. The sandbox steps of the go-live checklist make no sense there, so
// they are recorded as done by hand, by whom and why; the live keys must
// still be complete, belong to live mode, and be accepted by the provider
// when it has a connection test.
func (m *Manager) IssueGateway(ctx context.Context, g *GatewayConfig, by, reason string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("payment: issuing a gateway needs who and why")
	}
	var done []CheckOverride
	return m.saveGateway(ctx, g, func(g *GatewayConfig) {
		if g.Mode != ModeLive {
			return // in test mode the owner still has the sandbox steps to do
		}
		if g.State == nil {
			g.State = map[string]string{}
		}
		for _, key := range []string{CheckWebhook, CheckSandboxPayment, CheckSandboxRefund, CheckSandboxPayout} {
			if g.State[stateOverridePrefix+key] != "" {
				continue
			}
			o := CheckOverride{GatewayID: g.ID, Key: key, By: by, Reason: reason, At: time.Now()}
			b, _ := json.Marshal(o)
			g.State[stateOverridePrefix+key] = string(b)
			done = append(done, o)
		}
	}, func() {
		for _, o := range done {
			_ = m.events.Dispatch(EventCheckOverridden, o)
		}
	})
}

// ClearOverride removes an override.
func (m *Manager) ClearOverride(ctx context.Context, gatewayID, key string) error {
	return m.setState(ctx, gatewayID, stateOverridePrefix+key, "")
}

func (g *GatewayConfig) override(key string) *CheckOverride {
	raw := g.State[stateOverridePrefix+key]
	if raw == "" {
		return nil
	}
	var o CheckOverride
	if json.Unmarshal([]byte(raw), &o) != nil {
		return nil
	}
	return &o
}

// setState writes one state value without touching the gateway's settings.
func (m *Manager) setState(ctx context.Context, gatewayID, key, value string) error {
	g, err := m.store.Gateway(ctx, gatewayID)
	if err != nil {
		return err
	}
	if g.State == nil {
		g.State = map[string]string{}
	}
	if value == "" {
		delete(g.State, key)
	} else {
		g.State[key] = value
	}
	return m.store.SaveGateway(ctx, g)
}

// webhookVerified remembers the first verified webhook per mode, for the
// checklist.
func (m *Manager) webhookVerified(ctx context.Context, cfg *GatewayConfig) {
	key := stateWebhookPrefix + string(cfg.Mode)
	if cfg.State[key] != "" {
		return
	}
	if err := m.setState(ctx, cfg.ID, key, time.Now().UTC().Format(time.RFC3339)); err != nil {
		m.log.Warn("payment: could not record the webhook check", "gateway", cfg.ID, "error", err)
	}
}
