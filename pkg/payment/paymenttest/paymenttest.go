// Package paymenttest is the conformance suite every payment driver must
// pass, built-in or third-party.
//
// Run checks a driver against a fake of its provider: checkout, a webhook
// that settles the payment, forged, duplicated and out-of-order webhooks,
// refunds, and that two tenants with their own keys cannot reach each
// other's payments. It runs offline, on every commit.
//
// Sandbox checks a driver against the provider's real sandbox when its
// credentials are in the environment (PAYMENT_SANDBOX_<DRIVER>_<FIELD>),
// and skips otherwise. Run it nightly: a provider changing its API shows up
// there before an app meets it.
package paymenttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// Provider fakes a payment provider for one driver.
type Provider struct {
	Driver *payment.Driver
	// Currency the checkouts use; default USD.
	Currency string
	// Settings returns test-mode settings that point the driver at apiURL
	// (the fake API, empty when API is nil). secret is the webhook secret
	// (or the credential that signs notifications) to configure: each
	// tenant of the isolation check gets its own.
	Settings func(apiURL, secret string) map[string]string
	// API serves the provider's endpoints the driver calls. Nil when the
	// driver makes no calls for checkout and webhooks.
	API func(t testing.TB) http.Handler
	// Paid builds the notification saying p was paid (or authorized),
	// signed with secret.
	Paid func(t testing.TB, p *payment.Payment, secret string) (*http.Request, []byte)
	// Failed, when set, builds a notification saying p failed, for the
	// out-of-order check (a late failure must not undo a payment).
	Failed func(t testing.TB, p *payment.Payment, secret string) (*http.Request, []byte)
	// Refunds: the fake API answers refunds with these settings.
	Refunds bool
}

func (p Provider) currency() string {
	if p.Currency != "" {
		return p.Currency
	}
	return "USD"
}

// settled reports whether a payment went through (paid or authorized).
func settled(s payment.Status) bool { return s.Successful() || s == payment.StatusAuthorized }

type env struct {
	m        *payment.Manager
	settings func(secret string) map[string]string
	mu       sync.Mutex
	events   int
}

func (p Provider) env(t *testing.T, tenancy bool) *env {
	t.Helper()
	apiURL := ""
	if p.API != nil {
		srv := httptest.NewServer(p.API(t))
		t.Cleanup(srv.Close)
		apiURL = srv.URL
	}
	reg := payment.NewRegistry()
	reg.Register(p.Driver)
	e := &env{}
	e.m = payment.NewManager(payment.Options{BaseURL: "https://shop.test", Registry: reg, Tenancy: tenancy,
		Environment: "production"})
	e.m.OnStatusChange(func(context.Context, payment.StatusEvent) {
		e.mu.Lock()
		e.events++
		e.mu.Unlock()
	})
	e.settings = func(secret string) map[string]string { return p.Settings(apiURL, secret) }
	return e
}

func (e *env) changes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.events
}

func (e *env) gateway(t *testing.T, ctx context.Context, driver, secret string) string {
	t.Helper()
	g := &payment.GatewayConfig{ID: "gw", Driver: driver, Enabled: true, Settings: e.settings(secret)}
	if err := e.m.SaveGateway(ctx, g); err != nil {
		t.Fatalf("save gateway: %v", err)
	}
	return g.ID
}

func (e *env) checkout(t *testing.T, ctx context.Context, gw, currency string) *payment.Payment {
	t.Helper()
	p, err := e.m.Checkout(ctx, gw, payment.CheckoutRequest{Reference: "ORD-1", Amount: 25000, Currency: currency,
		Description: "Conformance order",
		Customer: payment.Customer{FirstName: "Test", LastName: "Buyer", Email: "buyer@example.com", Phone: "+94770000000",
			Address: &payment.Address{Line1: "1 Main St", City: "Colombo", Country: "LK"}},
		Items:      []payment.Item{{SKU: "A", Name: "Item", Quantity: 1, UnitAmount: 25000}},
		SuccessURL: "https://shop.test/done", CancelURL: "https://shop.test/cart"})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	return p
}

func (e *env) deliver(ctx context.Context, gw string, r *http.Request, body []byte) error {
	_, err := e.m.HandleWebhook(ctx, gw, r, body)
	return err
}

func (e *env) status(t *testing.T, ctx context.Context, id string) payment.Status {
	t.Helper()
	p, err := e.m.Payment(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return p.Status
}

// Run is the conformance suite.
func Run(t *testing.T, p Provider) {
	if p.Driver == nil || p.Settings == nil || p.Paid == nil {
		t.Fatal("paymenttest: a Provider needs Driver, Settings and Paid")
	}
	name := p.Driver.Name
	bg := context.Background()

	t.Run("checkout", func(t *testing.T) {
		e := p.env(t, false)
		gw := e.gateway(t, bg, name, "whsec-1")
		pay := e.checkout(t, bg, gw, p.currency())
		if pay.Status != payment.StatusPending || pay.Mode != payment.ModeTest {
			t.Fatalf("a new payment is %s in %s mode", pay.Status, pay.Mode)
		}
		if pay.Action == nil || pay.Action.Type == "" {
			t.Fatal("checkout gave no action to send the customer to")
		}
	})

	t.Run("webhook settles the payment", func(t *testing.T) {
		e := p.env(t, false)
		gw := e.gateway(t, bg, name, "whsec-1")
		pay := e.checkout(t, bg, gw, p.currency())
		r, body := p.Paid(t, pay, "whsec-1")
		if err := e.deliver(bg, gw, r, body); err != nil {
			t.Fatalf("webhook: %v", err)
		}
		if st := e.status(t, bg, pay.ID); !settled(st) {
			t.Fatalf("after the paid webhook the payment is %s", st)
		}
	})

	t.Run("forged webhook changes nothing", func(t *testing.T) {
		e := p.env(t, false)
		gw := e.gateway(t, bg, name, "whsec-1")
		pay := e.checkout(t, bg, gw, p.currency())
		r, body := p.Paid(t, pay, "forged-secret")
		err := e.deliver(bg, gw, r, body)
		if st := e.status(t, bg, pay.ID); st != payment.StatusPending {
			t.Fatalf("a forged webhook moved the payment to %s (err %v)", st, err)
		}
		if err != nil && !errors.Is(err, payment.ErrInvalidSignature) && !errors.Is(err, payment.ErrNotFound) {
			t.Logf("forged webhook answered %v", err)
		}
	})

	t.Run("duplicate webhook is applied once", func(t *testing.T) {
		e := p.env(t, false)
		gw := e.gateway(t, bg, name, "whsec-1")
		pay := e.checkout(t, bg, gw, p.currency())
		before := e.changes()
		for i := 0; i < 2; i++ {
			r, body := p.Paid(t, pay, "whsec-1")
			if err := e.deliver(bg, gw, r, body); err != nil {
				t.Fatalf("delivery %d: %v", i+1, err)
			}
		}
		if n := e.changes() - before; n != 1 {
			t.Fatalf("two deliveries of one notification changed the status %d times", n)
		}
	})

	if p.Failed != nil {
		t.Run("late failure does not undo a payment", func(t *testing.T) {
			e := p.env(t, false)
			gw := e.gateway(t, bg, name, "whsec-1")
			pay := e.checkout(t, bg, gw, p.currency())
			r, body := p.Paid(t, pay, "whsec-1")
			if err := e.deliver(bg, gw, r, body); err != nil {
				t.Fatal(err)
			}
			want := e.status(t, bg, pay.ID)
			r, body = p.Failed(t, pay, "whsec-1")
			_ = e.deliver(bg, gw, r, body)
			if st := e.status(t, bg, pay.ID); st != want {
				t.Fatalf("a late failure moved %s to %s", want, st)
			}
		})
	}

	if p.Refunds && p.Driver.Features.Refunds {
		t.Run("refund", func(t *testing.T) {
			e := p.env(t, false)
			gw := e.gateway(t, bg, name, "whsec-1")
			pay := e.checkout(t, bg, gw, p.currency())
			r, body := p.Paid(t, pay, "whsec-1")
			if err := e.deliver(bg, gw, r, body); err != nil {
				t.Fatal(err)
			}
			if e.status(t, bg, pay.ID) == payment.StatusAuthorized {
				if _, err := e.m.Capture(bg, pay.ID, 0); err != nil {
					t.Fatalf("capture: %v", err)
				}
			}
			got, err := e.m.Refund(bg, pay.ID, 0, "conformance")
			if err != nil || got.Status != payment.StatusRefunded || got.Refunded != got.Amount {
				t.Fatalf("refund: %v %+v", err, got)
			}
			if _, err := e.m.Refund(bg, pay.ID, 0, "again"); err == nil {
				t.Fatal("a refunded payment was refunded again")
			}
		})
	}

	t.Run("tenants cannot reach each other", func(t *testing.T) {
		e := p.env(t, true)
		ctxA, ctxB := privacy.WithTenantID(bg, "a"), privacy.WithTenantID(bg, "b")
		gwA := e.gateway(t, ctxA, name, "secret-a")
		gwB := e.gateway(t, ctxB, name, "secret-b")
		pay := e.checkout(t, ctxA, gwA, p.currency())
		r, body := p.Paid(t, pay, "secret-b")
		_ = e.deliver(bg, gwA, r, body) // B's signature on A's gateway
		r, body = p.Paid(t, pay, "secret-b")
		_ = e.deliver(bg, gwB, r, body) // A's payment through B's gateway
		if st := e.status(t, ctxA, pay.ID); st != payment.StatusPending {
			t.Fatalf("tenant B's notifications moved A's payment to %s", st)
		}
		if _, err := e.m.Payment(ctxB, pay.ID); !errors.Is(err, payment.ErrNotFound) {
			t.Fatalf("tenant B read A's payment: %v", err)
		}
		r, body = p.Paid(t, pay, "secret-a")
		if err := e.deliver(bg, gwA, r, body); err != nil {
			t.Fatalf("A's own webhook: %v", err)
		}
		if st := e.status(t, ctxA, pay.ID); !settled(st) {
			t.Fatalf("A's webhook left the payment %s", st)
		}
	})
}

// Sandbox runs a driver against the provider's real sandbox. Settings come
// from PAYMENT_SANDBOX_<DRIVER>_<FIELD> (PAYMENT_SANDBOX_STRIPE_SECRET_KEY,
// ...); without the required ones the test is skipped. It checks the
// credentials (Test connection) and starts a checkout of a small amount.
// Checkouts that post a form (PayHere) are submitted as a browser on
// PAYMENT_SANDBOX_<DRIVER>_ORIGIN would (default http://localhost), because
// such providers only accept the domains registered with them.
//
// A sandbox that is down (see Unreachable) skips the test, with a warning on
// the GitHub Actions run: it says nothing about the driver or the keys.
func Sandbox(t *testing.T, d *payment.Driver, currency string) {
	t.Helper()
	settings := map[string]string{}
	prefix := "PAYMENT_SANDBOX_" + strings.ToUpper(d.Name) + "_"
	for _, f := range d.Fields {
		if v := os.Getenv(prefix + strings.ToUpper(f.Name)); v != "" {
			settings[f.Name] = v
		} else if f.Required {
			t.Skipf("set %s%s to run %s against its sandbox", prefix, strings.ToUpper(f.Name), d.Label)
		}
	}
	reg := payment.NewRegistry()
	reg.Register(d)
	base := os.Getenv("PAYMENT_SANDBOX_BASE_URL")
	if base == "" {
		base = "https://example.com"
	}
	m := payment.NewManager(payment.Options{BaseURL: base, Registry: reg, Environment: "sandbox"})
	ctx := context.Background()
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "sandbox", Driver: d.Name, Enabled: true, Settings: settings}); err != nil {
		t.Fatalf("%s sandbox settings: %v", d.Label, err)
	}
	if err := m.TestGateway(ctx, "sandbox"); err != nil && !errors.Is(err, payment.ErrNotSupported) {
		skipOutage(t, d, err)
		t.Fatalf("%s sandbox refused the credentials: %v", d.Label, err)
	}
	amount := int64(1000)
	if currency == "LKR" {
		amount = 10000 // PayHere refuses less than LKR 30.00
	}
	p, err := m.Checkout(ctx, "sandbox", payment.CheckoutRequest{Reference: "SANDBOX-" + payment.NewID("t"), Amount: amount,
		Currency: currency, Description: "golaravel sandbox check",
		Customer: payment.Customer{FirstName: "Sandbox", LastName: "Buyer", Email: "sandbox@example.com", Phone: "+971500000001",
			Address: &payment.Address{Line1: "1 Test St", City: "Dubai", Country: "AE"}},
		Items:      []payment.Item{{SKU: "T", Name: "Test", Quantity: 1, UnitAmount: amount}},
		SuccessURL: base + "/done", CancelURL: base + "/cart"})
	if err != nil {
		skipOutage(t, d, err)
		t.Fatalf("%s sandbox checkout: %v", d.Label, err)
	}
	if p.Action == nil || p.Action.Type == "" {
		t.Fatalf("%s sandbox checkout gave no action: %+v", d.Label, p)
	}
	if p.Action.Type == payment.ActionPostForm {
		origin := os.Getenv(prefix + "ORIGIN")
		if origin == "" {
			origin = "http://localhost"
		}
		if err := SubmitForm(ctx, p.Action, origin); err != nil {
			skipOutage(t, d, err)
			t.Fatalf("%s sandbox refused the checkout form from %s: %v", d.Label, origin, err)
		}
	}
}

// Unreachable reports whether err means the provider is down rather than
// that it refused the request: a timeout, a refused or dropped connection,
// a gateway status (502 to 504, and Cloudflare's 520 to 524), or a page saying
// the sandbox is paused, which PayHere sends with status 403. A plain 500
// and a host name that doesn't exist are not outages: those can be the
// driver's fault.
func Unreachable(err error) bool {
	var api *payment.APIError
	if errors.As(err, &api) {
		return api.Status >= 502 && api.Status <= 504 || api.Status >= 520 && api.Status <= 524 ||
			strings.Contains(strings.ToLower(api.Body), "sandbox temporarily unavailable")
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return false
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout() || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
}

func skipOutage(t *testing.T, d *payment.Driver, err error) {
	t.Helper()
	if !Unreachable(err) {
		return
	}
	msg := fmt.Sprintf("%s's sandbox is down, so %s was not tested: %v", d.Label, d.Name, pageText(err.Error()))
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Printf("\n::warning title=Payment sandbox down::%s\n", strings.Join(strings.Fields(msg), " "))
	}
	t.Skip(msg)
}

// refusals are what hosted checkouts show, often with status 200, instead
// of the payment page (these are PayHere's).
var refusals = []string{"unauthorized payment request", "unexpected error occurred", "something went wrong", "this is a merchant's error"}

var hidden = regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>|<!--.*?-->|<[^>]*>`)

// pageText is the text a page shows, on one line.
func pageText(html string) string {
	return strings.Join(strings.Fields(hidden.ReplaceAllString(html, " ")), " ")
}

// SubmitForm posts a checkout form the way a browser on a page of origin
// ("http://localhost") does, and returns an error when the provider answers
// with an error page instead of its payment page. No payment is made.
func SubmitForm(ctx context.Context, a *payment.Action, origin string) error {
	form := url.Values{}
	for k, v := range a.Fields {
		form.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	origin = strings.TrimRight(origin, "/")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("Accept", "text/html")
	jar, _ := cookiejar.New(nil) // the payment page may follow a redirect that needs the session
	resp, err := (&http.Client{Jar: jar, Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	refused := &payment.APIError{Gateway: "checkout page", Status: resp.StatusCode, Body: string(body)}
	if Unreachable(refused) {
		return refused // before the refusals: an outage page may use the same words
	}
	page := pageText(string(body))
	for _, r := range refusals {
		if i := strings.Index(strings.ToLower(page), r); i >= 0 {
			// the provider's own reason is right before or after the marker
			return fmt.Errorf("status %d: …%s…", resp.StatusCode, strings.ToValidUTF8(page[max(i-300, 0):min(i+300, len(page))], ""))
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return refused
	}
	return nil
}

// API is a fake provider API from a route table ("POST /v1/refunds").
// Unknown routes fail the test.
func API(t testing.TB, routes map[string]func(r *http.Request, body []byte) (int, any)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			for k, v := range routes { // trailing "*" matches a path prefix
				if strings.HasSuffix(k, "*") && strings.HasPrefix(r.Method+" "+r.URL.Path, strings.TrimSuffix(k, "*")) {
					h, ok = v, true
					break
				}
			}
		}
		if !ok {
			t.Errorf("paymenttest: unexpected call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		code, out := h(r, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if out != nil {
			_ = json.NewEncoder(w).Encode(out)
		}
	})
}
