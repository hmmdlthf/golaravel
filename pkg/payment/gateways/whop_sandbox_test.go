package gateways_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/whop"
)

const whopSandbox = "https://sandbox-api.whop.com/api/v1"

// TestWhopSandboxPayment pays, declines and refunds for real in Whop's
// sandbox, with a browser on Whop's checkout page. The nightly CI job runs
// it. It needs PAYMENT_SANDBOX_WHOP_API_KEY, and PAYMENT_SANDBOX_BROWSER=1
// to say that node and playwright-core are there.
func TestWhopSandboxPayment(t *testing.T) {
	key := os.Getenv("PAYMENT_SANDBOX_WHOP_API_KEY")
	if key == "" || os.Getenv("PAYMENT_SANDBOX_BROWSER") == "" {
		t.Skip("set PAYMENT_SANDBOX_WHOP_API_KEY and PAYMENT_SANDBOX_BROWSER=1 to pay in Whop's sandbox")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	call := func(ctx context.Context, method, path string, in, out any) error {
		return payment.Call{Gateway: "whop", Method: method, URL: whopSandbox + path, Header: payment.Bearer(key), JSON: in}.Do(ctx, out)
	}

	// Whop can't reach this machine. It records what it sends, so the
	// notifications are read back from there and handed to the manager.
	const back = "https://example.com"
	var hook struct {
		ID     string `json:"id"`
		Secret string `json:"webhook_secret"`
	}
	if err := call(ctx, http.MethodPost, "/webhooks", map[string]any{"url": back + "/golaravel-ci", "api_version_date": "2026-11-23-1",
		"events": []string{"payment.succeeded", "payment.failed", "refund.created"}}, &hook); err != nil {
		t.Fatalf("create a webhook: %v", err)
	}
	t.Cleanup(func() {
		if err := call(context.Background(), http.MethodDelete, "/webhooks/"+hook.ID, nil, nil); err != nil {
			t.Errorf("delete the webhook: %v", err)
		}
	})

	reg := payment.NewRegistry()
	reg.Register(whop.Driver())
	m := payment.NewManager(payment.Options{BaseURL: back, Registry: reg, Environment: "sandbox"})
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "whop", Driver: "whop", Enabled: true,
		Settings: map[string]string{"api_key": key, "webhook_secret": hook.Secret}}); err != nil {
		t.Fatal(err)
	}
	checkout := func(kind string) *payment.Payment {
		p, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "SANDBOX-" + payment.NewID(kind), Amount: 1000, Currency: "USD",
			Description: "golaravel sandbox check",
			// a new buyer every time: Whop asks one it knows for a login code
			Customer:   payment.Customer{Email: fmt.Sprintf("golaravel-%s-%d@example.com", kind, time.Now().UnixNano())},
			SuccessURL: back + "/done", CancelURL: back + "/cart"})
		if err != nil {
			t.Fatalf("checkout: %v", err)
		}
		return p
	}
	type result struct{ Returned, Page string }
	browse := func(p *payment.Payment, card string) (r result, err error) {
		cmd := exec.CommandContext(ctx, "node", "testdata/whop-pay.cjs", p.Action.URL, card, back+"/")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return r, fmt.Errorf("%w: %s", err, stderr.String())
		}
		return r, json.Unmarshal(out, &r)
	}

	paid, declined := checkout("paid"), checkout("declined")
	var good, bad result
	var goodErr, badErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); good, goodErr = browse(paid, "4242424242424242") }()
	go func() { defer wg.Done(); bad, badErr = browse(declined, "4000000000000002") }()
	wg.Wait()
	const page = "this is about Whop's checkout page, which may look different now, and not the API: "
	if err := errors.Join(goodErr, badErr); err != nil {
		t.Fatal(page, err)
	}
	if good.Returned == "" {
		t.Fatalf("%sthe good card didn't pay; the page says %q", page, good.Page)
	}
	if bad.Returned != "" {
		t.Fatalf("%sthe declined card came back as paid", page)
	}

	// notify hands the recorded notifications of one type to the manager,
	// until p is as wanted
	notify := func(typ string, p *payment.Payment, want payment.Status) *payment.Payment {
		t.Helper()
		for {
			var list struct {
				Data []struct {
					Event string          `json:"event"`
					Body  json.RawMessage `json:"request_body"`
				} `json:"data"`
			}
			if err := call(ctx, http.MethodGet, "/webhooks/"+hook.ID+"/deliveries?first=50", nil, &list); err != nil {
				t.Fatalf("read the notifications Whop sent: %v", err)
			}
			for _, d := range list.Data {
				if d.Event != typ {
					continue
				}
				var ev struct{ ID string }
				_ = json.Unmarshal(d.Body, &ev)
				r := post(nil)
				whop.SignRequest(r, d.Body, hook.Secret, ev.ID, time.Now())
				if _, err := m.HandleWebhook(ctx, "whop", r, d.Body); err != nil {
					t.Fatalf("%s notification: %v", typ, err)
				}
			}
			got, err := m.Payment(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == want {
				return got
			}
			select {
			case <-ctx.Done():
				t.Fatalf("no %s notification made the payment %s; it is %s", typ, want, got.Status)
			case <-time.After(2 * time.Second):
			}
		}
	}

	notify("payment.succeeded", paid, payment.StatusPaid)
	if got := notify("payment.failed", declined, payment.StatusFailed); got.FailureReason == "" {
		t.Error("the declined payment has no reason")
	}
	// the same, by asking Whop
	for _, p := range []*payment.Payment{checkout("sync"), paid, declined} {
		before, _ := m.Payment(ctx, p.ID)
		if got, err := m.Sync(ctx, p.ID); err != nil || got.Status != before.Status {
			t.Fatalf("sync of a %s payment: %+v %v", before.Status, got, err)
		}
	}

	if got, err := m.Refund(ctx, paid.ID, 400, "sandbox check"); err != nil || got.Refunded != 400 || got.Status != payment.StatusPartiallyRefunded {
		t.Fatalf("partial refund: %+v %v", got, err)
	}
	if got := notify("refund.created", paid, payment.StatusPartiallyRefunded); got.Refunded != 400 {
		t.Fatalf("after the refund notification %d is refunded", got.Refunded)
	}
	if got, err := m.Refund(ctx, paid.ID, 0, ""); err != nil || got.Refunded != 1000 || got.Status != payment.StatusRefunded {
		t.Fatalf("refund of the rest: %+v %v", got, err)
	}
}
