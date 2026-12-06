package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/auth"
)

// testAuth reads "Bearer <user>:<scope,scope>[:<tenant>]".
func testAuth(r *http.Request) (*Caller, error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		return nil, errors.New("missing bearer token")
	}
	parts := strings.Split(tok, ":")
	c := &Caller{User: &auth.SimpleUser{ID: parts[0]}, Audience: "https://example.test/app/mcp", ClientID: "cl", ClientName: "TestAI"}
	if len(parts) > 1 && parts[1] != "" {
		c.Scopes = strings.Split(parts[1], ",")
	}
	if len(parts) > 2 {
		c.TenantID = parts[2]
	}
	return c, nil
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newTestServer(opts Options, tools ...Tool) *Server {
	if opts.Authenticate == nil {
		opts.Authenticate = testAuth
	}
	if opts.Logger == nil {
		opts.Logger = quietLogger()
	}
	return NewServer(opts).Register(Set{Tools: tools})
}

const rw = "alice:read,write"

type rpcOut struct {
	ID     json.RawMessage `json:"id"`
	Result struct {
		IsError           bool              `json:"isError"`
		Content           []Content         `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent"`
		Tools             []json.RawMessage `json:"tools"`
		ProtocolVersion   string            `json:"protocolVersion"`
		Instructions      string            `json:"instructions"`
		ServerInfo        map[string]any    `json:"serverInfo"`
		Contents          []map[string]any  `json:"contents"`
		Resources         []map[string]any  `json:"resources"`
	} `json:"result"`
	Error *RPCError `json:"error"`
}

func (o rpcOut) text() string {
	var parts []string
	for _, c := range o.Result.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}

func (o rpcOut) toolNames() []string {
	var names []string
	for _, raw := range o.Result.Tools {
		var t struct{ Name string }
		_ = json.Unmarshal(raw, &t)
		names = append(names, t.Name)
	}
	return names
}

func rpcBody(id any, method string, params any) string {
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	return string(rawJSON(m))
}

func callBody(id any, tool string, args map[string]any) string {
	return rpcBody(id, "tools/call", map[string]any{"name": tool, "arguments": args})
}

// do sends one request straight to the handler.
func do(t *testing.T, h http.Handler, token, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/app/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) rpcOut {
	t.Helper()
	var out rpcOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

func call(t *testing.T, h http.Handler, token, tool string, args map[string]any) rpcOut {
	t.Helper()
	return decode(t, do(t, h, token, callBody(1, tool, args), nil))
}

// ---- a real HTTP client that speaks SSE and answers server requests ----

type client struct {
	t       *testing.T
	base    string
	token   string
	session string
	caps    map[string]any
	// answer replies to a server request (elicitation/create); nil = no reply.
	answer func(method string, params map[string]any) any

	mu            sync.Mutex
	notifications []string
	streamed      bool
}

func (c *client) post(body string) (*http.Response, error) {
	req, _ := http.NewRequest(http.MethodPost, c.base, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.token)
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	return http.DefaultClient.Do(req)
}

func (c *client) initialize() rpcOut {
	c.t.Helper()
	caps := c.caps
	if caps == nil {
		caps = map[string]any{}
	}
	res, err := c.post(rpcBody(0, "initialize", map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": caps,
		"clientInfo": map[string]any{"name": "test", "version": "1"},
	}))
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	c.session = res.Header.Get("Mcp-Session-Id")
	if c.session == "" {
		c.t.Fatal("no Mcp-Session-Id")
	}
	var out rpcOut
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func (c *client) call(id int, tool string, args map[string]any) rpcOut {
	c.t.Helper()
	res, err := c.post(callBody(id, tool, args))
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		var out rpcOut
		raw, _ := io.ReadAll(res.Body)
		if err := json.Unmarshal(raw, &out); err != nil {
			c.t.Fatalf("decode %d %s: %v", res.StatusCode, raw, err)
		}
		return out
	}
	c.mu.Lock()
	c.streamed = true
	c.mu.Unlock()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var data bytes.Buffer
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			data.WriteString(v)
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		raw := append([]byte(nil), data.Bytes()...)
		data.Reset()
		_ = json.Unmarshal(raw, &msg)
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			if c.answer == nil {
				continue
			}
			reply := c.answer(msg.Method, msg.Params)
			if reply == nil {
				continue
			}
			go func(id json.RawMessage) {
				r, err := c.post(string(rawJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": reply})))
				if err != nil {
					c.t.Error(err)
					return
				}
				r.Body.Close()
				if r.StatusCode != http.StatusAccepted {
					c.t.Errorf("reply status %d", r.StatusCode)
				}
			}(msg.ID)
		case msg.Method != "":
			c.mu.Lock()
			c.notifications = append(c.notifications, msg.Method)
			c.mu.Unlock()
		default:
			var out rpcOut
			if err := json.Unmarshal(raw, &out); err != nil {
				c.t.Fatalf("decode final %s: %v", raw, err)
			}
			return out
		}
	}
	c.t.Fatalf("stream ended without an answer: %v", sc.Err())
	return rpcOut{}
}

func formCaps() map[string]any {
	return map[string]any{"elicitation": map[string]any{"form": map[string]any{}}}
}
func urlCaps() map[string]any {
	return map[string]any{"elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}}}
}

// counter is a write tool that counts its runs.
type counter struct {
	mu   sync.Mutex
	runs int
}

func (c *counter) tool(name string, ann Annotations, confirm Confirm) Tool {
	return Tool{
		Name: name, Description: "test tool", Annotations: ann, Confirm: confirm,
		Input:   Object(map[string]Schema{"id": Integer("id")}, "id"),
		Summary: func(a Args) string { return fmt.Sprintf("Delete item #%s", a.String("id")) },
		Handle: func(ctx context.Context, c2 *Caller, args Args) (Result, error) {
			c.mu.Lock()
			c.runs++
			c.mu.Unlock()
			return Text("done " + args.String("id")), nil
		},
	}
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs
}
