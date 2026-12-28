package gateways_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/payment/whop"
)

const whopSandbox = "https://sandbox-api.whop.com/api/v1"

// These tests pay, save cards and subscribe for real in Whop's sandbox, with a
// browser on Whop's pages. The nightly CI job runs them. They need
// PAYMENT_SANDBOX_WHOP_API_KEY, and PAYMENT_SANDBOX_BROWSER=1 to say that
// node and playwright-core are there.

const (
	whopBack = "https://example.com"
	whopPage = "this is about Whop's checkout page, which may look different now, and not the API: "
)

type whopRun struct {
	t      *testing.T
	ctx    context.Context
	m      *payment.Manager
	key    string
	hook   string
	secret string
}

func (w *whopRun) call(ctx context.Context, method, path string, in, out any) error {
	return payment.Call{Gateway: "whop", Method: method, URL: whopSandbox + path, Header: payment.Bearer(w.key), JSON: in}.Do(ctx, out)
}

// startWhop makes a manager on the sandbox, and a webhook. Whop can't reach
// this machine, but it records what it sends: notify reads that back.
func startWhop(t *testing.T, events ...string) *whopRun {
	t.Helper()
	w := &whopRun{t: t, key: os.Getenv("PAYMENT_SANDBOX_WHOP_API_KEY")}
	if w.key == "" || os.Getenv("PAYMENT_SANDBOX_BROWSER") == "" {
		t.Skip("set PAYMENT_SANDBOX_WHOP_API_KEY and PAYMENT_SANDBOX_BROWSER=1 to pay in Whop's sandbox")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	t.Cleanup(cancel)
	w.ctx = ctx
	var hook struct {
		ID     string `json:"id"`
		Secret string `json:"webhook_secret"`
	}
	if err := w.call(ctx, http.MethodPost, "/webhooks", map[string]any{"url": whopBack + "/golaravel-ci",
		"api_version_date": "2026-11-23-1", "events": events}, &hook); err != nil {
		t.Fatalf("create a webhook: %v", err)
	}
	w.hook, w.secret = hook.ID, hook.Secret
	t.Cleanup(func() {
		if err := w.call(context.Background(), http.MethodDelete, "/webhooks/"+hook.ID, nil, nil); err != nil {
			t.Errorf("delete the webhook: %v", err)
		}
	})
	reg := payment.NewRegistry()
	reg.Register(whop.Driver())
	w.m = payment.NewManager(payment.Options{BaseURL: whopBack, Registry: reg, Environment: "sandbox"})
	if err := w.m.SaveGateway(ctx, &payment.GatewayConfig{ID: "whop", Driver: "whop", Enabled: true,
		Settings: map[string]string{"api_key": w.key, "webhook_secret": hook.Secret}}); err != nil {
		t.Fatal(err)
	}
	return w
}

// buyer is a new customer every time: Whop asks one it knows for a login code.
func (w *whopRun) buyer(kind string) payment.Customer {
	return payment.Customer{Email: fmt.Sprintf("golaravel-%s-%d@example.com", kind, time.Now().UnixNano())}
}

type whopVisit struct{ Returned, Page string }

// whopBrowsers has one page open at a time: Whop answers 429 to more.
var whopBrowsers = make(chan struct{}, 1)

func (w *whopRun) browse(a *payment.Action, card string) (r whopVisit, err error) {
	return w.browser(a.URL, card)
}

// browser runs whop-pay.cjs.
func (w *whopRun) browser(page, card string, more ...string) (r whopVisit, err error) {
	whopBrowsers <- struct{}{}
	defer func() { <-whopBrowsers }()
	cmd := exec.CommandContext(w.ctx, "node", append([]string{"testdata/whop-pay.cjs", page, card, whopBack + "/"}, more...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return r, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return r, json.Unmarshal(out, &r)
}

// visit browses to a page that has to work, and hands the way back to the
// app, as the customer's browser would.
func (w *whopRun) visit(a *payment.Action, card string) {
	w.t.Helper()
	r, err := w.browse(a, card)
	w.comeBack(r, err)
}

func (w *whopRun) comeBack(r whopVisit, err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(whopPage, err)
	}
	if r.Returned == "" {
		w.t.Fatalf("%sthe customer didn't come back; the page says %q", whopPage, r.Page)
	}
	app := golaravel.New()
	w.m.Routes(app.Router)
	u, err := url.Parse(r.Returned)
	if err != nil {
		w.t.Fatal(err)
	}
	app.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(w.ctx, http.MethodGet, u.RequestURI(), nil))
}

// notify hands the recorded notifications of one type to the manager, until
// done says so.
func (w *whopRun) notify(typ string, done func() bool) {
	w.t.Helper()
	for {
		var list struct {
			Data []struct {
				Event string          `json:"event"`
				Body  json.RawMessage `json:"request_body"`
			} `json:"data"`
		}
		if err := w.call(w.ctx, http.MethodGet, "/webhooks/"+w.hook+"/deliveries?first=50", nil, &list); err != nil {
			w.t.Fatalf("read the notifications Whop sent: %v", err)
		}
		for _, d := range list.Data {
			if d.Event != typ {
				continue
			}
			var ev struct{ ID string }
			_ = json.Unmarshal(d.Body, &ev)
			r := post(nil)
			whop.SignRequest(r, d.Body, w.secret, ev.ID, time.Now())
			// tests run side by side on one account: skip what isn't ours
			if _, err := w.m.HandleWebhook(w.ctx, "whop", r, d.Body); err != nil && !errors.Is(err, payment.ErrNotFound) {
				w.t.Fatalf("%s notification: %v", typ, err)
			}
		}
		if done() {
			return
		}
		select {
		case <-w.ctx.Done():
			w.t.Fatalf("no %s notification had the expected effect", typ)
		case <-time.After(2 * time.Second):
		}
	}
}

func TestWhopSandboxPayment(t *testing.T) {
	w := startWhop(t, "payment.succeeded", "payment.failed", "refund.created")
	ctx, m := w.ctx, w.m
	checkout := func(kind string) *payment.Payment {
		p, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "SANDBOX-" + payment.NewID(kind), Amount: 1000, Currency: "USD",
			Description: "golaravel sandbox check", Customer: w.buyer(kind), SuccessURL: whopBack + "/done", CancelURL: whopBack + "/cart"})
		if err != nil {
			t.Fatalf("checkout: %v", err)
		}
		return p
	}

	paid, declined := checkout("paid"), checkout("declined")
	var good, bad whopVisit
	var goodErr, badErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); good, goodErr = w.browse(paid.Action, "4242424242424242") }()
	go func() { defer wg.Done(); bad, badErr = w.browse(declined.Action, "4000000000000002") }()
	wg.Wait()
	if err := errors.Join(goodErr, badErr); err != nil {
		t.Fatal(whopPage, err)
	}
	if good.Returned == "" {
		t.Fatalf("%sthe good card didn't pay; the page says %q", whopPage, good.Page)
	}
	if bad.Returned != "" {
		t.Fatalf("%sthe declined card came back as paid", whopPage)
	}

	status := func(p *payment.Payment, want payment.Status) func() bool {
		return func() bool { got, err := m.Payment(ctx, p.ID); return err == nil && got.Status == want }
	}
	w.notify("payment.succeeded", status(paid, payment.StatusPaid))
	w.charged(paid.ID, "10.00")
	w.notify("payment.failed", status(declined, payment.StatusFailed))
	if got, _ := m.Payment(ctx, declined.ID); got.FailureReason == "" {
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
	w.notify("refund.created", status(paid, payment.StatusPartiallyRefunded))
	if got, _ := m.Payment(ctx, paid.ID); got.Refunded != 400 {
		t.Fatalf("after the refund notification %d is refunded", got.Refunded)
	}
	if got, err := m.Refund(ctx, paid.ID, 0, ""); err != nil || got.Refunded != 1000 || got.Status != payment.StatusRefunded {
		t.Fatalf("refund of the rest: %+v %v", got, err)
	}
}

func TestWhopSandboxSavedCard(t *testing.T) {
	w := startWhop(t, "setup_intent.succeeded")
	ctx, m := w.ctx, w.m
	save := func(kind string) *payment.PaymentMethod {
		pm, err := m.SavePaymentMethod(ctx, "whop", payment.PreapprovalRequest{CustomerRef: kind, Currency: "USD", Customer: w.buyer(kind),
			SuccessURL: whopBack + "/done", CancelURL: whopBack + "/account"})
		if err != nil {
			t.Fatalf("save a card: %v", err)
		}
		return pm
	}
	good, bad := save("card"), save("declines")
	var badVisit whopVisit
	var badErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); badVisit, badErr = w.browse(bad.Action, "4000000000000341") }()
	w.visit(good.Action, "4242424242424242") // saved by the customer's return
	wg.Wait()
	if badErr != nil || badVisit.Returned == "" {
		t.Fatal(whopPage, badErr, badVisit.Page)
	}
	pm, err := m.PaymentMethod(ctx, good.ID)
	if err != nil || pm.Status != payment.MethodActive || pm.Display() != "Visa •••• 4242 (12/35)" {
		t.Fatalf("the saved card is %+v %v", pm, err)
	}
	w.notify("setup_intent.succeeded", func() bool { // saved by the notification
		pm, err := m.PaymentMethod(ctx, bad.ID)
		return err == nil && pm.Status == payment.MethodActive
	})

	charge := func(id string, later bool, want payment.Status) *payment.Payment {
		t.Helper()
		p, err := m.Charge(ctx, id, payment.ChargeRequest{Reference: "SANDBOX-CHARGE", Amount: 1250, Description: "golaravel sandbox check", CaptureLater: later})
		if err != nil {
			t.Fatalf("charge: %v", err)
		}
		for i := 0; p.Status == payment.StatusPending && i < 45; i++ { // Whop is often slower than Charge waits
			time.Sleep(time.Second)
			if p, err = m.Sync(ctx, p.ID); err != nil {
				t.Fatal(err)
			}
		}
		if p.Status != want {
			var at struct{ Status, Substatus string }
			err := w.call(ctx, http.MethodGet, "/payments/"+p.GatewayRef, nil, &at)
			t.Fatalf("the charge is %s, want %s: %s (at Whop: %s, %s, %v)", p.Status, want, p.FailureReason, at.Status, at.Substatus, err)
		}
		return p
	}
	p := charge(good.ID, false, payment.StatusPaid)
	if got, err := m.Refund(ctx, p.ID, 0, "sandbox check"); err != nil || got.Status != payment.StatusRefunded {
		t.Fatalf("refund: %+v %v", got, err)
	}
	if p := charge(bad.ID, false, payment.StatusFailed); p.FailureReason == "" {
		t.Error("the declined charge has no reason")
	}
	if got, err := m.Capture(ctx, charge(good.ID, true, payment.StatusAuthorized).ID, 0); err != nil || got.Status != payment.StatusPaid {
		t.Fatalf("capture: %+v %v", got, err)
	}
	if got, err := m.Cancel(ctx, charge(good.ID, true, payment.StatusAuthorized).ID); err != nil || got.Status != payment.StatusCanceled {
		t.Fatalf("release: %+v %v", got, err)
	}

	// a charge whose answer got lost is found by its time and our id
	gw, err := whop.Driver().New(payment.Config{Mode: payment.ModeTest, Settings: map[string]string{"api_key": w.key}})
	if err != nil {
		t.Fatal(err)
	}
	lost := &payment.Payment{ID: p.ID, PaymentMethodID: good.ID, Amount: p.Amount, Currency: p.Currency, CreatedAt: p.CreatedAt}
	if u, err := gw.(payment.StatusFetcher).FetchStatus(ctx, lost); err != nil || u.Status != payment.StatusRefunded {
		t.Fatalf("a lost charge: %+v %v", u, err)
	}
	lost.CreatedAt = p.CreatedAt.Add(-time.Hour) // nothing of ours at that time
	if u, err := gw.(payment.StatusFetcher).FetchStatus(ctx, lost); err != nil || u.Status != payment.StatusFailed {
		t.Fatalf("a charge that never arrived: %+v %v", u, err)
	}

	if _, err := m.RevokePaymentMethod(ctx, good.ID); err != nil {
		t.Fatalf("remove the card: %v", err)
	}
	if err := gw.(payment.MethodRevoker).RevokeMethod(ctx, &payment.PaymentMethod{Token: pm.GatewayRef, Data: pm.Data}); err != nil {
		t.Fatalf("remove a card that is gone: %v", err)
	}
}

// whopRenewal marks the memberships that TestWhopSandboxSubscription leaves
// behind for TestWhopSandboxRenewal to look at another day.
const whopRenewal = "golaravel_ci_renewal"

func TestWhopSandboxSubscription(t *testing.T) {
	w := startWhop(t, "payment.succeeded", "membership.activated", "membership.deactivated")
	ctx, m := w.ctx, w.m
	start := func(kind string, trial int, meta map[string]string) *payment.Subscription {
		sub, err := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "SANDBOX-" + kind, Amount: 900, Currency: "USD", TrialDays: trial,
			Description: "golaravel sandbox check", Customer: w.buyer(kind), Metadata: meta, SuccessURL: whopBack + "/done", CancelURL: whopBack + "/plans"})
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		return sub
	}
	sub, trial := start("plain", 0, nil), start("trial", 14, map[string]string{whopRenewal: "900"})
	var visit whopVisit
	var visitErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); visit, visitErr = w.browse(trial.Action, "4242424242424242") }()
	w.visit(sub.Action, "4242424242424242")
	wg.Wait()
	if visitErr != nil || visit.Returned == "" {
		t.Fatal(whopPage, visitErr, visit.Page)
	}

	read := func(id string) *payment.Subscription {
		t.Helper()
		s, err := m.Subscription(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := read(sub.ID); s.Status != payment.SubActive || s.CyclesPaid != 1 || s.NextBillingAt == nil {
		t.Fatalf("after signing up: %s, %d periods paid, %v", s.Status, s.CyclesPaid, s.NextBillingAt)
	}
	seen := 0
	w.notify("payment.succeeded", func() bool { seen++; return seen > 3 })
	w.notify("membership.activated", func() bool { return read(trial.ID).Status == payment.SubActive })
	if s := read(sub.ID); s.CyclesPaid != 1 {
		t.Fatalf("the notification counted the first period again: %d", s.CyclesPaid)
	}
	if s := read(trial.ID); s.CyclesPaid != 0 || !s.Trialing() || time.Until(*s.TrialEndsAt) < 13*24*time.Hour {
		t.Fatalf("the trial: %d periods paid, ends %v", s.CyclesPaid, s.TrialEndsAt)
	}

	synced := func(want payment.SubscriptionStatus) {
		t.Helper()
		if s, err := m.SyncSubscription(ctx, sub.ID); err != nil || s.Status != want || s.CyclesPaid != 1 {
			t.Fatalf("Whop says %+v %v, want %s", s, err, want)
		}
	}
	if _, err := m.PauseSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	synced(payment.SubPaused)
	if _, err := m.ResumeSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	synced(payment.SubActive)
	if _, err := m.ChangeSubscription(ctx, sub.ID, payment.SubscriptionChange{Reference: "SANDBOX-PRO", Amount: 1900}); err != nil {
		t.Fatalf("change: %v", err)
	}
	var at struct {
		Price struct{ Amount string } `json:"renewal_price"`
	}
	if err := w.call(ctx, http.MethodGet, "/memberships/"+read(sub.ID).GatewayRef, nil, &at); err != nil || at.Price.Amount != "19.00" {
		t.Fatalf("the next renewal costs %s at Whop (%v), want 19.00", at.Price.Amount, err)
	}
	synced(payment.SubActive)
	pays, _, err := m.SubscriptionPayments(ctx, sub.ID, 1, 10)
	if err != nil || len(pays) != 1 {
		t.Fatalf("payments: %d %v", len(pays), err)
	}
	if p, err := m.Refund(ctx, pays[0].ID, 0, "sandbox check"); err != nil || p.Status != payment.StatusRefunded {
		t.Fatalf("refund of a period: %+v %v", p, err)
	}
	if s, err := m.CancelSubscription(ctx, sub.ID); err != nil || s.Status != payment.SubCanceled {
		t.Fatalf("cancel: %+v %v", s, err)
	}

	// Whop renews tomorrow at the earliest: leave the trial for the next run
	if err := w.call(ctx, http.MethodPatch, "/memberships/"+read(trial.ID).GatewayRef,
		map[string]any{"current_period_end": time.Now().Add(25 * time.Hour).UTC().Format(time.RFC3339)}, nil); err != nil {
		t.Fatalf("move the renewal to tomorrow: %v", err)
	}
}

// A promo code on Whop's page: for the first period, and after a trial. The
// one after the trial is left for the renewal check.
func TestWhopSandboxPromoCode(t *testing.T) {
	w := startWhop(t, "membership.activated")
	ctx, m := w.ctx, w.m
	if err := m.SavePromoCode(ctx, &payment.PromoCode{Code: "launch", Percent: 40, Periods: 1, OncePerCustomer: true}); err != nil {
		t.Fatal(err)
	}
	start := func(kind string, trial int) *payment.Subscription {
		meta := map[string]string{}
		if trial > 0 {
			meta[whopRenewal] = "540"
		}
		sub, err := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "SANDBOX-" + kind, Amount: 900, Currency: "USD", TrialDays: trial,
			Interval: payment.Week, PromoCode: "Launch", Description: "golaravel promo check", Customer: w.buyer(kind), Metadata: meta,
			SuccessURL: whopBack + "/done", CancelURL: whopBack + "/plans"})
		if err != nil {
			t.Fatalf("subscribe with a promo code: %v", err)
		}
		return sub
	}
	first, trial := start("promo", 0), start("promotrial", 7)
	var visit whopVisit
	var visitErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); visit, visitErr = w.browse(trial.Action, "4242424242424242") }()
	w.visit(first.Action, "4242424242424242")
	wg.Wait()
	if visitErr != nil || visit.Returned == "" {
		t.Fatal(whopPage, visitErr, visit.Page)
	}
	w.notify("membership.activated", func() bool {
		s, err := m.Subscription(ctx, trial.ID)
		return err == nil && s.Status == payment.SubActive
	})
	renewal := func(id string) string {
		s, err := m.Subscription(ctx, id)
		if err != nil || s.Status != payment.SubActive {
			t.Fatalf("subscribed: %+v %v", s, err)
		}
		var at struct {
			Price struct{ Amount string } `json:"renewal_price"`
		}
		if err := w.call(ctx, http.MethodGet, "/memberships/"+s.GatewayRef, nil, &at); err != nil {
			t.Fatal(err)
		}
		return at.Price.Amount
	}
	pays, _, err := m.SubscriptionPayments(ctx, first.ID, 1, 10)
	if err != nil || len(pays) != 1 || pays[0].Amount != 540 {
		t.Fatalf("the first period: %v %v, want one payment of 5.40", pays, err)
	}
	if got := renewal(first.ID); got != "9.00" {
		t.Errorf("the second period costs %s, want 9.00", got)
	}
	if got := renewal(trial.ID); got != "5.40" {
		t.Errorf("the first period after the trial costs %s, want 5.40", got)
	}
	if s, err := m.CancelSubscription(ctx, first.ID); err != nil || s.Status != payment.SubCanceled {
		t.Errorf("cancel: %+v %v", s, err)
	}
	ref, _ := m.Subscription(ctx, trial.ID)
	if err := w.call(ctx, http.MethodPatch, "/memberships/"+ref.GatewayRef,
		map[string]any{"current_period_end": time.Now().Add(25 * time.Hour).UTC().Format(time.RFC3339)}, nil); err != nil {
		t.Fatalf("move the renewal to tomorrow: %v", err)
	}
}

// TestWhopSandboxRenewal looks at the renewals of subscriptions that earlier
// runs left behind, and cancels them.
func TestWhopSandboxRenewal(t *testing.T) {
	w := startWhop(t, "membership.deactivated")
	var list struct {
		Data []struct {
			ID        string         `json:"id"`
			Status    string         `json:"status"`
			VariantID string         `json:"variant_id"`
			Created   time.Time      `json:"created_at"`
			Start     time.Time      `json:"current_period_start"`
			End       time.Time      `json:"current_period_end"`
			Metadata  map[string]any `json:"metadata"`
		} `json:"data"`
	}
	var account struct{ ID string }
	if err := w.call(w.ctx, http.MethodGet, "/accounts/me", nil, &account); err != nil || account.ID == "" {
		t.Fatalf("account: %v", err)
	}
	if err := w.call(w.ctx, http.MethodGet, "/memberships?first=100&account_id="+url.QueryEscape(account.ID), nil, &list); err != nil {
		t.Fatalf("memberships: %v", err)
	}
	gw, err := whop.Driver().New(payment.Config{Mode: payment.ModeTest, Settings: map[string]string{"api_key": w.key}})
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, x := range list.Data {
		if x.Metadata[whopRenewal] == nil || x.Status == "canceled" || time.Since(x.Created) < 28*time.Hour {
			continue
		}
		if x.Start.Sub(x.Created) < time.Hour && time.Now().Before(x.End) {
			continue // not due: the run that made it stopped before moving its renewal
		}
		checked++
		id, _ := x.Metadata["subscription_id"].(string)
		sub := &payment.Subscription{ID: id, GatewayRef: x.ID, Currency: "USD"}
		u, err := gw.(payment.SubscriptionFetcher).FetchSubscription(w.ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprint(x.Metadata[whopRenewal])
		if want == "1" { // left by an earlier version of this test
			want = "900"
		}
		if u.Status != payment.SubActive || u.Installment == nil || u.Installment.Status != payment.StatusPaid || fmt.Sprint(u.Installment.Amount) != want {
			t.Errorf("after its renewal the subscription is %s with payment %+v", u.Status, u.Installment)
		}
		if _, err := gw.(payment.SubscriptionCanceler).CancelSubscription(w.ctx, sub); err != nil {
			t.Errorf("cancel: %v", err)
		}
	}
	t.Logf("%d renewals checked", checked)
}

// Whop's sandbox can't make a dispute, so this checks what can be checked:
// the list, the events, and storing a file for the evidence.
func TestWhopSandboxDisputes(t *testing.T) {
	w := startWhop(t, "dispute.created", "dispute.updated", "dispute_alert.created")
	if _, err := w.m.SyncDisputes(w.ctx, "whop", time.Time{}); err != nil {
		t.Errorf("list the disputes: %v", err)
	}
	g, err := whop.Driver().New(payment.Config{Settings: map[string]string{"api_key": w.key}, Mode: payment.ModeTest})
	if err != nil {
		t.Fatal(err)
	}
	if id, err := g.(*whop.Gateway).Upload(w.ctx, "receipt.pdf", []byte("%PDF-1.4\n%%EOF\n")); err != nil || id == "" {
		t.Errorf("store a file: %v", err)
	}
	if _, err := g.(payment.Disputer).FetchDispute(w.ctx, "dspt_missing"); !isStatus(err, http.StatusNotFound) {
		t.Errorf("a dispute that doesn't exist gave %v", err)
	}
}

func isStatus(err error, status int) bool {
	var e *payment.APIError
	return errors.As(err, &e) && e.Status == status
}

// TestWhopSandboxInvoices sends an invoice and voids it. Whop only sends
// invoices of accounts with a verified identity; for others the test checks
// that the draft is voided, because Whop would send it on its due date.
// charged checks that Whop took what the app asked for, without tax on top.
func (w *whopRun) charged(id, want string) {
	w.t.Helper()
	p, err := w.m.Payment(w.ctx, id)
	if err != nil {
		w.t.Fatal(err)
	}
	var at struct{ Total struct{ Amount string } }
	if err := w.call(w.ctx, http.MethodGet, "/payments/"+p.Data["whop_payment"], nil, &at); err != nil || at.Total.Amount != want {
		w.t.Errorf("Whop charged %s, not %s (%v)", at.Total.Amount, want, err)
	}
}

func TestWhopSandboxInvoices(t *testing.T) {
	w := startWhop(t, "payment.succeeded")
	send := func(kind string) (*payment.Payment, error) {
		customer := w.buyer(kind)
		customer.Address = &payment.Address{Line1: "500 W 2nd St", City: "Austin", Region: "TX", PostalCode: "78701", Country: "US"}
		return w.m.SendInvoice(w.ctx, "whop", payment.InvoiceRequest{DueAt: time.Now().AddDate(0, 0, 14), Memo: "golaravel invoice check",
			CheckoutRequest: payment.CheckoutRequest{Reference: "SANDBOX-" + kind, Amount: 2500, Currency: "USD", ShippingAmount: 500,
				Items: []payment.Item{{Name: "Mug", Quantity: 2, UnitAmount: 1000}}, Customer: customer}})
	}
	p, err := send("invoice")
	var e *payment.APIError
	if errors.As(err, &e) && strings.Contains(e.Message+e.Body, "verif") {
		if strings.Contains(err.Error(), "couldn't be voided") {
			t.Fatal("the draft is still there")
		}
		t.Skip("the sandbox account's identity isn't verified, so Whop doesn't send its invoices; the draft was voided")
	}
	if err != nil {
		t.Fatalf("send an invoice: %v", err)
	}
	_, err = w.browse(p.Action, "4242424242424242") // an invoice has no page to come back to
	if err != nil {
		t.Fatal(whopPage, err)
	}
	w.notify("payment.succeeded", func() bool {
		q, err := w.m.Payment(w.ctx, p.ID)
		return err == nil && q.Status == payment.StatusPaid
	})
	w.charged(p.ID, "25.00")
	if p, err = w.m.Refund(w.ctx, p.ID, 0, "test"); err != nil || p.Status != payment.StatusRefunded {
		t.Errorf("refund: %+v %v", p, err)
	}
	if p, err = send("voided"); err != nil {
		t.Fatal(err)
	}
	if p, err = w.m.Cancel(w.ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
		t.Errorf("void: %+v %v", p, err)
	}
	if p, err = w.m.Sync(w.ctx, p.ID); err != nil || p.Status != payment.StatusCanceled {
		t.Errorf("read a voided invoice: %+v %v", p, err)
	}
}

// form is the app's own page for a checkout, as whop-pay.cjs reads it.
func (w *whopRun) form(id string) string {
	w.t.Helper()
	app := golaravel.New()
	w.m.Routes(app.Router)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequestWithContext(w.ctx, http.MethodGet, w.m.URL(id+"/pay"), nil))
	if rec.Code != http.StatusOK {
		w.t.Fatalf("the page with the form: %d %s", rec.Code, rec.Body)
	}
	b, _ := json.Marshal(map[string]string{"html": rec.Body.String(), "csp": rec.Header().Get("Content-Security-Policy")})
	file := filepath.Join(w.t.TempDir(), "page.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		w.t.Fatal(err)
	}
	return file
}

const whopOwnPage = "https://example.org/pay"

// TestWhopSandboxOnPage pays and subscribes with Whop's form on a page of the
// app.
func TestWhopSandboxOnPage(t *testing.T) {
	w := startWhop(t, "payment.failed")
	ctx, m := w.ctx, w.m
	paid, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "SANDBOX-onpage", Amount: 1100, Currency: "USD", OnPage: true,
		Customer: w.buyer("onpage"), SuccessURL: whopBack + "/done", CancelURL: whopBack + "/cart"})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	sub, err := m.Subscribe(ctx, "whop", payment.SubscriptionRequest{Reference: "SANDBOX-onpage", Amount: 900, Currency: "USD", OnPage: true,
		Interval: payment.Month, Customer: w.buyer("onpagesub")})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{paid.ID, sub.ID}
	visits, errs := make([]whopVisit, 2), make([]error, 2)
	var wg sync.WaitGroup
	for i, id := range ids {
		file := w.form(id)
		wg.Add(1)
		go func() { defer wg.Done(); visits[i], errs[i] = w.browser(whopOwnPage, "4242424242424242", file) }()
	}
	wg.Wait()
	w.comeBack(visits[0], errs[0])
	w.comeBack(visits[1], errs[1])
	if p, _ := m.Payment(ctx, paid.ID); p.Status != payment.StatusPaid {
		t.Errorf("paid on the page: %+v", p)
	}
	if s, _ := m.Subscription(ctx, sub.ID); s.Status != payment.SubActive {
		t.Errorf("subscribed on the page: %+v", s)
	} else if _, err := m.CancelSubscription(ctx, sub.ID); err != nil {
		t.Errorf("cancel: %v", err)
	}
}

func TestWhopSandboxRules(t *testing.T) {
	w := startWhop(t, "payment.failed")
	ctx, m := w.ctx, w.m
	fields, err := m.RuleFields(ctx, "whop")
	if err != nil || len(fields) == 0 || fields[0].Name == "" || len(fields[0].Operators) == 0 {
		t.Errorf("fields %v %v", fields, err)
	}
	rule, err := m.SavePaymentRule(ctx, "whop", payment.PaymentRule{Name: "golaravel sandbox check", Action: payment.RuleReview, Disabled: true,
		Conditions: []payment.RuleCondition{{Field: "email_domain", Operator: "in", Value: []string{"golaravel.invalid"}}}})
	if err != nil || !rule.Disabled {
		t.Fatalf("make a rule: %+v %v", rule, err)
	}
	rule.Name, rule.Action, rule.Disabled = "golaravel sandbox check 2", payment.Rule3DS, false
	if rule, err = m.SavePaymentRule(ctx, "whop", *rule); err != nil || rule.Name != "golaravel sandbox check 2" || rule.Action != payment.Rule3DS || rule.Disabled {
		t.Errorf("change it: %+v %v", rule, err)
	}
	has := func() bool {
		list, err := m.PaymentRules(ctx, "whop")
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list, func(r *payment.PaymentRule) bool { return r.ID == rule.ID })
	}
	if !has() {
		t.Error("the list misses the rule")
	}
	if err := m.DeletePaymentRule(ctx, "whop", rule.ID); err != nil || has() {
		t.Errorf("the rule is still there: %v", err)
	}

}

// TestWhopSandboxRulesApply pays amounts that no other test asks for, which
// two rules block and hold. Whop takes minutes to use a new rule, so these
// two stay in the sandbox account.
func TestWhopSandboxRulesApply(t *testing.T) {
	w := startWhop(t, "payment.failed")
	ctx, m := w.ctx, w.m
	list, err := m.PaymentRules(ctx, "whop")
	if err != nil {
		t.Fatal(err)
	}
	young := false
	for name, want := range map[string]payment.PaymentRule{
		"golaravel sandbox check, block 13.37": {Action: payment.RuleBlock, Conditions: []payment.RuleCondition{{Field: "amount_in_usd", Operator: "eq", Value: 13.37}}},
		"golaravel sandbox check, hold 14.41":  {Action: payment.RuleReview, Conditions: []payment.RuleCondition{{Field: "amount_in_usd", Operator: "eq", Value: 14.41}}},
	} {
		i := slices.IndexFunc(list, func(r *payment.PaymentRule) bool { return r.Name == name && !r.Disabled })
		if i < 0 {
			want.Name = name
			if _, err := m.SavePaymentRule(ctx, "whop", want); err != nil {
				t.Fatal(err)
			}
			young = true
		} else if time.Since(list[i].CreatedAt) < 15*time.Minute {
			young = true
		}
	}
	if young {
		t.Skip("the rules are new, and Whop doesn't use them yet; run this again in 15 minutes")
	}

	start := func(amount int64) *payment.Payment {
		p, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "SANDBOX-rule", Amount: amount, Currency: "USD",
			Customer: w.buyer("rule"), SuccessURL: whopBack + "/done", CancelURL: whopBack + "/cart"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	blocked, held := start(1337), start(1441)
	if r, err := w.browse(blocked.Action, "4242424242424242"); err != nil || r.Returned != "" {
		t.Fatalf("the blocked payment came back: %+v %v", r, err)
	}
	// Whop sends no payment.failed for it
	if p, err := m.Sync(ctx, blocked.ID); err != nil || p.Status != payment.StatusFailed {
		t.Errorf("not blocked: %+v %v", p, err)
	}
	w.visit(held.Action, "4242424242424242")
	p, _ := m.Payment(ctx, held.ID)
	if p.Status != payment.StatusAuthorized {
		t.Fatalf("not held for review: %+v", p)
	}
	if p, err = m.Capture(ctx, p.ID, 0); err != nil || p.Status != payment.StatusPaid {
		t.Errorf("take the held money: %+v %v", p, err)
	}
}

// whopSeller is the external id of the one seller in the sandbox. It stays,
// because an account with a balance can't be deleted.
const whopSeller = "golaravel-ci-seller"

// A payment for a seller, a refund of it, and a payout to the seller. Nobody
// can prove the seller's identity here, so the test says that it is active.
func TestWhopSandboxMarketplace(t *testing.T) {
	w := startWhop(t, "transfer.completed")
	ctx, m := w.ctx, w.m
	var hook struct {
		ID     string `json:"id"`
		Secret string `json:"webhook_secret"`
	}
	if err := w.call(ctx, http.MethodPost, "/webhooks", map[string]any{"url": whopBack + "/golaravel-ci-sellers", "child_resource_events": true,
		"api_version_date": "2026-11-23-1", "events": []string{"payment.succeeded", "refund.created", "account.updated"}}, &hook); err != nil {
		t.Fatalf("create the sellers' webhook: %v", err)
	}
	t.Cleanup(func() {
		if err := w.call(context.Background(), http.MethodDelete, "/webhooks/"+hook.ID, nil, nil); err != nil {
			t.Errorf("delete the sellers' webhook: %v", err)
		}
	})
	settings := map[string]string{"api_key": w.key, "webhook_secret": w.secret, "connect_webhook_secret": hook.Secret}
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "whop", Driver: "whop", Enabled: true, Settings: settings}); err != nil {
		t.Fatal(err)
	}

	gw, err := whop.Driver().New(payment.Config{Mode: payment.ModeTest, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	seller := &payment.PayoutAccount{ID: whopSeller, GatewayID: "whop", Driver: "whop", Mode: payment.ModeTest,
		Recipient: payment.Recipient{Name: "golaravel CI seller", Email: "golaravel-seller@example.com", Country: "US"}}
	opened, err := gw.(payment.Payouter).CreatePayoutAccount(ctx, seller)
	if err != nil {
		t.Fatalf("open the seller's account: %v", err)
	}
	if opened.Status != payment.AccountOnboarding || opened.GatewayRef == "" {
		t.Fatalf("a new seller is %s", opened.Status)
	}
	seller.GatewayRef, seller.Status = opened.GatewayRef, opened.Status
	if err := m.PayoutStore().CreatePayoutAccount(ctx, seller); err != nil {
		t.Fatal(err)
	}
	if a, err := m.SyncPayoutAccount(ctx, whopSeller); err != nil || a.Status != payment.AccountOnboarding || len(a.RequirementsDue) == 0 {
		t.Fatalf("a seller who has to prove their identity: %+v %v", a, err)
	}
	link, err := m.PayoutOnboardingLink(ctx, whopSeller, whopBack+"/seller")
	if err != nil || !strings.HasPrefix(link, "https://") {
		t.Fatalf("no page for the identity check: %v", err)
	}
	activate := func() {
		a, err := m.PayoutStore().PayoutAccount(ctx, whopSeller)
		if err == nil {
			a.Status = payment.AccountActive
			err = m.PayoutStore().UpdatePayoutAccount(ctx, a)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	activate()

	p, err := m.Checkout(ctx, "whop", payment.CheckoutRequest{Reference: "SANDBOX-SPLIT", Amount: 2000, Currency: "USD",
		Description: "golaravel sandbox check", Customer: w.buyer("split"), SuccessURL: whopBack + "/done", CancelURL: whopBack + "/cart",
		Split: &payment.Split{AccountID: whopSeller, Fee: 300}})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if v, err := w.browse(p.Action, "4242424242424242"); err != nil || v.Returned == "" {
		t.Fatal(whopPage, err, v.Page)
	}
	platform, platformSecret := w.hook, w.secret
	w.hook, w.secret = hook.ID, hook.Secret
	status := func(want payment.Status) func() bool {
		return func() bool { got, err := m.Payment(ctx, p.ID); return err == nil && got.Status == want }
	}
	w.notify("payment.succeeded", status(payment.StatusPaid))
	if p, err = m.Sync(ctx, p.ID); err != nil || p.Status != payment.StatusPaid {
		t.Fatalf("sync: %+v %v", p, err)
	}
	var fees json.RawMessage
	if err := w.call(ctx, http.MethodGet, "/payments/"+p.Data["whop_payment"]+"/fees", nil, &fees); err != nil {
		t.Fatal(err)
	}
	if s := string(fees); !strings.Contains(s, "Application fee") || !strings.Contains(s, `"3.00"`) {
		t.Error("Whop doesn't list the platform's fee")
	}
	if got, err := m.Refund(ctx, p.ID, 500, "sandbox check"); err != nil || got.Refunded != 500 {
		t.Logf("refund: %v; reading it back", err) // Whop has answered 502 to refunds that it made
	}
	w.notify("refund.created", func() bool { got, err := m.Payment(ctx, p.ID); return err == nil && got.Refunded == 500 })

	// a change of the seller's account
	if err := w.call(ctx, http.MethodPatch, "/accounts/"+seller.GatewayRef, map[string]any{"metadata": map[string]any{"checked": time.Now().Format(time.RFC3339)}}, nil); err != nil {
		t.Fatal(err)
	}
	w.notify("account.updated", func() bool {
		a, err := m.PayoutAccount(ctx, whopSeller)
		return err == nil && a.Status == payment.AccountOnboarding
	})
	activate()

	w.hook, w.secret = platform, platformSecret
	po, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: whopSeller, Amount: 150, Currency: "USD", Description: "golaravel sandbox check"})
	var e *payment.APIError
	if errors.As(err, &e) && strings.Contains(e.Message+e.Body, "pending balance") {
		t.Log("payout not checked: the sandbox account has no settled money yet")
		return
	}
	if err != nil {
		t.Fatalf("payout: %v", err)
	}
	w.notify("transfer.completed", func() bool {
		got, err := m.Payout(ctx, po.ID)
		if err == nil && got.Status == payment.PayoutFailed {
			t.Fatalf("the payout failed: %s %s", got.FailureCode, got.FailureReason)
		}
		return err == nil && got.Status == payment.PayoutPaid
	})
	u, err := gw.(payment.PayoutStatusFetcher).PayoutStatus(ctx, &payment.Payout{GatewayRef: po.GatewayRef})
	if err != nil || u.Status != payment.PayoutPaid || u.PayoutID != po.ID {
		t.Fatalf("read the payout: %+v %v", u, err)
	}
	again, err := gw.(payment.Payouter).SendPayout(ctx, po, seller)
	if err != nil || again.GatewayRef != po.GatewayRef {
		t.Fatalf("the same payout again made another transfer: %v", err)
	}
}
