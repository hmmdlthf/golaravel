package paypal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/golaravel/golaravel/pkg/payment"
)

// Payouts through the PayPal Payouts API: money goes to a PayPal account
// by email, PayPal ID or phone. PayPal must approve the app for Payouts
// (Developer Dashboard → the app → Features → Payouts, and a request to
// PayPal for live). One payout is a batch of one; payout batches go in one
// call.
//
// Webhooks: subscribe the app's webhook to PAYMENT.PAYOUTS-ITEM.* events.
// An unclaimed payout (no PayPal account yet) stays processing and comes
// back returned after 30 days.

var recipientTypes = map[string]string{"EMAIL": "Email", "PAYPAL_ID": "PayPal account ID", "PHONE": "Phone"}

func payoutFields() []payment.Field {
	return []payment.Field{
		{Name: "recipient_type", Label: "Send to", Type: payment.FieldSelect, Default: "EMAIL", Options: recipientTypes},
		{Name: "receiver", Label: "PayPal email, ID or phone", Type: payment.FieldText,
			Help: "Blank uses the recipient's email."},
	}
}

func receiver(a *payment.PayoutAccount) (typ, to string) {
	return payment.Pick(a.Details["recipient_type"], "EMAIL"), payment.Pick(a.Details["receiver"], a.Recipient.Email)
}

// CreatePayoutAccount records the PayPal receiver; there is no onboarding.
func (g *Gateway) CreatePayoutAccount(_ context.Context, a *payment.PayoutAccount) (*payment.PayoutAccountUpdate, error) {
	typ, to := receiver(a)
	if _, ok := recipientTypes[typ]; !ok {
		return nil, errors.New("paypal: send payouts to EMAIL, PAYPAL_ID or PHONE")
	}
	if strings.TrimSpace(to) == "" {
		return nil, errors.New("paypal: a payout account needs the receiver's PayPal email, ID or phone")
	}
	return &payment.PayoutAccountUpdate{GatewayRef: typ + ":" + to, Status: payment.AccountActive}, nil
}

type payoutItem struct {
	PayoutItemID      string `json:"payout_item_id"`
	TransactionStatus string `json:"transaction_status"`
	PayoutBatchID     string `json:"payout_batch_id"`
	PayoutItemFee     *struct {
		Value    string `json:"value"`
		Currency string `json:"currency"`
	} `json:"payout_item_fee"`
	PayoutItem struct {
		SenderItemID string `json:"sender_item_id"`
	} `json:"payout_item"`
	Errors *struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	} `json:"errors"`
}

func (it *payoutItem) update() *payment.PayoutUpdate {
	u := &payment.PayoutUpdate{PayoutID: it.PayoutItem.SenderItemID, GatewayRef: it.PayoutItemID,
		Data: map[string]string{"batch_id": it.PayoutBatchID, "paypal_status": it.TransactionStatus}}
	switch it.TransactionStatus {
	case "SUCCESS":
		u.Status = payment.PayoutPaid
	case "FAILED", "BLOCKED", "DENIED":
		u.Status = payment.PayoutFailed
	case "RETURNED", "REFUNDED", "REVERSED":
		u.Status = payment.PayoutReturned
	case "CANCELED":
		u.Status = payment.PayoutCanceled
	default: // PENDING, UNCLAIMED, ONHOLD, NEW
		u.Status = payment.PayoutProcessing
	}
	if it.Errors != nil {
		u.FailureCode, u.FailureReason = it.Errors.Name, it.Errors.Message
	} else if u.Status == payment.PayoutReturned || u.Status == payment.PayoutFailed {
		u.FailureReason = "PayPal reported " + strings.ToLower(it.TransactionStatus)
	}
	if f := it.PayoutItemFee; f != nil && f.Value != "" {
		if fee, err := payment.ParseDecimal(f.Value, f.Currency); err == nil {
			u.Fee = fee
		}
	}
	return u
}

type batchAnswer struct {
	BatchHeader struct {
		PayoutBatchID string `json:"payout_batch_id"`
		BatchStatus   string `json:"batch_status"`
	} `json:"batch_header"`
	Items []payoutItem `json:"items"`
}

func (g *Gateway) sendItems(ctx context.Context, senderBatchID, subject string, payouts []*payment.Payout,
	accounts map[string]*payment.PayoutAccount) (*batchAnswer, error) {
	items := make([]map[string]any, 0, len(payouts))
	for _, p := range payouts {
		typ, to := receiver(accounts[p.AccountID])
		items = append(items, map[string]any{
			"recipient_type": typ, "receiver": to, "sender_item_id": p.ID,
			"amount": map[string]string{"currency": p.Currency, "value": payment.Decimal(p.Amount, p.Currency)},
			"note":   payment.Pick(p.Description, p.Reference, "Payout"),
		})
	}
	body := map[string]any{
		"sender_batch_header": map[string]string{"sender_batch_id": senderBatchID, "email_subject": subject},
		"items":               items,
	}
	var out batchAnswer
	if err := g.call(ctx, http.MethodPost, "/v1/payments/payouts", body, &out, senderBatchID); err != nil {
		return nil, err
	}
	return &out, nil
}

func batchUpdates(out *batchAnswer, payouts []*payment.Payout) []*payment.PayoutUpdate {
	var upds []*payment.PayoutUpdate
	for _, p := range payouts {
		u := &payment.PayoutUpdate{PayoutID: p.ID, GatewayRef: "batch:" + out.BatchHeader.PayoutBatchID,
			Status: payment.PayoutProcessing,
			Data:   map[string]string{"batch_id": out.BatchHeader.PayoutBatchID, "batch_ref": out.BatchHeader.PayoutBatchID}}
		if out.BatchHeader.BatchStatus == "DENIED" {
			u.Status, u.FailureReason = payment.PayoutFailed, "PayPal denied the payout batch"
		}
		upds = append(upds, u)
	}
	return upds
}

// SendPayout sends a batch of one. Its sender_batch_id is the payout's
// idempotency key, which PayPal refuses to pay twice.
func (g *Gateway) SendPayout(ctx context.Context, p *payment.Payout, a *payment.PayoutAccount) (*payment.PayoutUpdate, error) {
	out, err := g.sendItems(ctx, p.IdempotencyKey(), payment.Pick(p.Description, "You have a payout"),
		[]*payment.Payout{p}, map[string]*payment.PayoutAccount{p.AccountID: a})
	if err != nil {
		return nil, err
	}
	return batchUpdates(out, []*payment.Payout{p})[0], nil
}

// SendPayoutBatch sends many payouts in one PayPal batch.
func (g *Gateway) SendPayoutBatch(ctx context.Context, b *payment.PayoutBatch, payouts []*payment.Payout,
	accounts map[string]*payment.PayoutAccount) ([]*payment.PayoutUpdate, error) {
	out, err := g.sendItems(ctx, b.ID, payment.Pick(b.Note, "You have a payout"), payouts, accounts)
	if err != nil {
		return nil, err
	}
	return batchUpdates(out, payouts), nil
}

// PayoutStatus reads the item, or finds it in its batch the first time.
func (g *Gateway) PayoutStatus(ctx context.Context, p *payment.Payout) (*payment.PayoutUpdate, error) {
	if ref := p.GatewayRef; ref != "" && !strings.HasPrefix(ref, "batch:") {
		var it payoutItem
		if err := g.call(ctx, http.MethodGet, "/v1/payments/payouts-item/"+url.PathEscape(ref), nil, &it); err != nil {
			return nil, err
		}
		return it.update(), nil
	}
	batch := payment.Pick(p.Data["batch_id"], strings.TrimPrefix(p.GatewayRef, "batch:"))
	var out batchAnswer
	if err := g.call(ctx, http.MethodGet, "/v1/payments/payouts/"+url.PathEscape(batch)+"?page_size=1000", nil, &out); err != nil {
		return nil, err
	}
	for i := range out.Items {
		if out.Items[i].PayoutItem.SenderItemID == p.ID {
			out.Items[i].PayoutBatchID = batch
			return out.Items[i].update(), nil
		}
	}
	return &payment.PayoutUpdate{PayoutID: p.ID}, nil
}

// CancelPayout cancels an unclaimed item; the money comes back.
func (g *Gateway) CancelPayout(ctx context.Context, p *payment.Payout) (*payment.PayoutUpdate, error) {
	if strings.HasPrefix(p.GatewayRef, "batch:") || p.GatewayRef == "" {
		u, err := g.PayoutStatus(ctx, p)
		if err != nil {
			return nil, err
		}
		if u.GatewayRef == "" || strings.HasPrefix(u.GatewayRef, "batch:") {
			return nil, errors.New("paypal: the payout isn't known to PayPal yet; try again shortly")
		}
		p.GatewayRef = u.GatewayRef
	}
	var it payoutItem
	if err := g.call(ctx, http.MethodPost, "/v1/payments/payouts-item/"+url.PathEscape(p.GatewayRef)+"/cancel", nil, &it); err != nil {
		return nil, err
	}
	return it.update(), nil
}

// payoutEvent maps PAYMENT.PAYOUTS-ITEM.* events.
func payoutEvent(typ string, res json.RawMessage) (*payment.Update, bool) {
	switch {
	case strings.HasPrefix(typ, "PAYMENT.PAYOUTS-ITEM."):
		var it payoutItem
		_ = json.Unmarshal(res, &it)
		return &payment.Update{Payouts: []*payment.PayoutUpdate{it.update()}}, true
	case strings.HasPrefix(typ, "PAYMENT.PAYOUTSBATCH."):
		return &payment.Update{Ignore: true}, true
	}
	return nil, false
}
