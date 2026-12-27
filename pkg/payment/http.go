package payment

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"sort"
	"strings"

	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

// maxWebhookBody caps notification bodies; gateways send a few KB.
const maxWebhookBody = 1 << 20

// Handlers are the payment endpoints, for mounting them yourself.
type Handlers struct{ m *Manager }

// Handlers returns the payment endpoints.
func (m *Manager) Handlers() Handlers { return Handlers{m} }

// Pay sends the customer to the gateway: GET {prefix}/{payment}/pay.
func (h Handlers) Pay(c *gcontext.Context) error {
	id := c.Param("payment")
	ctx, err := h.m.scopeOfID(c.Context(), id)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	if k := Kind(id); k == "method" || k == "subscription" {
		var act *Action
		pending := false
		if k == "method" {
			if pm, err := h.m.store.Method(ctx, id); err == nil {
				act, pending = pm.Action, pm.Status == MethodPending
			}
		} else if sub, err := h.m.store.Subscription(ctx, id); err == nil {
			act, pending = sub.Action, sub.Status == SubPending
		}
		if act == nil || !pending {
			dest, err := h.m.handleRecordReturn(ctx, id, "", c.Request)
			if err != nil {
				return c.String(http.StatusNotFound, "Not found")
			}
			return c.Redirect(http.StatusSeeOther, dest)
		}
		return h.action(c, ctx, id, act)
	}
	p, err := h.m.Payment(ctx, id)
	if err != nil {
		return c.String(http.StatusNotFound, "Payment not found")
	}
	if p.Status != StatusPending || p.Action == nil {
		_, dest, _ := h.m.HandleReturn(ctx, p.ID, "", c.Request)
		return c.Redirect(http.StatusSeeOther, dest)
	}
	return h.action(c, ctx, p.ID, p.Action)
}

func (h Handlers) action(c *gcontext.Context, ctx context.Context, id string, a *Action) error {
	if a.Type == ActionOnPage {
		return h.m.writeOnPage(ctx, &c.Response, id)
	}
	return WriteAction(&c.Response, c.Request, a)
}

// Return is where the gateway sends the customer back:
// GET or POST {prefix}/{payment}/return?result=success|cancel|failure.
func (h Handlers) Return(c *gcontext.Context) error {
	if k := Kind(c.Param("payment")); k == "method" || k == "subscription" {
		dest, err := h.m.handleRecordReturn(c.Context(), c.Param("payment"), c.Query("result"), c.Request)
		if err != nil {
			return c.String(http.StatusNotFound, "Not found")
		}
		return c.Redirect(http.StatusSeeOther, dest)
	}
	_, dest, err := h.m.HandleReturn(c.Context(), c.Param("payment"), c.Query("result"), c.Request)
	if err != nil {
		return c.String(http.StatusNotFound, "Payment not found")
	}
	return c.Redirect(http.StatusSeeOther, dest)
}

// Webhook receives gateway notifications: POST {prefix}/webhooks/{gateway}.
func (h Handlers) Webhook(c *gcontext.Context) error {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxWebhookBody))
	if err != nil {
		return c.String(http.StatusBadRequest, "unreadable body")
	}
	_, err = h.m.HandleWebhook(c.Context(), c.Param("gateway"), c.Request, body)
	switch {
	case err == nil:
		return c.JSON(http.StatusOK, map[string]any{"received": true})
	case errors.Is(err, ErrInvalidSignature):
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "invalid signature"})
	case errors.Is(err, ErrNotFound):
		// unknown payment: a 404 lets the gateway retry if our record is
		// still being written
		return c.JSON(http.StatusNotFound, map[string]string{"error": "unknown payment"})
	default:
		h.m.log.Error("payment: webhook failed", "gateway", c.Param("gateway"), "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "webhook failed"})
	}
}

// Routes mounts the payment endpoints under the manager's prefix:
//
//	GET  /payments/{payment}/pay       send the customer to the gateway
//	GET  /payments/{payment}/return    the customer comes back
//	POST /payments/{payment}/return    (gateways that post the customer back)
//	POST /payments/webhooks/{gateway}  gateway notifications
//	GET  /payments/test-gateway        the test driver's checkout page
//	GET  /payments/payout-accounts/{account}/return   back from payout onboarding
//	GET  /payments/payout-accounts/{account}/refresh  an expired onboarding link
//
// Webhooks come from the gateway, not the browser: exempt them from CSRF,
// for example middleware.CSRF("/payments/webhooks/*").
func (m *Manager) Routes(r router.RouteRegistrar) {
	h := m.Handlers()
	r.GET(m.prefix+"/:payment/pay", h.Pay)
	r.GET(m.prefix+"/:payment/return", h.Return)
	r.POST(m.prefix+"/:payment/return", h.Return)
	r.POST(m.prefix+"/webhooks/:gateway", h.Webhook)
	r.GET(m.prefix+"/test-gateway", h.TestGateway)
	r.GET(m.prefix+"/payout-accounts/:account/return", h.PayoutOnboardingReturn)
	r.GET(m.prefix+"/payout-accounts/:account/refresh", h.PayoutOnboardingRefresh)
}

// PayoutOnboardingReturn is where a gateway sends a recipient after its
// hosted onboarding: the account's status is read again, and the recipient
// goes on to the return URL given to PayoutOnboardingLink.
//
// With no return URL (a link copied from an admin screen), it shows a short
// page saying where the account stands.
func (h Handlers) PayoutOnboardingReturn(c *gcontext.Context) error {
	dest, status, err := h.m.handleOnboardingReturn(c.Context(), c.Param("account"))
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	if dest != "" {
		return c.Redirect(http.StatusSeeOther, dest)
	}
	msg := "Thanks. We'll let you know if anything else is needed."
	switch status {
	case AccountActive:
		msg = "You're all set: payouts will reach your account."
	case AccountOnboarding, AccountRestricted:
		msg = "A few details are still missing. Open the link you were sent again to finish."
	case AccountVerifying:
		msg = "Thanks. Your details are being checked; payouts start once they are verified."
	}
	c.Response.Header().Set("Cache-Control", "no-store")
	return c.HTML(http.StatusOK, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Payout account</title>`+
		`<style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;padding:16px;color:#334155;text-align:center}</style></head>`+
		`<body><main><h1>Payout account</h1><p>`+html.EscapeString(msg)+`</p><p>You can close this page.</p></main></body></html>`)
}

// PayoutOnboardingRefresh makes a fresh onboarding link when the gateway's
// expired, and sends the recipient to it.
func (h Handlers) PayoutOnboardingRefresh(c *gcontext.Context) error {
	id := c.Param("account")
	a, err := h.m.payouts.PayoutAccount(c.Context(), id)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	ctx, err := h.m.recordScope(c.Context(), a.TenantID)
	if err != nil {
		return c.String(http.StatusNotFound, "Not found")
	}
	link, err := h.m.PayoutOnboardingLink(ctx, id, "")
	if err != nil {
		h.m.log.Error("payment: payout onboarding link failed", "account", id, "error", err)
		return c.String(http.StatusBadGateway, "The onboarding page could not be opened. Try again later.")
	}
	return c.Redirect(http.StatusSeeOther, link)
}

// TestGateway serves the test driver's pretend checkout page:
// GET {prefix}/test-gateway.
func (h Handlers) TestGateway(c *gcontext.Context) error {
	h.m.testGatewayPage(&c.Response, c.Request)
	return nil
}

// WriteAction hands the customer to the gateway: a redirect, or a page that
// posts a form to it. ActionClientSecret is answered as JSON for the
// application's own page to use.
func WriteAction(w http.ResponseWriter, r *http.Request, a *Action) error {
	switch a.Type {
	case ActionRedirect, ActionOnPage: // Handlers.Pay shows the form
		if a.URL == "" {
			break
		}
		http.Redirect(w, r, a.URL, http.StatusSeeOther)
		return nil
	case ActionPostForm:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		// the origin only: PayHere, for one, accepts a checkout only from a
		// domain it approved, and the payment's id stays out of it
		w.Header().Set("Referrer-Policy", "strict-origin")
		_, err := io.WriteString(w, AutoPostPage(a.URL, a.Fields))
		return err
	case ActionClientSecret:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, err := io.WriteString(w, `{"client_secret":"`+jsonEscape(a.ClientSecret)+`"}`)
		return err
	}
	http.Error(w, "Nothing to pay", http.StatusConflict)
	return nil
}

// AutoPostPage is a minimal page that posts fields to url straight away,
// with a button for browsers without JavaScript.
func AutoPostPage(url string, fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Redirecting to payment…</title>`)
	b.WriteString(`<style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;color:#334155}button{font:inherit;padding:.6rem 1.2rem;border-radius:.5rem;border:1px solid #cbd5e1;background:#fff;cursor:pointer}</style></head>`)
	b.WriteString(`<body onload="document.forms[0].submit()"><form method="post" action="` + html.EscapeString(url) + `">`)
	for _, k := range keys {
		b.WriteString(`<input type="hidden" name="` + html.EscapeString(k) + `" value="` + html.EscapeString(fields[k]) + `">`)
	}
	b.WriteString(`<p>Taking you to the payment page…</p><noscript><button type="submit">Continue to payment</button></noscript></form></body></html>`)
	return b.String()
}

func jsonEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "<", `<`)
	return r.Replace(s)
}
