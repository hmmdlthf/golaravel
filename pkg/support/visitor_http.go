package support

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

// VisitorOptions configures MountVisitors. A limit of 0 is its default.
type VisitorOptions struct {
	// Site is the website a request is for, by its host for example, and who
	// pays there. nil means it has no chat, and every route answers 404. It
	// is called for each request, so keep it quick. Required.
	Site func(c *gcontext.Context) (*VisitorSite, error)

	Hub           *broadcast.Hub // default broadcast.DefaultHub()
	SkipBroadcast bool           // as in Options

	MaxMessageLen    int // characters of a message; default 1000
	VisitorPerMinute int // messages of one visitor; default 6
	VisitorPerDay    int // default 30
	AddressPerMinute int // messages from one internet address; default 12
	AddressPerDay    int // default 60
	SitePerMinute    int // messages on one website; default 30
	SitePerDay       int // default 200; VisitorSite.MessagesPerDay overrides it
	PerConversation  int // messages of the visitor in one conversation; default 30
	ContactsPerHour  int // contact details left from one internet address; default 5
}

const (
	// VisitorCookie holds the random value a visitor's conversations are
	// found by. It is set with their first message.
	VisitorCookie = "gl_visitor"

	visitorCookieAge = 30 * 24 * 3600 // seconds
	visitorName      = "Visitor"
	visitorSiteVar   = "support.visitor_site"
)

type visitorHandlers struct {
	*handlers
	o       VisitorOptions
	counter MessageCounter
}

// MountVisitors registers the chat for people who are not signed in under
// prefix, for a service made with NewVisitorService:
//
//	GET /config, POST /tickets, GET /tickets, GET /tickets/{id},
//	POST /tickets/{id}/messages, /stop and /receipt,
//	POST /contact and /tickets/{id}/contact (leave a name and a phone number
//	or email address, for a person to get back to them),
//	GET /events, GET /widget.js and GET /widget.css.
//
// They answer like those of Mount. Nobody needs to be known: a visitor's
// first message sets a cookie, and only its hash is stored. A request that
// changes something must come from a page of the same origin, so these
// routes need no CSRF token and the pages can be cached; leave them out of a
// CSRF middleware. A message over a limit gets a 429 with the error
// "rate_limited" and a Retry-After, or "chat_limit" when there is no point in
// trying again soon.
//
// The limits per address need the real client address: see
// context.SetTrustedProxies.
func MountVisitors(r router.RouteRegistrar, prefix string, svc *Service, o VisitorOptions) {
	if o.Site == nil {
		panic("support: MountVisitors needs VisitorOptions.Site")
	}
	if !svc.ForVisitors() {
		panic("support: MountVisitors needs a service made with NewVisitorService")
	}
	counter, ok := svc.Store().(MessageCounter)
	if !ok {
		panic("support: MountVisitors needs a store that is a MessageCounter")
	}
	for _, d := range []struct {
		field *int
		def   int
	}{
		{&o.MaxMessageLen, 1000}, {&o.VisitorPerMinute, 6}, {&o.VisitorPerDay, 30}, {&o.AddressPerMinute, 12},
		{&o.AddressPerDay, 60}, {&o.SitePerMinute, 30}, {&o.SitePerDay, 200}, {&o.PerConversation, 30}, {&o.ContactsPerHour, 5},
	} {
		if *d.field <= 0 {
			*d.field = d.def
		}
	}
	if o.Hub == nil {
		o.Hub = broadcast.DefaultHub()
	}
	prefix = strings.TrimRight(prefix, "/")
	h := &visitorHandlers{o: o, counter: counter}
	h.handlers = &handlers{svc: svc, prefix: prefix, public: true, opts: Options{Hub: o.Hub, MaxMessageLen: o.MaxMessageLen, User: h.identity}}
	if !o.SkipBroadcast {
		svc.OnEvent(h.broadcast)
	}

	r.GET(prefix+"/widget.js", assetHandler("text/javascript; charset=utf-8", widgetJS))
	r.GET(prefix+"/widget.css", assetHandler("text/css; charset=utf-8", widgetCSS))

	r.GET(prefix+"/config", h.onSite, h.visitorConfig)
	r.GET(prefix+"/tickets", h.onSite, h.visitorTickets)
	r.POST(prefix+"/tickets", h.onSite, h.sameOrigin, h.known, h.limit, h.live, h.createTicket)
	r.POST(prefix+"/contact", h.onSite, h.sameOrigin, h.known, h.contactLimit, h.contact)
	r.GET(prefix+"/tickets/{id}", h.onSite, h.requireUser, h.showTicket)
	r.POST(prefix+"/tickets/{id}/messages", h.onSite, h.sameOrigin, h.requireUser, h.limit, h.live, h.postMessage)
	r.POST(prefix+"/tickets/{id}/contact", h.onSite, h.sameOrigin, h.requireUser, h.contactLimit, h.contact)
	r.POST(prefix+"/tickets/{id}/stop", h.onSite, h.sameOrigin, h.requireUser, h.stopReply)
	r.POST(prefix+"/tickets/{id}/receipt", h.onSite, h.sameOrigin, h.requireUser, h.postReceipt)
	r.GET(prefix+"/events", h.onSite, h.requireUser, h.eventLimit,
		broadcast.SSEHandlerWith(broadcast.Options{Hub: o.Hub, AuthorizeErr: h.authorizeChannel}))
}

// onSite finds the website of the request and puts it where the turn looks.
func (h *visitorHandlers) onSite(c *gcontext.Context) error {
	c.SetHeader("Cache-Control", "private, no-store")
	site, err := h.o.Site(c)
	if err != nil {
		c.Abort()
		return h.serverError(c, "", err)
	}
	if site == nil || site.ID == "" {
		c.Abort()
		return respondNotFound(c)
	}
	c.Set(visitorSiteVar, site)
	c.Request = c.Request.WithContext(WithVisitorSite(c.Request.Context(), site))
	return c.Next()
}

func currentSite(c *gcontext.Context) *VisitorSite {
	v, _ := c.Get(visitorSiteVar)
	site, _ := v.(*VisitorSite)
	return site
}

// sameOrigin refuses what another website's page sends: the cookie goes along
// with it, and its owner's credits must not.
func (h *visitorHandlers) sameOrigin(c *gcontext.Context) error {
	ok := false
	if from := c.Header("Sec-Fetch-Site"); from != "" {
		ok = from == "same-origin"
	} else if u, err := url.Parse(c.Header("Origin")); err == nil {
		ok = u.Host != "" && strings.EqualFold(u.Host, c.Request.Host)
	}
	if !ok {
		c.Abort()
		return failure(c, http.StatusForbidden, "other_origin")
	}
	return c.Next()
}

// identity is the visitor of a request that has the cookie, else nil.
func (h *visitorHandlers) identity(c *gcontext.Context) (*Identity, error) {
	value, err := c.Cookie(VisitorCookie)
	if raw, bad := hex.DecodeString(value); err != nil || bad != nil || len(raw) != 16 {
		return nil, nil
	}
	return visitorIdentity(value, currentSite(c)), nil
}

func visitorIdentity(value string, site *VisitorSite) *Identity {
	sum := sha256.Sum256([]byte(value))
	return &Identity{UserKey: "visitor:" + hex.EncodeToString(sum[:16]), UserName: visitorName, TenantID: site.ID, PanelID: site.Panel}
}

// known is requireUser for the routes that begin a conversation: a visitor
// without a cookie gets one.
func (h *visitorHandlers) known(c *gcontext.Context) error {
	id := h.user(c)
	if id == nil {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			c.Abort()
			return h.serverError(c, "", err)
		}
		value := hex.EncodeToString(b)
		secure := c.Request.TLS != nil || strings.EqualFold(c.Header("X-Forwarded-Proto"), "https")
		c.SetCookie(VisitorCookie, value, visitorCookieAge, "/", "", secure, true)
		id = visitorIdentity(value, currentSite(c))
	}
	c.Set(userKey, id)
	return c.Next()
}

// addressKey is the client's internet address for the counters. A home has
// a whole /64 of IPv6 addresses, so they count as one.
func addressKey(c *gcontext.Context) string {
	ip := c.ClientIP()
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip
}

// hit counts a message against a limit and answers the 429 when it is over.
// Unlike the throttles of an app's own users, a counter that fails refuses:
// somebody pays for each message.
func (h *visitorHandlers) hit(c *gcontext.Context, code, key string, most int, window time.Duration) (bool, error) {
	res, err := ratelimit.GetStore().Hit("rl:visitor:"+key, most, window)
	if err != nil {
		c.Abort()
		return false, h.serverError(c, c.Param("id"), err)
	}
	if res.Allowed {
		return true, nil
	}
	c.SetHeader("Retry-After", strconv.Itoa(max(1, int(math.Ceil(res.RetryAfter.Seconds())))))
	c.Abort()
	return false, failure(c, http.StatusTooManyRequests, code)
}

const (
	overRate = "rate_limited" // wait a moment
	overChat = "chat_limit"   // enough for today, or for this conversation
)

// limit holds messages to the limits of the visitor, their address, the
// website and the conversation. While a person answers, only those per
// minute count: no credits are spent.
func (h *visitorHandlers) limit(c *gcontext.Context) error {
	id, site := currentUser(c), currentSite(c)
	withPerson, written := false, 0
	if c.Param("id") != "" {
		t := h.userTicket(c)
		if t == nil {
			c.Abort()
			return nil
		}
		withPerson = t.Mode == ModeLive && t.Status != StatusResolved && t.Status != StatusClosed
		for i := range t.Messages {
			if t.Messages[i].SenderType == "user" {
				written++
			}
		}
	}
	address := addressKey(c)
	for _, l := range []struct {
		key  string
		max  int
		code string
		per  time.Duration
	}{
		{"address:" + address, h.o.AddressPerMinute, overRate, time.Minute},
		{"visitor:" + site.ID + ":" + id.UserKey, h.o.VisitorPerMinute, overRate, time.Minute},
		{"site:" + site.ID, h.o.SitePerMinute, overRate, time.Minute},
		{"address-day:" + address, h.o.AddressPerDay, overChat, 24 * time.Hour},
	} {
		if l.code == overChat && withPerson {
			continue
		}
		if ok, err := h.hit(c, l.code, l.key, l.max, l.per); !ok {
			return err
		}
	}
	if withPerson {
		return c.Next()
	}
	over := written >= h.o.PerConversation
	since := time.Now().Add(-24 * time.Hour)
	siteMax := h.o.SitePerDay
	if site.MessagesPerDay > 0 {
		siteMax = site.MessagesPerDay
	}
	for _, l := range []struct {
		userKey string
		max     int
	}{{id.UserKey, h.o.VisitorPerDay}, {"", siteMax}} {
		if over {
			break
		}
		n, err := h.counter.CountUserMessages(c.Context(), site.ID, l.userKey, since)
		if err != nil {
			c.Abort()
			return h.serverError(c, c.Param("id"), err)
		}
		over = n >= l.max
	}
	if over {
		c.Abort()
		return failure(c, http.StatusTooManyRequests, overChat)
	}
	return c.Next()
}

func (h *visitorHandlers) contactLimit(c *gcontext.Context) error {
	if ok, err := h.hit(c, overRate, "contact:"+addressKey(c), h.o.ContactsPerHour, time.Hour); !ok {
		return err
	}
	return c.Next()
}

// eventLimit keeps a visitor from opening live connections without end.
func (h *visitorHandlers) eventLimit(c *gcontext.Context) error {
	if ok, err := h.hit(c, overRate, "events:"+addressKey(c), 60, time.Minute); !ok {
		return err
	}
	return c.Next()
}

func (h *visitorHandlers) visitorConfig(c *gcontext.Context) error {
	return c.JSON(http.StatusOK, map[string]any{
		"max_message_len": h.o.MaxMessageLen, "voice": false, "requests": false, "contact": true,
	})
}

// visitorTickets lists the visitor's conversations: none for somebody who
// never wrote.
func (h *visitorHandlers) visitorTickets(c *gcontext.Context) error {
	id := h.user(c)
	if id == nil {
		return c.JSON(http.StatusOK, map[string]any{"tickets": []any{}})
	}
	c.Set(userKey, id)
	return h.listTickets(c)
}

// contact takes the visitor's contact details, on their conversation or on a
// new one. It works without the assistant.
func (h *visitorHandlers) contact(c *gcontext.Context) error {
	var t *Ticket
	if c.Param("id") != "" {
		if t = h.userTicket(c); t == nil {
			return nil
		}
	}
	var body struct {
		VisitorContact
		Language string `json:"language"`
	}
	if !bindJSON(c, &body, false) {
		return nil
	}
	if utf8.RuneCountInString(body.Note) > h.o.MaxMessageLen {
		return failure(c, http.StatusUnprocessableEntity, "message_too_long")
	}
	details, err := body.VisitorContact.checked()
	if err != nil {
		return failure(c, http.StatusUnprocessableEntity, "bad_contact")
	}
	if t == nil {
		id := currentUser(c)
		lang := "en"
		if IsValidLanguage(body.Language) {
			lang = NormalizeLanguage(body.Language)
		}
		t = &Ticket{
			ID: GenerateTicketID(), TenantID: id.TenantID, PanelID: id.PanelID, UserKey: id.UserKey, UserName: id.UserName,
			Subject: deriveSubject(firstOf(details.Note, details.Name)), Category: CategorySupport, Mode: ModeAI,
			Status: StatusOpen, Priority: PriorityNormal, Department: "Customer Support", Language: lang,
		}
		if err := h.svc.Store().CreateTicket(c.Context(), t); err != nil {
			return h.serverError(c, t.ID, err)
		}
		h.svc.dispatch(&TicketCreatedEvent{Ticket: t, Timestamp: time.Now()})
	}
	if err := h.svc.LeaveContact(c.Context(), t.ID, details); err != nil {
		if errors.Is(err, ErrBadContact) {
			return failure(c, http.StatusUnprocessableEntity, "bad_contact")
		}
		return h.serverError(c, t.ID, err)
	}
	tj, err := h.reload(c, t.ID)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket": tj})
}
