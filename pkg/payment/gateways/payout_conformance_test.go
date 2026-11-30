package gateways_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/payment/paymenttest"
	"github.com/golaravel/golaravel/pkg/payment/paypal"
	"github.com/golaravel/golaravel/pkg/payment/stripe"
)

// Every built-in driver that pays out passes the payout suite.

func TestPayoutConformanceTestDriver(t *testing.T) {
	note := func(outcome string) func(testing.TB, *payment.Payout, string) (*http.Request, []byte) {
		return func(_ testing.TB, p *payment.Payout, secret string) (*http.Request, []byte) {
			return post(nil), payment.TestWebhookBody(secret, p.GatewayRef, outcome)
		}
	}
	paymenttest.RunPayouts(t, paymenttest.PayoutProvider{
		Driver:    payment.TestDriver(),
		Settings:  func(_, secret string) map[string]string { return map[string]string{"signing_secret": secret} },
		Recipient: payment.Recipient{Name: "Agent", Email: "agent@example.com"},
		Paid:      note("paid"),
		Failed:    note("failed"),
		Returned:  note("returned"),
	})
}

func TestPayoutConformanceStripe(t *testing.T) {
	var mu sync.Mutex
	transfers := map[string]map[string]any{} // idempotency key → transfer
	event := func(typ string, obj map[string]any, secret string) (*http.Request, []byte) {
		ev, _ := json.Marshal(map[string]any{"id": "evt_" + typ + next(""), "type": typ, "data": map[string]any{"object": obj}})
		r := post(ev)
		r.Header.Set("Stripe-Signature", stripe.SignatureHeader(ev, secret, time.Now()))
		return r, ev
	}
	paymenttest.RunPayouts(t, paymenttest.PayoutProvider{
		Driver: stripe.Driver(),
		Settings: func(api, secret string) map[string]string {
			// one secret for both endpoints keeps the fake simple
			return map[string]string{"secret_key": "sk_test_payouts", "webhook_secret": "whsec_platform_" + secret,
				"connect_webhook_secret": secret, "api_base": api}
		},
		Recipient: payment.Recipient{Name: "Agent", Email: "agent@example.com", Country: "GB"},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /v1/accounts": func(r *http.Request, body []byte) (int, any) {
					v, _ := url.ParseQuery(string(body))
					if v.Get("type") != "express" || v.Get("capabilities[transfers][requested]") != "true" {
						return 400, map[string]any{"error": map[string]any{"message": "bad account request"}}
					}
					return 200, map[string]any{"id": next("acct_"), "details_submitted": false,
						"requirements": map[string]any{"currently_due": []string{"external_account"}}}
				},
				"POST /v1/account_links": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"url": "https://connect.stripe.com/setup/e/" + next("x")}
				},
				"POST /v1/transfers": func(r *http.Request, body []byte) (int, any) {
					key := r.Header.Get("Idempotency-Key")
					if key == "" {
						return 400, map[string]any{"error": map[string]any{"message": "send an Idempotency-Key"}}
					}
					v, _ := url.ParseQuery(string(body))
					mu.Lock()
					defer mu.Unlock()
					if tr, ok := transfers[key]; ok {
						return 200, tr
					}
					tr := map[string]any{"id": next("tr_"), "amount": v.Get("amount"),
						"metadata": map[string]string{"payout_id": v.Get("metadata[payout_id]")}}
					tr["amount"] = json.Number(v.Get("amount"))
					transfers[key] = tr
					return 200, tr
				},
			})
		},
		AccountReady: func(_ testing.TB, a *payment.PayoutAccount, secret string) (*http.Request, []byte) {
			return event("account.updated", map[string]any{"id": a.GatewayRef, "details_submitted": true,
				"payouts_enabled": true, "capabilities": map[string]any{"transfers": "active"}}, secret)
		},
		Returned: func(_ testing.TB, p *payment.Payout, secret string) (*http.Request, []byte) {
			return event("transfer.reversed", map[string]any{"id": p.GatewayRef, "amount": p.Amount,
				"amount_reversed": p.Amount, "reversed": true, "metadata": map[string]string{"payout_id": p.ID}}, secret)
		},
	})
}

func TestPayoutConformancePayPal(t *testing.T) {
	item := func(typ, status string, p *payment.Payout, secret string) (*http.Request, []byte) {
		ev, _ := json.Marshal(map[string]any{"id": "WH-" + next(""), "event_type": typ, "resource": map[string]any{
			"payout_item_id": "ITEM-" + p.ID, "transaction_status": status, "payout_batch_id": "B-" + p.ID,
			"payout_item":     map[string]any{"sender_item_id": p.ID},
			"payout_item_fee": map[string]any{"value": "0.25", "currency": p.Currency}}})
		r := post(ev)
		r.Header.Set("PAYPAL-TRANSMISSION-SIG", "sig-"+secret)
		return r, ev
	}
	paymenttest.RunPayouts(t, paymenttest.PayoutProvider{
		Driver: paypal.Driver(),
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"client_id": "cid", "client_secret": "cs", "webhook_id": secret, "api_base": api}
		},
		Recipient: payment.Recipient{Name: "Agent", Email: "agent@example.com"},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /v1/oauth2/token": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"access_token": "A21", "expires_in": 3600}
				},
				"POST /v1/payments/payouts": func(r *http.Request, body []byte) (int, any) {
					var v struct {
						Header struct {
							SenderBatchID string `json:"sender_batch_id"`
						} `json:"sender_batch_header"`
						Items []struct {
							Receiver string `json:"receiver"`
							Amount   struct{ Value, Currency string }
						} `json:"items"`
					}
					_ = json.Unmarshal(body, &v)
					if r.Header.Get("PayPal-Request-Id") == "" || v.Header.SenderBatchID == "" || len(v.Items) == 0 ||
						!strings.Contains(v.Items[0].Receiver, "@") || v.Items[0].Amount.Value != "25.00" {
						return 400, map[string]any{"message": "bad payout request"}
					}
					return 201, map[string]any{"batch_header": map[string]any{"payout_batch_id": next("B-"), "batch_status": "PENDING"}}
				},
				"POST /v1/notifications/verify-webhook-signature": func(_ *http.Request, body []byte) (int, any) {
					var v struct {
						WebhookID string `json:"webhook_id"`
						Sig       string `json:"transmission_sig"`
					}
					_ = json.Unmarshal(body, &v)
					status := "FAILURE"
					if v.Sig == "sig-"+v.WebhookID {
						status = "SUCCESS"
					}
					return 200, map[string]any{"verification_status": status}
				},
			})
		},
		Paid: func(_ testing.TB, p *payment.Payout, secret string) (*http.Request, []byte) {
			return item("PAYMENT.PAYOUTS-ITEM.SUCCEEDED", "SUCCESS", p, secret)
		},
		Failed: func(_ testing.TB, p *payment.Payout, secret string) (*http.Request, []byte) {
			return item("PAYMENT.PAYOUTS-ITEM.FAILED", "FAILED", p, secret)
		},
		Returned: func(_ testing.TB, p *payment.Payout, secret string) (*http.Request, []byte) {
			return item("PAYMENT.PAYOUTS-ITEM.RETURNED", "RETURNED", p, secret)
		},
	})
}
