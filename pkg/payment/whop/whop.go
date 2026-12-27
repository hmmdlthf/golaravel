// Package whop is the Whop driver: Whop's hosted checkout, signed webhooks,
// status lookup, refunds, saved cards, subscriptions and marketplaces.
package whop

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

const (
	liveAPI    = "https://api.whop.com/api/v1"
	sandboxAPI = "https://sandbox-api.whop.com/api/v1"
	// apiVersion pins the shape of Whop's answers.
	apiVersion = "2026-11-23-1"

	// taxIncluded has the customer pay the amount the app asked for; Whop would
	// otherwise add tax to it, depending on the account's settings.
	taxIncluded = "inclusive"

	// what the driver keeps in Payment.Data
	dataPayment = "whop_payment" // Whop's payment id, once the customer has tried to pay
	dataVariant = "whop_variant" // the price made for this checkout, and for nothing else
	dataSeller  = "whop_seller"  // the account it was taken in, when that is a seller's
)

// Tolerance is how old a webhook signature may be.
var Tolerance = 5 * time.Minute

// Driver returns the Whop driver.
func Driver() *payment.Driver {
	return &payment.Driver{
		Name:        "whop",
		Label:       "Whop",
		Description: "Cards, PayPal, bank transfers, instalments and crypto on Whop's checkout page.",
		Website:     "https://whop.com",
		Sandbox: &payment.Sandbox{
			KeysURL: "https://sandbox.whop.com/dashboard/developer",
			DocsURL: "https://docs.whop.com/developer/guides/sandbox",
			Notes: []string{
				"The sandbox is a separate account at sandbox.whop.com, with its own keys and webhooks. Its keys look the same as live ones but only work in test mode.",
				"Use any future expiry date, any 3-digit CVC and any billing address with the test cards.",
				"Apple Pay, Google Pay and bank debits don't work in the sandbox.",
				"Whop only sends customers back to https:// addresses, so BaseURL must be one while you test too.",
			},
			Cards: []payment.TestCard{
				{Number: "4242 4242 4242 4242", Brand: "Visa", Result: "Succeeds"},
				{Number: "4000 0000 0000 0002", Brand: "Visa", Result: "Declined"},
				{Number: "5385 3083 6013 5181", Brand: "Mastercard", Result: "Asks for 3-D Secure authentication: enter Checkout1!"},
			},
			Webhooks: "Add the webhook in the sandbox dashboard. " + payment.TunnelHelp,
		},
		Features: payment.Features{Refunds: true, PartialRefunds: true, StatusLookup: true, Capture: true, Cancel: true,
			Preapproval: true, Charging: true, HoldCharges: true, Disputes: true, Discounts: true, Invoices: true, OnPage: true, Rules: true,
			Subscriptions: true, Trials: true, PauseSubscriptions: true, ChangeSubscriptions: true,
			Payouts: true, PayoutOnboarding: true, Splits: true},
		Fields: []payment.Field{
			{Name: "api_key", Label: "API key", Type: payment.FieldSecret, Required: true,
				Help: "Dashboard → Developer → API keys. It must be allowed to create checkouts and plans, and to read and manage payments; for saved cards and subscriptions also payment methods, members, memberships and products, for promo codes on subscriptions also promo codes, for disputes also disputes, the Resolution Center and files, for payment rules also those, for invoices also invoices, and for marketplaces also accounts and transfers."},
			{Name: "webhook_secret", Label: "Webhook secret", Type: payment.FieldSecret, Required: true, Placeholder: "ws_…",
				Help: "Dashboard → Developer → Webhooks: add the endpoint shown on this gateway with the payment.*, refund.*, setup_intent.*, membership.*, dispute.*, dispute_alert.* and resolution_center_case.* events (and transfer.* for payouts). Whop shows the secret once."},
			{Name: "connect_webhook_secret", Label: "Sellers' webhook secret", Type: payment.FieldSecret, Placeholder: "ws_…",
				Help: "Only for marketplaces: the secret of a second webhook with the same URL and child_resource_events on, which reports on your sellers' accounts."},
			{Name: "account_id", Label: "Account ID", Type: payment.FieldText, Placeholder: "biz_…",
				Help: "Leave blank to use the account the key belongs to."},
			{Name: "product_id", Label: "Subscription product", Type: payment.FieldText, Placeholder: "prod_…",
				Help: "Whop sells subscriptions under a product, and shows its name to customers. Leave blank to use one called \"Subscriptions\", made the first time."},
			{Name: "api_base", Label: "API base URL", Type: payment.FieldText, Help: "Leave blank. For tests and proxies."},
		},
		OnPage: &payment.OnPage{Script: "https://cdn.whop.com/elements/amber/elements.js", Attr: "data-whop-elements", Mount: `function(el,f){` +
			`WhopElements({environment:f.environment}).checkout.create({checkoutConfiguration:f.checkout_configuration,promoCode:f.promo_code||undefined})` +
			`.create("checkout",{buyerEmail:f.email||undefined}).mount(el)}`},
		New: func(cfg payment.Config) (payment.Gateway, error) {
			base := liveAPI
			if cfg.Test() {
				base = sandboxAPI
			}
			return &Gateway{cfg: cfg, key: cfg.Get("api_key"), secret: cfg.Get("webhook_secret"), sellers: cfg.Get("connect_webhook_secret"), account: cfg.Get("account_id"), productID: cfg.Get("product_id"),
				api: strings.TrimRight(payment.Pick(cfg.Get("api_base"), base), "/")}, nil
		},
	}
}

// Gateway is a configured Whop account.
type Gateway struct {
	cfg     payment.Config
	key     string
	secret  string
	sellers string // the secret of the webhook for sellers' accounts
	api     string

	mu        sync.Mutex
	account   string
	productID string
}

func (g *Gateway) call(ctx context.Context, method, path string, in, out any) error {
	return g.callWith(ctx, method, path, http.Header{}, in, out)
}

func (g *Gateway) callWith(ctx context.Context, method, path string, h http.Header, in, out any) error {
	for k, v := range payment.Bearer(g.key) {
		h[k] = v
	}
	h.Set("Api-Version-Date", apiVersion)
	return payment.Call{Gateway: "whop", Client: g.cfg.Client(), Method: method, URL: g.api + path, Header: h, JSON: in}.Do(ctx, out)
}

// accountID is the platform's account: the one in the settings, or the one
// the key belongs to.
func (g *Gateway) accountID(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.account != "" {
		return g.account, nil
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := g.call(ctx, http.MethodGet, "/accounts/me", nil, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("whop: can't tell which account the key is for; fill in the account ID")
	}
	g.account = out.ID
	return g.account, nil
}

// money is an amount in a payment: {"amount":"12.34","currency":"usd"}.
type money struct {
	Amount   json.Number `json:"amount"`
	Currency string      `json:"currency"`
}

func (m *money) minor() int64 {
	if m == nil {
		return 0
	}
	n, err := payment.ParseDecimal(m.Amount.String(), m.Currency)
	if err != nil {
		return 0
	}
	return n
}

type whopPayment struct {
	ID             string         `json:"id"`
	Status         string         `json:"status"`    // draft, open, authorized, paid, pending, uncollectible, unresolved, void
	Substatus      string         `json:"substatus"` // succeeded, failed, refunded, ...
	Total          *money         `json:"total"`
	RefundedAmount *money         `json:"refunded_amount"`
	FailureMessage string         `json:"failure_message"`
	BillingReason  string         `json:"billing_reason"` // one_time, subscription_create, subscription_cycle, ...
	MembershipID   string         `json:"membership_id"`
	Metadata       map[string]any `json:"metadata"`
}

func paymentID(metadata map[string]any) string {
	id, _ := metadata["payment_id"].(string)
	return id
}

func (w *whopPayment) update() *payment.Update {
	u := &payment.Update{PaymentID: paymentID(w.Metadata), Data: map[string]string{dataPayment: w.ID}}
	refunded := w.RefundedAmount.minor()
	switch w.Status {
	case "paid":
		u.Status = payment.StatusPaid
		if w.Substatus == "refunded" || w.Substatus == "auto_refunded" || refunded > 0 && refunded >= w.Total.minor() {
			u.Status, u.Refunded = payment.StatusRefunded, refunded
		} else if refunded > 0 {
			u.Status, u.Refunded = payment.StatusPartiallyRefunded, refunded
		}
		return u
	case "authorized":
		u.Status = payment.StatusAuthorized
		return u
	case "void":
		u.Status = payment.StatusCanceled
		return u
	case "uncollectible":
		u.Status, u.FailureReason = payment.StatusFailed, w.FailureMessage
		return u
	}
	switch w.Substatus {
	case "failed", "blocked", "price_too_low":
		// the customer may try again on the same page; paid still follows failed
		u.Status, u.FailureReason = payment.StatusFailed, payment.Pick(w.FailureMessage, "The payment was declined")
	case "canceled":
		u.Status = payment.StatusCanceled
	default:
		u.Ignore = true
	}
	return u
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// Checkout creates a checkout configuration with a price of its own, which
// can be bought once.
func (g *Gateway) Checkout(ctx context.Context, req *payment.GatewayCheckout) (*payment.Session, error) {
	meta := map[string]string{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	meta["payment_id"], meta["reference"] = req.PaymentID, req.Reference
	variant := map[string]any{
		"billing_type":  "one_time",
		"initial_price": json.Number(payment.Decimal(req.Amount, req.Currency)),
		"currency":      strings.ToLower(req.Currency),
		"title":         cut(payment.Pick(req.Description, "Order "+req.Reference), 80),
		// a price is otherwise shared by checkouts that look the same
		"force_create_new_plan": true,
		// Whop's page can be opened again after paying: sell it once
		"stock": 1, "unlimited_stock": false,
		"override_tax_type": taxIncluded,
	}
	var lines []string
	for _, it := range req.Items {
		lines = append(lines, fmt.Sprintf("%d × %s", max(it.Quantity, 1), it.Name))
	}
	if len(lines) > 0 {
		variant["description"] = cut(strings.Join(lines, "\n"), 1000)
	}
	in := map[string]any{"metadata": meta, "variant": variant}
	if req.Seller != nil {
		in["account_id"] = req.Seller.GatewayRef
		if req.Split.Fee > 0 {
			variant["application_fee_amount"] = json.Number(payment.Decimal(req.Split.Fee, req.Currency))
		}
	}
	s, err := g.checkoutConfiguration(ctx, req.ReturnURL, req.Customer.Email, in)
	if err == nil && req.Seller != nil {
		s.Data[dataSeller] = req.Seller.GatewayRef
	}
	if err == nil && req.OnPage {
		g.onPage(s, s.GatewayRef)
	}
	return s, err
}

func (g *Gateway) payment(ctx context.Context, id string) (*whopPayment, error) {
	var w whopPayment
	if err := g.call(ctx, http.MethodGet, "/payments/"+url.PathEscape(id), nil, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// find looks for Whop's payment of a checkout: the one that went through, or
// else the last try. It returns nil when the customer hasn't tried yet.
func (g *Gateway) find(ctx context.Context, p *payment.Payment) (*whopPayment, error) {
	variant := p.Data[dataVariant]
	if variant == "" {
		switch id := payment.Pick(p.Data[dataPayment], p.GatewayRef); {
		case strings.HasPrefix(id, "pay_"):
			return g.payment(ctx, id) // a saved card's charge, or a subscription period
		case p.PaymentMethodID != "":
			return g.charged(ctx, p)
		}
		return nil, nil
	}
	seller := p.Data[dataSeller]
	account := seller
	if seller == "" {
		var err error
		if account, err = g.accountID(ctx); err != nil {
			return nil, err
		}
	}
	var out struct {
		Data []*whopPayment `json:"data"` // newest first
	}
	q := url.Values{"account_id": {account}, "variant_id": {variant}, "first": {"50"}}
	if err := g.call(ctx, http.MethodGet, "/payments?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	rank := map[string]int{"paid": 2, "authorized": 1}
	var best *whopPayment
	for _, w := range out.Data {
		if seller != "" && w.Total != nil && w.Total.minor() < p.Amount {
			continue // the seller can change the price in their dashboard
		}
		if paymentID(w.Metadata) == p.ID && (best == nil || rank[w.Status] > rank[best.Status]) {
			best = w
		}
	}
	return best, nil
}

// FetchStatus reads the payment made on the checkout page.
func (g *Gateway) FetchStatus(ctx context.Context, p *payment.Payment) (*payment.Update, error) {
	w, err := g.find(ctx, p)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return &payment.Update{Ignore: true}, nil
	}
	u := w.update()
	u.PaymentID = p.ID
	return u, nil
}

// ParseWebhook verifies the signature and reads payment.*, refund.*,
// setup_intent.*, membership.*, dispute.*, dispute_alert.*,
// resolution_center_case.* and transfer.* events, and those about sellers'
// accounts.
func (g *Gateway) ParseWebhook(ctx context.Context, r *http.Request, body []byte) (*payment.Update, error) {
	fromSeller := false
	if err := VerifySignature(r.Header, body, g.secret, time.Now()); err != nil {
		if VerifySignature(r.Header, body, g.sellers, time.Now()) != nil {
			return nil, err
		}
		fromSeller = true
	}
	var ev struct {
		Type    string          `json:"type"`
		Account string          `json:"account_id"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, fmt.Errorf("whop: unreadable webhook: %w", err)
	}
	if u, err := g.payoutEvent(ctx, ev.Type, ev.Account, ev.Data, fromSeller); u != nil || err != nil {
		if u != nil {
			u.EventID, u.Event = r.Header.Get("webhook-id"), ev.Type
		}
		return u, err
	}
	seller := ""
	if fromSeller {
		if seller = ev.Account; seller == "" || strings.HasPrefix(ev.Type, "setup_intent.") || strings.HasPrefix(ev.Type, "membership.") {
			return &payment.Update{Ignore: true}, nil
		}
	}
	var w *whopPayment
	switch {
	case strings.HasPrefix(ev.Type, "dispute.") || strings.HasPrefix(ev.Type, "resolution_center_case.") || ev.Type == "dispute_alert.created":
		u, err := g.disputeEvent(ctx, ev.Type, ev.Data)
		if err != nil {
			return nil, err
		}
		u.EventID, u.Event, u.SellerRef = r.Header.Get("webhook-id"), ev.Type, seller
		return u, nil
	case strings.HasPrefix(ev.Type, "payment."):
		if err := json.Unmarshal(ev.Data, &w); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", ev.Type, err)
		}
	case strings.HasPrefix(ev.Type, "refund."):
		var re struct {
			Payment struct {
				ID       string         `json:"id"`
				Metadata map[string]any `json:"metadata"`
			} `json:"payment"`
		}
		if err := json.Unmarshal(ev.Data, &re); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", ev.Type, err)
		}
		if paymentID(re.Payment.Metadata) == "" && metaString(re.Payment.Metadata, metaSub) == "" {
			break
		}
		// the event has this refund only; the payment has the total so far
		var err error
		if w, err = g.payment(ctx, re.Payment.ID); err != nil {
			return nil, err
		}
	case strings.HasPrefix(ev.Type, "setup_intent."):
		var s setupIntent
		if err := json.Unmarshal(ev.Data, &s); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", ev.Type, err)
		}
		u := s.update()
		u.EventID, u.Event = r.Header.Get("webhook-id"), ev.Type
		return u, nil
	case strings.HasPrefix(ev.Type, "membership."):
		var m *membership
		if err := json.Unmarshal(ev.Data, &m); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", ev.Type, err)
		}
		if m == nil || metaString(m.Metadata, metaSub) == "" {
			break
		}
		// the event has the membership as it was; it may have changed since
		m, err := g.membership(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		return &payment.Update{Subscription: m.update(), EventID: r.Header.Get("webhook-id"), Event: ev.Type}, nil
	}
	if w == nil {
		return &payment.Update{Ignore: true}, nil
	}
	var u *payment.Update
	switch {
	case paymentID(w.Metadata) != "":
		u = w.update()
	case metaString(w.Metadata, metaSub) == "" || seller != "":
		return &payment.Update{Ignore: true}, nil // not a payment made by this app
	case strings.HasPrefix(ev.Type, "refund."):
		u = w.update()
		u.GatewayRef = w.ID // the period is recorded under Whop's id
	default:
		var err error
		if u, err = g.membershipPayment(ctx, w); err != nil {
			return nil, err
		}
	}
	u.EventID, u.Event, u.SellerRef = r.Header.Get("webhook-id"), ev.Type, seller
	return u, nil
}

// Refund refunds all or part of a payment.
func (g *Gateway) Refund(ctx context.Context, p *payment.Payment, amount int64, reason string) (*payment.RefundResult, error) {
	w, err := g.find(ctx, p)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, fmt.Errorf("whop: payment %s wasn't found at Whop", p.ID)
	}
	// a refund whose answer got lost, or one made in Whop's dashboard, would
	// otherwise be paid out a second time
	if done := w.RefundedAmount.minor(); done > p.Refunded {
		return nil, fmt.Errorf("whop: %s of this payment is already refunded at Whop; sync the payment and try again",
			payment.FormatMoney(done, p.Currency))
	}
	meta := map[string]string{"payment_id": p.ID}
	if reason != "" {
		meta["reason"] = cut(reason, 500)
	}
	in := map[string]any{"metadata": meta}
	if amount < p.Refundable() {
		in["partial_amount"] = json.Number(payment.Decimal(amount, p.Currency))
	} // without an amount, Whop refunds everything left
	var out whopPayment
	if err := g.call(ctx, http.MethodPost, "/payments/"+url.PathEscape(w.ID)+"/refund", in, &out); err != nil {
		return nil, err
	}
	res := &payment.RefundResult{}
	if total := out.RefundedAmount.minor(); total > p.Refunded {
		res.Refunded = min(total, p.Amount) // the total can include tax added by Whop
	}
	return res, nil
}

// TestConnection reads the account and its payments.
func (g *Gateway) TestConnection(ctx context.Context) error {
	account, err := g.accountID(ctx)
	if err != nil {
		return err
	}
	return g.call(ctx, http.MethodGet, "/payments?first=1&account_id="+url.QueryEscape(account), nil, nil)
}

// VerifySignature checks the webhook-id, webhook-timestamp and
// webhook-signature headers ("v1,<base64>", several separated by spaces).
func VerifySignature(h http.Header, body []byte, secret string, now time.Time) error {
	id, ts := h.Get("webhook-id"), h.Get("webhook-timestamp")
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || secret == "" || id == "" {
		return payment.ErrInvalidSignature
	}
	if math.Abs(now.Sub(time.Unix(t, 0)).Seconds()) > Tolerance.Seconds() {
		return payment.ErrInvalidSignature
	}
	want := Sign(body, secret, id, t)
	for _, s := range strings.Fields(h.Get("webhook-signature")) {
		if hmac.Equal([]byte(s), []byte(want)) {
			return nil
		}
	}
	return payment.ErrInvalidSignature
}

// Sign computes the signature Whop sends. The key is the whole ws_ secret.
func Sign(body []byte, secret, id string, t int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(id + "." + strconv.FormatInt(t, 10) + "."))
	m.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// SignRequest adds the headers of a signed webhook to a request, for tests.
func SignRequest(r *http.Request, body []byte, secret, id string, t time.Time) {
	r.Header.Set("webhook-id", id)
	r.Header.Set("webhook-timestamp", strconv.FormatInt(t.Unix(), 10))
	r.Header.Set("webhook-signature", Sign(body, secret, id, t.Unix()))
}
