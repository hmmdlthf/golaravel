package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/redis"
	"github.com/golaravel/golaravel/pkg/redis/redistest"
)

func testSessionStore(t *testing.T, st SessionStore) {
	ctx := context.Background()
	s := &Session{ID: "s1", CallerKey: "k", ProtocolVersion: "2025-06-18", Elicitation: ElicitSupport{Form: true}}
	if err := st.Create(ctx, s, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx, "s1")
	if err != nil || got == nil || got.CallerKey != "k" || !got.Elicitation.Form {
		t.Fatalf("get %+v %v", got, err)
	}
	if got, _ := st.Get(ctx, "nope"); got != nil {
		t.Fatal("unknown session found")
	}

	// Replies nobody expects are dropped.
	_ = st.Deliver(ctx, "s1", "r0", json.RawMessage(`{"result":0}`))
	_ = st.Expect(ctx, "s1", "r0", time.Minute)
	short0, cancel0 := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel0()
	if raw, err := st.Await(short0, "s1", "r0"); !errors.Is(err, ErrNoReply) {
		t.Fatalf("unexpected reply kept: %s %v", raw, err)
	}

	// A reply delivered after the waiter starts, and one delivered before.
	_ = st.Expect(ctx, "s1", "r1", time.Minute)
	_ = st.Expect(ctx, "s1", "r2", time.Minute)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = st.Deliver(ctx, "s1", "r1", json.RawMessage(`{"result":1}`))
	}()
	wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if raw, err := st.Await(wctx, "s1", "r1"); err != nil || string(raw) != `{"result":1}` {
		t.Fatalf("await %s %v", raw, err)
	}
	_ = st.Deliver(ctx, "s1", "r2", json.RawMessage(`{"result":2}`))
	if raw, err := st.Await(wctx, "s1", "r2"); err != nil || string(raw) != `{"result":2}` {
		t.Fatalf("early %s %v", raw, err)
	}
	short, cancel2 := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel2()
	if _, err := st.Await(short, "s1", "r3"); !errors.Is(err, ErrNoReply) {
		t.Fatalf("no reply: %v", err)
	}

	if err := st.Delete(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(ctx, "s1"); got != nil {
		t.Fatal("deleted session found")
	}
	_ = st.Create(ctx, &Session{ID: "s2"}, 50*time.Millisecond)
	_ = st.Touch(ctx, "s2", time.Minute)
	time.Sleep(100 * time.Millisecond)
	if got, _ := st.Get(ctx, "s2"); got == nil {
		t.Fatal("touched session expired")
	}
	_ = st.Create(ctx, &Session{ID: "s3"}, 50*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	if got, _ := st.Get(ctx, "s3"); got != nil {
		t.Fatal("expired session found")
	}
}

func TestMemorySessions(t *testing.T) { testSessionStore(t, NewMemorySessions()) }

func TestRedisSessions(t *testing.T) {
	rs := redistest.Start(t)
	testSessionStore(t, NewRedisSessions(redis.Open(redis.Config{Addr: rs.Addr()}), "test:"))

	// Expected on instance A, answered on instance B.
	a := NewRedisSessions(redis.Open(redis.Config{Addr: rs.Addr()}), "test:")
	b := NewRedisSessions(redis.Open(redis.Config{Addr: rs.Addr()}), "test:")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = a.Expect(ctx, "s9", "q", time.Minute)
	_ = b.Deliver(ctx, "s9", "q", json.RawMessage(`{"result":9}`))
	_ = b.Deliver(ctx, "s9", "q", json.RawMessage(`{"result":"replayed"}`))
	if raw, err := a.Await(ctx, "s9", "q"); err != nil || string(raw) != `{"result":9}` {
		t.Fatalf("cross-instance %s %v", raw, err)
	}
	for _, k := range rs.Keys() {
		if !strings.HasPrefix(k, "test:") {
			t.Errorf("key %s outside prefix", k)
		}
	}
}

// Two app instances share Redis: the call waits on A while the client's
// reply to the confirmation is posted to B.
func TestElicitationAcrossInstances(t *testing.T) {
	rs := redistest.Start(t)
	var cnt counter
	mk := func() *httptest.Server {
		srv := newTestServer(Options{Sessions: NewRedisSessions(redis.Open(redis.Config{Addr: rs.Addr()}), "")},
			cnt.tool("del", Annotations{Destructive: true}, ConfirmInChat))
		hs := httptest.NewServer(srv)
		t.Cleanup(hs.Close)
		return hs
	}
	a, b := mk(), mk()

	c := &client{t: t, base: a.URL, token: rw, caps: formCaps()}
	c.answer = func(string, map[string]any) any {
		c.base = b.URL // the reply (and anything after) goes to instance B
		return map[string]any{"action": "accept", "content": map[string]any{"confirm": true}}
	}
	c.initialize()
	if out := c.call(1, "del", map[string]any{"id": 1}); out.Result.IsError || cnt.count() != 1 {
		t.Fatalf("%+v", out)
	}
}

// Mounted on a GoLaravel app, the SSE stream flushes through the app's
// response writer.
func TestMountOnGoLaravel(t *testing.T) {
	var cnt counter
	srv := newTestServer(Options{}, echoTool(), cnt.tool("del", Annotations{}, ConfirmInChat))
	app := golaravel.New()
	Mount(app, "/app/mcp", srv)
	hs := httptest.NewServer(app)
	t.Cleanup(hs.Close)

	c := &client{t: t, base: hs.URL + "/app/mcp", token: rw, caps: formCaps(), answer: func(string, map[string]any) any {
		return map[string]any{"action": "accept", "content": map[string]any{"confirm": true}}
	}}
	c.initialize()
	if out := c.call(1, "echo", map[string]any{"text": "hi"}); out.text() != "hi" {
		t.Fatalf("echo %+v", out)
	}
	if out := c.call(2, "del", map[string]any{"id": 1}); out.Result.IsError || !c.streamed || cnt.count() != 1 {
		t.Fatalf("del %+v", out)
	}
	req, _ := http.NewRequest(http.MethodGet, hs.URL+"/app/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+rw)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET %d", res.StatusCode)
	}
}
