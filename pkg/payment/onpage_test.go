package payment_test

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// formLink is the test gateway's address in the script of its form.
func formLink(t *testing.T, form string) string {
	t.Helper()
	m := regexp.MustCompile(`"url":"([^"]+)"`).FindStringSubmatch(form)
	if m == nil {
		t.Fatalf("no form: %s", form)
	}
	return strings.ReplaceAll(m[1], `\u0026`, "&")
}

func TestOnPage(t *testing.T) {
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	ctx := context.Background()
	p, err := h.m.Checkout(ctx, "test", payment.CheckoutRequest{Reference: "</script>", Amount: 10000, Currency: "USD", OnPage: true,
		SuccessURL: "https://shop.test/thanks", CancelURL: "https://shop.test/cart"})
	if err != nil || p.Action.Type != payment.ActionOnPage {
		t.Fatalf("%+v %v", p, err)
	}

	// the page it makes by itself
	r := h.get(h.m.PayURL(p))
	page := body(r)
	nonce := regexp.MustCompile(`'nonce-([^']+)' 'strict-dynamic'`).FindStringSubmatch(r.Header.Get("Content-Security-Policy"))
	if r.StatusCode != http.StatusOK || nonce == nil || !strings.Contains(page, `<script nonce="`+nonce[1]+`">`) || strings.Count(page, "<script") != 1 {
		t.Fatalf("%d %v\n%s", r.StatusCode, r.Header, page)
	}
	if again := h.get(h.m.PayURL(p)).Header.Get("Content-Security-Policy"); strings.Contains(again, nonce[1]) {
		t.Error("the nonce is used twice")
	}
	cancel := regexp.MustCompile(`<a href="([^"]+)">Cancel`).FindStringSubmatch(page)
	if back := h.get(cancel[1]).Header.Get("Location"); !strings.HasPrefix(back, "https://shop.test/cart") {
		t.Errorf("Cancel goes to %q", back)
	}

	// the form for the app's page
	p, _ = h.m.Checkout(ctx, "test", payment.CheckoutRequest{Reference: "ORD-2", Amount: 10000, Currency: "USD", OnPage: true})
	form, err := h.m.OnPageHTML(ctx, p.ID, "")
	if err != nil || strings.Contains(form, "nonce") {
		t.Fatalf("%s %v", form, err)
	}
	h.get(linkFor(t, body(h.get(formLink(t, form))), "pay"))
	if p, _ = h.m.Payment(ctx, p.ID); p.Status != payment.StatusPaid {
		t.Fatalf("after paying: %+v", p)
	}
	if _, err := h.m.OnPageHTML(ctx, p.ID, ""); err == nil {
		t.Error("a paid payment still has a form")
	}

	// saved cards and subscriptions
	pm, err := h.m.SavePaymentMethod(ctx, "test", payment.PreapprovalRequest{CustomerRef: "c", Currency: "USD", OnPage: true})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := h.m.Subscribe(ctx, "test", payment.SubscriptionRequest{Reference: "S", Amount: 500, Currency: "USD", Interval: payment.Month, OnPage: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{pm.ID, sub.ID} {
		page := body(h.get(h.m.PayURL(&payment.Payment{ID: id})))
		h.get(linkFor(t, body(h.get(formLink(t, page))), "pay"))
	}
	if pm, _ = h.m.PaymentMethod(ctx, pm.ID); pm.Status != payment.MethodActive {
		t.Errorf("saved %+v", pm)
	}
	if sub, _ = h.m.Subscription(ctx, sub.ID); sub.Status != payment.SubActive {
		t.Errorf("subscribed %+v", sub)
	}
}

func TestOnPagePerTenant(t *testing.T) {
	h := newTenantHarness(t, payment.NewMemoryStore())
	a, b := privacy.WithTenantID(context.Background(), "a"), privacy.WithTenantID(context.Background(), "b")
	g := tenantGateway(t, h.m, b, "secret-b")
	p, err := h.m.Checkout(b, g.ID, payment.CheckoutRequest{Reference: "R", Amount: 100, Currency: "USD", OnPage: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.OnPageHTML(a, p.ID, ""); !errors.Is(err, payment.ErrNotFound) {
		t.Errorf("another tenant's form gave %v", err)
	}
	page := body(h.get(h.srv.URL + "/payments/" + p.ID + "/pay"))
	if !strings.Contains(page, `<a href="https://b.shop.test/payments/`) {
		t.Errorf("Cancel leaves the tenant's domain: %s", page)
	}
}

func TestNotSupportedOnPageAndRules(t *testing.T) {
	m, _ := keyManager(t, payment.NewMemoryStore(), payment.Options{})
	ctx := context.Background()
	h := newHarness(t, payment.NewMemoryStore())
	h.saveTestGateway("capture", false)
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "g", Driver: "fake", Enabled: true, Settings: map[string]string{"api_key": "tk_1", "account": "a"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Checkout(ctx, "g", payment.CheckoutRequest{Reference: "R", Amount: 100, Currency: "USD", OnPage: true}); !errors.Is(err, payment.ErrNotSupported) {
		t.Errorf("on-page without support gave %v", err)
	}
	ok := payment.PaymentRule{Name: "n", Action: payment.RuleBlock, Conditions: []payment.RuleCondition{{Field: "f", Operator: "eq", Value: 1}}}
	if _, err := h.m.SavePaymentRule(ctx, "test", ok); !errors.Is(err, payment.ErrNotSupported) {
		t.Errorf("rules without support gave %v", err)
	}
	ok.Conditions = nil
	if _, err := h.m.SavePaymentRule(ctx, "test", ok); err == nil || !strings.Contains(err.Error(), "every payment") {
		t.Errorf("a rule without conditions gave %v", err)
	}
	p := paid(t, h.m)
	testHook(t, h.m, p.GatewayRef, "dispute")
	if _, err := h.m.AskCustomer(ctx, theDispute(t, h.m, p).ID, "Why?"); !errors.Is(err, payment.ErrNotSupported) {
		t.Errorf("asking in a bank dispute gave %v", err)
	}
}
