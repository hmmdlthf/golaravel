package mcp

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// keepAliveEvery is how often an SSE comment is sent while the server
// waits for the client (proxies drop idle streams).
var keepAliveEvery = 15 * time.Second

// readBody reads the whole body, undoing a gzip or deflate
// Content-Encoding, up to max bytes after decompression.
func readBody(r *http.Request, max int64) ([]byte, int, error) {
	var src io.Reader = r.Body
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, http.StatusBadRequest, fmt.Errorf("invalid gzip request body: %w", err)
		}
		defer zr.Close()
		src = zr
	case "deflate":
		zr := flate.NewReader(r.Body)
		defer zr.Close()
		src = zr
	default:
		return nil, http.StatusUnsupportedMediaType, fmt.Errorf("unsupported Content-Encoding %q; send identity, gzip or deflate", enc)
	}
	body, err := io.ReadAll(io.LimitReader(src, max+1))
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("reading request body: %w", err)
	}
	if int64(len(body)) > max {
		return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("request body exceeds %d bytes", max)
	}
	return body, http.StatusOK, nil
}

func trimSpace(b []byte) []byte { return bytes.TrimSpace(b) }

func acceptsSSE(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept") {
		if strings.Contains(strings.ToLower(v), "text/event-stream") {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// exchange is one HTTP request: who is calling, their session, and the
// response, which turns into an SSE stream the first time the server needs
// to send the client something before the answer (an elicitation).
type exchange struct {
	srv       *Server
	w         http.ResponseWriter
	r         *http.Request
	caller    *Caller
	session   *Session
	canStream bool // a single message whose client accepts text/event-stream

	enabledChecked bool
	enabledErr     error

	mu        sync.Mutex
	streaming bool
	finished  bool
}

func (x *exchange) ctx() context.Context {
	ctx := context.WithValue(x.r.Context(), callerKey, x.caller)
	return context.WithValue(ctx, exchangeKey, x)
}

// startStream switches the response to text/event-stream. Call with mu held.
func (x *exchange) startStream() {
	if x.streaming {
		return
	}
	h := x.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(x.w)
	_ = rc.SetWriteDeadline(time.Time{}) // the stream may outlive the server's write timeout
	x.w.WriteHeader(http.StatusOK)
	x.streaming = true
}

var errFinished = errors.New("mcp: the call already answered")

// send writes one JSON-RPC message as an SSE event.
func (x *exchange) send(v any) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.finished {
		return errFinished
	}
	x.startStream()
	if _, err := fmt.Fprintf(x.w, "event: message\ndata: %s\n\n", rawJSON(v)); err != nil {
		return err
	}
	return http.NewResponseController(x.w).Flush()
}

func (x *exchange) keepAlive() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.finished || !x.streaming {
		return nil
	}
	if _, err := io.WriteString(x.w, ": keep-alive\n\n"); err != nil {
		return err
	}
	return http.NewResponseController(x.w).Flush()
}

// finish writes the answer: an SSE event when the response is a stream,
// else plain JSON.
func (x *exchange) finish(res rpcResponse) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.finished {
		return
	}
	x.finished = true
	if x.streaming {
		fmt.Fprintf(x.w, "event: message\ndata: %s\n\n", rawJSON(res))
		_ = http.NewResponseController(x.w).Flush()
		return
	}
	status := http.StatusOK
	if res.Error != nil && res.Error.Code == CodeParseError {
		status = http.StatusBadRequest
	}
	writeJSON(x.w, status, res)
}

func (x *exchange) protocol() string {
	if x.session != nil {
		return x.session.ProtocolVersion
	}
	return ""
}

func (x *exchange) canElicit(mode string) bool {
	if !x.canStream || x.session == nil {
		return false
	}
	if mode == "url" {
		return x.session.Elicitation.URL
	}
	return x.session.Elicitation.Form
}

// request sends a server→client request on the stream and waits for the
// client's reply (posted on another HTTP request of the same session).
func (x *exchange) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := "srv-" + newID(12)
	wait := x.srv.opts.ConfirmTimeout
	if dl, ok := ctx.Deadline(); ok {
		wait = time.Until(dl) + time.Minute
	}
	if err := x.srv.opts.Sessions.Expect(ctx, x.session.ID, id, wait); err != nil {
		return nil, err
	}
	if err := x.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		done, cancel := context.WithCancel(ctx)
		cancel()
		_, _ = x.srv.opts.Sessions.Await(done, x.session.ID, id) // closes the slot
		return nil, err
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(keepAliveEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if x.keepAlive() != nil {
					return
				}
			}
		}
	}()
	raw, err := x.srv.opts.Sessions.Await(ctx, x.session.ID, id)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("mcp: unreadable reply to %s: %w", method, err)
	}
	if reply.Error != nil {
		return nil, reply.Error
	}
	return reply.Result, nil
}

// notify sends a server→client notification on the stream.
func (x *exchange) notify(method string, params any) error {
	return x.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// ---- elicitation (public) ----

// ErrElicitationUnsupported is returned by Elicit when this client (or
// this request) cannot be asked: the client did not declare elicitation,
// sent no session, did not accept a stream, or batched the call.
var ErrElicitationUnsupported = errors.New("mcp: the client cannot be asked during this call")

// ElicitResult is the user's answer to an elicitation.
type ElicitResult struct {
	Action  string         `json:"action"` // "accept", "decline" or "cancel"
	Content map[string]any `json:"content,omitempty"`
}

// Accepted reports whether the user accepted.
func (r ElicitResult) Accepted() bool { return r.Action == "accept" }

// Elicit asks the user a question through the AI app while a tool runs
// (form mode). schema is a flat object schema of primitive properties.
// The handler's ToolTimeout keeps running while the user answers, so
// prefer the server's confirmation levels for confirmations.
func Elicit(ctx context.Context, message string, schema Schema) (ElicitResult, error) {
	x, _ := ctx.Value(exchangeKey).(*exchange)
	if x == nil || !x.canElicit("form") {
		return ElicitResult{}, ErrElicitationUnsupported
	}
	return x.elicitForm(ctx, message, schema)
}

func (x *exchange) elicitForm(ctx context.Context, message string, schema Schema) (ElicitResult, error) {
	params := map[string]any{"message": message, "requestedSchema": schema}
	if x.protocol() >= "2025-11-25" {
		params["mode"] = "form"
	}
	return x.elicit(ctx, params)
}

func (x *exchange) elicitURL(ctx context.Context, message, url, elicitationID string) (ElicitResult, error) {
	return x.elicit(ctx, map[string]any{"mode": "url", "message": message, "url": url, "elicitationId": elicitationID})
}

func (x *exchange) elicit(ctx context.Context, params map[string]any) (ElicitResult, error) {
	raw, err := x.request(ctx, "elicitation/create", params)
	if err != nil {
		return ElicitResult{}, err
	}
	var res ElicitResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ElicitResult{}, fmt.Errorf("mcp: unreadable elicitation result: %w", err)
	}
	return res, nil
}
