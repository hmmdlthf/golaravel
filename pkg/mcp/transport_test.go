package mcp

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func echoTool() Tool {
	return Tool{
		Name: "echo", Description: "Echo text.", Annotations: Annotations{ReadOnly: true},
		Input: Object(map[string]Schema{"text": String("text")}, "text"),
		Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			return Text(a.String("text")), nil
		},
	}
}

func TestTransportEdgeCases(t *testing.T) {
	srv := newTestServer(Options{MaxRequestBytes: 1024}, echoTool())

	// Batches are answered as arrays; notifications inside get nothing.
	rec := do(t, srv, rw, `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":"b","method":"tools/list"}]`, nil)
	var batch []rpcOut
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch) != 2 || string(batch[0].ID) != "1" || string(batch[1].ID) != `"b"` {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
	}

	// A batch of only notifications: 202, no body.
	rec = do(t, srv, rw, `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, nil)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("notification batch: %d %q", rec.Code, rec.Body.String())
	}
	rec = do(t, srv, rw, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notification: %d", rec.Code)
	}

	// Oversized bodies: 413 and a JSON-RPC error, not a truncated parse.
	rec = do(t, srv, rw, callBody(9, "echo", map[string]any{"text": strings.Repeat("x", 4096)}), nil)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "exceeds 1024 bytes") {
		t.Fatalf("oversize: %d %s", rec.Code, rec.Body.String())
	}

	// Malformed params still echo the id.
	rec = do(t, srv, rw, `{"jsonrpc":"2.0","id":42,"method":"tools/call","params":"oops"}`, nil)
	if out := decode(t, rec); string(out.ID) != "42" || out.Error == nil || out.Error.Code != CodeInvalidParams {
		t.Fatalf("bad params: %s", rec.Body.String())
	}
	// Broken JSON: 400 with the id when it can be read.
	rec = do(t, srv, rw, `{"jsonrpc":"2.0","id":43,"method":"ping","params":[}`, nil)
	if rec.Code != http.StatusBadRequest || decode(t, rec).Error.Code != CodeParseError {
		t.Fatalf("bad json: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, srv, rw, `[{"jsonrpc":"2.0","id":7,"method":"ping"},{"jsonrpc":"2.0","id":8,"method":`+"\x01"+`}]`, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad batch: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, srv, rw, `{"jsonrpc":"2.0","id":44,"method":"nope"}`, nil)
	if out := decode(t, rec); string(out.ID) != "44" || out.Error.Code != CodeMethodNotFound {
		t.Fatalf("unknown method: %s", rec.Body.String())
	}
	rec = do(t, srv, rw, callBody(45, "missing_tool", nil), nil)
	if out := decode(t, rec); string(out.ID) != "45" || out.Error == nil || out.Error.Code != CodeInvalidParams {
		t.Fatalf("unknown tool: %s", rec.Body.String())
	}

	// Unsupported encodings are refused clearly.
	if rec = do(t, srv, rw, `{}`, map[string]string{"Content-Encoding": "br"}); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("br: %d", rec.Code)
	}
	if rec = do(t, srv, rw, `not gzip`, map[string]string{"Content-Encoding": "gzip"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad gzip: %d", rec.Code)
	}

	// Unsupported protocol version header: 400.
	if rec = do(t, srv, rw, rpcBody(1, "ping", nil), map[string]string{"MCP-Protocol-Version": "1999-01-01"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("version: %d", rec.Code)
	}

	// GET has no stream: 405 with Allow. Other methods too.
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		req := httptest.NewRequest(m, "/app/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+rw)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Header().Get("Allow"), "POST") {
			t.Fatalf("%s: %d %v", m, rec.Code, rec.Header())
		}
	}
}

func TestCompressedBodies(t *testing.T) {
	srv := newTestServer(Options{MaxRequestBytes: 64 << 10}, echoTool())
	big := strings.Repeat("abcdefgh", 4000) // 32 KB, compresses well
	body := callBody(5, "echo", map[string]any{"text": big})

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(body))
	zw.Close()
	var fl bytes.Buffer
	fw, _ := flate.NewWriter(&fl, flate.BestCompression)
	fw.Write([]byte(body))
	fw.Close()

	for enc, payload := range map[string][]byte{"gzip": gz.Bytes(), "deflate": fl.Bytes()} {
		out := decode(t, do(t, srv, rw, string(payload), map[string]string{"Content-Encoding": enc}))
		if string(out.ID) != "5" || out.Result.IsError || out.text() != big {
			t.Fatalf("%s: id=%s err=%v len=%d", enc, out.ID, out.Error, len(out.text()))
		}
	}

	// The cap applies after decompression (a zip bomb is refused).
	small := newTestServer(Options{MaxRequestBytes: 1024}, echoTool())
	if rec := do(t, small, rw, gz.String(), map[string]string{"Content-Encoding": "gzip"}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("bomb: %d", rec.Code)
	}
}

func TestUnauthenticatedGetsChallenge(t *testing.T) {
	srv := newTestServer(Options{}, echoTool())
	rec := do(t, srv, "", rpcBody(1, "initialize", nil), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}
	if h := rec.Header().Get("WWW-Authenticate"); !strings.Contains(h, `resource_metadata="https://example.com/.well-known/oauth-protected-resource/app/mcp"`) {
		t.Fatalf("challenge %q", h)
	}

	custom := newTestServer(Options{ResourceMetadataURL: func(*http.Request) string { return "https://x.test/meta" }})
	if h := do(t, custom, "", "{}", nil).Header().Get("WWW-Authenticate"); !strings.Contains(h, `"https://x.test/meta"`) {
		t.Fatalf("custom challenge %q", h)
	}
	// Without an Authenticate hook nobody gets in.
	none := NewServer(Options{Logger: quietLogger()})
	if rec := do(t, none, rw, rpcBody(1, "ping", nil), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth hook: %d", rec.Code)
	}
}

func TestInitializeNegotiatesAndBrands(t *testing.T) {
	srv := newTestServer(Options{Info: func(r *http.Request, c *Caller) ServerInfo {
		return ServerInfo{Name: "acme", Title: "Acme for " + c.UserID(), Version: "2.0.0", WebsiteURL: "https://acme.test",
			Icons: []Icon{{Src: "https://acme.test/i.png"}}, Instructions: "Use me."}
	}})
	for _, v := range SupportedProtocolVersions {
		rec := do(t, srv, rw, rpcBody(1, "initialize", map[string]any{"protocolVersion": v}), nil)
		out := decode(t, rec)
		if out.Result.ProtocolVersion != v || rec.Header().Get("Mcp-Session-Id") == "" {
			t.Fatalf("%s: %s", v, rec.Body.String())
		}
	}
	out := decode(t, do(t, srv, rw, rpcBody(1, "initialize", map[string]any{"protocolVersion": "2099-01-01"}), nil))
	if out.Result.ProtocolVersion != SupportedProtocolVersions[0] {
		t.Fatalf("fallback version %s", out.Result.ProtocolVersion)
	}
	si := out.Result.ServerInfo
	if si["name"] != "acme" || si["title"] != "Acme for alice" || si["websiteUrl"] != "https://acme.test" || si["icons"] == nil || out.Result.Instructions != "Use me." {
		t.Fatalf("serverInfo %+v %q", si, out.Result.Instructions)
	}
}

func TestSessions(t *testing.T) {
	srv := newTestServer(Options{}, echoTool())
	rec := do(t, srv, rw, rpcBody(1, "initialize", nil), nil)
	sid := rec.Header().Get("Mcp-Session-Id")

	if rec = do(t, srv, rw, rpcBody(2, "ping", nil), map[string]string{"Mcp-Session-Id": sid}); rec.Code != http.StatusOK {
		t.Fatalf("own session: %d", rec.Code)
	}
	// Unknown sessions, and sessions of another caller, are not found.
	if rec = do(t, srv, rw, rpcBody(2, "ping", nil), map[string]string{"Mcp-Session-Id": "nope"}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown session: %d", rec.Code)
	}
	if rec = do(t, srv, "bob:read,write", rpcBody(2, "ping", nil), map[string]string{"Mcp-Session-Id": sid}); rec.Code != http.StatusNotFound {
		t.Fatalf("stolen session: %d", rec.Code)
	}
	if rec = do(t, srv, "alice:read,write:t2", rpcBody(2, "ping", nil), map[string]string{"Mcp-Session-Id": sid}); rec.Code != http.StatusNotFound {
		t.Fatalf("other tenant: %d", rec.Code)
	}
	// Requests without a session still work (stateless clients).
	if rec = do(t, srv, rw, rpcBody(3, "ping", nil), nil); rec.Code != http.StatusOK {
		t.Fatalf("stateless: %d", rec.Code)
	}

	// DELETE ends the session.
	del := func(id string) int {
		req := httptest.NewRequest(http.MethodDelete, "/app/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+rw)
		if id != "" {
			req.Header.Set("Mcp-Session-Id", id)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := del(""); code != http.StatusBadRequest {
		t.Fatalf("delete without id: %d", code)
	}
	if code := del(sid); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if rec = do(t, srv, rw, rpcBody(4, "ping", nil), map[string]string{"Mcp-Session-Id": sid}); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d", rec.Code)
	}
}

func TestParseElicitSupport(t *testing.T) {
	cases := map[string]ElicitSupport{
		``:                     {},
		`null`:                 {},
		`{}`:                   {Form: true},
		`{"form":{}}`:          {Form: true},
		`{"url":{}}`:           {URL: true},
		`{"form":{},"url":{}}`: {Form: true, URL: true},
		`"weird"`:              {},
	}
	for in, want := range cases {
		if got := parseElicitSupport(json.RawMessage(in)); got != want {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

func TestRequestOrigin(t *testing.T) {
	for host, want := range map[string]string{
		"localhost:8080":      "http://localhost:8080",
		"[::1]:8080":          "http://[::1]:8080",
		"demo.localhost:3000": "http://demo.localhost:3000",
		"shop.example.com":    "https://shop.example.com",
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Host = host
		if got := RequestOrigin(r); got != want {
			t.Errorf("%s: %s", host, got)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Host = "localhost"
	r.Header.Set("X-Forwarded-Proto", "https, http")
	if got := RequestOrigin(r); got != "https://localhost" {
		t.Errorf("forwarded: %s", got)
	}
}
