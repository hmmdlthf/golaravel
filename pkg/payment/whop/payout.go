package whop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// Marketplaces: each seller gets an account under the platform's, and proves
// who they are on Whop's page. A payout is a transfer from the platform's
// balance to that account; the seller withdraws it from there.

type sellerAccount struct {
	ID           string `json:"id"`
	Status       string `json:"status"` // active, suspended
	StatusReason string `json:"status_reason"`
	Capabilities struct {
		Payout string `json:"standard_payout"` // active, inactive, pending
	} `json:"capabilities"`
	Verification map[string]*struct { // individual and business
		Status string `json:"status"` // not_started, pending, manual_review, approved, rejected
	} `json:"verification"`
	RequiredActions []struct {
		Action string `json:"action"`
		Status string `json:"status"` // required, pending
		Title  string `json:"title"`
	} `json:"required_actions"`
}

func (a *sellerAccount) update() *payment.PayoutAccountUpdate {
	u := &payment.PayoutAccountUpdate{GatewayRef: a.ID, Reason: a.StatusReason}
	for _, r := range a.RequiredActions {
		if r.Status == "required" {
			u.RequirementsDue = append(u.RequirementsDue, payment.Pick(r.Title, r.Action))
		}
	}
	var checks []string
	for _, v := range a.Verification {
		if v != nil {
			checks = append(checks, v.Status)
		}
	}
	switch {
	case a.Status == "suspended":
		u.Status = payment.AccountRestricted
	case a.Capabilities.Payout == "active":
		u.Status = payment.AccountActive
	case slices.Contains(checks, "pending"), slices.Contains(checks, "manual_review"):
		u.Status = payment.AccountVerifying
	case slices.Contains(checks, "approved") && a.Capabilities.Payout == "pending":
		u.Status = payment.AccountVerifying
	case slices.Contains(checks, "approved"), slices.Contains(checks, "rejected"):
		u.Status = payment.AccountRestricted
	default:
		u.Status = payment.AccountOnboarding
	}
	return u
}

// CreatePayoutAccount opens an account under the platform's. Whop answers
// with the same one when it is asked again.
func (g *Gateway) CreatePayoutAccount(ctx context.Context, a *payment.PayoutAccount) (*payment.PayoutAccountUpdate, error) {
	if a.Recipient.Email == "" {
		return nil, errors.New("whop: a seller's account needs an email address")
	}
	in := map[string]any{"email": a.Recipient.Email, "external_id": a.ID, "title": cut(payment.Pick(a.Recipient.Name, a.Recipient.Email), 80),
		"metadata": map[string]string{"payout_account_id": a.ID}}
	if a.Recipient.Country != "" {
		in["country"] = a.Recipient.Country
	}
	var out sellerAccount
	if err := g.call(ctx, http.MethodPost, "/accounts", in, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}

func (g *Gateway) seller(ctx context.Context, id string) (*payment.PayoutAccountUpdate, error) {
	var out sellerAccount
	if err := g.call(ctx, http.MethodGet, "/accounts/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}

// PayoutAccountStatus reads the seller's account.
func (g *Gateway) PayoutAccountStatus(ctx context.Context, a *payment.PayoutAccount) (*payment.PayoutAccountUpdate, error) {
	return g.seller(ctx, a.GatewayRef)
}

// PayoutOnboardingLink opens Whop's identity check, or for a seller who
// passed it, the page to withdraw money.
func (g *Gateway) PayoutOnboardingLink(ctx context.Context, a *payment.PayoutAccount, returnURL, refreshURL string) (string, error) {
	if !strings.HasPrefix(returnURL, "https://") {
		return "", errors.New("whop: sellers can only be sent back to an https:// address; set BaseURL to one (a tunnel while you develop)")
	}
	use := "account_onboarding"
	if a.Status == payment.AccountActive {
		use = "payouts_portal"
	}
	var out struct {
		URL string `json:"url"`
	}
	err := g.call(ctx, http.MethodPost, "/account_links", map[string]any{"account_id": a.GatewayRef, "use_case": use,
		"return_url": returnURL, "refresh_url": refreshURL}, &out)
	return out.URL, err
}

type transfer struct {
	ID            string         `json:"id"`
	Status        string         `json:"status"` // processing, succeeded, failed
	Fee           *money         `json:"fee"`
	FailureCode   string         `json:"failure_code"`
	FailureReason string         `json:"failure_reason"`
	Metadata      map[string]any `json:"metadata"`
}

func (t *transfer) update() *payment.PayoutUpdate {
	u := &payment.PayoutUpdate{PayoutID: metaString(t.Metadata, "payout_id"), GatewayRef: t.ID, Fee: t.Fee.minor(), Status: payment.PayoutProcessing}
	switch t.Status {
	case "succeeded":
		u.Status = payment.PayoutPaid
	case "failed":
		u.Status, u.FailureCode, u.FailureReason = payment.PayoutFailed, t.FailureCode, payment.Pick(t.FailureReason, "The transfer failed")
	}
	return u
}

// SendPayout transfers the amount to the seller's account.
func (g *Gateway) SendPayout(ctx context.Context, p *payment.Payout, a *payment.PayoutAccount) (*payment.PayoutUpdate, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	in := map[string]any{"type": "balance", "amount": json.Number(payment.Decimal(p.Amount, p.Currency)), "currency": strings.ToLower(p.Currency),
		"origin_id": account, "destination_id": a.GatewayRef, "idempotence_key": p.IdempotencyKey(),
		"metadata": map[string]string{"payout_id": p.ID, "payout_key": p.Key}}
	if n := payment.Pick(p.Description, p.Reference); n != "" {
		in["notes"] = cut(n, 50)
	}
	var t transfer
	if err := g.call(ctx, http.MethodPost, "/transfers", in, &t); err != nil {
		return nil, err
	}
	return t.update(), nil
}

// PayoutStatus reads the transfer.
func (g *Gateway) PayoutStatus(ctx context.Context, p *payment.Payout) (*payment.PayoutUpdate, error) {
	var t transfer
	if err := g.call(ctx, http.MethodGet, "/transfers/"+url.PathEscape(p.GatewayRef), nil, &t); err != nil {
		return nil, err
	}
	return t.update(), nil
}

// payoutEvent reads events about transfers and sellers' accounts; it returns
// nil for the others.
func (g *Gateway) payoutEvent(ctx context.Context, typ, account string, data json.RawMessage, fromSeller bool) (*payment.Update, error) {
	switch {
	case strings.HasPrefix(typ, "transfer."):
		if fromSeller { // a seller's own transfer, with a note of their choice
			return &payment.Update{Ignore: true}, nil
		}
		var t transfer
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", typ, err)
		}
		return &payment.Update{Payouts: []*payment.PayoutUpdate{t.update()}}, nil
	case typ == "account.updated":
		var a sellerAccount
		if err := json.Unmarshal(data, &a); err != nil {
			return nil, fmt.Errorf("whop: unreadable %s webhook: %w", typ, err)
		}
		account = a.ID
	case typ == "payout_account.status_updated", strings.HasPrefix(typ, "verification."), strings.HasPrefix(typ, "identity_profile."):
	default:
		return nil, nil
	}
	if !fromSeller || account == "" {
		return &payment.Update{Ignore: true}, nil // the platform's own account
	}
	// events can arrive out of order, and most don't have the account
	u, err := g.seller(ctx, account)
	if err != nil {
		return nil, err
	}
	return &payment.Update{PayoutAccount: u}, nil
}
