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
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// A case in Whop's Resolution Center is a customer asking Whop, and not
// their bank, for the money back. It is recorded as a dispute AtGateway.

const casePrefix = "reso_"

func isCase(ref string) bool { return strings.HasPrefix(ref, casePrefix) }

type resolutionCase struct {
	ID        string      `json:"id"`
	Status    string      `json:"status"` // awaiting_merchant, awaiting_customer, under_review, closed
	Outcome   string      `json:"outcome"`
	Actions   []string    `json:"available_actions"`
	Amount    json.Number `json:"amount"`
	Currency  string      `json:"currency"`
	Reason    string      `json:"reason"`
	DueAt     *time.Time  `json:"response_due_at"`
	CreatedAt time.Time   `json:"created_at"`
	Payment   struct {
		ID string `json:"id"`
	} `json:"payment"`
}

func (c *resolutionCase) update() *payment.DisputeUpdate {
	u := &payment.DisputeUpdate{GatewayRef: c.ID, Amount: (&money{Amount: c.Amount, Currency: c.Currency}).minor(), Currency: c.Currency,
		Reason: c.Reason, OpenedAt: c.CreatedAt, Inquiry: true, AtGateway: true}
	switch c.Status {
	case "awaiting_merchant":
		u.Status, u.DueAt = payment.DisputeNeedsResponse, c.DueAt
	case "awaiting_customer", "under_review":
		u.Status = payment.DisputeUnderReview
	case "closed":
		switch c.Outcome {
		case "customer_won":
			u.Status = payment.DisputeLost
		case "merchant_won":
			u.Status = payment.DisputeWon
		default: // the customer withdrew it
			u.Status = payment.DisputeClosed
		}
	}
	return u
}

func casePath(id string) string { return "/resolution_center_cases/" + url.PathEscape(id) }

func (g *Gateway) resolutionCase(ctx context.Context, id string) (*resolutionCase, error) {
	var c resolutionCase
	if err := g.call(ctx, http.MethodGet, casePath(id), nil, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (g *Gateway) fetchCase(ctx context.Context, id string) (*payment.DisputeUpdate, error) {
	c, err := g.resolutionCase(ctx, id)
	if err != nil {
		return nil, err
	}
	u := c.update()
	u.PaymentID, u.PaymentRef, err = g.locate(ctx, c.Payment.ID)
	return u, err
}

// GatewayDisputes lists the account's Resolution Center cases.
func (g *Gateway) GatewayDisputes(ctx context.Context, cursor string) ([]*payment.DisputeUpdate, string, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{"account_id": {account}, "first": {"50"}, "order": {"created_at"}, "direction": {"desc"}}
	if cursor != "" {
		q.Set("after", cursor)
	}
	var out struct {
		Data     []*resolutionCase `json:"data"`
		PageInfo pageInfo          `json:"page_info"`
	}
	if err := g.call(ctx, http.MethodGet, "/resolution_center_cases?"+q.Encode(), nil, &out); err != nil {
		return nil, "", err
	}
	var list []*payment.DisputeUpdate
	for _, c := range out.Data {
		u := c.update()
		if u.PaymentID, u.PaymentRef, err = g.locate(ctx, c.Payment.ID); err != nil {
			return nil, "", err
		}
		list = append(list, u)
	}
	return list, out.PageInfo.next(), nil
}

// answerCase does one of the things that Whop allows at this point.
func (g *Gateway) answerCase(ctx context.Context, id, message string, files []payment.DisputeFile, actions ...string) (*payment.DisputeUpdate, error) {
	c, err := g.resolutionCase(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Status != "awaiting_merchant" {
		return c.update(), nil // answered before, and the answer got lost
	}
	i := slices.IndexFunc(actions, func(a string) bool { return slices.Contains(c.Actions, a) })
	if i < 0 {
		return nil, fmt.Errorf("%w: Whop now only takes: %s", payment.ErrNotSupported, strings.ReplaceAll(strings.Join(c.Actions, ", "), "_", " "))
	}
	if len(files) > 3 {
		return nil, errors.New("whop: a Resolution Center case takes up to 3 files at a time; merge them")
	}
	in := map[string]any{}
	if message != "" {
		in["message"] = message
	}
	var docs []map[string]string
	for _, f := range files {
		ref, err := g.Upload(ctx, f.Name, f.Data)
		if err != nil {
			return nil, err
		}
		docs = append(docs, map[string]string{"id": ref})
	}
	if docs != nil {
		in["attachments"] = docs
	}
	var out resolutionCase
	if err := g.call(ctx, http.MethodPost, casePath(id)+"/"+actions[i], in, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}

// caseMessage puts the evidence in words, because a case takes only a text.
func caseMessage(e *payment.DisputeEvidence) string {
	var lines []string
	if e.Notes != "" {
		lines = append(lines, e.Notes)
	}
	for _, x := range []struct{ label, value string }{
		{"Product", e.ProductDescription}, {"Service date", e.ServiceDate}, {"Use of the product", e.AccessLog},
		{"Why no refund is due", e.RefundRefusal}, {"Refund policy", e.RefundPolicy}, {"Cancellation policy", e.CancellationPolicy},
		{"Shipped to", e.ShippingAddress}, {"Carrier", e.ShippingCarrier}, {"Shipped on", e.ShippingDate}, {"Tracking number", e.TrackingNumber},
	} {
		if x.value != "" {
			lines = append(lines, x.label+": "+x.value)
		}
	}
	if len(lines) == 0 {
		return "See the attached files."
	}
	return strings.Join(lines, "\n")
}

// AskCustomer asks the customer of a Resolution Center case for more.
func (g *Gateway) AskCustomer(ctx context.Context, d *payment.Dispute, message string) (*payment.DisputeUpdate, error) {
	if !isCase(d.GatewayRef) {
		return nil, fmt.Errorf("%w: a bank dispute goes through the bank; contact the customer yourself", payment.ErrNotSupported)
	}
	return g.answerCase(ctx, d.GatewayRef, message, nil, "request_info")
}
