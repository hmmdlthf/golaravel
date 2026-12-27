package support

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

//go:embed widget.js
var widgetJS []byte

//go:embed widget.css
var widgetCSS []byte

// Identity is the signed-in user of the support chat.
type Identity struct{ UserKey, UserName, UserEmail, TenantID, PanelID string }

// StaffIdentity is a staff member answering handed-off tickets.
type StaffIdentity struct {
	ID, Name, Role, Panel string
	TenantID              string // "" = all tenants
}

// Options configures Mount.
type Options struct {
	User  func(c *gcontext.Context) (*Identity, error)      // required; Mount panics when nil
	Staff func(c *gcontext.Context) (*StaffIdentity, error) // nil = no staff routes
	Hub   *broadcast.Hub                                    // default broadcast.DefaultHub()

	MaxMessageLen       int     // default 4000 (runes)
	MaxRecordingBytes   int64   // default 10 << 20
	MaxRecordingSeconds float64 // default 120
	MessagesPerMinute   int     // default 20, per tenant and user key
	VoicePerMinute      int     // default 5, per tenant and user key

	// SkipBroadcast: Mount serves the routes but does not send the service's
	// events to Hub; set it on every Mount after the first for one Service.
	SkipBroadcast bool
}

const (
	maxJSONBody        = 1 << 20  // bytes of a JSON request body
	multipartAllowance = 64 << 10 // form framing and fields around a recording
	ticketChannelBase  = "private-support.ticket."
	userKey            = "support.user"
	staffKey           = "support.staff"
)

// TicketChannel returns the broadcast channel of a ticket's live updates.
func TicketChannel(ticketID string) string { return ticketChannelBase + ticketID }

// Mount registers the support chat routes under prefix:
//
//	GET /config, POST /tickets, GET /tickets, GET /tickets/{id},
//	POST /tickets/{id}/messages, /voice and /human,
//	POST /tickets/{id}/stop (stop the reply being written),
//	POST /tickets/{id}/receipt (a message arrived, or was seen),
//	GET /requests (what the user asked for and how far it is; 404 without a
//	request queue),
//	GET /events (server-sent events), GET /recordings/{id},
//	GET /widget.js and GET /widget.css (the chat widget's assets, public),
//	and, when Options.Staff is set, GET /staff/tickets, GET /staff/tickets/{id},
//	POST /staff/tickets/{id}/messages and /resolve.
//
// The routes that make the assistant answer (POST /tickets, /messages and
// /voice) answer with JSON, or, to a client that accepts text/event-stream,
// with what the assistant is doing and its reply as it is written.
//
// Each ticket's messages and state changes are broadcast on
// TicketChannel(id) through Options.Hub, unless Options.SkipBroadcast is set.
func Mount(r router.RouteRegistrar, prefix string, svc *Service, opts Options) {
	if opts.User == nil {
		panic("support: Mount needs Options.User")
	}
	if opts.Hub == nil {
		opts.Hub = broadcast.DefaultHub()
	}
	if opts.MaxMessageLen <= 0 {
		opts.MaxMessageLen = 4000
	}
	if opts.MaxRecordingBytes <= 0 {
		opts.MaxRecordingBytes = 10 << 20
	}
	if opts.MaxRecordingSeconds <= 0 {
		opts.MaxRecordingSeconds = 120
	}
	if opts.MessagesPerMinute <= 0 {
		opts.MessagesPerMinute = 20
	}
	if opts.VoicePerMinute <= 0 {
		opts.VoicePerMinute = 5
	}
	prefix = strings.TrimRight(prefix, "/")
	h := &handlers{svc: svc, opts: opts, prefix: prefix}

	if !opts.SkipBroadcast {
		svc.OnEvent(h.broadcast)
	}

	msgLimit := ratelimit.ThrottleMax(opts.MessagesPerMinute, time.Minute, func(c *gcontext.Context) string {
		return rateKey("msg", currentUser(c))
	})
	voiceLimit := ratelimit.ThrottleMax(opts.VoicePerMinute, time.Minute, func(c *gcontext.Context) string {
		return rateKey("voice", currentUser(c))
	})

	r.GET(prefix+"/widget.js", assetHandler("text/javascript; charset=utf-8", widgetJS))
	r.GET(prefix+"/widget.css", assetHandler("text/css; charset=utf-8", widgetCSS))

	r.GET(prefix+"/config", h.requireUser, h.config)
	r.POST(prefix+"/tickets", h.requireUser, msgLimit, h.live, h.createTicket)
	r.GET(prefix+"/tickets", h.requireUser, h.listTickets)
	r.GET(prefix+"/requests", h.requireUser, h.listRequests)
	r.GET(prefix+"/tickets/{id}", h.requireUser, h.showTicket)
	r.POST(prefix+"/tickets/{id}/messages", h.requireUser, msgLimit, h.live, h.postMessage)
	r.POST(prefix+"/tickets/{id}/stop", h.requireUser, h.stopReply)
	r.POST(prefix+"/tickets/{id}/voice", h.requireUser, voiceLimit, h.live, h.postVoice)
	r.POST(prefix+"/tickets/{id}/human", h.requireUser, msgLimit, h.requestHuman)
	r.POST(prefix+"/tickets/{id}/receipt", h.requireUser, h.postReceipt)
	r.GET(prefix+"/events", h.requireAny, broadcast.SSEHandlerWith(broadcast.Options{Hub: opts.Hub, AuthorizeErr: h.authorizeChannel}))
	r.GET(prefix+"/recordings/{id}", h.requireAny, h.recording)

	if opts.Staff != nil {
		r.GET(prefix+"/staff/tickets", h.requireStaff, h.staffList)
		r.GET(prefix+"/staff/tickets/{id}", h.requireStaff, h.staffShow)
		r.POST(prefix+"/staff/tickets/{id}/messages", h.requireStaff, h.staffMessage)
		r.POST(prefix+"/staff/tickets/{id}/resolve", h.requireStaff, h.staffResolve)
	}
}

// rateKey is the rate-limit bucket of a user: the same user key in two
// tenants is two users.
func rateKey(kind string, id *Identity) string {
	return "support:" + kind + ":" + id.TenantID + ":" + id.UserKey
}

type handlers struct {
	svc    *Service
	opts   Options
	prefix string
	public bool // for visitors: a ticket's JSON has nothing internal
}

// broadcast sends ticket events to the ticket's channel. ErrorEvent and
// other events are never sent to browsers.
func (h *handlers) broadcast(event any) {
	switch e := event.(type) {
	case *MessageAddedEvent:
		if e.Message == nil {
			return
		}
		id := e.Message.TicketID
		if e.Ticket != nil {
			id = e.Ticket.ID
		}
		h.opts.Hub.Broadcast(TicketChannel(id), "message", h.messageJSON(e.Message))
	case *receiptsEvent:
		h.opts.Hub.Broadcast(TicketChannel(e.TicketID), "receipts", receiptsJSON(e.Receipts))
	case *TicketEscalatedEvent:
		if e.Ticket != nil {
			h.broadcastTicket(e.Ticket)
		}
	case *ticketResolvedEvent:
		if e.Ticket != nil {
			h.broadcastTicket(e.Ticket)
		}
	case *ticketReopenedEvent:
		if e.Ticket != nil {
			h.broadcastTicket(e.Ticket)
		}
	case *ticketModeEvent:
		if e.Ticket != nil {
			h.broadcastTicket(e.Ticket)
		}
	}
}

// receiptsJSON holds the times that are set.
func receiptsJSON(r Receipts) map[string]any {
	out := map[string]any{}
	for key, at := range map[string]time.Time{
		"user_delivered_at": r.UserDeliveredAt, "user_read_at": r.UserReadAt,
		"staff_delivered_at": r.StaffDeliveredAt, "staff_read_at": r.StaffReadAt,
	} {
		if !at.IsZero() {
			out[key] = at
		}
	}
	return out
}

func (h *handlers) broadcastTicket(t *Ticket) {
	h.opts.Hub.Broadcast(TicketChannel(t.ID), "ticket", ticketState(t))
}

// ticketState is the part of a ticket the widget follows: mode and status.
func ticketState(t *Ticket) map[string]any {
	return map[string]any{"mode": t.Mode, "status": t.Status}
}

// assetHandler serves an embedded widget asset. It needs no identity.
func assetHandler(contentType string, body []byte) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		c.SetHeader("Cache-Control", "public, max-age=3600")
		c.SetHeader("X-Content-Type-Options", "nosniff")
		return c.Bytes(http.StatusOK, contentType, body)
	}
}

// --- identities ---

func (h *handlers) user(c *gcontext.Context) *Identity {
	id, err := h.opts.User(c)
	if err != nil || id == nil || id.UserKey == "" {
		return nil
	}
	return id
}

func (h *handlers) staff(c *gcontext.Context) *StaffIdentity {
	if h.opts.Staff == nil {
		return nil
	}
	s, err := h.opts.Staff(c)
	if err != nil || s == nil || s.Panel == "" {
		return nil
	}
	return s
}

func currentUser(c *gcontext.Context) *Identity {
	if v, ok := c.Get(userKey); ok {
		if id, ok := v.(*Identity); ok {
			return id
		}
	}
	return &Identity{}
}

func currentStaff(c *gcontext.Context) *StaffIdentity {
	if v, ok := c.Get(staffKey); ok {
		if s, ok := v.(*StaffIdentity); ok {
			return s
		}
	}
	return nil
}

func unauthenticated(c *gcontext.Context) error {
	c.Abort()
	return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
}

func (h *handlers) requireUser(c *gcontext.Context) error {
	id := h.user(c)
	if id == nil {
		return unauthenticated(c)
	}
	c.Set(userKey, id)
	return c.Next()
}

func (h *handlers) requireStaff(c *gcontext.Context) error {
	s := h.staff(c)
	if s == nil {
		return unauthenticated(c)
	}
	c.Set(staffKey, s)
	return c.Next()
}

// requireAny accepts a user or a staff member.
func (h *handlers) requireAny(c *gcontext.Context) error {
	id, s := h.user(c), h.staff(c)
	if id == nil && s == nil {
		return unauthenticated(c)
	}
	if id != nil {
		c.Set(userKey, id)
	}
	if s != nil {
		c.Set(staffKey, s)
	}
	return c.Next()
}

// --- access ---

func userMay(id *Identity, t *Ticket) bool {
	return id != nil && id.UserKey != "" && t.UserKey == id.UserKey && t.TenantID == id.TenantID
}

// staffMay reports whether staff may touch t: it was handed off, to their
// panel (empty counts as the default panel), and of their tenant when set.
func (h *handlers) staffMay(s *StaffIdentity, t *Ticket) bool {
	// A conversation only ever held with the AI is private to its user.
	if s == nil || (t.Mode != ModeLive && t.EscalatedAt == nil) {
		return false
	}
	target := t.TargetPanel
	if target == "" {
		target = h.svc.DefaultPanel()
	}
	return target == s.Panel && (s.TenantID == "" || t.TenantID == s.TenantID)
}

// mayAccess reports whether the identities set on the request may see t.
func (h *handlers) mayAccess(c *gcontext.Context, t *Ticket) bool {
	return userMay(currentUser(c), t) || h.staffMay(currentStaff(c), t)
}

// userTicket loads the ticket named in the path when the user may touch it.
// When it returns nil it has written the response: 404 for a ticket that is
// missing or not theirs, 500 when the store failed.
func (h *handlers) userTicket(c *gcontext.Context) *Ticket {
	return h.pathTicket(c, func(t *Ticket) bool { return userMay(currentUser(c), t) })
}

// staffTicket is userTicket for the staff member on the request.
func (h *handlers) staffTicket(c *gcontext.Context) *Ticket {
	return h.pathTicket(c, func(t *Ticket) bool { return h.staffMay(currentStaff(c), t) })
}

func (h *handlers) pathTicket(c *gcontext.Context, may func(*Ticket) bool) *Ticket {
	id := c.Param("id")
	t, err := h.svc.Store().GetTicket(c.Context(), id)
	switch {
	case errors.Is(err, ErrTicketNotFound):
		_ = respondNotFound(c)
		return nil
	case err != nil:
		// Not "not found": a passing store error must not make clients
		// give up on a ticket that exists.
		_ = h.serverError(c, id, err)
		return nil
	case !may(t):
		_ = respondNotFound(c)
		return nil
	}
	return t
}

// authorizeChannel lets the caller listen only on the channel of a ticket it
// may see. A store error other than not-found is an error, not a refusal.
func (h *handlers) authorizeChannel(c *gcontext.Context, channel string) (bool, error) {
	id, ok := strings.CutPrefix(channel, ticketChannelBase)
	if !ok || id == "" {
		return false, nil
	}
	t, err := h.svc.Store().GetTicket(c.Context(), id)
	if errors.Is(err, ErrTicketNotFound) {
		return false, nil
	}
	if err != nil {
		h.svc.reportError(id, "http", err)
		return false, err
	}
	return h.mayAccess(c, t), nil
}

// --- responses ---

func respondNotFound(c *gcontext.Context) error {
	return c.JSON(http.StatusNotFound, map[string]string{"error": "not_found"})
}

func failure(c *gcontext.Context, status int, code string) error {
	if l := liveOf(c); l != nil && l.begun {
		return l.send("error", map[string]string{"error": code})
	}
	return c.JSON(status, map[string]string{"error": code})
}

// serverError reports err to listeners as an ErrorEvent with Op "http" and
// answers 500 server_error. ticketID may be empty.
func (h *handlers) serverError(c *gcontext.Context, ticketID string, err error) error {
	h.svc.reportError(ticketID, "http", err)
	return failure(c, http.StatusInternalServerError, "server_error")
}

// messageJSON is the public form of a message: never inline audio, and an
// audio_url when it has a recording.
func (h *handlers) messageJSON(m *SupportMessage) map[string]any {
	out := map[string]any{
		"id":          m.ID,
		"ticket_id":   m.TicketID,
		"sender_type": m.SenderType,
		"sender_name": m.SenderName,
		"content":     m.Content,
		"created_at":  m.CreatedAt,
	}
	if m.SenderRole != "" {
		out["sender_role"] = m.SenderRole
	}
	if m.OriginalLanguage != "" {
		out["original_language"] = m.OriginalLanguage
	}
	if m.TranslatedEnglish != "" {
		out["translated_english"] = m.TranslatedEnglish
	}
	if m.RecordingID != "" {
		out["recording_id"] = m.RecordingID
		out["audio_url"] = h.prefix + "/recordings/" + m.RecordingID
	}
	if m.SenderType == "ai" {
		if intro, qs := ParseQuestions(m.Content); len(qs) > 0 {
			out["intro"], out["questions"] = intro, qs
		}
	}
	return out
}

// ticketJSON is the public form of a ticket, with its messages when withMessages.
func (h *handlers) ticketJSON(t *Ticket, withMessages bool) map[string]any {
	out := map[string]any{
		"id":          t.ID,
		"tenant_id":   t.TenantID,
		"panel_id":    t.PanelID,
		"user_key":    t.UserKey,
		"user_name":   t.UserName,
		"user_email":  t.UserEmail,
		"subject":     t.Subject,
		"category":    t.Category,
		"mode":        t.Mode,
		"status":      t.Status,
		"priority":    t.Priority,
		"department":  t.Department,
		"language":    t.Language,
		"created_at":  t.CreatedAt,
		"updated_at":  t.UpdatedAt,
		"resolved_at": t.ResolvedAt,
	}
	if t.TargetPanel != "" {
		out["target_panel"] = t.TargetPanel
	}
	if t.EscalatedAt != nil {
		out["escalated_at"] = t.EscalatedAt
	}
	if t.Feasibility != "" {
		out["feasibility"] = t.Feasibility
	}
	if h.svc.ReceiptsKept() {
		out["receipts"] = receiptsJSON(t.Receipts)
	}
	if h.public {
		for _, key := range []string{"tenant_id", "panel_id", "user_key", "target_panel", "priority", "department"} {
			delete(out, key)
		}
	}
	if withMessages {
		msgs := make([]map[string]any, 0, len(t.Messages))
		for i := range t.Messages {
			msgs = append(msgs, h.messageJSON(&t.Messages[i]))
		}
		out["messages"] = msgs
	}
	return out
}

// staffJSON is ticketJSON for staff: with why the ticket was handed to them,
// which is a note between staff and never sent to the user.
func (h *handlers) staffJSON(t *Ticket, withMessages bool) map[string]any {
	out := h.ticketJSON(t, withMessages)
	if t.EscalatedAt != nil {
		out["escalated_reason"] = t.EscalatedReason
	}
	return out
}

func (h *handlers) optionalMessage(m *SupportMessage) any {
	if m == nil {
		return nil
	}
	return h.messageJSON(m)
}

// reload returns the stored ticket, with messages, after a change.
func (h *handlers) reload(c *gcontext.Context, id string) (map[string]any, error) {
	t, err := h.svc.Store().GetTicket(c.Context(), id)
	if err != nil {
		return nil, err
	}
	return h.ticketJSON(t, true), nil
}

// --- request bodies ---

// bindJSON decodes a JSON body. An empty body decodes to the zero value
// when allowEmpty. It writes the error response and returns false on failure.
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
	_ = failure(c, http.StatusBadRequest, "invalid_json")
	return false
}

// checkMessage validates message text and writes the 422 when it fails.
func (h *handlers) checkMessage(c *gcontext.Context, msg string) bool {
	switch {
	case strings.TrimSpace(msg) == "":
		_ = failure(c, http.StatusUnprocessableEntity, "empty_message")
		return false
	case utf8.RuneCountInString(msg) > h.opts.MaxMessageLen:
		_ = failure(c, http.StatusUnprocessableEntity, "message_too_long")
		return false
	}
	return true
}

type messageBody struct {
	Message  string `json:"message"`
	Language string `json:"language"`
}

// --- user handlers ---

func (h *handlers) createTicket(c *gcontext.Context) error {
	var body messageBody
	if !bindJSON(c, &body, false) || !h.checkMessage(c, body.Message) {
		return nil
	}
	id := currentUser(c)
	lang := ResolveSupportLanguage(c.Request)
	if IsValidLanguage(body.Language) {
		lang = NormalizeLanguage(body.Language)
	}
	if !IsValidLanguage(lang) {
		lang = "en"
	}
	t := &Ticket{
		ID:         GenerateTicketID(),
		TenantID:   id.TenantID,
		PanelID:    id.PanelID,
		UserKey:    id.UserKey,
		UserName:   id.UserName,
		UserEmail:  id.UserEmail,
		Subject:    deriveSubject(body.Message),
		Category:   CategorySupport,
		Mode:       ModeAI,
		Status:     StatusOpen,
		Priority:   PriorityNormal,
		Department: "Customer Support",
		Language:   lang,
	}
	if err := h.svc.Store().CreateTicket(c.Context(), t); err != nil {
		return h.serverError(c, t.ID, err)
	}
	h.svc.dispatch(&TicketCreatedEvent{Ticket: t, Timestamp: time.Now()})

	_, reply, err := h.svc.SendUserMessage(c.Context(), t.ID, id.UserKey, id.UserName, body.Message, lang)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	tj, err := h.reload(c, t.ID)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	out := map[string]any{"ticket": tj, "reply": h.optionalMessage(reply)}
	if cur, err := h.svc.Store().GetTicket(c.Context(), t.ID); err == nil {
		h.addWalk(c, out, cur)
	}
	return answer(c, http.StatusCreated, out)
}

// config answers the limits a client checks before sending, and whether
// voice notes are accepted and the user's requests can be listed.
func (h *handlers) config(c *gcontext.Context) error {
	c.SetHeader("Cache-Control", "private, no-store")
	return c.JSON(http.StatusOK, map[string]any{
		"max_message_len":       h.opts.MaxMessageLen,
		"max_recording_bytes":   h.opts.MaxRecordingBytes,
		"max_recording_seconds": h.opts.MaxRecordingSeconds,
		"voice":                 h.svc.VoiceAvailable(),
		"requests":              h.svc.userRequestsHook() != nil,
	})
}

func (h *handlers) listTickets(c *gcontext.Context) error {
	id := currentUser(c)
	now := time.Now()
	list, err := h.svc.Store().ListTickets(c.Context(), TicketFilter{UserKey: id.UserKey, TenantID: id.TenantID})
	if err != nil {
		return h.serverError(c, "", err)
	}
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		// The tenant filter is strict, but an empty tenant means no filter.
		if userMay(id, t) {
			h.delivered(c, t, SideUser, now)
			out = append(out, h.ticketJSON(t, false))
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"tickets": out})
}

// delivered records that a ticket's messages reached side with a list loaded
// at now. Only a conversation handed to a person has two sides. A failure is
// reported, and never spoils the list.
func (h *handlers) delivered(c *gcontext.Context, t *Ticket, side Side, now time.Time) {
	if t.Mode != ModeLive && t.EscalatedAt == nil {
		return
	}
	if err := h.svc.MarkSeen(c.Context(), t, side, false, now); err != nil {
		h.svc.reportError(t.ID, "store", err)
	}
}

// postReceipt records that the messages up to message_id reached the user
// or, with read, that the user saw them.
func (h *handlers) postReceipt(c *gcontext.Context) error {
	t := h.userTicket(c)
	if t == nil {
		return nil
	}
	var body struct {
		MessageID string `json:"message_id"`
		Read      bool   `json:"read"`
	}
	if !bindJSON(c, &body, false) {
		return nil
	}
	for i := range t.Messages {
		if t.Messages[i].ID != body.MessageID {
			continue
		}
		if err := h.svc.MarkSeen(c.Context(), t, SideUser, body.Read, t.Messages[i].CreatedAt); err != nil {
			return h.serverError(c, t.ID, err)
		}
		return c.JSON(http.StatusOK, map[string]bool{"ok": true})
	}
	return failure(c, http.StatusUnprocessableEntity, "unknown_message")
}

func (h *handlers) showTicket(c *gcontext.Context) error {
	t := h.userTicket(c)
	if t == nil {
		return nil
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket": h.ticketJSON(t, true)})
}

func (h *handlers) postMessage(c *gcontext.Context) error {
	t := h.userTicket(c)
	if t == nil {
		return nil
	}
	var body messageBody
	if !bindJSON(c, &body, false) || !h.checkMessage(c, body.Message) {
		return nil
	}
	id := currentUser(c)
	msg, reply, err := h.svc.SendUserMessage(c.Context(), t.ID, id.UserKey, id.UserName, body.Message)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	return h.sent(c, t.ID, msg, reply)
}

// sent answers a stored user message with the message, the reply, and the
// ticket's mode and status after the turn (a reopen or a hand-off changes them).
func (h *handlers) sent(c *gcontext.Context, ticketID string, msg, reply *SupportMessage) error {
	t, err := h.svc.Store().GetTicket(c.Context(), ticketID)
	if err != nil {
		return h.serverError(c, ticketID, err)
	}
	out := map[string]any{"message": h.messageJSON(msg), "reply": h.optionalMessage(reply), "ticket": ticketState(t)}
	// The assistant handed over: the notice that says so follows its reply.
	if n := len(t.Messages); n > 0 && reply != nil && t.Messages[n-1].SenderType == "system" && t.Messages[n-1].ID != reply.ID {
		out["notice"] = h.messageJSON(&t.Messages[n-1])
	}
	h.addWalk(c, out, t)
	return answer(c, http.StatusOK, out)
}

// addWalk adds the ticket's walk to an answer when it has an active or
// paused one.
func (h *handlers) addWalk(c *gcontext.Context, out map[string]any, t *Ticket) {
	if w := h.svc.activeWalk(c.Context(), t); w != nil {
		out["walk"] = w
	}
}

func (h *handlers) postVoice(c *gcontext.Context) error {
	t := h.userTicket(c)
	if t == nil {
		return nil
	}
	limit := h.opts.MaxRecordingBytes
	c.Request.Body = http.MaxBytesReader(&c.Response, c.Request.Body, limit+multipartAllowance)
	if err := c.Request.ParseMultipartForm(limit + multipartAllowance); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return failure(c, http.StatusRequestEntityTooLarge, "recording_too_large")
		}
		return failure(c, http.StatusBadRequest, "invalid_form")
	}
	defer func() { _ = c.Request.MultipartForm.RemoveAll() }()

	file, fh, err := c.Request.FormFile("audio")
	if err != nil {
		return failure(c, http.StatusUnprocessableEntity, "missing_audio")
	}
	defer file.Close()
	if fh.Size > limit {
		return failure(c, http.StatusRequestEntityTooLarge, "recording_too_large")
	}
	mimeType := fh.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(mimeType), "audio/") {
		return failure(c, http.StatusUnprocessableEntity, "not_audio")
	}
	duration, err := strconv.ParseFloat(c.Request.FormValue("duration"), 64)
	if err != nil || math.IsNaN(duration) || duration < 0 {
		duration = 0
	}
	if duration > h.opts.MaxRecordingSeconds {
		return failure(c, http.StatusUnprocessableEntity, "recording_too_long")
	}
	audio, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	if int64(len(audio)) > limit {
		return failure(c, http.StatusRequestEntityTooLarge, "recording_too_large")
	}

	lang := c.Request.FormValue("language")
	if !IsValidLanguage(lang) {
		lang = ""
	}
	id := currentUser(c)
	msg, reply, err := h.svc.SendVoiceMessage(c.Context(), VoiceFeatureRequest{
		TicketID:        t.ID,
		AudioBytes:      audio,
		MimeType:        mimeType,
		DurationSeconds: duration,
		Language:        lang,
		UserKey:         id.UserKey,
		UserName:        id.UserName,
		UserEmail:       id.UserEmail,
		TenantID:        id.TenantID,
		PanelID:         id.PanelID,
	})
	switch {
	case errors.Is(err, ErrVoiceNotConfigured):
		noticeLang := lang
		if noticeLang == "" {
			noticeLang = ticketLang(t)
		}
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "voice_unavailable", "notice": noticeVoiceUnavailable(noticeLang)})
	case errors.Is(err, ErrEmptyTranscript):
		return failure(c, http.StatusUnprocessableEntity, "empty_transcript")
	case err != nil:
		return h.serverError(c, t.ID, err)
	}
	return h.sent(c, t.ID, msg, reply)
}

func (h *handlers) requestHuman(c *gcontext.Context) error {
	t := h.userTicket(c)
	if t == nil {
		return nil
	}
	if err := h.svc.EscalateToLive(c.Context(), t.ID, "requested by user"); err != nil {
		return h.serverError(c, t.ID, err)
	}
	tj, err := h.reload(c, t.ID)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket": tj})
}

// recording serves a recording's audio to whoever may see its ticket.
func (h *handlers) recording(c *gcontext.Context) error {
	rs, ok := h.svc.Store().(RecordingStore)
	if !ok {
		return respondNotFound(c)
	}
	ticketID, _, err := rs.GetRecording(c.Context(), c.Param("id"))
	if err != nil {
		return respondNotFound(c)
	}
	t, err := h.svc.Store().GetTicket(c.Context(), ticketID)
	if err != nil && !errors.Is(err, ErrTicketNotFound) {
		return h.serverError(c, ticketID, err)
	}
	if err != nil || !h.mayAccess(c, t) {
		return respondNotFound(c)
	}
	_, rec, audio, err := h.svc.OpenRecording(c.Context(), c.Param("id"))
	if err != nil {
		return respondNotFound(c)
	}
	// Only audio types are served as such; anything else is a download.
	ctype := rec.MimeType
	if !strings.HasPrefix(strings.ToLower(ctype), "audio/") {
		ctype = "application/octet-stream"
	}
	c.SetHeader("Content-Type", ctype)
	c.SetHeader("Cache-Control", "private, no-store")
	c.SetHeader("X-Content-Type-Options", "nosniff")
	// ServeContent answers Range requests, so browsers can seek. The audio is
	// at most MaxRecordingBytes, so it is served from memory.
	http.ServeContent(&c.Response, c.Request, "", time.Time{}, bytes.NewReader(audio))
	return nil
}

// --- staff handlers ---

func (h *handlers) staffList(c *gcontext.Context) error {
	s := currentStaff(c)
	now := time.Now()
	list, err := h.svc.Store().ListTickets(c.Context(), TicketFilter{
		TenantID:           s.TenantID,
		Mode:               ModeLive,
		TargetPanel:        s.Panel,
		IncludeEmptyTarget: s.Panel == h.svc.DefaultPanel(),
	})
	if err != nil {
		return h.serverError(c, "", err)
	}
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		if t.Mode == ModeLive && h.staffMay(s, t) {
			h.delivered(c, t, SideStaff, now)
			out = append(out, h.staffJSON(t, false))
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"tickets": out})
}

// staffShow answers one conversation, and records that staff saw it.
func (h *handlers) staffShow(c *gcontext.Context) error {
	t := h.staffTicket(c)
	if t == nil {
		return nil
	}
	if err := h.svc.MarkSeen(c.Context(), t, SideStaff, true, time.Time{}); err != nil {
		h.svc.reportError(t.ID, "store", err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket": h.staffJSON(t, true)})
}

// notLive answers 409 not_live: staff write only to tickets in live mode.
func notLive(c *gcontext.Context) error {
	return failure(c, http.StatusConflict, "not_live")
}

func (h *handlers) staffMessage(c *gcontext.Context) error {
	t := h.staffTicket(c)
	if t == nil {
		return nil
	}
	if t.Mode != ModeLive {
		return notLive(c)
	}
	var body messageBody
	if !bindJSON(c, &body, false) || !h.checkMessage(c, body.Message) {
		return nil
	}
	s := currentStaff(c)
	msg, err := h.svc.SendAgentMessage(c.Context(), t.ID, s.ID, s.Name, s.Role, body.Message)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"message": h.messageJSON(msg)})
}

func (h *handlers) staffResolve(c *gcontext.Context) error {
	t := h.staffTicket(c)
	if t == nil {
		return nil
	}
	if t.Mode != ModeLive {
		return notLive(c)
	}
	var body struct {
		Notes string `json:"notes"`
	}
	if !bindJSON(c, &body, true) {
		return nil
	}
	if utf8.RuneCountInString(body.Notes) > h.opts.MaxMessageLen {
		return failure(c, http.StatusUnprocessableEntity, "message_too_long")
	}
	if err := h.svc.ResolveTicket(c.Context(), t.ID, strings.TrimSpace(body.Notes)); err != nil {
		return h.serverError(c, t.ID, err)
	}
	now, err := h.svc.Store().GetTicket(c.Context(), t.ID)
	if err != nil {
		return h.serverError(c, t.ID, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket": h.staffJSON(now, true)})
}
