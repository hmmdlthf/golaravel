package visits

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

//go:embed visits.js
var script []byte

var scriptVersion = func() string {
	sum := sha256.Sum256(script)
	return hex.EncodeToString(sum[:6])
}()

const (
	maxBody    = 32 << 10
	maxBatch   = 50
	hitsPerIP  = 600 // reports in 10 minutes; offices share an address
	hitsWindow = 10 * time.Minute
	maxAgo     = 30 * time.Minute
	maxSeconds = 4 * 3600
)

// Routes answers under Config.Prefix:
//
//	GET  /visits/visits.js   the script
//	POST /visits             what it reports
//	GET  /visits/off, /on    stop and start recording this browser
func (r *Recorder) Routes(rt router.RouteRegistrar) {
	rt.GET(r.cfg.Prefix+"/visits.js", r.handleScript)
	rt.POST(r.cfg.Prefix, r.handleReport)
	rt.GET(r.OffPath(), r.handleOff)
	rt.GET(r.OnPath(), r.handleOn)
}

// Tag is the script element for the pages to record. It works under a
// Content-Security-Policy of script-src 'self'; connect-src 'self'.
func (r *Recorder) Tag() template.HTML {
	p := template.HTMLEscapeString(r.cfg.Prefix)
	return template.HTML(`<script src="` + p + `/visits.js?v=` + scriptVersion + `" data-to="` + p + `" defer></script>`)
}

func (r *Recorder) handleScript(c *gcontext.Context) error {
	c.SetHeader("X-Content-Type-Options", "nosniff")
	if c.Query("v") == scriptVersion {
		c.SetHeader("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.SetHeader("Cache-Control", "public, max-age=3600")
	}
	return c.Bytes(http.StatusOK, "text/javascript; charset=utf-8", script)
}

func (r *Recorder) offCookie() string { return r.cfg.Cookie + "_off" }

func (r *Recorder) handleOff(c *gcontext.Context) error {
	c.SetHeader("Cache-Control", "no-store")
	c.SetCookie(r.offCookie(), "1", 2*365*86400, "/", "", !r.cfg.Insecure, true)
	c.SetCookie(r.cfg.Cookie, "", -1, "/", "", !r.cfg.Insecure, true)
	return c.String(http.StatusOK, "%s", "Visits from this browser are no longer recorded. Open "+r.OnPath()+" to undo this.")
}

func (r *Recorder) handleOn(c *gcontext.Context) error {
	c.SetHeader("Cache-Control", "no-store")
	c.SetCookie(r.offCookie(), "", -1, "/", "", !r.cfg.Insecure, true)
	return c.String(http.StatusOK, "%s", "Visits from this browser are recorded again.")
}

var (
	idRe  = regexp.MustCompile(`^[A-Z2-7]{26}$`)
	botRe = regexp.MustCompile(`(?i)bot|crawl|spider|slurp|preview|headless|lighthouse|facebookexternalhit|^whatsapp/|monitor|curl|wget|python|http-client`)
)

// IsBot reports whether a User-Agent is a known program instead of a person,
// such as a search engine or the preview WhatsApp makes of a link. An empty one
// is a program too.
func IsBot(userAgent string) bool { return userAgent == "" || botRe.MatchString(userAgent) }

// id is the visitor of a request ("": none, or it isn't recorded).
func (r *Recorder) id(req *http.Request) string {
	if !r.allowed(req) {
		return ""
	}
	if ck, err := req.Cookie(r.cfg.Cookie); err == nil && idRe.MatchString(ck.Value) {
		return ck.Value
	}
	return ""
}

func (r *Recorder) allowed(req *http.Request) bool {
	if req.Header.Get("Sec-GPC") == "1" || req.Header.Get("DNT") == "1" {
		return false
	}
	_, err := req.Cookie(r.offCookie())
	return err != nil
}

// sameSite refuses reports other websites send.
func sameSite(req *http.Request) bool {
	if s := req.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	o := req.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, req.Host)
}

type report struct {
	Path     string `json:"p"`
	Referrer string `json:"r"`
	Query    string `json:"q"`
	Events   []struct {
		Kind    string `json:"k"`
		Name    string `json:"n"`
		Value   string `json:"v"`
		Seconds int    `json:"s"`
		Ago     int64  `json:"a"` // milliseconds
	} `json:"e"`
}

// handleReport answers 204 whether or not it recorded anything: a page never
// fails because of its statistics.
func (r *Recorder) handleReport(c *gcontext.Context) error {
	c.SetHeader("Cache-Control", "no-store")
	ua := c.Request.UserAgent()
	if !sameSite(c.Request) || !r.allowed(c.Request) || IsBot(ua) {
		return c.NoContent(http.StatusNoContent)
	}
	if res, err := ratelimit.GetStore().Hit("visits:"+c.ClientIP(), hitsPerIP, hitsWindow); err == nil && !res.Allowed {
		return c.NoContent(http.StatusTooManyRequests)
	}
	var in report
	if err := json.NewDecoder(io.LimitReader(c.Request.Body, maxBody)).Decode(&in); err != nil {
		return c.NoContent(http.StatusBadRequest)
	}
	path := r.pageName(in.Path)
	if path == "" {
		return c.NoContent(http.StatusNoContent)
	}
	now := r.cfg.Now()
	var list []Event
	opened := false
	for _, e := range in.Events[:min(len(in.Events), maxBatch)] {
		if !browserKinds[e.Kind] {
			continue
		}
		ev := Event{At: now.Add(-min(max(time.Duration(e.Ago)*time.Millisecond, 0), maxAgo)), Kind: e.Kind, Name: e.Name}
		switch e.Kind {
		case Page:
			ev.Name, opened = path, true
		case Leave:
			ev.Name, ev.Seconds = path, min(max(e.Seconds, 0), maxSeconds)
		case Field:
			if !nameRe.MatchString(e.Value) {
				continue
			}
			ev.Value = e.Value
		}
		if !nameRe.MatchString(ev.Name) {
			continue
		}
		list = append(list, ev)
	}
	ctx, id := c.Request.Context(), r.id(c.Request)
	if id == "" && !opened {
		return c.NoContent(http.StatusNoContent) // cookies are off, or it left before the first answer
	}
	if id == "" {
		id = rand.Text()
	}
	err := error(nil)
	if opened {
		v := Visitor{ID: id, FirstAt: now, Landing: path, Device: device(ua)}
		v.Source, v.Medium, v.Campaign = source(in.Query, in.Referrer, c.Request.Host)
		err = r.store.arrive(ctx, v)
	}
	if err == nil {
		err = r.store.add(ctx, id, list, true)
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("visits: not recorded", "error", err)
		}
		return c.NoContent(http.StatusNoContent)
	}
	c.SetCookie(r.cfg.Cookie, id, r.cfg.CookieDays*86400, "/", "", !r.cfg.Insecure, true)
	return c.NoContent(http.StatusNoContent)
}

func (r *Recorder) pageName(path string) string {
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	if path = strings.TrimRight(path, "/"); path == "" {
		path = "/"
	}
	if r.cfg.PageName != nil {
		path = r.cfg.PageName(path)
	}
	if !nameRe.MatchString(path) {
		return ""
	}
	return path
}

// Goal records something the visitor of a request achieved, and who it is: a
// form was accepted, an account created. Without a recorded visitor it does
// nothing. An empty who.ID leaves the visitor anonymous.
func (r *Recorder) Goal(ctx context.Context, req *http.Request, name string, who Who) error {
	id := r.id(req)
	if id == "" {
		return nil
	}
	if !nameRe.MatchString(name) {
		return fmt.Errorf("visits: goal name %q", name)
	}
	e := Event{At: r.cfg.Now(), Kind: Goal, Name: name}
	if who.ID != "" {
		who.Name = clip(who.Name, 120)
		e.Value = who.key()
		if err := r.store.name(ctx, id, who); err != nil {
			return err
		}
	}
	return r.store.add(ctx, id, []Event{e}, false)
}

func device(ua string) string {
	has := func(s string) bool { return strings.Contains(ua, s) }
	switch {
	case has("iPad"), has("Tablet"), has("Android") && !has("Mobile"):
		return "tablet"
	case has("Mobi"), has("iPhone"), has("Android"):
		return "phone"
	}
	return "computer"
}

// clickIDs are what ad networks add to an ad's link by themselves. Facebook
// adds its own to shared posts too, so that one doesn't say "ad".
var clickIDs = []struct{ param, source, medium string }{
	{"gclid", "google", "ad"}, {"gbraid", "google", "ad"}, {"wbraid", "google", "ad"},
	{"ttclid", "tiktok", "ad"}, {"msclkid", "bing", "ad"}, {"li_fat_id", "linkedin", "ad"},
	{"fbclid", "facebook", "link"},
}

// source reads where a visit came from: the link's utm_ labels, then an ad
// network's click, then the website before this one.
func source(query, referrer, host string) (src, medium, campaign string) {
	q, _ := url.ParseQuery(strings.TrimPrefix(query, "?"))
	campaign = clip(q.Get("utm_campaign"), 100)
	src = strings.ToLower(clip(q.Get("utm_source"), 60))
	medium = strings.ToLower(clip(q.Get("utm_medium"), 60))
	if src != "" {
		return src, medium, campaign
	}
	from := site(referrer, host)
	for _, c := range clickIDs {
		if q.Get(c.param) != "" {
			src = c.source
			if src == "facebook" && from == "instagram" {
				src = from
			}
			return src, firstOf(medium, c.medium), campaign
		}
	}
	if from != "" {
		return from, firstOf(medium, "link"), campaign
	}
	return Direct, medium, campaign
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

var knownSites = map[string]string{"facebook": "facebook", "fb": "facebook", "instagram": "instagram", "google": "google",
	"bing": "bing", "youtube": "youtube", "linkedin": "linkedin", "tiktok": "tiktok", "whatsapp": "whatsapp", "twitter": "x"}

// site names the website of a referrer: "facebook" for l.facebook.com, the
// host for others, "" for our own pages.
func site(referrer, host string) string {
	u, err := url.Parse(referrer)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if own, _, err := net.SplitHostPort(host); err == nil {
		host = own
	}
	if strings.EqualFold(h, host) {
		return ""
	}
	switch h {
	case "t.co", "x.com":
		return "x"
	case "lnkd.in":
		return "linkedin"
	}
	parts := strings.Split(h, ".")
	// the name before the ending: google.lk, google.com, google.co.uk
	for i := max(len(parts)-3, 0); i < len(parts)-1; i++ {
		if n := knownSites[parts[i]]; n != "" {
			return n
		}
	}
	return clip(strings.TrimPrefix(h, "www."), 100)
}

// Records reports whether a page is recorded, so the others can go without
// the script.
func (r *Recorder) Records(path string) bool { return r.pageName(path) != "" }
