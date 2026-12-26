package gateways_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/onepay"
	"github.com/hmmdlthf/golaravel/pkg/payment/payhere"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
	"github.com/hmmdlthf/golaravel/pkg/payment/paypal"
	"github.com/hmmdlthf/golaravel/pkg/payment/stripe"
	"github.com/hmmdlthf/golaravel/pkg/payment/tabby"
	"github.com/hmmdlthf/golaravel/pkg/payment/tamara"
	"github.com/hmmdlthf/golaravel/pkg/payment/whop"
)

// Every built-in driver passes the conformance suite against a fake of its
// provider. Third-party drivers run paymenttest.Run the same way.

var seq atomic.Int64

func next(prefix string) string { return fmt.Sprintf("%s%d", prefix, seq.Add(1)) }

func post(body []byte) *http.Request { return httptest.NewRequest(http.MethodPost, "/", nil) }

type answer = func(r *http.Request, body []byte) (int, any)

func TestConformanceTestDriver(t *testing.T) {
	paymenttest.Run(t, paymenttest.Provider{
		Driver:   payment.TestDriver(),
		Settings: func(_, secret string) map[string]string { return map[string]string{"signing_secret": secret} },
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return post(nil), payment.TestWebhookBody(secret, p.GatewayRef, "pay")
		},
		Failed: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return post(nil), payment.TestWebhookBody(secret, p.GatewayRef, "decline")
		},
		Refunds: true,
	})
}

func TestConformanceStripe(t *testing.T) {
	event := func(typ string, p *payment.Payment, secret string) (*http.Request, []byte) {
		ev := []byte(`{"id":"evt_` + typ + p.ID + `","type":"` + typ + `","data":{"object":{"id":"` + p.GatewayRef +
			`","status":"complete","payment_status":"paid","client_reference_id":"` + p.ID + `","payment_intent":"pi_` + p.ID + `"}}}`)
		r := post(ev)
		r.Header.Set("Stripe-Signature", stripe.SignatureHeader(ev, secret, time.Now()))
		return r, ev
	}
	paymenttest.Run(t, paymenttest.Provider{
		Driver: stripe.Driver(),
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"secret_key": "sk_test_conformance", "webhook_secret": secret, "api_base": api}
		},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /v1/checkout/sessions": func(*http.Request, []byte) (int, any) {
					id := next("cs_test_")
					return 200, map[string]any{"id": id, "url": "https://checkout.stripe.com/c/pay/" + id}
				},
				"POST /v1/refunds": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"id": next("re_"), "status": "succeeded"}
				},
			})
		},
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return event("checkout.session.completed", p, secret)
		},
		Failed: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return event("checkout.session.async_payment_failed", p, secret)
		},
		Refunds: true,
	})
}

func TestConformancePayHere(t *testing.T) {
	notify := func(code string, p *payment.Payment, secret string) (*http.Request, []byte) {
		amount := payment.Decimal(p.Amount, p.Currency)
		v := url.Values{"merchant_id": {"1211149"}, "order_id": {p.ID}, "payment_id": {"PH" + p.ID},
			"payhere_amount": {amount}, "payhere_currency": {p.Currency}, "status_code": {code},
			"md5sig": {payhere.NotifySig("1211149", p.ID, amount, p.Currency, code, secret)}, "method": {"VISA"}}
		return post(nil), []byte(v.Encode())
	}
	paymenttest.Run(t, paymenttest.Provider{
		Driver:   payhere.Driver(),
		Currency: "LKR",
		Settings: func(_, secret string) map[string]string {
			return map[string]string{"merchant_id": "1211149", "merchant_secret": secret}
		},
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return notify("2", p, secret)
		},
		Failed: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return notify("-2", p, secret)
		},
		// refunds go through the business app's OAuth API (see TestPayHereRecurring)
	})
}

func TestConformancePayPal(t *testing.T) {
	var mu sync.Mutex
	orders := map[string]bool{}
	capture := func(typ string, p *payment.Payment, secret string) (*http.Request, []byte) {
		ev := []byte(`{"id":"WH-` + typ + p.ID + `","event_type":"` + typ + `","resource":{"id":"CAP-` + p.ID +
			`","custom_id":"` + p.ID + `","supplementary_data":{"related_ids":{"order_id":"` + p.GatewayRef + `"}}}}`)
		r := post(ev)
		r.Header.Set("PAYPAL-TRANSMISSION-SIG", "sig-"+secret)
		return r, ev
	}
	paymenttest.Run(t, paymenttest.Provider{
		Driver: paypal.Driver(),
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"client_id": "cid", "client_secret": "cs", "webhook_id": secret, "api_base": api}
		},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /v1/oauth2/token": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"access_token": "A21", "expires_in": 3600}
				},
				"POST /v2/checkout/orders": func(*http.Request, []byte) (int, any) {
					id := next("ORD-")
					mu.Lock()
					orders[id] = true
					mu.Unlock()
					return 201, map[string]any{"id": id, "status": "PAYER_ACTION_REQUIRED",
						"links": []any{map[string]any{"rel": "payer-action", "href": "https://www.sandbox.paypal.com/checkoutnow?token=" + id}}}
				},
				// a signature is valid when it was made for the webhook id asking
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
				"POST /v2/payments/captures/*": func(*http.Request, []byte) (int, any) {
					return 201, map[string]any{"id": next("RF-"), "status": "COMPLETED"}
				},
			})
		},
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return capture("PAYMENT.CAPTURE.COMPLETED", p, secret)
		},
		Failed: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			return capture("PAYMENT.CAPTURE.DENIED", p, secret)
		},
		Refunds: true,
	})
}

func TestConformanceTabby(t *testing.T) {
	type tp struct{ status, ref string }
	var mu sync.Mutex
	pays := map[string]*tp{}
	paymenttest.Run(t, paymenttest.Provider{
		Driver:   tabby.Driver(),
		Currency: "AED",
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"secret_key": "sk_test_conf", "merchant_code": "ae", "webhook_secret": secret, "api_base": api}
		},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /api/v2/checkout": func(_ *http.Request, body []byte) (int, any) {
					var b struct {
						Payment struct {
							Order struct {
								ReferenceID string `json:"reference_id"`
							} `json:"order"`
						} `json:"payment"`
					}
					_ = json.Unmarshal(body, &b)
					id := next("pay_tabby_")
					mu.Lock()
					pays[id] = &tp{status: "CREATED", ref: b.Payment.Order.ReferenceID}
					mu.Unlock()
					return 200, map[string]any{"id": next("sess_"), "status": "created", "payment": map[string]any{"id": id},
						"configuration": map[string]any{"available_products": map[string]any{
							"installments": []any{map[string]any{"web_url": "https://checkout.tabby.ai/?p=" + id}}}}}
				},
				"GET /api/v2/payments/*": func(r *http.Request, _ []byte) (int, any) {
					id := strings.TrimPrefix(r.URL.Path, "/api/v2/payments/")
					mu.Lock()
					defer mu.Unlock()
					p, ok := pays[id]
					if !ok {
						return 404, map[string]any{"error": "not found"}
					}
					out := map[string]any{"id": id, "status": p.status, "amount": "250.00", "currency": "AED",
						"order": map[string]any{"reference_id": p.ref}}
					if p.status == "CLOSED" {
						out["captures"] = []any{map[string]any{"id": "cap", "amount": "250.00"}}
					}
					return 200, out
				},
				"POST /api/v2/payments/*": func(r *http.Request, _ []byte) (int, any) {
					id := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/payments/"), "/")[0]
					mu.Lock()
					if p, ok := pays[id]; ok && strings.HasSuffix(r.URL.Path, "/captures") {
						p.status = "CLOSED"
					}
					mu.Unlock()
					return 200, map[string]any{}
				},
			})
		},
		// Tabby's notification only names the payment: the driver reads it back
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			mu.Lock()
			if tp, ok := pays[p.GatewayRef]; ok && tp.status == "CREATED" {
				tp.status = "AUTHORIZED"
			}
			mu.Unlock()
			r := post(nil)
			r.Header.Set("X-Webhook-Secret", secret)
			return r, []byte(`{"id":"` + p.GatewayRef + `","status":"authorized"}`)
		},
		Refunds: true,
	})
}

func TestConformanceTamara(t *testing.T) {
	var mu sync.Mutex
	refs := map[string]string{}
	paymenttest.Run(t, paymenttest.Provider{
		Driver:   tamara.Driver(),
		Currency: "SAR",
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"api_token": "tok", "notification_token": secret, "api_base": api}
		},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /checkout": func(_ *http.Request, body []byte) (int, any) {
					var b map[string]any
					_ = json.Unmarshal(body, &b)
					id := next("tm_")
					mu.Lock()
					refs[id], _ = b["order_reference_id"].(string)
					mu.Unlock()
					return 200, map[string]any{"order_id": id, "checkout_id": next("ck_"), "checkout_url": "https://checkout-sandbox.tamara.co/" + id, "status": "new"}
				},
				"GET /orders/*": func(r *http.Request, _ []byte) (int, any) {
					id := strings.TrimPrefix(r.URL.Path, "/orders/")
					mu.Lock()
					defer mu.Unlock()
					return 200, map[string]any{"order_id": id, "order_reference_id": refs[id], "status": "approved"}
				},
				"POST /orders/*": func(r *http.Request, _ []byte) (int, any) {
					id := strings.Split(strings.TrimPrefix(r.URL.Path, "/orders/"), "/")[0]
					return 200, map[string]any{"order_id": id, "status": "authorised", "auto_captured": false}
				},
				"POST /payments/capture": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"capture_id": next("cap_"), "status": "fully_captured"}
				},
				"POST /payments/simplified-refund/*": func(*http.Request, []byte) (int, any) {
					return 200, map[string]any{"refund_id": next("rf_")}
				},
			})
		},
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			r := post(nil)
			r.Header.Set("Authorization", "Bearer "+tamara.SignToken(secret, map[string]any{"exp": time.Now().Add(time.Hour).Unix()}))
			return r, []byte(`{"order_id":"` + p.GatewayRef + `","order_reference_id":"` + p.ID + `","event_type":"order_approved"}`)
		},
		Refunds: true,
	})
}

// OnePay's callbacks are not signed: the driver reads the transaction back
// with its own app token. The fake knows which merchant (token) created
// each transaction and whether it was really paid.
func TestConformanceOnePay(t *testing.T) {
	type tx struct {
		token, ref string
		paid       bool
	}
	var mu sync.Mutex
	txs := map[string]*tx{}
	paymenttest.Run(t, paymenttest.Provider{
		Driver:   onepay.Driver(),
		Currency: "LKR",
		Settings: func(api, secret string) map[string]string {
			return map[string]string{"app_id": "APP1", "app_token": secret, "hash_salt": "SALT", "api_base": api}
		},
		API: func(t testing.TB) http.Handler {
			return paymenttest.API(t, map[string]answer{
				"POST /api/ipg/gateway/request-payment-link/": func(r *http.Request, body []byte) (int, any) {
					var b struct {
						Reference string `json:"reference"`
					}
					_ = json.Unmarshal(body, &b)
					id := next("OP")
					mu.Lock()
					txs[id] = &tx{token: r.Header.Get("Authorization"), ref: b.Reference}
					mu.Unlock()
					return 200, map[string]any{"status": 1000, "message": "success", "data": map[string]any{
						"ipg_transaction_id": id, "gateway": map[string]any{"redirect_url": "https://gateway.onepay.lk/redirect/" + id}}}
				},
				"POST /api/ipg/gateway/request-transaction/": func(r *http.Request, body []byte) (int, any) {
					var b struct {
						ID string `json:"onepay_transaction_id"`
					}
					_ = json.Unmarshal(body, &b)
					mu.Lock()
					defer mu.Unlock()
					x, ok := txs[b.ID]
					if !ok || x.token != r.Header.Get("Authorization") {
						return 404, map[string]any{"status": 404, "message": "transaction not found"}
					}
					st := "PENDING"
					if x.paid {
						st = "SUCCESS"
					}
					return 200, map[string]any{"status": 1000, "data": map[string]any{"ipg_transaction_id": b.ID, "reference": x.ref, "status": st}}
				},
			})
		},
		// a callback is "genuine" when the merchant whose token it names really took the money
		Paid: func(_ testing.TB, p *payment.Payment, secret string) (*http.Request, []byte) {
			mu.Lock()
			if x, ok := txs[p.GatewayRef]; ok && x.token == secret {
				x.paid = true
			}
			mu.Unlock()
			return post(nil), []byte(`{"transaction_id":"` + p.GatewayRef + `","status":1}`)
		},
	})
}

// TestSandboxes runs each driver against its real sandbox when credentials
// are set (PAYMENT_SANDBOX_<DRIVER>_<FIELD>); the nightly CI job sets them.
func TestSandboxes(t *testing.T) {
	for _, c := range []struct {
		d        *payment.Driver
		currency string
	}{{stripe.Driver(), "USD"}, {paypal.Driver(), "USD"}, {payhere.Driver(), "LKR"}, {tabby.Driver(), "AED"},
		{tamara.Driver(), "SAR"}, {onepay.Driver(), "LKR"}, {whop.Driver(), "USD"}} {
		t.Run(c.d.Name, func(t *testing.T) { paymenttest.Sandbox(t, c.d, c.currency) })
	}
}
