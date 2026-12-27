package stripe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

const filesAPI = "https://files.stripe.com"

type dispute struct {
	ID                 string `json:"id"`
	Amount             int64  `json:"amount"`
	Currency           string `json:"currency"`
	Created            int64  `json:"created"`
	PaymentIntent      any    `json:"payment_intent"`
	Reason             string `json:"reason"`
	Status             string `json:"status"`
	BalanceTransaction []struct {
		Fee      int64  `json:"fee"`
		Currency string `json:"currency"`
	} `json:"balance_transactions"`
	EvidenceDetails struct {
		DueBy           int64 `json:"due_by"`
		SubmissionCount int   `json:"submission_count"`
	} `json:"evidence_details"`
	PaymentMethodDetails struct {
		Card struct {
			NetworkReasonCode string `json:"network_reason_code"`
		} `json:"card"`
	} `json:"payment_method_details"`
}

func (d *dispute) update() *payment.DisputeUpdate {
	u := &payment.DisputeUpdate{GatewayRef: d.ID, Amount: d.Amount, Currency: d.Currency, Reason: d.Reason,
		ReasonCode: d.PaymentMethodDetails.Card.NetworkReasonCode, OpenedAt: time.Unix(d.Created, 0)}
	status, inquiry := strings.CutPrefix(d.Status, "warning_")
	u.Inquiry = inquiry
	switch strings.TrimPrefix(status, "appeal_") {
	case "needs_response":
		u.Status = payment.DisputeNeedsResponse
	case "under_review":
		u.Status = payment.DisputeUnderReview
	case "won":
		u.Status = payment.DisputeWon
	case "lost":
		u.Status = payment.DisputeLost
	case "prevented":
		u.Status = payment.DisputePrevented
	case "closed":
		u.Status = payment.DisputeClosed
	}
	if d.EvidenceDetails.DueBy > 0 {
		t := time.Unix(d.EvidenceDetails.DueBy, 0)
		u.DueAt = &t
	}
	for _, b := range d.BalanceTransaction { // a fee given back is negative
		u.Fee += b.Fee
		u.FeeCurrency = b.Currency
	}
	return u
}

// located adds which payment the dispute is about.
func (g *Gateway) located(ctx context.Context, d *dispute) (*payment.DisputeUpdate, error) {
	u := d.update()
	var err error
	u.PaymentID, u.PaymentRef, err = g.locate(ctx, idOf(d.PaymentIntent))
	return u, err
}

// locate finds this app's payment of a payment intent: its id, or the
// invoice a subscription period is recorded under.
func (g *Gateway) locate(ctx context.Context, intentID string) (id, ref string, err error) {
	if intentID == "" {
		return "", "", nil
	}
	var pi struct {
		Metadata map[string]string `json:"metadata"`
		Invoice  any               `json:"invoice"`
	}
	if err := g.call(ctx, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(intentID), nil, &pi); err != nil {
		return "", "", err
	}
	if id := pi.Metadata["payment_id"]; id != "" {
		return id, "", nil
	}
	if ref := idOf(pi.Invoice); ref != "" {
		return "", ref, nil
	}
	// newer API versions link the two from the invoice's side
	var out struct {
		Data []struct {
			Invoice any `json:"invoice"`
		} `json:"data"`
	}
	q := url.Values{"payment[type]": {"payment_intent"}, "payment[payment_intent]": {intentID}}
	err = g.call(ctx, http.MethodGet, "/v1/invoice_payments?"+q.Encode(), nil, &out)
	var apiErr *payment.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusBadRequest) {
		return "", "", nil // an older API version, and no invoice
	}
	if err != nil || len(out.Data) == 0 {
		return "", "", err
	}
	return "", idOf(out.Data[0].Invoice), nil
}

func (g *Gateway) disputeEvent(ctx context.Context, typ string, obj json.RawMessage) (*payment.Update, bool, error) {
	switch {
	case strings.HasPrefix(typ, "charge.dispute."):
		var d dispute
		if err := json.Unmarshal(obj, &d); err != nil {
			return nil, true, fmt.Errorf("stripe: unreadable %s webhook: %w", typ, err)
		}
		// events can arrive out of order, so take the dispute as it is now
		u, err := g.FetchDispute(ctx, d.ID)
		return &payment.Update{Dispute: u}, true, err
	case typ == "radar.early_fraud_warning.created":
		var w struct {
			Actionable    bool `json:"actionable"`
			PaymentIntent any  `json:"payment_intent"`
		}
		if err := json.Unmarshal(obj, &w); err != nil {
			return nil, true, fmt.Errorf("stripe: unreadable %s webhook: %w", typ, err)
		}
		if !w.Actionable { // already refunded or disputed
			return &payment.Update{Ignore: true}, true, nil
		}
		id, ref, err := g.locate(ctx, idOf(w.PaymentIntent))
		return &payment.Update{DisputeAlert: &payment.DisputeAlertUpdate{PaymentID: id, PaymentRef: ref, Kind: payment.DisputeAlertFraud}}, true, err
	}
	return nil, false, nil
}

// FetchDispute reads a dispute.
func (g *Gateway) FetchDispute(ctx context.Context, ref string) (*payment.DisputeUpdate, error) {
	var d dispute
	if err := g.call(ctx, http.MethodGet, "/v1/disputes/"+url.PathEscape(ref), nil, &d); err != nil {
		return nil, err
	}
	return g.located(ctx, &d)
}

// Disputes lists the account's disputes.
func (g *Gateway) Disputes(ctx context.Context, cursor string) ([]*payment.DisputeUpdate, string, error) {
	q := url.Values{"limit": {"50"}}
	if cursor != "" {
		q.Set("starting_after", cursor)
	}
	var out struct {
		Data    []*dispute `json:"data"`
		HasMore bool       `json:"has_more"`
	}
	if err := g.call(ctx, http.MethodGet, "/v1/disputes?"+q.Encode(), nil, &out); err != nil {
		return nil, "", err
	}
	var list []*payment.DisputeUpdate
	for _, d := range out.Data {
		u, err := g.located(ctx, d)
		if err != nil {
			return nil, "", err
		}
		list = append(list, u)
	}
	if !out.HasMore || len(out.Data) == 0 {
		return list, "", nil
	}
	return list, out.Data[len(out.Data)-1].ID, nil
}

var evidenceFiles = map[payment.DisputeFileKind]string{
	payment.DisputeFileReceipt:       "receipt",
	payment.DisputeFileCommunication: "customer_communication",
	payment.DisputeFileShipping:      "shipping_documentation",
	payment.DisputeFileService:       "service_documentation",
	payment.DisputeFileRefunds:       "refund_policy",
	payment.DisputeFileCancellation:  "cancellation_policy",
	payment.DisputeFileOther:         "uncategorized_file",
}

// RespondDispute uploads the files and submits the evidence. Stripe takes
// one file of each kind, PDF, JPEG or PNG, and 4.5 MB in all.
func (g *Gateway) RespondDispute(ctx context.Context, d *payment.Dispute, e *payment.DisputeEvidence) (*payment.DisputeUpdate, error) {
	f := url.Values{"submit": {"true"}}
	for k, v := range map[string]string{
		"customer_name": e.CustomerName, "customer_email_address": e.CustomerEmail, "customer_purchase_ip": e.CustomerIP,
		"billing_address": e.BillingAddress, "product_description": e.ProductDescription, "service_date": e.ServiceDate,
		"access_activity_log": e.AccessLog, "refund_policy_disclosure": e.RefundPolicy, "refund_refusal_explanation": e.RefundRefusal,
		"cancellation_policy_disclosure": e.CancellationPolicy, "shipping_address": e.ShippingAddress, "shipping_carrier": e.ShippingCarrier,
		"shipping_date": e.ShippingDate, "shipping_tracking_number": e.TrackingNumber, "uncategorized_text": e.Notes,
	} {
		if v != "" {
			f.Set("evidence["+k+"]", v)
		}
	}
	files, size := map[string]payment.DisputeFile{}, 0
	for _, file := range e.Files {
		k := payment.Pick(evidenceFiles[file.Kind], "uncategorized_file")
		if _, twice := files[k]; twice {
			return nil, fmt.Errorf("stripe: only one %s file fits in the evidence; merge them into one PDF", strings.ReplaceAll(k, "_", " "))
		}
		files[k] = file
		size += len(file.Data)
	}
	if size > 4_500_000 {
		return nil, errors.New("stripe: the evidence files can't be more than 4.5 MB together")
	}
	for k, file := range files {
		id, err := g.upload(ctx, d, file)
		if err != nil {
			return nil, err
		}
		f.Set("evidence["+k+"]", id)
	}
	var out dispute
	if err := g.call(ctx, http.MethodPost, "/v1/disputes/"+url.PathEscape(d.GatewayRef), f, &out); err != nil {
		return nil, err
	}
	u := out.update()
	if u.Status == payment.DisputeNeedsResponse && out.EvidenceDetails.SubmissionCount > 0 {
		u.Status = payment.DisputeUnderReview
	}
	return u, nil
}

func (g *Gateway) upload(ctx context.Context, d *payment.Dispute, file payment.DisputeFile) (string, error) {
	base := g.api
	if base == defaultAPI {
		base = filesAPI
	}
	h := payment.Bearer(g.key)
	sum := sha256.Sum256(append([]byte(d.ID+"/"+string(file.Kind)+"/"+file.Name+"/"), file.Data...))
	h.Set("Idempotency-Key", hex.EncodeToString(sum[:]))
	var out struct {
		ID string `json:"id"`
	}
	err := payment.Call{Gateway: "stripe", Client: g.cfg.Client(), Method: http.MethodPost, URL: base + "/v1/files", Header: h,
		Form:  url.Values{"purpose": {"dispute_evidence"}},
		Files: []payment.CallFile{{Field: "file", Name: payment.Pick(file.Name, "evidence"), ContentType: file.ContentType, Data: file.Data}},
	}.Do(ctx, &out)
	return out.ID, err
}

// AcceptDispute closes the dispute as lost.
func (g *Gateway) AcceptDispute(ctx context.Context, d *payment.Dispute) (*payment.DisputeUpdate, error) {
	var out dispute
	if err := g.call(ctx, http.MethodPost, "/v1/disputes/"+url.PathEscape(d.GatewayRef)+"/close", url.Values{}, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}
