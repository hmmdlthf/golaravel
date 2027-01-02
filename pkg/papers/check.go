package papers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/qrcode"
)

// qrSVG is a QR code mm wide.
func qrSVG(content string, mm float64) (string, error) {
	m, err := qrcode.Matrix(content)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	n := len(m)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" role="img" aria-label="QR code" width="%.0fmm" height="%.0fmm" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path d="`, mm, mm, n, n, n, n)
	for y, row := range m {
		for x := 0; x < len(row); x++ {
			if !row[x] {
				continue
			}
			from := x
			for x < len(row) && row[x] {
				x++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", from, y, x-from, x-from)
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func (b *Book) mac(owner, id string) string {
	m := hmac.New(sha256.New, b.o.Key)
	m.Write([]byte("papers-check\x00" + owner + "\x00" + id))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:12])
}

// CheckCode names a document on the check page. It can't be guessed.
func (b *Book) CheckCode(owner, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(owner)) + "." + id + "." + b.mac(owner, id)
}

func (b *Book) openCode(code string) (owner, id string, ok bool) {
	p := strings.Split(code, ".")
	if len(p) != 3 {
		return "", "", false
	}
	o, err := base64.RawURLEncoding.DecodeString(p[0])
	if err != nil || !hmac.Equal([]byte(p[2]), []byte(b.mac(string(o), p[1]))) {
		return "", "", false
	}
	return string(o), p[1], true
}

var checkPage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>Check a document</title>
<style>:root{color-scheme:light dark;--bg:#f4f4f5;--card:#fff;--text:#18181b;--soft:#52525b;--line:#e4e4e7}
@media(prefers-color-scheme:dark){:root{--bg:#18181b;--card:#27272a;--text:#fafafa;--soft:#a1a1aa;--line:#3f3f46}}
body{margin:0;background:var(--bg);color:var(--text);font:16px/1.5 system-ui,sans-serif}main{max-width:480px;margin:0 auto;padding:32px 16px}
.card{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:24px}h1{font-size:1.3rem;line-height:1.3;margin:0 0 12px}
.good{color:#15803d}.bad{color:#b91c1c}@media(prefers-color-scheme:dark){.good{color:#4ade80}.bad{color:#f87171}}
dl{margin:16px 0 0}dt{color:var(--soft);font-size:.9rem;margin-top:12px}dd{margin:0;overflow-wrap:anywhere}p{margin:0}</style></head>
<body><main><div class="card"><h1 class="{{if .Good}}good{{else}}bad{{end}}">{{.Head}}</h1><p>{{.About}}</p>
{{if .Rows}}<dl>{{range .Rows}}<dt>{{index . 0}}</dt><dd{{if index . 2}} translate="no"{{end}}>{{index . 1}}</dd>{{end}}</dl>{{end}}</div></main></body></html>`))

type checkView struct {
	Good        bool
	Head, About string
	Rows        [][3]string // the last one says not to translate it
}

// Check serves the page behind the QR code: who issued the document, when,
// and whether it still counts, with Document.Facts. It shows nothing else of
// the text. code reads the CheckCode from the address, and name is who an
// owner is.
func (b *Book) Check(code func(*http.Request) string, name func(ctx context.Context, owner string) (string, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, v := http.StatusOK, checkView{Head: "This document can't be found", About: "The code is wrong, or this document was not made here. Ask who gave it to you."}
		owner, id, ok := b.openCode(code(r))
		var d *Document
		var err error
		if ok {
			d, err = b.Document(r.Context(), owner, id)
			if err != nil && !errors.Is(err, ErrNotFound) {
				slog.ErrorContext(r.Context(), "papers: check", "document", id, "error", err)
				http.Error(w, "This didn't work. Please try again.", http.StatusInternalServerError)
				return
			}
		}
		if d == nil || d.Number == "" {
			status = http.StatusNotFound
		} else {
			from, err := name(r.Context(), owner)
			if err != nil {
				slog.ErrorContext(r.Context(), "papers: check", "document", id, "error", err)
				http.Error(w, "This didn't work. Please try again.", http.StatusInternalServerError)
				return
			}
			k, _ := b.Kind(d.Kind)
			v.Rows = [][3]string{{"Issued by", from, "1"}, {"Kind", k.Label}, {"Number", d.Number, "1"}, {"Date", LongDay(d.Date), "1"}}
			if d.State == Issued {
				for _, f := range d.Facts {
					v.Rows = append(v.Rows, [3]string{f.Label, f.Value, "1"})
				}
			}
			if d.Until != "" {
				v.Rows = append(v.Rows, [3]string{"Valid until", LongDay(d.Until), "1"})
			}
			switch {
			case d.State == Cancelled:
				v.Head, v.About = "This document is no longer valid", "It was cancelled by who issued it."
			case d.State != Issued:
				v.Head, v.About = "This document is being changed", "The copy you have may be out of date. Ask for the new one."
			case d.Until != "" && b.o.Now().In(b.Zone(r.Context(), owner)).Format(time.DateOnly) > d.Until:
				v.Head, v.About = "This document has run out", "It was issued here, but its last day is over."
			default:
				v.Good, v.Head, v.About = true, "This document is real", "Compare what is here with your copy."
			}
		}
		var out bytes.Buffer
		if err := checkPage.Execute(&out, v); err != nil {
			http.Error(w, "This didn't work. Please try again.", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.WriteHeader(status)
		_, _ = w.Write(out.Bytes())
	})
}
