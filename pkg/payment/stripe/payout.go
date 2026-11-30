package stripe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/golaravel/golaravel/pkg/payment"
)

// Payouts through Stripe Connect: each recipient gets an Express connected
// account, finishes Stripe's hosted onboarding, and a payout is a transfer
// from the platform's balance to that account. Stripe then pays the
// account out to its bank on the account's schedule. The platform needs
// Connect enabled (Dashboard → Connect).
//
// Webhooks: transfer.* events reach the gateway's normal endpoint;
// account.updated for connected accounts needs a Connect endpoint
// ("Events on connected accounts") pointing at the same URL, whose signing
// secret goes in connect_webhook_secret.

type account struct {
	ID               string `json:"id"`
	DetailsSubmitted bool   `json:"details_submitted"`
	PayoutsEnabled   bool   `json:"payouts_enabled"`
	Capabilities     struct {
		Transfers string `json:"transfers"` // active, inactive, pending
	} `json:"capabilities"`
	Requirements struct {
		CurrentlyDue   []string `json:"currently_due"`
		PastDue        []string `json:"past_due"`
		PendingVerify  []string `json:"pending_verification"`
		DisabledReason string   `json:"disabled_reason"`
	} `json:"requirements"`
}

func (a *account) update() *payment.PayoutAccountUpdate {
	u := &payment.PayoutAccountUpdate{GatewayRef: a.ID, Reason: a.Requirements.DisabledReason}
	due := append(append([]string{}, a.Requirements.PastDue...), a.Requirements.CurrentlyDue...)
	switch {
	case strings.HasPrefix(a.Requirements.DisabledReason, "rejected"):
		u.Status = payment.AccountDisabled
	case a.PayoutsEnabled && a.Capabilities.Transfers == "active":
		u.Status = payment.AccountActive
	case !a.DetailsSubmitted:
		u.Status = payment.AccountOnboarding
	case len(due) > 0 || a.Requirements.DisabledReason != "":
		u.Status = payment.AccountRestricted
	default:
		u.Status = payment.AccountVerifying
	}
	u.RequirementsDue = dedupe(due)
	return u
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (g *Gateway) callIdem(ctx context.Context, method, path string, form url.Values, key string, out any) error {
	h := payment.Bearer(g.key)
	if key != "" {
		h.Set("Idempotency-Key", key)
	}
	return payment.Call{Gateway: "stripe", Client: g.cfg.Client(), Method: method, URL: g.api + path, Header: h,
		Form: form}.Do(ctx, out)
}

// CreatePayoutAccount opens an Express connected account.
func (g *Gateway) CreatePayoutAccount(ctx context.Context, a *payment.PayoutAccount) (*payment.PayoutAccountUpdate, error) {
	f := url.Values{
		"type":                                  {"express"},
		"capabilities[transfers][requested]":    {"true"},
		"metadata[payout_account_id]":           {a.ID},
		"business_profile[product_description]": {payment.Pick(a.Recipient.Name, "Payouts")},
	}
	if a.Recipient.Country != "" {
		f.Set("country", a.Recipient.Country)
	}
	if a.Recipient.Email != "" {
		f.Set("email", a.Recipient.Email)
	}
	if a.Recipient.OwnerType != "" {
		f.Set("metadata[owner]", a.Recipient.OwnerType+":"+a.Recipient.OwnerID)
	}
	var acc account
	if err := g.callIdem(ctx, http.MethodPost, "/v1/accounts", f, "acct-"+a.ID, &acc); err != nil {
		return nil, err
	}
	return acc.update(), nil
}

// PayoutAccountStatus reads the connected account.
func (g *Gateway) PayoutAccountStatus(ctx context.Context, a *payment.PayoutAccount) (*payment.PayoutAccountUpdate, error) {
	var acc account
	if err := g.call(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(a.GatewayRef), nil, &acc); err != nil {
		return nil, err
	}
	return acc.update(), nil
}

// PayoutOnboardingLink creates an Account Link to Stripe's hosted
// onboarding.
func (g *Gateway) PayoutOnboardingLink(ctx context.Context, a *payment.PayoutAccount, returnURL, refreshURL string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := g.call(ctx, http.MethodPost, "/v1/account_links", url.Values{"account": {a.GatewayRef},
		"return_url": {returnURL}, "refresh_url": {refreshURL}, "type": {"account_onboarding"}}, &out)
	return out.URL, err
}

type transfer struct {
	ID             string            `json:"id"`
	Amount         int64             `json:"amount"`
	AmountReversed int64             `json:"amount_reversed"`
	Reversed       bool              `json:"reversed"`
	Metadata       map[string]string `json:"metadata"`
}

func (t *transfer) update() *payment.PayoutUpdate {
	u := &payment.PayoutUpdate{PayoutID: t.Metadata["payout_id"], GatewayRef: t.ID, Status: payment.PayoutPaid}
	if t.Reversed || (t.Amount > 0 && t.AmountReversed >= t.Amount) {
		u.Status, u.FailureCode, u.FailureReason = payment.PayoutReturned, "reversed", "The transfer was reversed"
	}
	return u
}

// SendPayout transfers the amount to the connected account. The money
// leaves the platform's balance at once, so the payout is paid.
func (g *Gateway) SendPayout(ctx context.Context, p *payment.Payout, a *payment.PayoutAccount) (*payment.PayoutUpdate, error) {
	f := url.Values{
		"amount":               {strconv.FormatInt(p.Amount, 10)},
		"currency":             {strings.ToLower(p.Currency)},
		"destination":          {a.GatewayRef},
		"metadata[payout_id]":  {p.ID},
		"metadata[payout_key]": {p.Key},
	}
	if p.Reference != "" {
		f.Set("transfer_group", p.Reference)
	}
	if p.Description != "" {
		f.Set("description", p.Description)
	}
	var t transfer
	if err := g.callIdem(ctx, http.MethodPost, "/v1/transfers", f, p.IdempotencyKey(), &t); err != nil {
		return nil, err
	}
	return t.update(), nil
}

// PayoutStatus reads the transfer, which reports a reversal.
func (g *Gateway) PayoutStatus(ctx context.Context, p *payment.Payout) (*payment.PayoutUpdate, error) {
	var t transfer
	if err := g.call(ctx, http.MethodGet, "/v1/transfers/"+url.PathEscape(p.GatewayRef), nil, &t); err != nil {
		return nil, err
	}
	return t.update(), nil
}

// payoutEvent maps Connect events; handled is false for other events.
func payoutEvent(typ string, obj json.RawMessage) (*payment.Update, bool) {
	switch {
	case typ == "account.updated":
		var acc account
		_ = json.Unmarshal(obj, &acc)
		return &payment.Update{PayoutAccount: acc.update()}, true
	case strings.HasPrefix(typ, "transfer."):
		var t transfer
		_ = json.Unmarshal(obj, &t)
		u := t.update()
		if typ == "transfer.created" || typ == "transfer.updated" || typ == "transfer.reversed" {
			return &payment.Update{Payouts: []*payment.PayoutUpdate{u}}, true
		}
		return &payment.Update{Ignore: true}, true
	}
	return nil, false
}
