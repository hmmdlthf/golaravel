// Package landing serves a one-page site with a form: what is on offer, what
// it costs, and "leave your number". It needs no JavaScript, sets no cookies
// and loads nothing from elsewhere.
//
//	site := landing.New(landing.Options{Key: appKey, Submit: save})
//	site.Serve(w, r, page) // GET shows it, POST takes the form
//
// The app says what is on the page; texts are plain and are escaped. Themes
// are its ready-made looks. Prompt writes what to ask an AI for a page of
// one's own, Check says whether that page may be shown, and Page.Own shows it
// with the same form.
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
	"maps"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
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

	// Theme is the look (Themes; the first when it is none of them).
	Theme string
	// Parts are what is shown under the top, in this order (Theme.Parts when
	// empty). A part without anything in it is left out; the form never is.
	Parts []string
	// About is a few words about whose page it is, Photos their pictures.
	About  Point
	Photos []Photo

	// Own is a page made elsewhere (Check), shown instead of a theme. The
	// form, the plans and the contact are still this Page's.
	Own *Own
	// Pictures are what {{picture:<name>}} in Own shows: name → address.
	Pictures map[string]string
	// WhatsApp and Start are where {{whatsapp}} and {{start}} in Own lead.
	WhatsApp, Start string
}

// Photo is a picture of a Page.
type Photo struct{ URL, Alt string }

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

//go:embed page.html
var pageHTML string

func cssHash(css string) string {
	sum := sha256.Sum256([]byte(css))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{"tel": tel}).Parse(pageHTML))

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
	// Look is a page only looked at: its form can't be sent.
	Look bool
}

// Say is one of the page's own words in its language.
func (v view) Say(english string) string { return Say(v.Lang, english) }

// Dir is the direction of the page's language.
func (v view) Dir() string { return dir(v.Lang) }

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
	v.Page, v.Accent = p, accent(p.Color)
	if p.Form != nil && !v.Sent {
		v.Token = s.token()
	}
	var buf bytes.Buffer
	var err error
	styles := "'unsafe-inline'" // of a page made elsewhere, with styles anywhere
	images := "'self' data:"
	if p.Own != nil {
		err = p.Own.render(&buf, v)
		images += origins(p)
	} else {
		css := themeOf(p.Theme).css
		v.CSS = template.CSS(css)
		styles, images = cssHash(css)+" "+cssHash(":root{--accent:"+string(v.Accent)+"}"), "'self' https: data:"
		err = pageTmpl.Execute(&buf, v)
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "landing: page", "error", err)
		http.Error(w, "Something went wrong. Please try again.", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store") // each form has a token of its own
	h.Set("X-Content-Type-Options", "nosniff")
	frames, by := "DENY", "'none'"
	if v.Look { // LookBoth shows it in frames
		frames, by = "SAMEORIGIN", "'self'"
	}
	h.Set("X-Frame-Options", frames)
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src "+images+"; style-src "+styles+"; form-action 'self'; frame-ancestors "+by+"; base-uri 'none'")
	if p.Hidden || status != http.StatusOK || v.Sent || v.Look {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

// origins are the other hosts a page's logo and pictures are on.
func origins(p *Page) string {
	out := ""
	for _, a := range append(slices.Collect(maps.Values(p.Pictures)), p.Logo) {
		if u, err := url.Parse(a); err == nil && (u.Scheme == "https" || u.Scheme == "http") && hostRe.MatchString(u.Host) {
			if o := " " + u.Scheme + "://" + u.Host; !strings.Contains(out+" ", o+" ") {
				out += o
			}
		}
	}
	return out
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?$`)

func (s *Site) submit(w http.ResponseWriter, r *http.Request, p *Page) {
	if p.Form == nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	say := func(english string) string { return Say(p.Lang, english) }
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		s.show(w, r, http.StatusBadRequest, p, view{Errors: FieldErrors{"": say("The form could not be read. Please try again.")}})
		return
	}
	values, bad := map[string]string{}, FieldErrors{}
	for _, f := range p.Form.Fields {
		v := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get(f.Name), "\r\n", "\n"))
		values[f.Name] = v
		switch {
		case v == "" && f.Required:
			bad[f.Name] = say("Please fill this in.")
		case len([]rune(v)) > cmp.Or(f.Max, 200):
			bad[f.Name] = say("That is too long.")
		case v != "" && f.Type == "email":
			if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
				bad[f.Name] = say("That is not an email address.")
			}
		case v != "" && len(f.Options) > 0:
			known := false
			for _, o := range f.Options {
				known = known || o == v
			}
			if !known {
				bad[f.Name] = say("Please choose one.")
			}
		}
	}
	if len(bad) == 0 {
		if r.PostForm.Get(trapField) != "" {
			bad[""] = say("Please check the form and send it again.")
		} else if msg := s.checkToken(r.PostForm.Get(tokenField)); msg != "" {
			bad[""] = say(msg)
		}
	}
	status := http.StatusUnprocessableEntity
	if len(bad) == 0 { // only complete forms count, so a typo uses up nothing
		res, err := ratelimit.GetStore().Hit("landing:"+s.o.ClientIP(r), s.o.PerHour, time.Hour)
		if err == nil && !res.Allowed {
			status = http.StatusTooManyRequests
			bad[""] = say("That was sent a few times already. Please call or write to us instead.")
		}
	}
	if len(bad) == 0 {
		if err := s.o.Submit(r.Context(), r, p, values); err != nil && !errors.As(err, &bad) {
			slog.ErrorContext(r.Context(), "landing: form", "error", err)
			status = http.StatusInternalServerError
			bad = FieldErrors{"": say("It couldn't be sent. Please try again, or call us.")}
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
