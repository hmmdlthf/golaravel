package gateways_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/paymenttest"
	"github.com/hmmdlthf/golaravel/pkg/payment/stripe"
)

func disputeManager(t *testing.T, driver string, settings map[string]string, api http.Handler) *payment.Manager {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	settings["api_base"] = srv.URL
	return manager(t, driver, driver, payment.ModeTest, settings)
}

func onlyDispute(t *testing.T, m *payment.Manager) *payment.Dispute {
	t.Helper()
	list, _, err := m.Disputes(context.Background(), payment.DisputeQuery{})
	if err != nil || len(list) != 1 {
		t.Fatalf("disputes %v %v", list, err)
	}
	return list[0]
}

func TestStripeDisputes(t *testing.T) {
	ctx := context.Background()
	d := map[string]any{"id": "dp_1", "amount": 1500, "currency": "usd", "created": 1700000000, "payment_intent": "pi_1", "reason": "fraudulent",
		"status": "needs_response", "evidence_details": map[string]any{"due_by": 1900000000, "submission_count": 0},
		"balance_transactions":   []any{map[string]any{"fee": 1500, "currency": "usd"}},
		"payment_method_details": map[string]any{"card": map[string]any{"network_reason_code": "10.4"}}}
	var app string
	var sent url.Values
	uploads := 0
	m := disputeManager(t, "stripe", map[string]string{"secret_key": "sk_test_1", "webhook_secret": "whsec_x"}, paymenttest.API(t, map[string]answer{
		"POST /v1/checkout/sessions": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"id": "cs_1", "url": "https://checkout.stripe.com/c/cs_1"}
		},
		"GET /v1/disputes/dp_1": func(*http.Request, []byte) (int, any) { return 200, d },
		"GET /v1/disputes": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("starting_after") == "" {
				return 200, map[string]any{"has_more": true, "data": []any{d}}
			}
			return 200, map[string]any{"data": []any{map[string]any{"id": "dp_other", "status": "lost", "payment_intent": "pi_other"}}}
		},
		"GET /v1/payment_intents/pi_1": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"id": "pi_1", "metadata": map[string]any{"payment_id": app}}
		},
		"GET /v1/payment_intents/pi_other": func(*http.Request, []byte) (int, any) { return 200, map[string]any{"id": "pi_other"} },
		"GET /v1/invoice_payments":         func(*http.Request, []byte) (int, any) { return 200, map[string]any{"data": []any{}} },
		"POST /v1/files": func(r *http.Request, body []byte) (int, any) {
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			f, h, err := r.FormFile("file")
			if err != nil || r.FormValue("purpose") != "dispute_evidence" || h.Filename != "receipt.pdf" || h.Header.Get("Content-Type") != "application/pdf" {
				t.Errorf("upload: %v %v %v", err, r.Form, h)
				return 400, nil
			}
			if b, _ := io.ReadAll(f); string(b) != "%PDF" {
				t.Errorf("uploaded %q", b)
			}
			uploads++
			return 200, map[string]any{"id": "file_1"}
		},
		"POST /v1/disputes/dp_1": func(_ *http.Request, body []byte) (int, any) {
			sent, _ = url.ParseQuery(string(body))
			d["status"] = "under_review"
			return 200, d
		},
	}))
	p, err := m.Checkout(ctx, "stripe", payment.CheckoutRequest{Reference: "R", Amount: 1500, Currency: "USD", Customer: payment.Customer{Email: "a@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	app = p.ID
	stripeEvent(t, m, "charge.dispute.created", `{"id":"dp_1"}`)
	got := onlyDispute(t, m)
	if got.PaymentID != p.ID || got.Status != payment.DisputeNeedsResponse || got.Amount != 1500 || got.Fee != 1500 || got.FeeCurrency != "USD" ||
		got.ReasonCode != "10.4" || got.DueAt == nil || got.OpenedAt.Unix() != 1700000000 {
		t.Fatalf("recorded %+v", got)
	}
	file := payment.DisputeFile{Kind: payment.DisputeFileReceipt, Name: "receipt.pdf", ContentType: "application/pdf", Data: []byte("%PDF")}
	if _, err := m.RespondDispute(ctx, got.ID, payment.DisputeEvidence{Files: []payment.DisputeFile{file, file}}); err == nil || uploads != 0 {
		t.Fatalf("two receipts: %v", err)
	}
	got, err = m.RespondDispute(ctx, got.ID, payment.DisputeEvidence{Notes: "It arrived", TrackingNumber: "T1", Files: []payment.DisputeFile{file}})
	if err != nil || got.Status != payment.DisputeUnderReview {
		t.Fatalf("answered %+v %v", got, err)
	}
	for k, v := range map[string]string{"evidence[receipt]": "file_1", "evidence[uncategorized_text]": "It arrived", "submit": "true",
		"evidence[shipping_tracking_number]": "T1", "evidence[customer_email_address]": "a@example.com"} {
		if sent.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, sent.Get(k), v)
		}
	}
	// the decision's notification got lost
	d["status"] = "won"
	d["balance_transactions"] = []any{map[string]any{"fee": 1500, "currency": "usd"}, map[string]any{"fee": -1500, "currency": "usd"}}
	if n, err := m.SyncDisputes(ctx, "stripe", time.Time{}); err != nil || n != 1 {
		t.Fatalf("synced %d %v", n, err)
	}
	if got = onlyDispute(t, m); got.Status != payment.DisputeWon || got.Fee != 0 {
		t.Fatalf("after the sync %+v", got)
	}
}

// A subscription period is recorded under Stripe's invoice.
func TestStripeSubscriptionDispute(t *testing.T) {
	g, err := stripe.Driver().New(payment.Config{Settings: map[string]string{"secret_key": "sk_test_1", "api_base": "https://stripe.test"},
		HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) any {
			switch r.URL.Path {
			case "/v1/disputes/dp_1":
				return map[string]any{"id": "dp_1", "status": "warning_needs_response", "payment_intent": "pi_1"}
			case "/v1/payment_intents/pi_1":
				return map[string]any{"id": "pi_1"}
			}
			return map[string]any{"data": []any{map[string]any{"invoice": "in_1"}}}
		})}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := g.(payment.Disputer).FetchDispute(context.Background(), "dp_1")
	if err != nil || u.PaymentRef != "in_1" || !u.Inquiry || u.Status != payment.DisputeNeedsResponse {
		t.Fatalf("%+v %v", u, err)
	}
}

type roundTrip func(*http.Request) any

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := json.Marshal(f(r))
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
}

func TestWhopDisputes(t *testing.T) {
	ctx := context.Background()
	f := &fakeWhop{}
	d := map[string]any{"id": "dspt_1", "amount": 12.34, "currency": "usd", "status": "needs_response", "inquiry": false, "acceptable": false,
		"reason": "product_not_received", "reason_code": "13.1", "evidence_due_at": "2030-01-02T03:04:05Z", "created_at": "2026-12-01T00:00:00Z",
		"evidence_submitted_at": nil, "fee": map[string]any{"amount": "15.00", "currency": "usd"}, "payment": map[string]any{"id": ""}}
	var evidence map[string]any
	files, polls := 0, 0
	pay := f.api(t)
	var base string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/disputes") && !strings.HasPrefix(r.URL.Path, "/resolution") && !strings.HasPrefix(r.URL.Path, "/files") && r.URL.Path != "/bucket" {
			pay.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var out any = d
		switch r.Method + " " + r.URL.Path {
		case "GET /disputes":
			out = map[string]any{"data": []any{map[string]any{"id": "dspt_1"}}, "page_info": map[string]any{"has_next_page": false}}
		case "GET /resolution_center_cases":
			out = map[string]any{"data": []any{}}
		case "GET /disputes/dspt_1":
		case "POST /files":
			files++
			base = "http://" + r.Host
			out = map[string]any{"id": "file_" + strings.Repeat("i", files), "upload_url": base + "/bucket", "upload_headers": map[string]any{"X-Up": "1"}}
		case "PUT /bucket":
			if string(body) != "%PDF" || r.Header.Get("X-Up") != "1" || r.Header.Get("Authorization") != "" {
				t.Errorf("stored %q with %v", body, r.Header)
			}
			return
		case "GET /files/file_i", "GET /files/file_ii", "GET /files/file_iii":
			polls++
			out = map[string]any{"id": "f", "upload_status": map[bool]string{true: "processing", false: "ready"}[polls == 1]}
		case "PATCH /disputes/dspt_1":
			var in struct{ Evidence map[string]any }
			_ = json.Unmarshal(body, &in)
			evidence = in.Evidence
		case "POST /disputes/dspt_1/submit":
			d["status"] = "generating_response"
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	m := disputeManager(t, "whop", map[string]string{"api_key": "k", "webhook_secret": "ws_1"}, api)
	hook := func(typ string, data map[string]any) {
		t.Helper()
		r, body := whopEvent(typ, data, "ws_1", next("msg_"))
		if _, err := m.HandleWebhook(ctx, "whop", r, body); err != nil {
			t.Fatal(typ, err)
		}
	}
	p := whopCheckout(t, m, 1234, "USD")
	w := f.try(p, "paid", "succeeded")
	if _, err := m.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	d["payment"] = map[string]any{"id": w.id}

	var alerts []payment.DisputeAlert
	m.Events().Listen(payment.EventDisputeAlert, func(v any) error { alerts = append(alerts, v.(payment.DisputeAlert)); return nil })
	hook("dispute_alert.created", map[string]any{"id": "dspa_1", "type": "dispute_alert", "payment_id": w.id, "auto_refunded": false})
	hook("dispute_alert.created", map[string]any{"id": "dspa_2", "type": "dispute_alert", "payment_id": nil}) // not matched yet
	if len(alerts) != 1 || alerts[0].Kind != payment.DisputeAlertComplaint || alerts[0].Payment.ID != p.ID {
		t.Fatalf("alerts %+v", alerts)
	}

	hook("dispute.created", map[string]any{"id": "dspt_1"})
	got := onlyDispute(t, m)
	if got.PaymentID != p.ID || got.Amount != 1234 || got.Fee != 1500 || got.Reason != "product_not_received" || got.DueAt.Year() != 2030 {
		t.Fatalf("recorded %+v", got)
	}
	if _, err := m.AcceptDispute(ctx, got.ID); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("accepting what Whop won't accept gave %v", err)
	}
	pdf := func(k payment.DisputeFileKind) payment.DisputeFile {
		return payment.DisputeFile{Kind: k, Name: string(k) + ".pdf", ContentType: "application/pdf", Data: []byte("%PDF")}
	}
	got, err := m.RespondDispute(ctx, got.ID, payment.DisputeEvidence{Notes: "It arrived.", TrackingNumber: "T1",
		Files: []payment.DisputeFile{pdf(payment.DisputeFileCommunication), pdf(payment.DisputeFileCommunication), pdf(payment.DisputeFileShipping)}})
	if err != nil || got.Status != payment.DisputeUnderReview || got.SubmittedAt == nil {
		t.Fatalf("answered %+v %v", got, err)
	}
	b, _ := json.Marshal(evidence)
	want := `{"customer_communication_attachment":{"id":"file_i"},"customer_email_address":"a+b@example.com",` +
		`"documents":[{"document_type":"customer_communication","id":"file_ii"},{"document_type":"physical_fulfillment","id":"file_iii"}],` +
		`"notes":"It arrived.\nTracking number: T1"}`
	if string(b) != want {
		t.Fatalf("evidence\n%s, want\n%s", b, want)
	}

	// the bank's side refuses the file, so it has to be answered again
	d["status"], d["submission_failure_reason"] = "needs_response", "A file is too big"
	hook("dispute.updated", map[string]any{"id": "dspt_1"})
	if got = onlyDispute(t, m); got.Status != payment.DisputeNeedsResponse || got.FailureReason != "A file is too big" || got.SubmittedAt != nil {
		t.Fatalf("refused %+v", got)
	}
	if got, err = m.RespondDispute(ctx, got.ID, payment.DisputeEvidence{Notes: "Again"}); err != nil {
		t.Fatal(err)
	}
	d["status"], d["submission_failure_reason"] = "lost", nil
	if n, err := m.SyncDisputes(ctx, "whop", time.Time{}); err != nil || n != 1 {
		t.Fatalf("synced %d %v", n, err)
	}
	if got, _ = m.Dispute(ctx, got.ID); got.Status != payment.DisputeLost || got.ClosedAt == nil {
		t.Fatalf("lost %+v", got)
	}
}
