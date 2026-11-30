package payment_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/events"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/privacy"
	"github.com/golaravel/golaravel/pkg/session"
)

func payoutManager(t *testing.T, opts payment.Options) (*payment.Manager, *[]string) {
	t.Helper()
	reg := payment.NewRegistry()
	reg.Register(payment.TestDriver())
	reg.Register(payment.ManualPayoutDriver())
	opts.Registry = reg
	if opts.BaseURL == "" {
		opts.BaseURL = "https://platform.test"
	}
	if opts.Encrypter == nil {
		opts.Encrypter = session.NewEncrypter("payout-test-key")
	}
	ev := events.NewDispatcher()
	var mu sync.Mutex
	var seen []string
	for _, name := range []string{"payout.paid", "payout.failed", "payout.returned", "payout.canceled", payment.EventPayoutAccountUpdated} {
		ev.Listen(name, func(n string) events.Listener {
			return func(any) error { mu.Lock(); seen = append(seen, n); mu.Unlock(); return nil }
		}(name))
	}
	opts.Events = ev
	m := payment.NewManager(opts)
	return m, &seen
}

func TestPayoutsWithTheTestGateway(t *testing.T) {
	m, seen := payoutManager(t, payment.Options{})
	ctx := context.Background()
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "test", Driver: "test", Enabled: true,
		Settings: map[string]string{"signing_secret": "s"}}); err != nil {
		t.Fatal(err)
	}
	acct, err := m.CreatePayoutAccount(ctx, "test", payment.PayoutAccountRequest{
		Recipient: payment.Recipient{OwnerType: "partner", OwnerID: "42", Name: "Agent 42", Email: "a@x.test", Country: "gb"},
		Data:      map[string]string{payment.TestScenarioKey: payment.TestScenarioOnboarding}})
	if err != nil {
		t.Fatal(err)
	}
	if acct.Status != payment.AccountOnboarding || acct.Mode != payment.ModeTest || acct.Recipient.Country != "GB" {
		t.Fatalf("account %+v", acct)
	}
	// can't pay before onboarding
	if _, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 1000, Currency: "USD"}); !errors.Is(err, payment.ErrPayoutAccountNotReady) {
		t.Fatalf("paid an account still onboarding: %v", err)
	}
	link, err := m.PayoutOnboardingLink(ctx, acct.ID, "https://app.test/partner/payouts")
	if err != nil || !strings.Contains(link, "/payments/payout-accounts/"+acct.ID+"/return") {
		t.Fatalf("link %q %v", link, err)
	}
	// the recipient comes back: the account is synced and they go on to the app
	app := golaravelApp(m)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/payments/payout-accounts/"+acct.ID+"/return", nil))
	if rec.Code != 303 || rec.Header().Get("Location") != "https://app.test/partner/payouts" {
		t.Fatalf("return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if acct, _ = m.PayoutAccount(ctx, acct.ID); acct.Status != payment.AccountActive {
		t.Fatalf("after onboarding %s", acct.Status)
	}
	// a link copied from an admin screen has no return URL: a short page
	other, _ := m.CreatePayoutAccount(ctx, "test", payment.PayoutAccountRequest{
		Data: map[string]string{payment.TestScenarioKey: payment.TestScenarioOnboarding}})
	if _, err := m.PayoutOnboardingLink(ctx, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/payments/payout-accounts/"+other.ID+"/return", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "all set") {
		t.Fatalf("return without a URL: %d %s", rec.Code, rec.Body.String())
	}

	// send, idempotently
	req := payment.PayoutRequest{AccountID: acct.ID, Amount: 1500, Currency: "usd", Key: "statement:2026-03:42", Reference: "Commission March", ApprovedBy: "admin@x.test"}
	p, err := m.SendPayout(ctx, req)
	if err != nil || p.Status != payment.PayoutProcessing || p.GatewayRef == "" || p.ApprovedBy != "admin@x.test" {
		t.Fatalf("send %+v %v", p, err)
	}
	again, err := m.SendPayout(ctx, req)
	if err != nil || again.ID != p.ID {
		t.Fatalf("same key twice: %+v %v", again, err)
	}
	req.Amount = 1600
	if _, err := m.SendPayout(ctx, req); !errors.Is(err, payment.ErrPayoutKeyConflict) {
		t.Fatalf("same key, other amount: %v", err)
	}
	// a webhook settles it; a replay changes nothing
	body := payment.TestWebhookEvent("s", p.GatewayRef, "paid", "evt_1")
	for i := 0; i < 2; i++ {
		if _, err := m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil), body); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ = m.Payout(ctx, p.ID); p.Status != payment.PayoutPaid || p.PaidAt.IsZero() {
		t.Fatalf("after webhook %+v", p)
	}
	evs, _ := m.PayoutEvents(ctx, p.ID)
	webhooks := 0
	for _, e := range evs {
		if e.Event == "webhook" {
			webhooks++
		}
	}
	if webhooks != 1 {
		t.Fatalf("webhook applied %d times", webhooks)
	}
	// a late "failed" after paid is ignored; "returned" is allowed
	_, _ = m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil), payment.TestWebhookBody("s", p.GatewayRef, "failed"))
	if p, _ = m.Payout(ctx, p.ID); p.Status != payment.PayoutPaid {
		t.Fatalf("failed after paid: %s", p.Status)
	}
	_, _ = m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil), payment.TestWebhookBody("s", p.GatewayRef, "returned"))
	if p, _ = m.Payout(ctx, p.ID); p.Status != payment.PayoutReturned || p.FailureReason == "" {
		t.Fatalf("returned: %+v", p)
	}
	// forged webhook
	if _, err := m.HandleWebhook(ctx, "test", httptest.NewRequest("POST", "/", nil), payment.TestWebhookBody("wrong", p.GatewayRef, "paid")); !errors.Is(err, payment.ErrInvalidSignature) {
		t.Fatalf("forged: %v", err)
	}

	// a refused payout can be retried as a new attempt
	failed, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 2013, Currency: "USD"})
	if err != nil || failed.Status != payment.PayoutFailed || failed.FailureCode != "account_closed" {
		t.Fatalf("failing payout %+v %v", failed, err)
	}
	retried, err := m.RetryPayout(ctx, failed.ID, "admin@x.test")
	if err != nil || retried.Attempts != 2 || retried.Status != payment.PayoutFailed {
		t.Fatalf("retry %+v %v", retried, err)
	}
	// sync: processing → paid; amounts ending .66 come back returned
	syncMe, _ := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 500, Currency: "USD"})
	bounce, _ := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 566, Currency: "USD"})
	if n, err := m.SyncPayouts(context.Background(), 0); err != nil || n != 2 {
		t.Fatalf("sync %d %v", n, err)
	}
	if p, _ := m.Payout(ctx, syncMe.ID); p.Status != payment.PayoutPaid {
		t.Fatalf("synced %s", p.Status)
	}
	if p, _ := m.Payout(ctx, bounce.ID); p.Status != payment.PayoutReturned {
		t.Fatalf("bounced %s", p.Status)
	}
	// cancel a processing payout through the gateway
	c, _ := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 700, Currency: "USD"})
	if c, err = m.CancelPayout(ctx, c.ID, "admin"); err != nil || c.Status != payment.PayoutCanceled {
		t.Fatalf("cancel %+v %v", c, err)
	}
	if _, err := m.MarkPayoutPaid(ctx, syncMe.ID, "x", "admin"); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("marked a gateway payout paid by hand: %v", err)
	}

	// the go-live checklist knows about payouts
	cl, _ := m.ReadyForLive(ctx, "test")
	for _, it := range cl.Items {
		if it.Key == payment.CheckSandboxPayout && (!it.Done || it.Required) {
			t.Fatalf("payout item %+v", it)
		}
	}
	// a disabled account can't be paid
	if _, err := m.DisablePayoutAccount(ctx, acct.ID, "fraud check"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 100, Currency: "USD"}); !errors.Is(err, payment.ErrPayoutAccountNotReady) {
		t.Fatalf("paid a disabled account: %v", err)
	}
	want := map[string]bool{"payout.paid": true, "payout.failed": true, "payout.returned": true, "payout.canceled": true, payment.EventPayoutAccountUpdated: true}
	for _, s := range *seen {
		delete(want, s)
	}
	if len(want) > 0 {
		t.Fatalf("events not fired: %v", want)
	}
}

func TestManualPayoutsAndBatches(t *testing.T) {
	m, _ := payoutManager(t, payment.Options{
		PayoutDailyLimit: func(context.Context, *payment.PayoutAccount, string) int64 { return 100000 },
	})
	ctx := context.Background()
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "bank", Driver: "manual_payout", Enabled: true,
		Settings: map[string]string{"instructions": "Pay from the HNB current account"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Checkout(ctx, "bank", payment.CheckoutRequest{Reference: "x", Amount: 1, Currency: "USD"}); !errors.Is(err, payment.ErrNotSupported) {
		t.Fatalf("checkout on a payouts-only gateway: %v", err)
	}
	if opts, _ := m.Options(ctx, "USD"); len(opts) != 0 {
		t.Fatalf("a payouts-only gateway at checkout: %+v", opts)
	}
	if _, err := m.CreatePayoutAccount(ctx, "bank", payment.PayoutAccountRequest{Details: map[string]string{"bank_name": "HNB"}}); err == nil {
		t.Fatal("an account without the holder's name")
	}
	acct, err := m.CreatePayoutAccount(ctx, "bank", payment.PayoutAccountRequest{
		Recipient: payment.Recipient{Name: "Reseller A"},
		Details:   map[string]string{"account_holder": "Reseller A (Pvt) Ltd", "bank_name": "HNB", "account_number": "001234567890"}})
	if err != nil || acct.Status != payment.AccountActive {
		t.Fatalf("account %+v %v", acct, err)
	}
	if acct.Details["account_number"] != payment.MaskedValue+"7890" {
		t.Fatalf("account number shown: %q", acct.Details["account_number"])
	}
	raw, _ := m.PayoutStore().PayoutAccount(ctx, acct.ID)
	if strings.Contains(raw.Details["account_number"], "1234567890") {
		t.Fatal("the account number is stored in the clear")
	}

	p, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 60000, Currency: "LKR", ApprovedBy: "ops"})
	if err != nil || p.Status != payment.PayoutProcessing || p.Data["instructions"] == "" {
		t.Fatalf("manual send %+v %v", p, err)
	}
	if _, err := m.SendPayout(ctx, payment.PayoutRequest{AccountID: acct.ID, Amount: 50000, Currency: "LKR"}); !errors.Is(err, payment.ErrPayoutLimit) {
		t.Fatalf("over the daily limit: %v", err)
	}
	if _, err := m.MarkPayoutPaid(ctx, p.ID, "HNB-TRX-1", ""); err == nil {
		t.Fatal("marked paid without saying who")
	}
	if p, err = m.MarkPayoutPaid(ctx, p.ID, "HNB-TRX-1", "ops@x.test"); err != nil || p.Status != payment.PayoutPaid || p.GatewayRef != "HNB-TRX-1" {
		t.Fatalf("mark paid %+v %v", p, err)
	}
	if p, err = m.MarkPayoutReturned(ctx, p.ID, "Account closed", "ops@x.test"); err != nil || p.Status != payment.PayoutReturned {
		t.Fatalf("mark returned %+v %v", p, err)
	}

	// a batch: drafted, reviewed, sent
	acct2, _ := m.CreatePayoutAccount(ctx, "bank", payment.PayoutAccountRequest{Recipient: payment.Recipient{Name: "B"},
		Details: map[string]string{"account_holder": "B", "iban": "GB33BUKB20201555555555"}})
	b, err := m.CreatePayoutBatch(ctx, "bank", []payment.PayoutRequest{
		{AccountID: acct.ID, Amount: 1000, Currency: "LKR", Key: "b1"},
		{AccountID: acct2.ID, Amount: 2000, Currency: "LKR", Key: "b2"},
	}, "March commissions", "ops")
	if err != nil || b.Status != payment.BatchDraft {
		t.Fatalf("batch %+v %v", b, err)
	}
	sum, list, _ := m.PayoutBatchSummary(ctx, b.ID)
	if _, err := m.MarkPayoutPaid(ctx, list[0].ID, "x", "ops"); !errors.Is(err, payment.ErrPayoutStatus) {
		t.Fatalf("marked a payout of an unapproved batch paid: %v", err)
	}
	if sum.Count != 2 || sum.Totals["LKR"] != 3000 || sum.ByStatus[payment.PayoutPending] != 2 || len(list) != 2 {
		t.Fatalf("draft summary %+v", sum)
	}
	if n, _ := m.SyncPayouts(ctx, 0); n != 0 {
		t.Fatalf("sync touched an unsent batch: %d", n)
	}
	if _, err := m.SendPayoutBatch(ctx, b.ID, ""); err == nil {
		t.Fatal("sent without an approver")
	}
	if b, err = m.SendPayoutBatch(ctx, b.ID, "cfo@x.test"); err != nil || b.Status != payment.BatchSubmitted || b.ApprovedBy != "cfo@x.test" {
		t.Fatalf("send batch %+v %v", b, err)
	}
	sum, list, _ = m.PayoutBatchSummary(ctx, b.ID)
	if sum.ByStatus[payment.PayoutProcessing] != 2 || list[0].ApprovedBy != "cfo@x.test" {
		t.Fatalf("sent summary %+v", sum)
	}
	cancelMe, _ := m.CreatePayoutBatch(ctx, "bank", []payment.PayoutRequest{{AccountID: acct.ID, Amount: 10, Currency: "LKR"}}, "", "ops")
	if _, err := m.CancelPayoutBatch(ctx, cancelMe.ID, "ops"); err != nil {
		t.Fatal(err)
	}
	if sum, _, _ := m.PayoutBatchSummary(ctx, cancelMe.ID); sum.ByStatus[payment.PayoutCanceled] != 1 {
		t.Fatalf("canceled batch %+v", sum)
	}

	// the checklist of a payouts-only driver
	cl, _ := m.ReadyForLive(ctx, "bank")
	for _, it := range cl.Items {
		switch it.Key {
		case payment.CheckSandboxPayment, payment.CheckSandboxRefund:
			t.Fatalf("payment items on a payouts-only gateway: %+v", it)
		case payment.CheckSandboxPayout:
			if !it.Required || !it.Done {
				t.Fatalf("payout item %+v", it)
			}
		case payment.CheckWebhook:
			if it.Required {
				t.Fatalf("webhook required for manual payouts: %+v", it)
			}
		}
	}
	cleared, err := m.ClearTestData(ctx)
	if err != nil || cleared.Payouts == 0 {
		t.Fatalf("clear %+v %v", cleared, err)
	}
	if _, n, _ := m.Payouts(ctx, payment.PayoutQuery{}); n != 0 {
		t.Fatalf("%d test payouts left", n)
	}
}

func TestPayoutsPerTenant(t *testing.T) {
	m, _ := payoutManager(t, payment.Options{Tenancy: true})
	a, b := privacy.WithTenantID(context.Background(), "a"), privacy.WithTenantID(context.Background(), "b")
	for _, c := range []context.Context{a, b} {
		if err := m.SaveGateway(c, &payment.GatewayConfig{Driver: "manual_payout", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	gs, _ := m.GatewayConfigs(a)
	acct, err := m.CreatePayoutAccount(a, gs[0].ID, payment.PayoutAccountRequest{Details: map[string]string{"account_holder": "x", "notes": "cash"}})
	if err != nil || acct.TenantID != "a" {
		t.Fatalf("%+v %v", acct, err)
	}
	if _, err := m.PayoutAccount(b, acct.ID); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("b read a's account: %v", err)
	}
	if _, err := m.SendPayout(b, payment.PayoutRequest{AccountID: acct.ID, Amount: 1, Currency: "USD"}); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("b paid out of a's account: %v", err)
	}
	p, err := m.SendPayout(a, payment.PayoutRequest{AccountID: acct.ID, Amount: 1, Currency: "USD", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.MarkPayoutPaid(b, p.ID, "r", "x"); !errors.Is(err, payment.ErrNotFound) {
		t.Fatalf("b settled a's payout: %v", err)
	}
	if list, _, _ := m.Payouts(b, payment.PayoutQuery{}); len(list) != 0 {
		t.Fatalf("b lists %d", len(list))
	}
	if list, _, _ := m.Payouts(privacy.WithBypassTenancy(context.Background()), payment.PayoutQuery{}); len(list) != 1 {
		t.Fatalf("support view %d", len(list))
	}
	// the same key in another tenant is another payout
	gb, _ := m.GatewayConfigs(b)
	acctB, _ := m.CreatePayoutAccount(b, gb[0].ID, payment.PayoutAccountRequest{Details: map[string]string{"account_holder": "y", "notes": "cash"}})
	if pb, err := m.SendPayout(b, payment.PayoutRequest{AccountID: acctB.ID, Amount: 1, Currency: "USD", Key: "k"}); err != nil || pb.ID == p.ID {
		t.Fatalf("b's own key: %v", err)
	}
}

func golaravelApp(m *payment.Manager) *golaravel.Engine {
	app := golaravel.New()
	m.Routes(app.Router)
	return app
}
