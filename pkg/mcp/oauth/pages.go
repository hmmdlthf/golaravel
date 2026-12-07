package oauth

import (
	"crypto/subtle"
	"html/template"
	"net/http"
	"regexp"
	"strings"
)

// ConsentView is what the consent page shows and must post back.
type ConsentView struct {
	Brand        Brand
	ClientName   string // the AI app, as it registered (not verified)
	RedirectHost string // where the app receives the code, e.g. "claude.ai"
	Identity     Identity
	Scopes       []string
	CanChange    bool   // write access is asked for
	Disabled     string // why the connector is off for this user ("" = on)
	// Areas are offered as checkboxes named "area" (value Area.Key), all
	// ticked; Notice is shown above them.
	Areas  []Area
	Notice string
	Error  string
	// The form posts to Action with fields CSRFField=CSRFToken and
	// decision=allow|deny.
	Action    string
	CSRFField string
	CSRFToken string
}

const (
	csrfField  = "csrf_token"
	csrfCookie = "mcp_oauth_csrf"
)

func secureHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// setCSRF issues a double-submit token: the same random value in a
// SameSite=Lax cookie and in the form. A cross-site page cannot read the
// cookie nor make the browser send it with a POST.
func setCSRF(w http.ResponseWriter, r *http.Request, path string) string {
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 32 {
		return c.Value
	}
	tok := randomString("", 24)
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: tok, Path: path, HttpOnly: true, Secure: isHTTPS(r),
		SameSite: http.SameSiteLaxMode, MaxAge: 3600})
	return tok
}

func checkCSRF(r *http.Request) bool {
	c, err := r.Cookie(csrfCookie)
	form := r.PostFormValue(csrfField)
	return err == nil && len(c.Value) >= 32 && subtle.ConstantTimeCompare([]byte(c.Value), []byte(form)) == 1
}

func clearCSRF(w http.ResponseWriter, r *http.Request, path string) {
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: "", Path: path, HttpOnly: true, Secure: isHTTPS(r),
		SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func (s *Server) renderConsent(w http.ResponseWriter, r *http.Request, v ConsentView) {
	secureHeaders(w)
	if s.o.Consent != nil {
		s.o.Consent(w, r, v)
		return
	}
	RenderPage(w, http.StatusOK, v.Brand, "Connect "+v.ClientName, consentBody, v)
}

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	secureHeaders(w)
	RenderPage(w, status, s.brand(r), "Cannot connect", errorBody, msg)
}

var reHex = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

func safeColor(c, def string) string {
	if c = strings.TrimSpace(c); reHex.MatchString(c) {
		return c
	}
	return def
}

func safeImage(u string) string {
	u = strings.TrimSpace(u)
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || (strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//")) {
		return u
	}
	return ""
}

type page struct {
	Brand         Brand
	Title         string
	Primary, Logo string
	Initial       string
	Body          template.HTML
}

// RenderPage renders body (a template executed with data) inside the
// branded card the built-in pages use, so a custom SignIn can look the same.
func RenderPage(w http.ResponseWriter, status int, b Brand, title string, body *template.Template, data any) {
	var sb strings.Builder
	if err := body.Execute(&sb, data); err != nil {
		http.Error(w, "page error", http.StatusInternalServerError)
		return
	}
	p := page{Brand: b, Title: title, Primary: safeColor(b.PrimaryColor, "#111827"),
		Logo: safeImage(firstNonEmpty(b.LogoURL, b.IconURL)), Body: template.HTML(sb.String())}
	for _, r := range strings.TrimSpace(b.Name) {
		p.Initial = strings.ToUpper(string(r))
		break
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = layout.Execute(w, p)
}

var layout = template.Must(template.New("layout").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}} · {{.Brand.Name}}</title>
<style>
:root{--primary:{{.Primary}};color-scheme:light dark}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f8fafc;color:#0f172a;font:15px/1.5 system-ui,-apple-system,sans-serif;padding:16px;box-sizing:border-box}
.card{width:min(440px,100%);background:#fff;border:1px solid #e2e8f0;border-top:4px solid var(--primary);border-radius:16px;padding:28px;box-sizing:border-box}
.brand{display:flex;align-items:center;gap:12px;margin-bottom:18px}.brand img{max-height:44px;max-width:180px;object-fit:contain}
.mark{width:44px;height:44px;border-radius:12px;background:var(--primary);color:#fff;display:grid;place-items:center;font-weight:700}
h1{margin:0 0 8px;font-size:1.3rem}p{margin:0 0 14px;color:#475569}ul{margin:0 0 14px;padding-left:20px;color:#334155}
.err{background:#fef2f2;color:#b91c1c;border:1px solid #fecaca;padding:10px 12px;border-radius:10px;margin-bottom:14px}
label{display:block;font-size:.85rem;font-weight:600;margin:10px 0 4px}
input[type=email],input[type=password],input[type=text]{width:100%;box-sizing:border-box;padding:10px 12px;border:1px solid #cbd5e1;border-radius:10px;font:inherit}
.actions{display:flex;gap:10px;margin-top:20px}button{flex:1;padding:11px 16px;border-radius:10px;border:none;font:600 .95rem system-ui,sans-serif;cursor:pointer}
.primary{background:var(--primary);color:#fff}.secondary{background:#f1f5f9;color:#0f172a}.muted{font-size:.8rem;color:#94a3b8;text-align:center;margin:16px 0 0}
@media (prefers-color-scheme:dark){body{background:#0b1220;color:#e2e8f0}.card{background:#111827;border-color:#1f2937}p,ul{color:#cbd5e1}.secondary{background:#1f2937;color:#e2e8f0}input{background:#0b1220;color:#e2e8f0;border-color:#334155}}
</style></head><body><main class="card">
<div class="brand">{{if .Logo}}<img src="{{.Logo}}" alt="{{.Brand.Name}}">{{else}}<span class="mark" aria-hidden="true">{{.Initial}}</span>{{end}}<strong>{{.Brand.Name}}</strong></div>
{{.Body}}
{{if .Brand.PoweredBy}}<p class="muted">Powered by {{.Brand.PoweredBy}}</p>{{end}}
</main></body></html>`))

var consentBody = template.Must(template.New("consent").Parse(`<h1>Connect {{.ClientName}}?</h1>
{{if .Error}}<div class="err" role="alert">{{.Error}}</div>{{end}}
{{if .Disabled}}<div class="err" role="alert">{{.Disabled}}</div>{{end}}
<p><strong>{{.ClientName}}</strong> wants to use {{.Brand.Name}} as <strong>{{if .Identity.Name}}{{.Identity.Name}}{{else}}{{.Identity.Email}}{{end}}</strong>. {{if .Areas}}It will work only in the areas you tick, with your own access{{if .CanChange}}, and may change things where it says so (it may ask you first for risky ones){{end}}:{{else}}It will be able to:{{end}}</p>
{{if .Notice}}<p>{{.Notice}}</p>{{end}}
{{if .Areas}}<fieldset style="border:1px solid #e2e8f0;border-radius:10px;padding:8px 12px;margin:0 0 14px"><legend style="font-size:.85rem;font-weight:600;padding:0 4px">Where it may work</legend>
{{range .Areas}}<label style="display:flex;gap:8px;align-items:center;margin:6px 0;font-weight:400"><input type="checkbox" name="area" value="{{.Key}}" checked form="consent-form"> {{.Label}}{{if .Change}} <span style="color:#64748b;font-size:.8rem">(see and change)</span>{{end}}</label>{{end}}
</fieldset>{{else}}<ul><li>see what you can see in {{.Brand.Name}}</li>{{if .CanChange}}<li>make changes you are allowed to make (it may ask you first for risky ones)</li>{{end}}</ul>{{end}}
<p>It receives access at <strong>{{.RedirectHost}}</strong>. You can disconnect it at any time in your profile.</p>
<form method="post" action="{{.Action}}" id="consent-form">
<input type="hidden" name="{{.CSRFField}}" value="{{.CSRFToken}}">
<div class="actions"><button type="submit" name="decision" value="deny" class="secondary">Cancel</button>
{{if not .Disabled}}<button type="submit" name="decision" value="allow" class="primary">Allow</button>{{end}}</div>
</form>`))

var errorBody = template.Must(template.New("error").Parse(`<h1>Cannot connect</h1><div class="err" role="alert">{{.}}</div>`))
