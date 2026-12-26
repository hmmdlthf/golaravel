// Package landing serves a one-page site with a form: what is on offer, what
// it costs, and "leave your number". It needs no JavaScript, sets no cookies
// and loads nothing from elsewhere.
//
//	site := landing.New(landing.Options{Key: appKey, Submit: save})
//	site.Serve(w, r, page) // GET shows it, POST takes the form
//
// The app says what is on the page; texts are plain and are escaped.
package landing

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
)

// Page is what is shown.
type Page struct {
	// Lang is the language of the texts ("en" when empty).
	Lang string
	// Name is whose page it is, Logo its picture (optional) and Color its
	// colour (#rrggbb).
	Name, Logo, Color string
	// Title is for the browser and shared links (Headline when empty).
	Title          string
	Headline, Text string
	// Photo is shown next to the headline, and with shared links when it is
	// a full address. Optional.
	Photo, PhotoAlt string
	// Price is a line under the text ("From Rs. 2,900 a month").
	Price   string
	Buttons []Button
	Points  []Point
	Plans   []Plan
	Terms   string // under the plans
	// Questions are answered under the plans.
	Questions []Point
	Form      *Form
	Contact   Contact
	// Address is the full address of the page, for shared links.
	Address string
	// Hidden asks search engines to leave the page out.
	Hidden bool
}

// Button is a link that stands out.
type Button struct {
	Label, URL string
	Primary    bool
}

// Point is a short heading with a sentence.
type Point struct{ Title, Text string }

// Plan is something to buy.
type Plan struct {
	Name, Price, Period, Text string
	Features                  []string
	Featured                  bool
}

// Contact is how to reach who the page is of.
type Contact struct{ Name, Phone, Email, Address string }

// Form asks visitors to leave their details.
type Form struct {
	Title, Text string
	Fields      []Field
	Button      string // "Send" when empty
	// Privacy says what happens with the details (required).
	Privacy string
	// PrivacyURL is where more about it is. Optional.
	PrivacyURL string
	// Thanks is shown when it was sent.
	Thanks string
}

// Field of a Form.
type Field struct {
	Name, Label string
	// Type is "text" (default), "tel", "email" or "textarea".
	Type string
	// Autocomplete is the browser's word for it, such as "tel".
	Autocomplete string
	Required     bool
	Options      []string // a list to choose from
	Max          int      // letters (default 200)
}

// FieldErrors are what is wrong with the values, by field. "" is about the
// form as a whole.
type FieldErrors map[string]string

func (e FieldErrors) Error() string {
	for f, m := range e {
		return "landing: " + f + ": " + m
	}
	return "landing: invalid"
}

// Options configure a Site. Key and Submit are required.
type Options struct {
	// Key signs the forms.
	Key string
	// Submit takes a form that is filled in right. FieldErrors go back to
	// the visitor.
	Submit func(ctx context.Context, r *http.Request, p *Page, values map[string]string) error
	// PerHour is how many forms one address may send in an hour (default 5).
	PerHour int
	// ClientIP is the visitor's address (r.RemoteAddr when nil).
	ClientIP func(r *http.Request) string
	// Now is the clock.
	Now func() time.Time
}

// Site serves pages.
type Site struct{ o Options }

// New checks the options, and panics without Key or Submit.
func New(o Options) *Site {
	if o.Key == "" || o.Submit == nil {
		panic("landing: Key and Submit are required")
	}
	if o.PerHour <= 0 {
		o.PerHour = 5
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ClientIP == nil {
		o.ClientIP = func(r *http.Request) string {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				return r.RemoteAddr
			}
			return host
		}
	}
	return &Site{o}
}

const (
	tokenField = "form_token"
	// trapField is hidden, so only a program fills it in.
	trapField = "website"
	minAge    = 2 * time.Second
	maxAge    = 12 * time.Hour
	maxForm   = 64 << 10
)

//go:embed page.css
var css string

//go:embed page.html
var html string

var cssHash = func() string {
	sum := sha256.Sum256([]byte(css))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{"tel": tel}).Parse(html))

var telClean = regexp.MustCompile(`[^0-9+]`)

func tel(s string) template.URL { return template.URL("tel:" + telClean.ReplaceAllString(s, "")) }

type view struct {
	*Page
	CSS    template.CSS
	Accent template.CSS
	Token  string
	Values map[string]string
	Errors FieldErrors
	Sent   bool
}

func (v view) ShareTitle() string { return cmp.Or(v.Title, v.Headline) }

func (v view) SharePhoto() string {
	if strings.HasPrefix(v.Photo, "https://") || strings.HasPrefix(v.Photo, "http://") {
		return v.Photo
	}
	return ""
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// accent is the page's colour, dark enough for white text on it.
func accent(c string) template.CSS {
	if !colorRe.MatchString(c) {
		return "#1f4fd8"
	}
	n, _ := strconv.ParseUint(c[1:], 16, 32)
	r, g, b := float64(n>>16), float64(n>>8&255), float64(n&255)
	for (0.299*r + 0.587*g + 0.114*b) > 115 {
		r, g, b = r*0.92, g*0.92, b*0.92
	}
	return template.CSS("#" + hex.EncodeToString([]byte{byte(r), byte(g), byte(b)}))
}

func (s *Site) sign(ts string) string {
	m := hmac.New(sha256.New, []byte("landing:"+s.o.Key))
	m.Write([]byte(ts))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

func (s *Site) token() string {
	ts := strconv.FormatInt(s.o.Now().Unix(), 10)
	return ts + "." + s.sign(ts)
}

// checkToken says what is wrong with the token of a form ("": nothing).
func (s *Site) checkToken(t string) string {
	const old = "The page was open for a long time. Please send it again."
	ts, sig, _ := strings.Cut(t, ".")
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || !hmac.Equal([]byte(sig), []byte(s.sign(ts))) {
		return old
	}
	switch age := s.o.Now().Sub(time.Unix(n, 0)); {
	case age < minAge:
		return "That was quick. Please look at it once more and send it again."
	case age > maxAge:
		return old
	}
	return ""
}

// Serve shows the page, or takes its form. It answers GET, HEAD and POST.
func (s *Site) Serve(w http.ResponseWriter, r *http.Request, p *Page) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.show(w, r, http.StatusOK, p, view{Sent: p.Form != nil && r.URL.Query().Get("sent") == "1"})
	case http.MethodPost:
		s.submit(w, r, p)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Site) show(w http.ResponseWriter, r *http.Request, status int, p *Page, v view) {
	v.Page, v.CSS, v.Accent = p, template.CSS(css), accent(p.Color)
	if p.Form != nil && !v.Sent {
		v.Token = s.token()
	}
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, v); err != nil {
		slog.ErrorContext(r.Context(), "landing: page", "error", err)
		http.Error(w, "Something went wrong. Please try again.", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store") // each form has a token of its own
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' https: data:; style-src "+cssHash+" "+accentHash(v.Accent)+"; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	if p.Hidden || status != http.StatusOK || v.Sent {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

// accentHash lets the page's one own style through.
func accentHash(c template.CSS) string {
	sum := sha256.Sum256([]byte(":root{--accent:" + string(c) + "}"))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func (s *Site) submit(w http.ResponseWriter, r *http.Request, p *Page) {
	if p.Form == nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		s.show(w, r, http.StatusBadRequest, p, view{Errors: FieldErrors{"": "The form could not be read. Please try again."}})
		return
	}
	values, bad := map[string]string{}, FieldErrors{}
	for _, f := range p.Form.Fields {
		v := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get(f.Name), "\r\n", "\n"))
		values[f.Name] = v
		switch {
		case v == "" && f.Required:
			bad[f.Name] = "Please fill this in."
		case len([]rune(v)) > cmp.Or(f.Max, 200):
			bad[f.Name] = "That is too long."
		case v != "" && f.Type == "email":
			if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
				bad[f.Name] = "That is not an email address."
			}
		case v != "" && len(f.Options) > 0:
			known := false
			for _, o := range f.Options {
				known = known || o == v
			}
			if !known {
				bad[f.Name] = "Please choose one."
			}
		}
	}
	if len(bad) == 0 {
		if r.PostForm.Get(trapField) != "" {
			bad[""] = "Please check the form and send it again."
		} else if msg := s.checkToken(r.PostForm.Get(tokenField)); msg != "" {
			bad[""] = msg
		}
	}
	status := http.StatusUnprocessableEntity
	if len(bad) == 0 { // only complete forms count, so a typo uses up nothing
		res, err := ratelimit.GetStore().Hit("landing:"+s.o.ClientIP(r), s.o.PerHour, time.Hour)
		if err == nil && !res.Allowed {
			status = http.StatusTooManyRequests
			bad[""] = "That was sent a few times already. Please call or write to us instead."
		}
	}
	if len(bad) == 0 {
		if err := s.o.Submit(r.Context(), r, p, values); err != nil && !errors.As(err, &bad) {
			slog.ErrorContext(r.Context(), "landing: form", "error", err)
			status = http.StatusInternalServerError
			bad = FieldErrors{"": "It couldn't be sent. Please try again, or call us."}
		}
	}
	if len(bad) > 0 {
		s.show(w, r, status, p, view{Values: values, Errors: bad})
		return
	}
	// a reload doesn't send it again
	to := url.URL{Path: r.URL.Path, RawQuery: "sent=1", Fragment: "form"}
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}
