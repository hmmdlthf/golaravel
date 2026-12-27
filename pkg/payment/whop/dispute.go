package whop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

type dispute struct {
	ID            string      `json:"id"`
	Status        string      `json:"status"`
	Inquiry       bool        `json:"inquiry"`
	Acceptable    bool        `json:"acceptable"`
	Amount        json.Number `json:"amount"` // whole units
	Currency      string      `json:"currency"`
	Reason        string      `json:"reason"`
	ReasonCode    string      `json:"reason_code"`
	DueAt         *time.Time  `json:"evidence_due_at"`
	SubmittedAt   *time.Time  `json:"evidence_submitted_at"`
	CreatedAt     time.Time   `json:"created_at"`
	FailureReason string      `json:"submission_failure_reason"`
	Fee           *money      `json:"fee"`
	Payment       struct {
		ID string `json:"id"`
	} `json:"payment"`
}

func (d *dispute) update() *payment.DisputeUpdate {
	amount := &money{Amount: d.Amount, Currency: d.Currency}
	u := &payment.DisputeUpdate{GatewayRef: d.ID, Amount: amount.minor(), Currency: d.Currency, Reason: d.Reason, ReasonCode: d.ReasonCode,
		Inquiry: d.Inquiry, DueAt: d.DueAt, SubmittedAt: d.SubmittedAt, OpenedAt: d.CreatedAt, FailureReason: d.FailureReason}
	if d.Fee != nil {
		u.Fee, u.FeeCurrency = d.Fee.minor(), d.Fee.Currency
	}
	status, inquiry := strings.CutPrefix(d.Status, "warning_")
	u.Inquiry = u.Inquiry || inquiry
	switch status {
	case "needs_response":
		u.Status = payment.DisputeNeedsResponse
	case "under_review", "generating_response": // Whop is handing the evidence in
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
	return u
}

func (g *Gateway) dispute(ctx context.Context, id string) (*dispute, error) {
	var d dispute
	if err := g.call(ctx, http.MethodGet, "/disputes/"+url.PathEscape(id), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// locate finds this app's payment of a Whop payment: its id, or Whop's id,
// under which a subscription period is recorded.
func (g *Gateway) locate(ctx context.Context, id string) (paymentRef, whopRef string, err error) {
	if id == "" {
		return "", "", nil
	}
	w, err := g.payment(ctx, id)
	if err != nil {
		return "", "", err
	}
	return paymentID(w.Metadata), w.ID, nil
}

// FetchDispute reads a dispute.
func (g *Gateway) FetchDispute(ctx context.Context, ref string) (*payment.DisputeUpdate, error) {
	if isCase(ref) {
		return g.fetchCase(ctx, ref)
	}
	d, err := g.dispute(ctx, ref)
	if err != nil {
		return nil, err
	}
	u := d.update()
	u.PaymentID, u.PaymentRef, err = g.locate(ctx, d.Payment.ID)
	return u, err
}

// Disputes lists the account's disputes.
func (g *Gateway) Disputes(ctx context.Context, cursor string) ([]*payment.DisputeUpdate, string, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{"account_id": {account}, "first": {"50"}}
	if cursor != "" {
		q.Set("after", cursor)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		PageInfo pageInfo `json:"page_info"`
	}
	if err := g.call(ctx, http.MethodGet, "/disputes?"+q.Encode(), nil, &out); err != nil {
		return nil, "", err
	}
	var list []*payment.DisputeUpdate
	for _, d := range out.Data { // the list leaves out the deadline and more
		u, err := g.FetchDispute(ctx, d.ID)
		if err != nil {
			return nil, "", err
		}
		list = append(list, u)
	}
	return list, out.PageInfo.next(), nil
}

type pageInfo struct {
	EndCursor   string `json:"end_cursor"`
	HasNextPage bool   `json:"has_next_page"`
}

func (p pageInfo) next() string {
	if !p.HasNextPage {
		return ""
	}
	return p.EndCursor
}

// Whop has four places for one file each, and a list for the others.
var (
	evidenceSlots = map[payment.DisputeFileKind]string{
		payment.DisputeFileCommunication: "customer_communication_attachment",
		payment.DisputeFileRefunds:       "refund_policy_attachment",
		payment.DisputeFileCancellation:  "cancellation_policy_attachment",
		payment.DisputeFileOther:         "uncategorized_attachment",
	}
	evidenceTypes = map[payment.DisputeFileKind]string{
		payment.DisputeFileCommunication: "customer_communication",
		payment.DisputeFileReceipt:       "customer_order_history",
		payment.DisputeFileShipping:      "physical_fulfillment",
		payment.DisputeFileService:       "digital_fulfillment",
	}
)

// RespondDispute uploads the files, fills in the evidence and submits it.
// Whop then hands it to the bank, and may come back with a FailureReason.
func (g *Gateway) RespondDispute(ctx context.Context, d *payment.Dispute, e *payment.DisputeEvidence) (*payment.DisputeUpdate, error) {
	if isCase(d.GatewayRef) {
		return g.answerCase(ctx, d.GatewayRef, caseMessage(e), e.Files, "deny", "reply")
	}
	now, err := g.dispute(ctx, d.GatewayRef)
	if err != nil {
		return nil, err
	}
	if u := now.update(); u.Status != payment.DisputeNeedsResponse {
		if now.SubmittedAt == nil && now.Status != "generating_response" {
			return nil, errors.New("whop: the time to answer this dispute has passed")
		}
		return u, nil // submitted before, and the answer got lost
	}
	ev := map[string]any{}
	notes := []string{e.Notes}
	for _, x := range []struct{ label, value string }{ // Whop has no fields for these
		{"Shipped to", e.ShippingAddress}, {"Carrier", e.ShippingCarrier}, {"Shipped on", e.ShippingDate},
		{"Tracking number", e.TrackingNumber}, {"Customer's IP address", e.CustomerIP},
	} {
		if x.value != "" {
			notes = append(notes, x.label+": "+x.value)
		}
	}
	for k, v := range map[string]string{
		"customer_name": e.CustomerName, "customer_email_address": e.CustomerEmail, "billing_address": e.BillingAddress,
		"product_description": e.ProductDescription, "service_date": e.ServiceDate, "access_activity_log": e.AccessLog,
		"refund_policy_disclosure": e.RefundPolicy, "refund_refusal_explanation": e.RefundRefusal,
		"cancellation_policy_disclosure": e.CancellationPolicy, "notes": strings.TrimSpace(strings.Join(notes, "\n")),
	} {
		if v != "" {
			ev[k] = v
		}
	}
	docs := []any{}
	for _, f := range e.Files {
		slot, kind := evidenceSlots[f.Kind], evidenceTypes[f.Kind]
		if slot == "" && kind == "" {
			slot = evidenceSlots[payment.DisputeFileOther]
		}
		if (slot == "" || ev[slot] != nil) && kind == "" {
			return nil, fmt.Errorf("whop: only one %s file fits in the evidence; merge them into one PDF", strings.ReplaceAll(string(f.Kind), "_", " "))
		}
		id, err := g.Upload(ctx, f.Name, f.Data)
		if err != nil {
			return nil, err
		}
		if slot != "" && ev[slot] == nil {
			ev[slot] = map[string]string{"id": id}
		} else {
			docs = append(docs, map[string]string{"id": id, "document_type": kind})
		}
	}
	ev["documents"] = docs // replaces those of an earlier try
	path := "/disputes/" + url.PathEscape(d.GatewayRef)
	if err := g.call(ctx, http.MethodPatch, path, map[string]any{"evidence": ev}, nil); err != nil {
		return nil, err
	}
	var out dispute
	if err := g.call(ctx, http.MethodPost, path+"/submit", nil, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}

// Upload stores a private file at Whop and returns its id once it is ready.
func (g *Gateway) Upload(ctx context.Context, name string, data []byte) (string, error) {
	type file struct {
		ID      string         `json:"id"`
		Status  string         `json:"upload_status"` // pending, processing, ready, failed
		URL     string         `json:"upload_url"`
		Headers map[string]any `json:"upload_headers"`
	}
	var f file
	if err := g.call(ctx, http.MethodPost, "/files", map[string]any{"filename": payment.Pick(name, "evidence.pdf"), "visibility": "private"}, &f); err != nil {
		return "", err
	}
	if f.URL == "" {
		return "", errors.New("whop: the file upload got no address")
	}
	h := http.Header{}
	for k, v := range f.Headers {
		h.Set(k, fmt.Sprint(v))
	}
	// the storage isn't Whop's API: it must not see the key
	if err := (payment.Call{Gateway: "whop files", Client: g.cfg.Client(), Method: http.MethodPut, URL: f.URL, Header: h, Raw: data}).Do(ctx, nil); err != nil {
		return "", err
	}
	id := f.ID
	for wait := 200 * time.Millisecond; ; wait = min(wait*2, 3*time.Second) {
		f = file{}
		if err := g.call(ctx, http.MethodGet, "/files/"+url.PathEscape(id), nil, &f); err != nil {
			return "", err
		}
		switch f.Status {
		case "ready":
			return id, nil
		case "failed":
			return "", fmt.Errorf("whop: the file %q was refused", name)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
}

// AcceptDispute concedes the dispute. Whop doesn't take this for inquiries.
func (g *Gateway) AcceptDispute(ctx context.Context, d *payment.Dispute) (*payment.DisputeUpdate, error) {
	if isCase(d.GatewayRef) { // Whop refunds the payment
		return g.answerCase(ctx, d.GatewayRef, "", nil, "accept")
	}
	now, err := g.dispute(ctx, d.GatewayRef)
	if err != nil {
		return nil, err
	}
	if u := now.update(); u.Status != payment.DisputeNeedsResponse {
		return u, nil
	}
	if !now.Acceptable {
		return nil, fmt.Errorf("%w: Whop doesn't let this dispute be accepted; refund the payment, or let the deadline pass", payment.ErrNotSupported)
	}
	var out dispute
	if err := g.call(ctx, http.MethodPost, "/disputes/"+url.PathEscape(d.GatewayRef)+"/accept", nil, &out); err != nil {
		return nil, err
	}
	return out.update(), nil
}

func (g *Gateway) disputeEvent(ctx context.Context, typ string, data json.RawMessage) (*payment.Update, error) {
	var ev struct {
		ID           string `json:"id"`
		Type         string `json:"type"`
		PaymentID    string `json:"payment_id"`
		AutoRefunded bool   `json:"auto_refunded"`
	}
	if err := json.Unmarshal(data, &ev); err != nil || ev.ID == "" {
		return nil, fmt.Errorf("whop: unreadable %s webhook: %v", typ, err)
	}
	if strings.HasPrefix(typ, "dispute.") || strings.HasPrefix(typ, "resolution_center_case.") {
		// events can arrive out of order, so take the dispute as it is now
		u, err := g.FetchDispute(ctx, ev.ID)
		return &payment.Update{Dispute: u}, err
	}
	a := &payment.DisputeAlertUpdate{Refunded: ev.AutoRefunded}
	switch ev.Type {
	case "early_fraud_warning":
		a.Kind = payment.DisputeAlertFraud
	case "dispute_alert":
		a.Kind = payment.DisputeAlertComplaint
	case "rapid_dispute_resolution":
		a.Kind = payment.DisputeAlertResolved
	default:
		return &payment.Update{Ignore: true}, nil
	}
	var err error
	a.PaymentID, a.PaymentRef, err = g.locate(ctx, ev.PaymentID)
	return &payment.Update{DisputeAlert: a}, err
}
