package guide

import (
	_ "embed"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

//go:embed assets/guide.js
var guideJS []byte

//go:embed assets/guide.css
var guideCSS []byte

// Options configures Mount.
type Options struct {
	User             func(c *gcontext.Context) (*support.Identity, error) // required; Mount panics when nil
	PlansPerMinute   int                                                  // default 12, per tenant and user key
	ActionsPerMinute int                                                  // default 120; mode and end share it
}

const (
	maxBody     = 256 << 10 // bytes of a JSON request body
	userCtxKey  = "guide.user"
	maxReported = 50 // actions in one request
)

// Mount registers the guide routes under prefix:
//
//	GET  /walk                 the caller's walk, the switch and the overlay texts
//	POST /walks/{id}/plan      body Page; answers the Plan
//	POST /walks/{id}/actions   body {"actions":[...]}; 204
//	POST /walks/{id}/mode      body {"mode":"do"}; answers the walk
//	POST /walks/{id}/end       body {"state":"stopped"}; 204
//	GET  /guide.js, GET /guide.css  the overlay's assets, public
//
// The POST routes sit behind the same CSRF middleware as the chat routes;
// the overlay sends the token the way the chat widget does. Errors are
// {"error": "<code>"}; every walk that is not the caller's, is unknown, or
// is switched off answers the same 404 not_found, and so does every
// /walks/{id} route but end for a walk that has ended. End on the caller's
// own ended walk answers 204 (422 bad_state for a state not in the list).
// A 500 is handed to the guide's OnEvent listener as a support.ErrorEvent
// with Op "http".
func Mount(r router.RouteRegistrar, prefix string, g *Guide, opts Options) {
	if opts.User == nil {
		panic("guide: Mount needs Options.User")
	}
	if opts.PlansPerMinute <= 0 {
		opts.PlansPerMinute = 12
	}
	if opts.ActionsPerMinute <= 0 {
		opts.ActionsPerMinute = 120
	}
	prefix = strings.TrimRight(prefix, "/")
	h := &handlers{g: g, opts: opts}

	planLimit := limit("plan", opts.PlansPerMinute)
	actionLimit := limit("actions", opts.ActionsPerMinute)

	r.GET(prefix+"/guide.js", assetHandler("text/javascript; charset=utf-8", guideJS))
	r.GET(prefix+"/guide.css", assetHandler("text/css; charset=utf-8", guideCSS))

	r.GET(prefix+"/walk", h.requireUser, h.showWalk)
	r.POST(prefix+"/walks/{id}/plan", h.requireUser, planLimit, h.plan)
	r.POST(prefix+"/walks/{id}/actions", h.requireUser, actionLimit, h.actions)
	r.POST(prefix+"/walks/{id}/mode", h.requireUser, actionLimit, h.mode)
	r.POST(prefix+"/walks/{id}/end", h.requireUser, actionLimit, h.end)
}

type handlers struct {
	g    *Guide
	opts Options
}

// assetHandler serves an embedded asset. It needs no identity.
func assetHandler(contentType string, body []byte) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		c.SetHeader("Cache-Control", "public, max-age=3600")
		c.SetHeader("X-Content-Type-Options", "nosniff")
		return c.Bytes(http.StatusOK, contentType, body)
	}
}

// --- identity and limits ---

func failure(c *gcontext.Context, status int, code string) error {
	return c.JSON(status, map[string]string{"error": code})
}

func notFound(c *gcontext.Context) error { return failure(c, http.StatusNotFound, "not_found") }

func (h *handlers) requireUser(c *gcontext.Context) error {
	id, err := h.opts.User(c)
	if err != nil || id == nil || id.UserKey == "" {
		c.Abort()
		return failure(c, http.StatusUnauthorized, "unauthenticated")
	}
	c.Set(userCtxKey, id)
	return c.Next()
}

func identity(c *gcontext.Context) *support.Identity {
	if v, ok := c.Get(userCtxKey); ok {
		if id, ok := v.(*support.Identity); ok {
			return id
		}
	}
	return &support.Identity{}
}

// limit allows n requests a minute per tenant and user key. The kind keeps
// the plan and the action buckets apart. A broken counter lets the request
// through, as the chat's limiter does.
func limit(kind string, n int) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		id := identity(c)
		key := fmt.Sprintf("guide:%s:%d:%s:%s", kind, n, id.TenantID, id.UserKey)
		res, err := ratelimit.Hit(key, n, time.Minute)
		if err != nil || res.Allowed {
			return c.Next()
		}
		secs := int(math.Ceil(res.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		c.SetHeader("Retry-After", strconv.Itoa(secs))
		c.Abort()
		return failure(c, http.StatusTooManyRequests, "rate_limited")
	}
}

// --- bodies and errors ---

// bindJSON decodes a JSON body of at most 256 KiB. It writes the error
// answer and returns false on failure. Unknown fields are ignored.
func bindJSON(c *gcontext.Context, v any) bool {
	if c.Request.Body != nil {
		c.Request.Body = http.MaxBytesReader(&c.Response, c.Request.Body, maxBody)
	}
	err := c.BindJSON(v)
	if err == nil {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		_ = failure(c, http.StatusRequestEntityTooLarge, "too_large")
		return false
	}
	_ = failure(c, http.StatusBadRequest, "bad_request")
	return false
}

// fail answers the status of an error from the guide. Nothing of the error
// text reaches the body.
func fail(c *gcontext.Context, err error) error {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrDisabled):
		return notFound(c)
	case errors.Is(err, ErrBadPage):
		return failure(c, http.StatusUnprocessableEntity, "bad_page")
	case errors.Is(err, ErrBadMode):
		return failure(c, http.StatusUnprocessableEntity, "bad_mode")
	case errors.Is(err, ErrBadState):
		return failure(c, http.StatusUnprocessableEntity, "bad_state")
	case errors.Is(err, ErrUnavailable):
		return failure(c, http.StatusServiceUnavailable, "unavailable")
	}
	return failure(c, http.StatusInternalServerError, "server_error")
}

// isServerError reports whether fail answers err with 500.
func isServerError(err error) bool {
	for _, known := range []error{ErrNotFound, ErrDisabled, ErrBadPage, ErrBadMode, ErrBadState, ErrUnavailable} {
		if errors.Is(err, known) {
			return false
		}
	}
	return true
}

// fail is fail that first hands an error answered with 500 to the guide's
// listener as a support.ErrorEvent with Op "http", so it can be logged.
func (h *handlers) fail(c *gcontext.Context, err error) error {
	if isServerError(err) {
		h.g.emit(support.ErrorEvent{Op: "http", Err: err})
	}
	return fail(c, err)
}

func (h *handlers) viewer(c *gcontext.Context) Viewer {
	return Viewer{Identity: identity(c)}
}

// --- answers ---

// walkJSON is a walk as the overlay sees it: the chat's view plus what a
// paused walk waits for. It holds no ticket, user or tenant.
type walkJSON struct {
	support.GuideWalk
	Need []string `json:"need"`
}

func (h *handlers) walkJSON(w *Walk) walkJSON {
	need := append([]string{}, w.Need...)
	return walkJSON{GuideWalk: *h.g.toSupport(w), Need: need}
}

func switchName(s Switch) string {
	switch s {
	case GuideOnly:
		return "guide"
	case Off:
		return "off"
	}
	return "all"
}

// callersTicket returns the caller's most recent open ticket, or the one
// named by ?ticket= when it is the caller's and open. nil when there is none.
func (h *handlers) callersTicket(c *gcontext.Context) (*support.Ticket, error) {
	id := identity(c)
	list, err := h.g.cfg.Support.Store().ListTickets(c.Context(), support.TicketFilter{UserKey: id.UserKey, TenantID: id.TenantID})
	if err != nil {
		return nil, err
	}
	want := c.Request.URL.Query().Get("ticket")
	for _, t := range list { // most recently updated first
		if !ownedBy(id, t) || (want != "" && t.ID != want) {
			continue
		}
		return t, nil
	}
	return nil, nil
}

func (h *handlers) showWalk(c *gcontext.Context) error {
	t, err := h.callersTicket(c)
	if err != nil {
		return h.fail(c, err)
	}
	v := Viewer{Ticket: t, Identity: identity(c)}
	lang := support.ResolveSupportLanguage(c.Request)
	if t != nil {
		lang = ticketLanguage(t)
	}
	sw := h.g.switchFor(c.Context(), v)
	out := map[string]any{"switch": switchName(sw), "walk": nil, "labels": Labels(lang), "lang": lang}
	if t != nil && sw != Off {
		w, err := h.g.Walk(c.Context(), v)
		if err != nil {
			return h.fail(c, err)
		}
		if w != nil {
			out["walk"] = h.walkJSON(w)
		}
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handlers) plan(c *gcontext.Context) error {
	var page Page
	if !bindJSON(c, &page) {
		return nil
	}
	p, err := h.g.Plan(c.Context(), h.viewer(c), c.Param("id"), page)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(http.StatusOK, p)
}

type actionJSON struct {
	Kind    string `json:"kind"`
	Control string `json:"control"`
	Do      string `json:"do"`
	By      string `json:"by"`
	Detail  string `json:"detail"`
}

func (h *handlers) actions(c *gcontext.Context) error {
	var body struct {
		Actions []actionJSON `json:"actions"`
	}
	if !bindJSON(c, &body) {
		return nil
	}
	if len(body.Actions) > maxReported {
		return failure(c, http.StatusUnprocessableEntity, "too_many")
	}
	list := make([]Action, len(body.Actions))
	for i, a := range body.Actions {
		list[i] = Action{Kind: a.Kind, Control: a.Control, Do: a.Do, By: a.By, Detail: a.Detail}
	}
	if err := h.g.Report(c.Context(), h.viewer(c), c.Param("id"), list); err != nil {
		return h.fail(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (h *handlers) mode(c *gcontext.Context) error {
	var body struct {
		Mode string `json:"mode"`
	}
	if !bindJSON(c, &body) {
		return nil
	}
	w, err := h.g.SetMode(c.Context(), h.viewer(c), c.Param("id"), body.Mode)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(http.StatusOK, h.walkJSON(w))
}

func (h *handlers) end(c *gcontext.Context) error {
	var body struct {
		State string `json:"state"`
	}
	if !bindJSON(c, &body) {
		return nil
	}
	if err := h.g.End(c.Context(), h.viewer(c), c.Param("id"), body.State); err != nil {
		return h.fail(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
