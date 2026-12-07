package mcp

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func noop(ctx context.Context, c *Caller, a Args) (Result, error) { return Text("ok"), nil }

func TestToolFilteringByScopeAbilityAndAllow(t *testing.T) {
	srv := newTestServer(Options{
		Authorize: func(ctx context.Context, c *Caller, t *Tool) bool {
			return t.Ability == "" || (c.UserID() == "alice" && t.Ability == "products.view")
		},
	},
		Tool{Name: "products_list", Annotations: Annotations{ReadOnly: true}, Ability: "products.view", Handle: noop},
		Tool{Name: "products_delete", Annotations: Annotations{Destructive: true}, Ability: "products.delete", Handle: noop},
		Tool{Name: "notes_add", Handle: noop},
		Tool{Name: "me", Annotations: Annotations{ReadOnly: true}, Handle: noop},
		Tool{Name: "beta_only", Annotations: Annotations{ReadOnly: true}, Handle: noop,
			Allow: func(ctx context.Context, c *Caller) bool { return c.TenantID == "beta" }},
	)
	list := func(token string) []string {
		return decode(t, do(t, srv, token, rpcBody(1, "tools/list", nil), nil)).toolNames()
	}
	cases := map[string][]string{
		"alice:read,write": {"products_list", "notes_add", "me"},
		"alice:read":       {"products_list", "me"},
		"alice:write":      {"notes_add"},
		"bob:read,write":   {"notes_add", "me"},
		"bob:read:beta":    {"me", "beta_only"},
		"alice:":           nil,
	}
	for token, want := range cases {
		if got := list(token); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", token, got, want)
		}
	}

	// tools/call checks again: hidden tools are refused with a reason.
	checks := []struct{ token, tool, want string }{
		{"alice:read", "notes_add", "read-only access"},
		{"alice:write", "me", "not granted read access"},
		{"bob:read,write", "products_list", "do not have permission"},
		{"alice:read,write", "products_delete", "do not have permission"},
		{"alice:read", "beta_only", "not available"},
	}
	for _, c := range checks {
		out := call(t, srv, c.token, c.tool, nil)
		if !out.Result.IsError || !strings.Contains(out.text(), c.want) {
			t.Errorf("%s %s: %+v", c.token, c.tool, out)
		}
	}
	if out := call(t, srv, "alice:read", "products_list", nil); out.Result.IsError || out.text() != "ok" {
		t.Fatalf("allowed call: %+v", out)
	}
}

// Refusal explains a refusal; "" falls back to the default text.
func TestToolRefusalReason(t *testing.T) {
	srv := newTestServer(Options{
		Authorize: func(ctx context.Context, c *Caller, t *Tool) bool { return false },
		Refusal: func(ctx context.Context, c *Caller, t *Tool) string {
			if t.Name == "themes_publish" {
				return "AI change is off for themes on your role"
			}
			return ""
		},
	},
		Tool{Name: "themes_publish", Ability: "themes.update", Handle: noop},
		Tool{Name: "notes_add", Ability: "notes.create", Handle: noop},
	)
	if out := call(t, srv, rw, "themes_publish", nil); !out.Result.IsError || out.text() != "AI change is off for themes on your role" {
		t.Fatalf("refusal: %+v", out)
	}
	if out := call(t, srv, rw, "notes_add", nil); !strings.Contains(out.text(), "do not have permission to use notes_add") {
		t.Fatalf("default refusal: %+v", out)
	}
}

func TestToolSpecs(t *testing.T) {
	srv := newTestServer(Options{},
		Tool{Name: "a", Title: "A tool", Description: "does a", Annotations: Annotations{ReadOnly: true}, Handle: noop},
		Tool{Name: "b", Input: Object(map[string]Schema{"n": Integer("n"), "k": Enum("kind", "x", "y")}, "n"),
			Output: Object(map[string]Schema{"n": Integer("")}), Handle: noop},
	)
	out := decode(t, do(t, srv, rw, rpcBody(1, "tools/list", nil), nil))
	if len(out.Result.Tools) != 2 {
		t.Fatalf("%s", out.Result.Tools)
	}
	a, b := string(out.Result.Tools[0]), string(out.Result.Tools[1])
	for _, want := range []string{`"title":"A tool"`, `"inputSchema":{"properties":{},"type":"object"}`, `"readOnlyHint":true`, `"destructiveHint":false`, `"openWorldHint":false`} {
		if !strings.Contains(a, want) {
			t.Errorf("a lacks %s: %s", want, a)
		}
	}
	for _, want := range []string{`"required":["n"]`, `"enum":["x","y"]`, `"outputSchema"`, `"readOnlyHint":false`} {
		if !strings.Contains(b, want) {
			t.Errorf("b lacks %s: %s", want, b)
		}
	}
}

func TestEnabledHook(t *testing.T) {
	srv := newTestServer(Options{
		Enabled: func(ctx context.Context, c *Caller) error {
			if c.TenantID == "free" {
				return errors.New("the AI connector is not in your plan")
			}
			return nil
		},
		Info: func(*http.Request, *Caller) ServerInfo { return ServerInfo{Instructions: "Hello."} },
	}, echoTool())
	off := "alice:read,write:free"
	if names := decode(t, do(t, srv, off, rpcBody(1, "tools/list", nil), nil)).toolNames(); len(names) != 0 {
		t.Fatalf("listed %v", names)
	}
	out := call(t, srv, off, "echo", map[string]any{"text": "x"})
	if !out.Result.IsError || !strings.Contains(out.text(), "not in your plan") {
		t.Fatalf("call: %+v", out)
	}
	init := decode(t, do(t, srv, off, rpcBody(1, "initialize", nil), nil))
	if !strings.Contains(init.Result.Instructions, "not in your plan") || !strings.Contains(init.Result.Instructions, "Hello.") {
		t.Fatalf("instructions %q", init.Result.Instructions)
	}
	if out := call(t, srv, "alice:read,write:paid", "echo", map[string]any{"text": "x"}); out.Result.IsError {
		t.Fatalf("paid: %+v", out)
	}
}

func TestResultsAndErrors(t *testing.T) {
	type row struct {
		N int `json:"n"`
	}
	srv := newTestServer(Options{},
		Tool{Name: "structured", Annotations: Annotations{ReadOnly: true}, Output: Object(map[string]Schema{"n": Integer("")}),
			Handle: func(context.Context, *Caller, Args) (Result, error) { return JSON(row{N: 3}), nil }},
		Tool{Name: "plain", Annotations: Annotations{ReadOnly: true},
			Handle: func(context.Context, *Caller, Args) (Result, error) { return JSON(map[string]int{"n": 4}), nil }},
		Tool{Name: "goerr", Annotations: Annotations{ReadOnly: true},
			Handle: func(context.Context, *Caller, Args) (Result, error) { return Result{}, errors.New("database is down") }},
		Tool{Name: "hinted", Annotations: Annotations{ReadOnly: true},
			Handle: func(context.Context, *Caller, Args) (Result, error) {
				return Error("unknown slot 'x'", "valid slots: a, b", " "), nil
			}},
	)
	out := call(t, srv, rw, "structured", nil)
	if out.text() != `{"n":3}` || string(out.Result.StructuredContent) != `{"n":3}` {
		t.Fatalf("structured: %+v %s", out, out.Result.StructuredContent)
	}
	if out = call(t, srv, rw, "plain", nil); out.text() != `{"n":4}` || out.Result.StructuredContent != nil {
		t.Fatalf("plain: %+v", out)
	}
	if out = call(t, srv, rw, "goerr", nil); !out.Result.IsError || out.text() != "database is down" || out.Error != nil {
		t.Fatalf("goerr: %+v", out)
	}
	if out = call(t, srv, rw, "hinted", nil); !out.Result.IsError || out.text() != "unknown slot 'x'\n- valid slots: a, b" {
		t.Fatalf("hinted: %q", out.text())
	}
}

func TestMissingRequiredArguments(t *testing.T) {
	srv := newTestServer(Options{}, echoTool())
	out := call(t, srv, rw, "echo", map[string]any{"text": nil})
	if !out.Result.IsError || !strings.Contains(out.text(), "missing required argument(s): text") {
		t.Fatalf("%+v", out)
	}
}

func TestToolTimeoutAndPanicBecomeToolErrors(t *testing.T) {
	var audit []CallRecord
	var mu sync.Mutex
	srv := newTestServer(Options{
		ToolTimeout: 100 * time.Millisecond,
		Audit: func(ctx context.Context, c *Caller, rec CallRecord) {
			mu.Lock()
			audit = append(audit, rec)
			mu.Unlock()
		},
	},
		Tool{Name: "stuck", Annotations: Annotations{ReadOnly: true}, Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond) // ignores the deadline for a while
			return Text("late"), nil
		}},
		Tool{Name: "boom", Annotations: Annotations{ReadOnly: true}, Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			var m map[string]int
			m["x"] = 1
			return Result{}, nil
		}},
	)
	start := time.Now()
	out := call(t, srv, rw, "stuck", nil)
	if time.Since(start) > 2*time.Second || !out.Result.IsError || !strings.Contains(out.text(), "did not finish within 100ms") || string(out.ID) != "1" {
		t.Fatalf("timeout: %+v", out)
	}
	out = call(t, srv, rw, "boom", nil)
	if !out.Result.IsError || !strings.Contains(out.text(), "internal error in boom") {
		t.Fatalf("panic: %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(audit) != 2 || audit[0].Outcome != OutcomeTimeout || audit[1].Outcome != OutcomePanic {
		t.Fatalf("audit: %+v", audit)
	}
}

func TestAuditHook(t *testing.T) {
	var got []CallRecord
	var who []string
	srv := newTestServer(Options{
		Audit: func(ctx context.Context, c *Caller, rec CallRecord) {
			if ctx.Err() != nil {
				t.Error("audit context is cancelled")
			}
			got = append(got, rec)
			who = append(who, c.UserID()+"@"+c.ClientName)
		},
	}, echoTool(), Tool{Name: "write", Handle: noop, Summary: func(a Args) string { return "Write " + a.String("v") }})

	call(t, srv, rw, "echo", map[string]any{"text": "hi"})
	call(t, srv, "alice:read", "write", map[string]any{"v": "1"})
	call(t, srv, rw, "write", map[string]any{"v": "2"})
	do(t, srv, rw, rpcBody(1, "tools/list", nil), nil) // not audited

	if len(got) != 3 {
		t.Fatalf("records: %+v", got)
	}
	if got[0].Tool != "echo" || got[0].Outcome != OutcomeOK || got[0].Arguments.String("text") != "hi" || got[0].ResultBytes != 2 || got[0].Confirm != ConfirmNone {
		t.Errorf("echo: %+v", got[0])
	}
	if got[1].Outcome != OutcomeDenied || !strings.Contains(got[1].Error, "read-only") {
		t.Errorf("denied: %+v", got[1])
	}
	if got[2].Outcome != OutcomeOK || got[2].Summary != "Write 2" || got[2].Confirm != ConfirmByClient {
		t.Errorf("write: %+v", got[2])
	}
	if who[0] != "alice@TestAI" {
		t.Errorf("who %v", who)
	}
}

func TestCallerInContext(t *testing.T) {
	srv := newTestServer(Options{}, Tool{Name: "who", Annotations: Annotations{ReadOnly: true},
		Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			return Text(CallerFrom(ctx).UserID() + "/" + c.TenantID), nil
		}})
	if out := call(t, srv, "carol:read:t9", "who", nil); out.text() != "carol/t9" {
		t.Fatalf("%q", out.text())
	}
}

func TestResources(t *testing.T) {
	srv := NewServer(Options{Authenticate: testAuth, Logger: quietLogger()}).Register(Set{Resources: []Resource{
		{URI: "app://brand", Name: "Brand", MimeType: "application/json",
			Read: func(ctx context.Context, c *Caller) (string, error) { return `{"name":"acme"}`, nil }},
		{URI: "app://secret", Ability: "secret", Read: func(context.Context, *Caller) (string, error) { return "s", nil }},
		{URI: "app://broken", Read: func(context.Context, *Caller) (string, error) { panic("x") }},
	}})
	srv.opts.Authorize = func(ctx context.Context, c *Caller, t *Tool) bool { return t.Ability == "" }

	out := decode(t, do(t, srv, "alice:read", rpcBody(1, "resources/list", nil), nil))
	if len(out.Result.Resources) != 2 || out.Result.Resources[0]["uri"] != "app://brand" {
		t.Fatalf("list: %+v", out.Result.Resources)
	}
	out = decode(t, do(t, srv, "alice:read", rpcBody(2, "resources/read", map[string]any{"uri": "app://brand"}), nil))
	if len(out.Result.Contents) != 1 || out.Result.Contents[0]["text"] != `{"name":"acme"}` {
		t.Fatalf("read: %+v", out)
	}
	for _, uri := range []string{"app://secret", "app://nope"} {
		out = decode(t, do(t, srv, "alice:read", rpcBody(3, "resources/read", map[string]any{"uri": uri}), nil))
		if out.Error == nil || out.Error.Code != CodeResourceMissing {
			t.Fatalf("%s: %+v", uri, out)
		}
	}
	out = decode(t, do(t, srv, "alice:read", rpcBody(4, "resources/read", map[string]any{"uri": "app://broken"}), nil))
	if out.Error == nil || !strings.Contains(out.Error.Message, "internal error") {
		t.Fatalf("panic: %+v", out)
	}
	// Resources need the read scope.
	if out = decode(t, do(t, srv, "alice:write", rpcBody(5, "resources/list", nil), nil)); len(out.Result.Resources) != 0 {
		t.Fatalf("write-only: %+v", out.Result.Resources)
	}
}

func TestRegisterPanicsOnMistakes(t *testing.T) {
	for name, tools := range map[string][]Tool{
		"no name":   {{Handle: noop}},
		"no handle": {{Name: "x"}},
		"duplicate": {{Name: "x", Handle: noop}, {Name: "x", Handle: noop}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			NewServer(Options{}).Register(Set{Tools: tools})
		}()
	}
}

func TestCancelledNotificationStopsCall(t *testing.T) {
	started := make(chan struct{})
	srv := newTestServer(Options{}, Tool{Name: "slow", Annotations: Annotations{ReadOnly: true},
		Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			close(started)
			<-ctx.Done()
			return Result{}, ctx.Err()
		}})
	sid := do(t, srv, rw, rpcBody(0, "initialize", nil), nil).Header().Get("Mcp-Session-Id")
	hdr := map[string]string{"Mcp-Session-Id": sid}
	done := make(chan rpcOut, 1)
	go func() { done <- decode(t, do(t, srv, rw, callBody(77, "slow", nil), hdr)) }()
	<-started
	if rec := do(t, srv, rw, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":77}}`, hdr); rec.Code != http.StatusAccepted {
		t.Fatalf("cancel: %d", rec.Code)
	}
	select {
	case out := <-done:
		if !out.Result.IsError || !strings.Contains(out.text(), "cancelled") {
			t.Fatalf("%+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call not cancelled")
	}
}
