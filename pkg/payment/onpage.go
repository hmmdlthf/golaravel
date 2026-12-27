package payment

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// OnPage shows a gateway's payment form on a page of the application.
// Drivers with Features.OnPage set Driver.OnPage.
type OnPage struct {
	// Script is the address of the gateway's script.
	Script string
	// Attr is an attribute the script tag needs, for example data-x.
	Attr string
	// Mount is a JavaScript function (el, f) that shows the form in the
	// element el. f is Action.Fields.
	Mount string
}

func onPageNotSupported(d *Driver) error {
	return fmt.Errorf("%w: %s has no form for your own page; leave OnPage out to use its page", ErrNotSupported, d.Label)
}

// action returns what a pending record waits for.
func (m *Manager) action(ctx context.Context, id string) (a *Action, driver, tenantID string, err error) {
	switch Kind(id) {
	case "method":
		pm, err := m.store.Method(ctx, id)
		if err != nil {
			return nil, "", "", err
		}
		if pm.Status == MethodPending {
			a = pm.Action
		}
		return a, pm.Driver, pm.TenantID, nil
	case "subscription":
		sub, err := m.store.Subscription(ctx, id)
		if err != nil {
			return nil, "", "", err
		}
		if sub.Status == SubPending {
			a = sub.Action
		}
		return a, sub.Driver, sub.TenantID, nil
	}
	p, err := m.store.Payment(ctx, id)
	if err != nil {
		return nil, "", "", err
	}
	if p.Status == StatusPending {
		a = p.Action
	}
	return a, p.Driver, p.TenantID, nil
}

// OnPageHTML is the gateway's payment form, to put in a page of your own: a
// div and two scripts. id is a payment, saved method or subscription that was
// started with OnPage. Pass the nonce of the page's Content-Security-Policy,
// or "" without one.
func (m *Manager) OnPageHTML(ctx context.Context, id, nonce string) (string, error) {
	form, _, err := m.onPage(ctx, id, nonce)
	return form, err
}

func (m *Manager) onPage(ctx context.Context, id, nonce string) (form, tenantID string, err error) {
	a, driver, tenantID, err := m.action(ctx, id)
	if err != nil {
		return "", "", err
	}
	if a == nil || a.Type != ActionOnPage {
		return "", "", fmt.Errorf("payment: %s has no form to show; it is settled, or wasn't started with OnPage", id)
	}
	d, ok := m.registry.Driver(driver)
	if !ok || d.OnPage == nil {
		return "", "", fmt.Errorf("%w: the driver %s has no form for your own page", ErrNotSupported, driver)
	}
	fields, err := json.Marshal(a.Fields) // escapes <, > and &
	if err != nil {
		return "", "", err
	}
	attr := ""
	if nonce != "" {
		attr = ` nonce="` + html.EscapeString(nonce) + `"`
	}
	var b strings.Builder
	el := "payment-form-" + id
	b.WriteString(`<div id="` + html.EscapeString(el) + `"></div>`)
	if d.OnPage.Script != "" {
		b.WriteString(`<script src="` + html.EscapeString(d.OnPage.Script) + `"`)
		if d.OnPage.Attr != "" {
			b.WriteString(" " + d.OnPage.Attr)
		}
		b.WriteString(attr + `></script>`)
	}
	elJSON, _ := json.Marshal(el)
	b.WriteString(`<script` + attr + `>(` + d.OnPage.Mount + `)(document.getElementById(` + string(elJSON) + `),` + string(fields) + `)</script>`)
	return b.String(), tenantID, nil
}

// writeOnPage serves a plain page with the form, for applications that send
// the customer to PayURL.
func (m *Manager) writeOnPage(ctx context.Context, w http.ResponseWriter, id string) error {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	form, tenantID, err := m.onPage(ctx, id, nonce)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	// instead of the application's policy, which can't know the gateway
	h.Set("Content-Security-Policy", "script-src 'nonce-"+nonce+"' 'strict-dynamic'; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")
	back := m.URLFor(ctx, tenantID, id+"/return", url.Values{"result": {"cancel"}})
	_, err = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Payment</title>` +
		`<style>body{font-family:system-ui,sans-serif;max-width:34rem;margin:0 auto;padding:1.5rem 1rem;color:#334155}a{color:inherit}</style></head><body>` +
		form + `<p><a href="` + html.EscapeString(back) + `">Cancel</a></p></body></html>`))
	return err
}
