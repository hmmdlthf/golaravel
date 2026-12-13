package requests

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

//go:embed page.js
var pageJS []byte

//go:embed page.css
var pageCSS []byte

// Options configures Mount.
type Options struct {
	Approver func(c *gcontext.Context) (*Approver, error)         // required; Mount panics when nil
	User     func(c *gcontext.Context) (*support.Identity, error) // nil = no requester pricing routes

	DecisionsPerMinute int   // default 60, per approver ID (per user on the requester routes)
	MaxWebhookBytes    int64 // default 1 << 20
}

const (
	maxJSONBody  = 64 << 10 // bytes of a JSON request body
	maxListItems = 200      // items in one list
	approverKey  = "requests.approver"
	userCtxKey   = "requests.user"
)

// Mount registers the request queue's routes under prefix. They all answer
// JSON; nothing is registered that the configuration turns off.
//
//	GET  /page.js, /page.css                       the requests page's assets (public)
//	GET  /items?view=waiting|decided|developer|price&state=   lists, 200 at most
//	GET  /items/{id}, /items/{id}/sources/{sid}/recording
//	POST /items/{id}/approve, /reject, /merge      approvers; /reject is also the developer's
//	POST /items/{id}/accept, /done, /reopen        the developer; 409 tracker_decides with a tracker
//	GET, PUT /boundaries; GET /refusals            the developer
//	GET /outbox; POST /outbox/{id}/retry           the developer
//	pricing on:
//	POST /items/{id}/quote                         the developer; 409 tracker_decides with a tracker
//	GET, POST /items/{id}/price                    a stage
//	POST /mine/{id}/accept, /decline               the requester, when Options.User is set
//	a tracker that reads webhooks:
//	POST /github/webhook                           no approver; the signature decides
func Mount(r router.RouteRegistrar, prefix string, q *Queue, opts Options) {
	if opts.Approver == nil {
		panic("requests: Mount needs Options.Approver")
	}
	if opts.DecisionsPerMinute <= 0 {
		opts.DecisionsPerMinute = 60
	}
	if opts.MaxWebhookBytes <= 0 {
		opts.MaxWebhookBytes = 1 << 20
	}
	prefix = strings.TrimRight(prefix, "/")
	h := &handlers{q: q, opts: opts, prefix: prefix}

	decide := ratelimit.ThrottleMax(opts.DecisionsPerMinute, time.Minute, func(c *gcontext.Context) string {
		return "requests:decide:" + currentApprover(c).ID
	})
	answer := ratelimit.ThrottleMax(opts.DecisionsPerMinute, time.Minute, func(c *gcontext.Context) string {
		u := currentUser(c)
		return "requests:mine:" + u.TenantID + ":" + u.UserKey
	})

	r.GET(prefix+"/page.js", assetHandler("text/javascript; charset=utf-8", pageJS))
	r.GET(prefix+"/page.css", assetHandler("text/css; charset=utf-8", pageCSS))

	r.GET(prefix+"/items", h.requireApprover, h.list)
	r.GET(prefix+"/items/{id}", h.requireApprover, h.show)
	r.GET(prefix+"/items/{id}/sources/{sid}/recording", h.requireApprover, h.recording)
	r.POST(prefix+"/items/{id}/approve", h.requireApprover, decide, h.approve)
	r.POST(prefix+"/items/{id}/reject", h.requireApprover, decide, h.reject)
	r.POST(prefix+"/items/{id}/merge", h.requireApprover, decide, h.merge)

	r.GET(prefix+"/boundaries", h.requireApprover, h.getBoundaries)
	r.PUT(prefix+"/boundaries", h.requireApprover, decide, h.putBoundaries)
	r.GET(prefix+"/refusals", h.requireApprover, h.refusals)
	r.GET(prefix+"/outbox", h.requireApprover, h.outbox)
	r.POST(prefix+"/outbox/{id}/retry", h.requireApprover, decide, h.retry)

	r.POST(prefix+"/items/{id}/accept", h.requireApprover, decide, h.developerMove((*Queue).Accept))
	r.POST(prefix+"/items/{id}/done", h.requireApprover, decide, h.developerMove((*Queue).Done))
	r.POST(prefix+"/items/{id}/reopen", h.requireApprover, decide, h.developerMove((*Queue).Reopen))

	if q.cfg.Pricing.Enabled {
		r.POST(prefix+"/items/{id}/quote", h.requireApprover, decide, h.quote)
		r.GET(prefix+"/items/{id}/price", h.requireApprover, h.price)
		r.POST(prefix+"/items/{id}/price", h.requireApprover, decide, h.decidePrice)
		if opts.User != nil {
			r.POST(prefix+"/mine/{id}/accept", h.requireUser, answer, h.answer(true))
			r.POST(prefix+"/mine/{id}/decline", h.requireUser, answer, h.answer(false))
		}
	}
	if _, ok := q.cfg.Tracker.(WebhookTracker); ok {
		r.POST(prefix+"/github/webhook", h.webhook)
	}
}

type handlers struct {
	q      *Queue
	opts   Options
	prefix string
}

// assetHandler serves an embedded page asset. It needs no identity.
func assetHandler(contentType string, body []byte) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		c.SetHeader("Cache-Control", "public, max-age=3600")
		c.SetHeader("X-Content-Type-Options", "nosniff")
		return c.Bytes(http.StatusOK, contentType, body)
	}
}

// --- identities ---

func (h *handlers) requireApprover(c *gcontext.Context) error {
	a, err := h.opts.Approver(c)
	if err != nil || a == nil || a.ID == "" {
		return unauthenticated(c)
	}
	c.Set(approverKey, a)
	return c.Next()
}

func (h *handlers) requireUser(c *gcontext.Context) error {
	u, err := h.opts.User(c)
	if err != nil || u == nil || u.UserKey == "" {
		return unauthenticated(c)
	}
	c.Set(userCtxKey, u)
	return c.Next()
}

func currentApprover(c *gcontext.Context) *Approver {
	if v, ok := c.Get(approverKey); ok {
		if a, ok := v.(*Approver); ok {
			return a
		}
	}
	return &Approver{}
}

func currentUser(c *gcontext.Context) *support.Identity {
	if v, ok := c.Get(userCtxKey); ok {
		if u, ok := v.(*support.Identity); ok {
			return u
		}
	}
	return &support.Identity{}
}

func unauthenticated(c *gcontext.Context) error {
	c.Abort()
	return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
}

// --- responses ---

func failure(c *gcontext.Context, status int, code string) error {
	return c.JSON(status, map[string]string{"error": code})
}

// fail answers a queue error. Anything it does not know is a 500 that is
// reported as an ErrorEvent and never described to the caller.
func (h *handlers) fail(c *gcontext.Context, itemID string, err error) error {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrPricingOff):
		return failure(c, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrConflict):
		return failure(c, http.StatusConflict, "conflict")
	case errors.Is(err, ErrTrackerDecides):
		return failure(c, http.StatusConflict, "tracker_decides")
	case errors.Is(err, ErrBelowFloor):
		return failure(c, http.StatusUnprocessableEntity, "below_floor")
	case errors.Is(err, ErrInvalidMove):
		return failure(c, http.StatusUnprocessableEntity, "invalid_move")
	case errors.Is(err, ErrInvalid):
		return failure(c, http.StatusUnprocessableEntity, "invalid")
	}
	return h.serverError(c, itemID, err)
}

func (h *handlers) serverError(c *gcontext.Context, itemID string, err error) error {
	h.q.emit(&ErrorEvent{ItemID: itemID, Op: "http", Err: err})
	return failure(c, http.StatusInternalServerError, "server_error")
}

func ok(c *gcontext.Context) error {
	return c.JSON(http.StatusOK, map[string]bool{"ok": true})
}

// bindJSON decodes a JSON body of at most 64 KiB. An empty body decodes to
// the zero value when allowEmpty. It writes the error response and returns
// false on failure.
func bindJSON(c *gcontext.Context, v any, allowEmpty bool) bool {
	if c.Request.Body != nil {
		c.Request.Body = http.MaxBytesReader(&c.Response, c.Request.Body, maxJSONBody)
	}
	err := c.BindJSON(v)
	if err == nil || (allowEmpty && errors.Is(err, io.EOF)) {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		_ = failure(c, http.StatusRequestEntityTooLarge, "body_too_large")
		return false
	}
	_ = failure(c, http.StatusUnprocessableEntity, "invalid_body")
	return false
}

// --- JSON forms ---

// itemJSON is the public form of an item: spelled out field by field, so a
// field added to Item later is not sent by accident.
type itemJSON struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Summary      string    `json:"summary"`
	Details      string    `json:"details"`
	Level        string    `json:"level"`
	AppName      string    `json:"app_name"`
	AppVersion   string    `json:"app_version"`
	State        State     `json:"state"`
	Stage        string    `json:"stage,omitempty"` // where a pending item waits
	RejectedBy   string    `json:"rejected_by,omitempty"`
	RejectReason string    `json:"reject_reason,omitempty"`
	MergedInto   string    `json:"merged_into,omitempty"`
	IssueNumber  int       `json:"issue_number,omitempty"`
	IssueURL     string    `json:"issue_url,omitempty"`
	Quote        *int64    `json:"quote,omitempty"`
	Currency     string    `json:"currency,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (h *handlers) itemJSON(a *Approver, i *Item) itemJSON {
	out := itemJSON{
		ID: i.ID, Kind: i.Kind, Summary: i.Summary, Details: i.Details, Level: i.Level,
		AppName: i.AppName, AppVersion: i.AppVersion, State: i.State,
		RejectedBy: i.RejectedBy, RejectReason: i.RejectReason, MergedInto: i.MergedInto,
		IssueNumber: i.IssueNumber, IssueURL: i.IssueURL, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
	}
	if i.State == StatePending {
		out.Stage = i.Stage().Name
	}
	if h.q.cfg.Pricing.Enabled {
		out.Currency = h.q.cfg.Pricing.Currency
		if a != nil && a.Developer {
			out.Quote = i.Quote // everyone else learns a price from the price route and their sources
		}
	}
	return out
}

type historyJSON struct {
	From   State     `json:"from"`
	To     State     `json:"to"`
	Stage  string    `json:"stage,omitempty"`
	By     string    `json:"by,omitempty"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

// isPriceDecision reports whether a history row is a stage's or a requester's
// answer to a price (what DecidePrice and RequesterAnswer write), as opposed
// to the developer setting a quote again.
func isPriceDecision(x *History) bool {
	if x.From != StateQuoted || x.To != StateQuoted {
		return false
	}
	return x.By == payerRequester || (x.Stage.Name != "" && x.Stage.Name != StageDeveloper)
}

// historyFor is the one place that turns an item's history rows into JSON for
// a viewer. A level sees only its own price decisions, and who acted at other
// stages and why is not told: those rows keep their states and time. The
// developer sees every row but the levels' price decisions.
func historyFor(a *Approver, rows []*History) []historyJSON {
	out := make([]historyJSON, 0, len(rows))
	for _, x := range rows {
		own := a.stageMatches(x.Stage)
		switch {
		case a.Developer && isPriceDecision(x):
			continue
		case a.Developer || own:
		case isPriceDecision(x):
			continue
		default:
			out = append(out, historyJSON{From: x.From, To: x.To, At: x.At})
			continue
		}
		out = append(out, historyJSON{From: x.From, To: x.To, Stage: x.Stage.Name, By: x.By, Reason: x.Reason, At: x.At})
	}
	return out
}

// sourceJSON is one requester as an approver may see it: never who they are.
type sourceJSON struct {
	ID           string `json:"id"`
	Original     string `json:"original,omitempty"`
	HasRecording bool   `json:"has_recording"`
	Offer        *int64 `json:"offer,omitempty"`
	Payer        string `json:"payer,omitempty"`
}

// listItemJSON is an item in a list: the item and how many requesters it has,
// the same number Open gives (sources that were not dropped).
type listItemJSON struct {
	itemJSON
	Count int `json:"count"`
}

func (h *handlers) itemsJSON(ctx context.Context, a *Approver, items []*Item) ([]listItemJSON, error) {
	out := make([]listItemJSON, 0, len(items))
	for _, i := range items {
		if len(out) == maxListItems {
			break
		}
		sources, err := h.q.cfg.Store.Sources(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, s := range sources {
			if !s.Dropped {
				n++
			}
		}
		out = append(out, listItemJSON{itemJSON: h.itemJSON(a, i), Count: n})
	}
	return out, nil
}

// --- reading ---

func (h *handlers) list(c *gcontext.Context) error {
	a := currentApprover(c)
	ctx := c.Context()
	var items []*Item
	var err error
	switch view := c.DefaultQuery("view", "waiting"); view {
	case "waiting":
		items, err = h.q.Waiting(ctx, a)
	case "decided":
		items, err = h.q.Decided(ctx, a)
	case "developer":
		var states []State
		if s := c.Query("state"); s != "" {
			st := State(s)
			if !validState(st) {
				return failure(c, http.StatusUnprocessableEntity, "invalid_state")
			}
			states = []State{st}
		}
		items, err = h.q.DeveloperItems(ctx, a, states)
	case "price":
		if !h.q.cfg.Pricing.Enabled {
			return failure(c, http.StatusUnprocessableEntity, "invalid_view")
		}
		items, err = h.q.AwaitingPrice(ctx, a)
	default:
		return failure(c, http.StatusUnprocessableEntity, "invalid_view")
	}
	if err != nil {
		return h.fail(c, "", err)
	}
	out, err := h.itemsJSON(ctx, a, items)
	if err != nil {
		return h.fail(c, "", err)
	}
	return c.JSON(http.StatusOK, map[string]any{"items": out})
}

func validState(s State) bool {
	switch s {
	case StatePending, StateWithDeveloper, StateAccepted, StateQuoted, StateAgreed, StateDone, StateRejected, StateMerged:
		return true
	}
	return false
}

func (h *handlers) show(c *gcontext.Context) error {
	a, id := currentApprover(c), c.Param("id")
	v, err := h.q.Open(c.Context(), a, id)
	if err != nil {
		return h.fail(c, id, err)
	}
	sources, err := h.sourceJSONs(c, a, v)
	if err != nil {
		return h.fail(c, id, err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"item": h.itemJSON(a, v.Item), "count": v.Count, "can_act": v.CanAct, "history": historyFor(a, v.History), "sources": sources,
	})
}

// sourceJSONs lists the sources of an opened item. The offer and payer of a
// source go only to a stage the requester's ladder includes, and only with
// pricing on.
func (h *handlers) sourceJSONs(c *gcontext.Context, a *Approver, v *ItemView) ([]sourceJSON, error) {
	var stored map[string]*Source
	if h.q.cfg.Pricing.Enabled {
		all, err := h.q.cfg.Store.Sources(c.Context(), v.Item.ID)
		if err != nil {
			return nil, err
		}
		stored = make(map[string]*Source, len(all))
		for _, s := range all {
			stored[s.ID] = s
		}
	}
	out := make([]sourceJSON, 0, len(v.Sources))
	for _, sv := range v.Sources {
		sj := sourceJSON{ID: sv.ID, Original: sv.Original, HasRecording: sv.HasRecording}
		if s := stored[sv.ID]; s != nil && onLadder(a, s) {
			sj.Offer, sj.Payer = s.Offer, s.Payer
		}
		out = append(out, sj)
	}
	return out, nil
}

// onLadder reports whether the approver stands at a stage of the source's ladder.
func onLadder(a *Approver, s *Source) bool {
	for _, st := range s.Ladder {
		if a.stageMatches(st) {
			return true
		}
	}
	return false
}

// recording serves the audio of one source of an item the approver may open,
// when their stage may hear it.
func (h *handlers) recording(c *gcontext.Context) error {
	a, id, sid := currentApprover(c), c.Param("id"), c.Param("sid")
	ctx := c.Context()
	v, err := h.q.Open(ctx, a, id)
	if err != nil {
		return h.fail(c, id, err)
	}
	visible := false
	for _, sv := range v.Sources {
		if sv.ID == sid && sv.HasRecording {
			visible = true
		}
	}
	if !visible {
		return failure(c, http.StatusNotFound, "not_found")
	}
	sources, err := h.q.cfg.Store.Sources(ctx, id)
	if err != nil {
		return h.fail(c, id, err)
	}
	var src *Source
	for _, s := range sources {
		if s.ID == sid && s.ItemID == id {
			src = s
		}
	}
	if src == nil || src.RecordingID == "" {
		return failure(c, http.StatusNotFound, "not_found")
	}
	ticketID, rec, audio, err := h.q.cfg.Support.OpenRecording(ctx, src.RecordingID)
	if err != nil || ticketID != src.TicketID {
		return failure(c, http.StatusNotFound, "not_found")
	}
	// Only audio types are served as such; anything else is a download.
	ctype := rec.MimeType
	if !strings.HasPrefix(strings.ToLower(ctype), "audio/") {
		ctype = "application/octet-stream"
	}
	c.SetHeader("Content-Type", ctype)
	c.SetHeader("Cache-Control", "private, no-store")
	c.SetHeader("X-Content-Type-Options", "nosniff")
	// ServeContent answers Range requests, so browsers can seek.
	http.ServeContent(&c.Response, c.Request, "", time.Time{}, bytes.NewReader(audio))
	return nil
}

// --- deciding ---

func (h *handlers) approve(c *gcontext.Context) error {
	id := c.Param("id")
	var body struct{}
	if !bindJSON(c, &body, true) {
		return nil
	}
	if err := h.q.Approve(c.Context(), currentApprover(c), id); err != nil {
		return h.fail(c, id, err)
	}
	return ok(c)
}

// reject is the stage's reject for an item waiting at their stage, and the
// developer's reject for anything else the developer may open.
func (h *handlers) reject(c *gcontext.Context) error {
	a, id := currentApprover(c), c.Param("id")
	var body struct {
		Reason string `json:"reason"`
	}
	if !bindJSON(c, &body, true) {
		return nil
	}
	if strings.TrimSpace(body.Reason) == "" {
		return failure(c, http.StatusUnprocessableEntity, "reason_required")
	}
	ctx := c.Context()
	v, openErr := h.q.Open(ctx, a, id)
	if openErr != nil && !errors.Is(openErr, ErrNotFound) {
		return h.fail(c, id, openErr)
	}
	var err error
	if openErr == nil && a.Developer && !v.CanAct && developerMayOpen(v.Item, v.History) {
		err = h.q.DeveloperReject(ctx, a, id, body.Reason)
	} else {
		err = h.q.Reject(ctx, a, id, body.Reason)
	}
	if err != nil {
		return h.fail(c, id, err)
	}
	return ok(c)
}

func (h *handlers) merge(c *gcontext.Context) error {
	id := c.Param("id")
	var body struct {
		Into string `json:"into"`
	}
	if !bindJSON(c, &body, false) {
		return nil
	}
	if strings.TrimSpace(body.Into) == "" {
		return failure(c, http.StatusUnprocessableEntity, "invalid")
	}
	if err := h.q.Merge(c.Context(), currentApprover(c), id, body.Into); err != nil {
		return h.fail(c, id, err)
	}
	return ok(c)
}

// developerMove is the handler of one of the developer's three plain moves.
func (h *handlers) developerMove(move func(*Queue, context.Context, *Approver, string) error) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		id := c.Param("id")
		var body struct{}
		if !bindJSON(c, &body, true) {
			return nil
		}
		if err := move(h.q, c.Context(), currentApprover(c), id); err != nil {
			return h.fail(c, id, err)
		}
		return ok(c)
	}
}

// --- the developer's settings and outbox ---

type boundariesJSON struct {
	Allowed []string `json:"allowed"`
	Refused []string `json:"refused"`
	Notes   string   `json:"notes"`
}

func boundariesBody(b *Boundaries) boundariesJSON {
	out := boundariesJSON{Allowed: []string{}, Refused: []string{}}
	if b != nil {
		out.Notes = b.Notes
		out.Allowed = append(out.Allowed, b.Allowed...)
		out.Refused = append(out.Refused, b.Refused...)
	}
	return out
}

func (h *handlers) getBoundaries(c *gcontext.Context) error {
	b, err := h.q.GetBoundaries(c.Context(), currentApprover(c))
	if err != nil {
		return h.fail(c, "", err)
	}
	return c.JSON(http.StatusOK, map[string]any{"boundaries": boundariesBody(b)})
}

func (h *handlers) putBoundaries(c *gcontext.Context) error {
	a := currentApprover(c)
	if !a.Developer {
		return failure(c, http.StatusNotFound, "not_found")
	}
	var body boundariesJSON
	if !bindJSON(c, &body, false) {
		return nil
	}
	if err := h.q.SetBoundaries(c.Context(), a, &Boundaries{Allowed: body.Allowed, Refused: body.Refused, Notes: body.Notes}); err != nil {
		return h.fail(c, "", err)
	}
	b, err := h.q.GetBoundaries(c.Context(), a)
	if err != nil {
		return h.fail(c, "", err)
	}
	return c.JSON(http.StatusOK, map[string]any{"boundaries": boundariesBody(b)})
}

func (h *handlers) refusals(c *gcontext.Context) error {
	list, err := h.q.Refusals(c.Context(), currentApprover(c), maxListItems, 0)
	if err != nil {
		return h.fail(c, "", err)
	}
	out := make([]map[string]any, 0, len(list))
	for _, r := range list {
		out = append(out, map[string]any{
			"summary": r.Summary, "reason": r.Reason, "tenant_id": r.TenantID, "created_at": r.CreatedAt,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{"refusals": out})
}

func (h *handlers) outbox(c *gcontext.Context) error {
	jobs, err := h.q.Parked(c.Context(), currentApprover(c))
	if err != nil {
		return h.fail(c, "", err)
	}
	out := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		if len(out) == maxListItems {
			break
		}
		out = append(out, map[string]any{
			"id": j.ID, "item_id": j.ItemID, "kind": j.Kind, "tries": j.Tries, "last_error": j.LastError, "run_at": j.RunAt,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{"jobs": out})
}

func (h *handlers) retry(c *gcontext.Context) error {
	if err := h.q.RetryParked(c.Context(), currentApprover(c), c.Param("id")); err != nil {
		return h.fail(c, "", err)
	}
	return ok(c)
}

// --- pricing ---

func (h *handlers) quote(c *gcontext.Context) error {
	id := c.Param("id")
	var body struct {
		Amount int64 `json:"amount"`
		Free   bool  `json:"free"`
	}
	if !bindJSON(c, &body, false) {
		return nil
	}
	if err := h.q.SetQuote(c.Context(), currentApprover(c), id, body.Amount, body.Free); err != nil {
		return h.fail(c, id, err)
	}
	return ok(c)
}

// price tells a stage the price that reaches it.
func (h *handlers) price(c *gcontext.Context) error {
	id := c.Param("id")
	above, err := h.q.PriceFor(c.Context(), currentApprover(c), id)
	if err != nil {
		return h.fail(c, id, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"price": above, "currency": h.q.cfg.Pricing.Currency})
}

func (h *handlers) decidePrice(c *gcontext.Context) error {
	id := c.Param("id")
	var body struct {
		Choice string `json:"choice"`
		Amount int64  `json:"amount"`
	}
	if !bindJSON(c, &body, false) {
		return nil
	}
	if err := h.q.DecidePrice(c.Context(), currentApprover(c), id, body.Choice, body.Amount); err != nil {
		return h.fail(c, id, err)
	}
	return ok(c)
}

func (h *handlers) answer(accept bool) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		id := c.Param("id")
		var body struct{}
		if !bindJSON(c, &body, true) {
			return nil
		}
		if err := h.q.RequesterAnswer(c.Context(), currentUser(c), id, accept); err != nil {
			return h.fail(c, id, err)
		}
		return ok(c)
	}
}

// --- the tracker's webhook ---

// webhook syncs the issue a signed call is about. Only the tracker's
// signature authenticates it. The body is read once, under a cap, and is
// never logged or echoed.
func (h *handlers) webhook(c *gcontext.Context) error {
	wt, isWebhook := h.q.cfg.Tracker.(WebhookTracker)
	if !isWebhook {
		return failure(c, http.StatusNotFound, "not_found")
	}
	if c.Request.Body == nil {
		c.Request.Body = http.NoBody
	}
	body, err := io.ReadAll(http.MaxBytesReader(&c.Response, c.Request.Body, h.opts.MaxWebhookBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return failure(c, http.StatusRequestEntityTooLarge, "body_too_large")
		}
		return failure(c, http.StatusUnprocessableEntity, "invalid_body")
	}
	issue, relevant, err := wt.Webhook(c.Request.Header, body)
	switch {
	case errors.Is(err, ErrBadSignature):
		return failure(c, http.StatusUnauthorized, "bad_signature")
	case err != nil:
		// A signed call the tracker cannot read: nothing to retry.
		h.q.emit(&ErrorEvent{Op: "http", Err: err})
		return c.JSON(http.StatusAccepted, map[string]bool{"ok": true})
	}
	if relevant {
		// A failed sync is not the tracker's to retry; the scheduled sync is the fallback.
		if err := h.q.SyncIssue(c.Context(), issue); err != nil {
			h.q.emit(&ErrorEvent{Op: "http", Err: err})
		}
	}
	return c.JSON(http.StatusAccepted, map[string]bool{"ok": true})
}
