package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
)

// Defaults for Options.
const (
	DefaultMaxRequestBytes int64 = 8 << 20
	DefaultToolTimeout           = 30 * time.Second
	DefaultConfirmTimeout        = 5 * time.Minute
)

// SupportedProtocolVersions lists the MCP revisions the server speaks,
// newest first.
var SupportedProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// Options configures a Server. Only Authenticate is required.
type Options struct {
	// Authenticate returns the caller for a request (from its bearer token).
	// An error answers 401 with a WWW-Authenticate challenge.
	Authenticate func(r *http.Request) (*Caller, error)
	// Authorize decides whether c may see and call t (t.Ability is the
	// usual input). nil allows every tool the caller's scopes allow.
	Authorize func(ctx context.Context, c *Caller, t *Tool) bool
	// Refusal says why Authorize refused t for c, so the AI app can tell the
	// user what to change ("AI change is off for themes on your role").
	// nil or "" keeps the default "you do not have permission to use <tool>".
	Refusal func(ctx context.Context, c *Caller, t *Tool) string
	// Enabled is checked on every request: an error (e.g. "the AI connector
	// is not in your plan") hides all tools and is returned by every call.
	Enabled func(ctx context.Context, c *Caller) error
	// Info presents the server (name, title, icons, instructions) to c.
	Info func(r *http.Request, c *Caller) ServerInfo
	// Audit receives every tools/call after it ends.
	Audit func(ctx context.Context, c *Caller, rec CallRecord)

	// ToolTimeout bounds one tool handler (default 30s). Waiting for the
	// user's confirmation does not count.
	ToolTimeout time.Duration
	// ConfirmTimeout bounds waiting for a confirmation in chat or an
	// approval in the panel (default 5 minutes).
	ConfirmTimeout time.Duration
	// Confirm sets how tools that change data are confirmed.
	Confirm ConfirmPolicy
	// Approvals keeps ConfirmInPanel approvals (default: in memory).
	Approvals ApprovalStore
	// ApprovalURL is the panel page where the user approves a; required
	// for ConfirmInPanel.
	ApprovalURL func(r *http.Request, c *Caller, a *Approval) string
	// ApprovalTTL is how long an approval waits and then stays usable
	// (default 10 minutes).
	ApprovalTTL time.Duration

	// Sessions keeps Mcp-Session-Id sessions (default: in memory). Use
	// RedisSessions when the app runs on several instances.
	Sessions   SessionStore
	SessionTTL time.Duration // idle lifetime, default 24h

	// MaxRequestBytes caps a (decompressed) request body; default 8 MiB.
	MaxRequestBytes int64
	// ResourceMetadataURL is sent in the 401 challenge (RFC 9728). Default:
	// <origin>/.well-known/oauth-protected-resource<request path>.
	ResourceMetadataURL func(r *http.Request) string
	// Logger gets one line per JSON-RPC request; nil uses slog.Default().
	Logger *slog.Logger
}

// Server is an MCP server over Streamable HTTP. Create it with NewServer,
// add tools with Register and mount it with Mount (or use it as an
// http.Handler).
type Server struct {
	opts Options

	mu        sync.RWMutex
	tools     map[string]*Tool
	toolOrder []string
	resources map[string]*Resource
	resOrder  []string

	inflight sync.Map // session\x1frequest id -> context.CancelFunc
}

// NewServer returns a server with no tools.
func NewServer(opts Options) *Server {
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = DefaultToolTimeout
	}
	if opts.ConfirmTimeout <= 0 {
		opts.ConfirmTimeout = DefaultConfirmTimeout
	}
	if opts.ApprovalTTL <= 0 {
		opts.ApprovalTTL = DefaultApprovalTTL
	}
	if opts.Approvals == nil {
		opts.Approvals = NewMemoryApprovals()
	}
	if opts.Sessions == nil {
		opts.Sessions = NewMemorySessions()
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = DefaultSessionTTL
	}
	if opts.MaxRequestBytes <= 0 {
		opts.MaxRequestBytes = DefaultMaxRequestBytes
	}
	return &Server{opts: opts, tools: map[string]*Tool{}, resources: map[string]*Resource{}}
}

// Register adds the providers' tools and resources. It panics on a tool
// without a name or handler, or a name registered twice: those are
// programming errors.
func (s *Server) Register(providers ...Provider) *Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range providers {
		for _, t := range p.MCPTools() {
			t := t
			if t.Name == "" || t.Handle == nil {
				panic("mcp: tool needs a Name and a Handle")
			}
			if _, dup := s.tools[t.Name]; dup {
				panic("mcp: tool registered twice: " + t.Name)
			}
			s.tools[t.Name] = &t
			s.toolOrder = append(s.toolOrder, t.Name)
		}
		for _, r := range p.MCPResources() {
			r := r
			if r.URI == "" || r.Read == nil {
				panic("mcp: resource needs a URI and a Read")
			}
			if _, dup := s.resources[r.URI]; dup {
				panic("mcp: resource registered twice: " + r.URI)
			}
			s.resources[r.URI] = &r
			s.resOrder = append(s.resOrder, r.URI)
		}
	}
	return s
}

// Tool returns a registered tool.
func (s *Server) Tool(name string) (*Tool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.tools[name]
	return t, ok
}

// Approvals is the server's approval store, for the panel's approval page.
func (s *Server) Approvals() ApprovalStore { return s.opts.Approvals }

func (s *Server) logger() *slog.Logger {
	if s.opts.Logger != nil {
		return s.opts.Logger
	}
	return slog.Default()
}

// ---- JSON-RPC ----

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("mcp: %d %s", e.Code, e.Message) }

// JSON-RPC and MCP error codes.
const (
	CodeParseError      = -32700
	CodeInvalidRequest  = -32600
	CodeMethodNotFound  = -32601
	CodeInvalidParams   = -32602
	CodeInternalError   = -32603
	CodeUnauthorized    = -32001
	CodeResourceMissing = -32002
)

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

func rawID(id json.RawMessage) any {
	if len(id) == 0 {
		return nil
	}
	return id
}

// idKey is the id as a map key: a string's value, or a number's text.
func idKey(id json.RawMessage) string {
	var s string
	if json.Unmarshal(id, &s) == nil {
		return s
	}
	return string(id)
}

func errResponse(code int, msg string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", Error: &RPCError{Code: code, Message: msg}}
}

// ---- HTTP ----

// ServeHTTP implements the Streamable HTTP transport: POST carries
// JSON-RPC messages, DELETE ends a session, GET answers 405 (no
// server-initiated stream).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodPost, http.MethodGet, http.MethodDelete:
	default:
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, errResponse(CodeInvalidRequest, "method not allowed"))
		return
	}

	caller, err := s.authenticate(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", resource_metadata=%q`, s.resourceMetadataURL(r)))
		writeJSON(w, http.StatusUnauthorized, errResponse(CodeUnauthorized, "unauthorized: "+err.Error()))
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, errResponse(CodeInvalidRequest, "this server sends no stream on GET; POST JSON-RPC messages"))
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersion(v) {
		writeJSON(w, http.StatusBadRequest, errResponse(CodeInvalidRequest, "unsupported MCP-Protocol-Version "+v+"; supported: "+strings.Join(SupportedProtocolVersions, ", ")))
		return
	}

	ctx := r.Context()
	var sess *Session
	if id := r.Header.Get("Mcp-Session-Id"); id != "" {
		sess, err = s.opts.Sessions.Get(ctx, id)
		if err != nil {
			s.logger().Error("mcp: session store", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, errResponse(CodeInternalError, "session store unavailable; try again"))
			return
		}
		// A session belongs to the caller that opened it.
		if sess == nil || sess.CallerKey != caller.Key() {
			writeJSON(w, http.StatusNotFound, errResponse(CodeInvalidRequest, "session not found; initialize again"))
			return
		}
		_ = s.opts.Sessions.Touch(ctx, sess.ID, s.opts.SessionTTL)
	}
	if r.Method == http.MethodDelete {
		if sess == nil {
			writeJSON(w, http.StatusBadRequest, errResponse(CodeInvalidRequest, "Mcp-Session-Id required"))
			return
		}
		_ = s.opts.Sessions.Delete(ctx, sess.ID)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	body, status, err := readBody(r, s.opts.MaxRequestBytes)
	if err != nil {
		s.logger().Warn("mcp: unreadable request", "error", err, "content_encoding", r.Header.Get("Content-Encoding"),
			"content_length", r.ContentLength, "user", caller.UserID(), "tenant", caller.TenantID)
		code := CodeParseError
		if status == http.StatusRequestEntityTooLarge || status == http.StatusUnsupportedMediaType {
			code = CodeInvalidRequest
		}
		writeJSON(w, status, errResponse(code, err.Error()))
		return
	}

	x := &exchange{srv: s, w: w, r: r, caller: caller, session: sess}
	trimmed := trimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// JSON-RPC batch (MCP 2025-03-26). Batched calls cannot stream, so
		// they cannot ask the user anything.
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil || len(batch) == 0 {
			writeJSON(w, http.StatusBadRequest, errResponse(CodeParseError, "invalid JSON-RPC batch"))
			return
		}
		var out []rpcResponse
		for _, raw := range batch {
			if res := s.handleRaw(x, raw); res != nil {
				out = append(out, *res)
			}
		}
		if len(out) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}

	x.canStream = acceptsSSE(r)
	res := s.handleRaw(x, trimmed)
	if res == nil {
		// Notifications and the client's replies: 202, no body.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	x.finish(*res)
}

func (s *Server) authenticate(r *http.Request) (*Caller, error) {
	if s.opts.Authenticate == nil {
		return nil, errors.New("no authenticator configured")
	}
	c, err := s.opts.Authenticate(r)
	if err == nil && c == nil {
		err = errors.New("no caller")
	}
	return c, err
}

func (s *Server) resourceMetadataURL(r *http.Request) string {
	if s.opts.ResourceMetadataURL != nil {
		return s.opts.ResourceMetadataURL(r)
	}
	return RequestOrigin(r) + "/.well-known/oauth-protected-resource" + strings.TrimSuffix(r.URL.Path, "/")
}

// handleRaw answers one JSON-RPC message; nil means no response (a
// notification, or the client's reply to a server request).
func (s *Server) handleRaw(x *exchange, raw json.RawMessage) *rpcResponse {
	var msg rpcMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		// Answer with the id when one can be read, so the client does not
		// wait forever for this request.
		var idOnly struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(raw, &idOnly)
		res := errResponse(CodeParseError, "invalid JSON-RPC message: "+err.Error())
		res.ID = rawID(idOnly.ID)
		return &res
	}
	hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
	if msg.Method == "" {
		if hasID && (len(msg.Result) > 0 || len(msg.Error) > 0) {
			s.deliverReply(x, msg.ID, raw)
			return nil
		}
		res := errResponse(CodeInvalidRequest, "missing method")
		res.ID = rawID(msg.ID)
		return &res
	}
	if !hasID {
		s.notification(x, msg)
		return nil
	}

	start := time.Now()
	res, tool, outcome := s.dispatch(x, msg)
	res.JSONRPC = "2.0"
	res.ID = rawID(msg.ID)

	attrs := []any{"method", msg.Method, "ms", time.Since(start).Milliseconds(), "bytes", len(raw),
		"user", x.caller.UserID(), "tenant", x.caller.TenantID, "client", x.caller.ClientName}
	if tool != "" {
		attrs = append(attrs, "tool", tool, "outcome", string(outcome))
	}
	if x.session != nil {
		attrs = append(attrs, "session", x.session.ID)
	}
	switch {
	case res.Error != nil:
		s.logger().Warn("mcp: request failed", append(attrs, "code", res.Error.Code, "error", res.Error.Message)...)
	case outcome != "" && outcome != OutcomeOK:
		s.logger().Info("mcp: tool call not ok", attrs...)
	default:
		s.logger().Info("mcp: request", attrs...)
	}
	return &res
}

func (s *Server) deliverReply(x *exchange, id json.RawMessage, raw json.RawMessage) {
	if x.session == nil {
		s.logger().Warn("mcp: reply without a session ignored", "id", string(id))
		return
	}
	if err := s.opts.Sessions.Deliver(x.r.Context(), x.session.ID, idKey(id), raw); err != nil {
		s.logger().Error("mcp: delivering client reply", "error", err)
	}
}

func (s *Server) notification(x *exchange, msg rpcMsg) {
	if msg.Method == "notifications/cancelled" && x.session != nil {
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		if cancel, ok := s.inflight.Load(x.session.ID + "\x1f" + idKey(p.RequestID)); ok {
			cancel.(context.CancelFunc)()
		}
	}
}

func (s *Server) dispatch(x *exchange, msg rpcMsg) (rpcResponse, string, Outcome) {
	ok := func(v any) rpcResponse { return rpcResponse{Result: v} }
	switch msg.Method {
	case "initialize":
		return s.initialize(x, msg), "", ""
	case "ping":
		return ok(map[string]any{}), "", ""
	case "tools/list":
		return ok(map[string]any{"tools": s.listTools(x)}), "", ""
	case "tools/call":
		return s.callTool(x, msg)
	case "resources/list":
		return ok(map[string]any{"resources": s.listResources(x)}), "", ""
	case "resources/templates/list":
		return ok(map[string]any{"resourceTemplates": []any{}}), "", ""
	case "resources/read":
		return s.readResource(x, msg), "", ""
	case "prompts/list":
		return ok(map[string]any{"prompts": []any{}}), "", ""
	default:
		return errResponse(CodeMethodNotFound, "method not found: "+msg.Method), "", ""
	}
}

func supportedVersion(v string) bool {
	for _, s := range SupportedProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

func negotiateVersion(requested string) string {
	if supportedVersion(requested) {
		return requested
	}
	return SupportedProtocolVersions[0]
}

func (s *Server) initialize(x *exchange, msg rpcMsg) rpcResponse {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Elicitation json.RawMessage `json:"elicitation"`
		} `json:"capabilities"`
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if len(msg.Params) > 0 {
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return errResponse(CodeInvalidParams, "invalid params: "+err.Error())
		}
	}
	version := negotiateVersion(p.ProtocolVersion)

	sess := &Session{
		ID:              newID(24),
		CallerKey:       x.caller.Key(),
		ProtocolVersion: version,
		ClientName:      p.ClientInfo.Name,
		ClientVersion:   p.ClientInfo.Version,
		Elicitation:     parseElicitSupport(p.Capabilities.Elicitation),
		CreatedAt:       time.Now().UTC(),
	}
	if err := s.opts.Sessions.Create(x.r.Context(), sess, s.opts.SessionTTL); err != nil {
		s.logger().Error("mcp: creating session", "error", err)
	} else {
		x.session = sess
		x.w.Header().Set("Mcp-Session-Id", sess.ID)
	}

	info := s.info(x)
	serverInfo := map[string]any{"name": info.Name, "version": info.Version}
	if info.Title != "" {
		serverInfo["title"] = info.Title
	}
	if len(info.Icons) > 0 {
		serverInfo["icons"] = info.Icons
	}
	if info.WebsiteURL != "" {
		serverInfo["websiteUrl"] = info.WebsiteURL
	}
	result := map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": false},
			"resources": map[string]any{},
		},
		"serverInfo": serverInfo,
	}
	instructions := info.Instructions
	if err := s.enabled(x); err != nil {
		instructions = strings.TrimSpace("This connector is turned off: " + err.Error() + "\n\n" + instructions)
	}
	if instructions != "" {
		result["instructions"] = instructions
	}
	return rpcResponse{Result: result}
}

// parseElicitSupport reads the client's elicitation capability: {} means
// form only (before 2025-11-25); {"form":{}, "url":{}} names the modes.
func parseElicitSupport(raw json.RawMessage) ElicitSupport {
	if len(raw) == 0 || string(raw) == "null" {
		return ElicitSupport{}
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ElicitSupport{}
	}
	_, form := m["form"]
	_, url := m["url"]
	if !form && !url {
		form = true
	}
	return ElicitSupport{Form: form, URL: url}
}

func (s *Server) info(x *exchange) ServerInfo {
	var info ServerInfo
	if s.opts.Info != nil {
		info = s.opts.Info(x.r, x.caller)
	}
	if info.Name == "" {
		info.Name = "golaravel"
	}
	if info.Version == "" {
		info.Version = "1.0.0"
	}
	return info
}

// enabled runs Options.Enabled once per HTTP request.
func (s *Server) enabled(x *exchange) error {
	if s.opts.Enabled == nil {
		return nil
	}
	if !x.enabledChecked {
		x.enabledChecked = true
		x.enabledErr = s.opts.Enabled(x.ctx(), x.caller)
	}
	return x.enabledErr
}

// toolDenial says why c may not call t, or "" when it may.
func (s *Server) toolDenial(ctx context.Context, x *exchange, t *Tool) string {
	if err := s.enabled(x); err != nil {
		return err.Error()
	}
	c := x.caller
	if t.Annotations.ReadOnly {
		if !c.HasScope(ScopeRead) {
			return "this connection was not granted read access; reconnect the app and allow read access"
		}
	} else if !c.HasScope(ScopeWrite) {
		return "this connection has read-only access; " + t.Name + " changes data. Reconnect the app and allow changes to use it"
	}
	if t.Allow != nil && !t.Allow(ctx, c) {
		return t.Name + " is not available to you here"
	}
	if s.opts.Authorize != nil && !s.opts.Authorize(ctx, c, t) {
		if s.opts.Refusal != nil {
			if why := s.opts.Refusal(ctx, c, t); why != "" {
				return why
			}
		}
		return "you do not have permission to use " + t.Name
	}
	return ""
}

func (s *Server) sortedTools() []*Tool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Tool, 0, len(s.toolOrder))
	for _, n := range s.toolOrder {
		out = append(out, s.tools[n])
	}
	return out
}

func (s *Server) listTools(x *exchange) []map[string]any {
	ctx := x.ctx()
	out := []map[string]any{}
	for _, t := range s.sortedTools() {
		if s.toolDenial(ctx, x, t) != "" {
			continue
		}
		input := t.Input
		if input == nil {
			input = Schema{"type": "object", "properties": map[string]any{}}
		}
		spec := map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": input,
			"annotations": t.Annotations.wire(t.Title),
		}
		if t.Title != "" {
			spec["title"] = t.Title
		}
		if t.Output != nil {
			spec["outputSchema"] = t.Output
		}
		out = append(out, spec)
	}
	return out
}

func (s *Server) resourceDenial(ctx context.Context, x *exchange, r *Resource) bool {
	pseudo := &Tool{Name: r.URI, Title: r.Title, Ability: r.Ability, Allow: r.Allow, Annotations: Annotations{ReadOnly: true}}
	return s.toolDenial(ctx, x, pseudo) != ""
}

func (s *Server) listResources(x *exchange) []map[string]any {
	ctx := x.ctx()
	s.mu.RLock()
	list := make([]*Resource, 0, len(s.resOrder))
	for _, u := range s.resOrder {
		list = append(list, s.resources[u])
	}
	s.mu.RUnlock()
	out := []map[string]any{}
	for _, r := range list {
		if s.resourceDenial(ctx, x, r) {
			continue
		}
		m := map[string]any{"uri": r.URI, "name": r.Name}
		if r.Name == "" {
			m["name"] = r.URI
		}
		if r.Title != "" {
			m["title"] = r.Title
		}
		if r.Description != "" {
			m["description"] = r.Description
		}
		if r.MimeType != "" {
			m["mimeType"] = r.MimeType
		}
		out = append(out, m)
	}
	return out
}

func (s *Server) readResource(x *exchange, msg rpcMsg) rpcResponse {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return errResponse(CodeInvalidParams, "invalid params: "+err.Error())
	}
	s.mu.RLock()
	r, ok := s.resources[p.URI]
	s.mu.RUnlock()
	ctx := x.ctx()
	if !ok || s.resourceDenial(ctx, x, r) {
		return errResponse(CodeResourceMissing, "resource not found: "+p.URI)
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.ToolTimeout)
	defer cancel()
	text, err := safeRead(ctx, r, x.caller)
	if err != nil {
		return errResponse(CodeInternalError, "reading "+p.URI+": "+err.Error())
	}
	mime := r.MimeType
	if mime == "" {
		mime = "text/plain"
	}
	return rpcResponse{Result: map[string]any{
		"contents": []map[string]any{{"uri": p.URI, "mimeType": mime, "text": text}},
	}}
}

func safeRead(ctx context.Context, r *Resource, c *Caller) (text string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("internal error: %v", rec)
		}
	}()
	return r.Read(ctx, c)
}

// ---- tools/call ----

func (s *Server) callTool(x *exchange, msg rpcMsg) (rpcResponse, string, Outcome) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return errResponse(CodeInvalidParams, "invalid params: "+err.Error()), "", ""
	}
	t, ok := s.Tool(p.Name)
	if !ok {
		return errResponse(CodeInvalidParams, "unknown tool: "+p.Name), p.Name, OutcomeInvalid
	}
	args := Args(p.Arguments)
	if args == nil {
		args = Args{}
	}

	ctx, cancel := context.WithCancel(x.ctx())
	defer cancel()
	if x.session != nil {
		key := x.session.ID + "\x1f" + idKey(msg.ID)
		s.inflight.Store(key, cancel)
		defer s.inflight.Delete(key)
	}

	rec := CallRecord{Tool: t.Name, Arguments: args, StartedAt: time.Now(), RequestID: idKey(msg.ID)}
	if x.session != nil {
		rec.SessionID = x.session.ID
	}
	res := s.runCall(ctx, x, t, args, &rec)
	rec.Duration = time.Since(rec.StartedAt)
	rec.ResultBytes = res.size()
	if rec.Outcome != OutcomeOK && rec.Error == "" {
		rec.Error = res.text()
	}
	s.audit(x, rec)
	return rpcResponse{Result: res.wire(t.Output != nil)}, t.Name, rec.Outcome
}

func (s *Server) runCall(ctx context.Context, x *exchange, t *Tool, args Args, rec *CallRecord) Result {
	if why := s.toolDenial(ctx, x, t); why != "" {
		rec.Outcome = OutcomeDenied
		return Error(why)
	}
	if missing := missingRequired(t.Input, args); len(missing) > 0 {
		rec.Outcome = OutcomeInvalid
		return Error("missing required argument(s): "+strings.Join(missing, ", "),
			"call "+t.Name+" again with every required argument from its inputSchema")
	}
	if t.Summary != nil {
		rec.Summary = safeSummary(t, args)
	}

	if res, run := s.confirm(ctx, x, t, args, rec); !run {
		return res
	}
	if err := ctx.Err(); err != nil {
		rec.Outcome = OutcomeCancelled
		return Error(t.Name + " was cancelled; nothing was run")
	}

	callCtx, cancel := context.WithTimeout(ctx, s.opts.ToolTimeout)
	defer cancel()
	type outcome struct {
		res   Result
		err   error
		panic any
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				s.logger().Error("mcp: tool panicked", "tool", t.Name, "panic", p, "stack", string(debug.Stack()))
				done <- outcome{panic: p}
			}
		}()
		res, err := t.Handle(callCtx, x.caller, args)
		done <- outcome{res: res, err: err}
	}()
	select {
	case o := <-done:
		switch {
		case o.panic != nil:
			rec.Outcome = OutcomePanic
			return Error(fmt.Sprintf("internal error in %s: %v", t.Name, o.panic), "this is a bug in the app, not in your request; tell the user")
		case o.err != nil:
			rec.Outcome = OutcomeError
			return Error(o.err.Error())
		case o.res.IsError:
			rec.Outcome = OutcomeError
			return o.res
		}
		rec.Outcome = OutcomeOK
		return o.res
	case <-callCtx.Done():
		if ctx.Err() != nil {
			rec.Outcome = OutcomeCancelled
			return Error(t.Name + " was cancelled")
		}
		rec.Outcome = OutcomeTimeout
		return Error(fmt.Sprintf("%s did not finish within %s; it may or may not have been saved", t.Name, s.opts.ToolTimeout),
			"check the current state with a read tool before calling it again")
	}
}

func safeSummary(t *Tool, args Args) (s string) {
	defer func() {
		if recover() != nil {
			s = ""
		}
	}()
	return t.Summary(args)
}

func missingRequired(schema Schema, args Args) []string {
	if schema == nil {
		return nil
	}
	var req []string
	switch v := schema["required"].(type) {
	case []string:
		req = v
	case []any:
		for _, r := range v {
			if s, ok := r.(string); ok {
				req = append(req, s)
			}
		}
	}
	var missing []string
	for _, name := range req {
		if v, ok := args[name]; !ok || v == nil {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

func (s *Server) audit(x *exchange, rec CallRecord) {
	if s.opts.Audit == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			s.logger().Error("mcp: audit hook panicked", "panic", p)
		}
	}()
	s.opts.Audit(context.WithoutCancel(x.ctx()), x.caller, rec)
}

// RequestOrigin is scheme://host of r, honouring X-Forwarded-Proto.
func RequestOrigin(r *http.Request) string {
	scheme := "https"
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = strings.TrimSpace(strings.Split(p, ",")[0])
	} else if r.TLS == nil {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host == "::1" || host == "localhost" || host == "127.0.0.1" || host == "[::1]" || strings.HasSuffix(host, ".localhost") {
			scheme = "http"
		}
	}
	return scheme + "://" + r.Host
}
