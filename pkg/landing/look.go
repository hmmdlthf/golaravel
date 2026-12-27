package landing

import (
	"html/template"
	"log/slog"
	"net/http"
)

// Look shows a page to who made it, before others can see it. Its form can't
// be sent, and search engines leave it out.
func (s *Site) Look(w http.ResponseWriter, r *http.Request, p *Page) {
	s.show(w, r, http.StatusOK, p, view{Look: true})
}

const bothCSS = `*{box-sizing:border-box}body{margin:0;background:#e6e8ee;color:#1b1f27;font:16px/1.5 system-ui,sans-serif}
main{display:flex;flex-wrap:wrap;gap:28px;justify-content:center;padding:20px}h1{font-size:18px;margin:0 0 8px}
.screen{overflow:hidden;border-radius:14px;background:#fff;box-shadow:0 8px 30px rgba(20,28,50,.18)}
iframe{border:0;display:block;transform-origin:0 0}
.phone{width:390px;max-width:calc(100vw - 40px);height:780px}.phone iframe{width:100%;height:100%}
.computer{width:832px;height:780px}.computer iframe{width:1280px;height:1200px;transform:scale(.65)}
@media(max-width:899px){.wide{display:none}}`

var bothTmpl = template.Must(template.New("both").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}}</title><style>{{.CSS}}</style></head>
<body><main><section><h1>On a phone</h1><div class="screen phone"><iframe src="{{.URL}}" title="On a phone"></iframe></div></section>
<section class="wide"><h1>On a computer</h1><div class="screen computer"><iframe src="{{.URL}}" title="On a computer"></iframe></div></section></main></body></html>`))

// LookBoth shows the page at address, which Look answers on the same host, on
// a phone and a computer next to each other.
func LookBoth(w http.ResponseWriter, r *http.Request, title, address string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-src 'self'; style-src "+cssHash(bothCSS)+"; frame-ancestors 'none'; base-uri 'none'")
	if err := bothTmpl.Execute(w, map[string]any{"Title": title, "URL": address, "CSS": template.CSS(bothCSS)}); err != nil {
		slog.ErrorContext(r.Context(), "landing: look", "error", err)
	}
}
