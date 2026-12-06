package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func approvalURL(r *http.Request, c *Caller, a *Approval) string {
	return "https://example.test/app/ai-requests/" + a.ID
}

// confirmServer runs srv over real HTTP (elicitation needs a second request
// while the first is open).
func confirmServer(t *testing.T, opts Options, tools ...Tool) (*Server, *httptest.Server) {
	srv := newTestServer(opts, tools...)
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	return srv, hs
}

func TestConfirmNoneAndByClientRunDirectly(t *testing.T) {
	var cnt counter
	var recs []CallRecord
	_, hs := confirmServer(t, Options{Audit: func(_ context.Context, _ *Caller, r CallRecord) { recs = append(recs, r) }},
		cnt.tool("write", Annotations{}, ConfirmDefault),
		cnt.tool("del", Annotations{Destructive: true}, ConfirmDefault),
		cnt.tool("forced_none", Annotations{Destructive: true}, ConfirmNone),
	)
	c := &client{t: t, base: hs.URL, token: rw, caps: formCaps(), answer: func(string, map[string]any) any {
		t.Error("asked the user")
		return nil
	}}
	c.initialize()
	for i, name := range []string{"write", "del", "forced_none"} {
		if out := c.call(i+1, name, map[string]any{"id": 1}); out.Result.IsError {
			t.Fatalf("%s: %+v", name, out)
		}
	}
	if cnt.count() != 3 || c.streamed {
		t.Fatalf("runs %d streamed %v", cnt.count(), c.streamed)
	}
	if recs[0].Confirm != ConfirmByClient || recs[1].Confirm != ConfirmByClient || recs[2].Confirm != ConfirmNone {
		t.Fatalf("levels %v %v %v", recs[0].Confirm, recs[1].Confirm, recs[2].Confirm)
	}
}

func TestConfirmInChat(t *testing.T) {
	var cnt counter
	_, hs := confirmServer(t, Options{Confirm: ConfirmPolicy{Destructive: ConfirmInChat}},
		cnt.tool("items_delete", Annotations{Destructive: true}, ConfirmDefault))

	var asked []map[string]any
	var mu sync.Mutex
	answer := "yes"
	c := &client{t: t, base: hs.URL, token: rw, caps: formCaps(), answer: func(method string, p map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		if method != "elicitation/create" {
			t.Errorf("method %s", method)
		}
		asked = append(asked, p)
		switch answer {
		case "yes":
			return map[string]any{"action": "accept", "content": map[string]any{"confirm": true}}
		case "unchecked":
			return map[string]any{"action": "accept", "content": map[string]any{"confirm": false}}
		default:
			return map[string]any{"action": answer}
		}
	}}
	c.initialize()

	if out := c.call(1, "items_delete", map[string]any{"id": 7}); out.Result.IsError || out.text() != "done 7" {
		t.Fatalf("accepted: %+v", out)
	}
	if cnt.count() != 1 || !c.streamed {
		t.Fatalf("runs %d streamed %v", cnt.count(), c.streamed)
	}
	if asked[0]["message"] != "Delete item #7?" || asked[0]["mode"] != "form" {
		t.Fatalf("elicitation params %+v", asked[0])
	}
	for _, a := range []string{"decline", "cancel", "unchecked"} {
		answer = a
		out := c.call(2, "items_delete", map[string]any{"id": 8})
		if !out.Result.IsError || !strings.Contains(out.text(), "declined") {
			t.Fatalf("%s: %+v", a, out)
		}
	}
	if cnt.count() != 1 {
		t.Fatalf("declined calls ran: %d", cnt.count())
	}
}

func TestConfirmInChatWithoutAnswerTimesOut(t *testing.T) {
	var cnt counter
	_, hs := confirmServer(t, Options{ConfirmTimeout: 200 * time.Millisecond},
		cnt.tool("x", Annotations{}, ConfirmInChat))
	c := &client{t: t, base: hs.URL, token: rw, caps: formCaps(), answer: func(string, map[string]any) any { return nil }}
	c.initialize()
	out := c.call(1, "x", map[string]any{"id": 1})
	if !out.Result.IsError || !strings.Contains(out.text(), "did not answer") || cnt.count() != 0 {
		t.Fatalf("%+v", out)
	}
}

func TestConfirmInChatFallsBackWithoutElicitation(t *testing.T) {
	// No ApprovalURL: the fallback is the client's own prompt.
	var cnt counter
	_, hs := confirmServer(t, Options{}, cnt.tool("x", Annotations{}, ConfirmInChat))
	c := &client{t: t, base: hs.URL, token: rw}
	c.initialize()
	if out := c.call(1, "x", map[string]any{"id": 1}); out.Result.IsError || cnt.count() != 1 {
		t.Fatalf("by client: %+v", out)
	}

	// With approvals set up, the fallback is the panel.
	var cnt2 counter
	_, hs2 := confirmServer(t, Options{ApprovalURL: approvalURL}, cnt2.tool("x", Annotations{}, ConfirmInChat))
	c2 := &client{t: t, base: hs2.URL, token: rw}
	c2.initialize()
	out := c2.call(1, "x", map[string]any{"id": 1})
	if !out.Result.IsError || !strings.Contains(out.text(), "https://example.test/app/ai-requests/") || cnt2.count() != 0 {
		t.Fatalf("panel fallback: %+v", out)
	}

	// A form-capable client in a batch cannot be asked either.
	srv3 := newTestServer(Options{}, cnt.tool("y", Annotations{}, ConfirmInChat))
	rec := do(t, srv3, rw, "["+callBody(1, "y", map[string]any{"id": 2})+"]", nil)
	if !strings.Contains(rec.Body.String(), `"done 2"`) {
		t.Fatalf("batch: %s", rec.Body.String())
	}
}

func approvalID(t *testing.T, srv *Server, text string) string {
	t.Helper()
	i := strings.Index(text, "/ai-requests/")
	if i < 0 {
		t.Fatalf("no link in %q", text)
	}
	id := text[i+len("/ai-requests/"):]
	if j := strings.IndexAny(id, " \n"); j >= 0 {
		id = id[:j]
	}
	return id
}

func TestConfirmInPanelLinkAndRetry(t *testing.T) {
	var cnt counter
	srv, hs := confirmServer(t, Options{ApprovalURL: approvalURL, Confirm: ConfirmPolicy{Default: ConfirmInPanel}},
		cnt.tool("payout_request", Annotations{}, ConfirmDefault))
	c := &client{t: t, base: hs.URL, token: rw} // no elicitation
	c.initialize()
	ctx := context.Background()

	out := c.call(1, "payout_request", map[string]any{"id": 5})
	if !out.Result.IsError || !strings.Contains(out.text(), "same arguments") {
		t.Fatalf("first call: %+v", out)
	}
	id := approvalID(t, srv, out.text())

	// Retrying before approval returns the same pending request.
	out = c.call(2, "payout_request", map[string]any{"id": 5})
	if approvalID(t, srv, out.text()) != id || cnt.count() != 0 {
		t.Fatalf("retry while pending: %+v", out)
	}
	pending, _ := srv.Approvals().Pending(ctx, ApprovalFilter{UserID: "alice"})
	if len(pending) != 1 || pending[0].Summary != "Delete item #5" || pending[0].ClientName != "TestAI" {
		t.Fatalf("pending %+v", pending)
	}

	// Only the requesting user can decide; the model has no tool for it.
	if err := srv.Approve(ctx, id, "mallory"); !errors.Is(err, ErrApprovalForbidden) {
		t.Fatalf("other user: %v", err)
	}
	if err := srv.Approve(ctx, id, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := srv.Approve(ctx, id, "alice"); !errors.Is(err, ErrApprovalNotPending) {
		t.Fatalf("twice: %v", err)
	}

	// Different arguments are not covered by the approval.
	out = c.call(3, "payout_request", map[string]any{"id": 6})
	if !out.Result.IsError || approvalID(t, srv, out.text()) == id || cnt.count() != 0 {
		t.Fatalf("changed args ran: %+v", out)
	}
	// Another caller (another AI app of the same user) is not covered.
	other := &client{t: t, base: hs.URL, token: rw + ":other-tenant"}
	other.initialize()
	if out = other.call(4, "payout_request", map[string]any{"id": 5}); !out.Result.IsError || cnt.count() != 0 {
		t.Fatalf("other caller ran: %+v", out)
	}

	// The same call runs, once.
	if out = c.call(5, "payout_request", map[string]any{"id": 5}); out.Result.IsError || cnt.count() != 1 {
		t.Fatalf("approved call: %+v", out)
	}
	out = c.call(6, "payout_request", map[string]any{"id": 5})
	if !out.Result.IsError || approvalID(t, srv, out.text()) == id || cnt.count() != 1 {
		t.Fatalf("replay ran: %+v", out)
	}

	// A rejection is reported and sticks.
	id2 := approvalID(t, srv, out.text())
	if err := srv.Reject(ctx, id2, "alice"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if out = c.call(7, "payout_request", map[string]any{"id": 5}); !strings.Contains(out.text(), "rejected") || cnt.count() != 1 {
			t.Fatalf("rejected: %+v", out)
		}
	}
}

func TestConfirmInPanelExpiry(t *testing.T) {
	var cnt counter
	srv, hs := confirmServer(t, Options{ApprovalURL: approvalURL, ApprovalTTL: 150 * time.Millisecond},
		cnt.tool("x", Annotations{}, ConfirmInPanel))
	c := &client{t: t, base: hs.URL, token: rw}
	out := c.call(1, "x", map[string]any{"id": 1}) // stateless: also fine
	id := approvalID(t, srv, out.text())
	time.Sleep(200 * time.Millisecond)
	if err := srv.Approve(context.Background(), id, "alice"); !errors.Is(err, ErrApprovalNotPending) {
		t.Fatalf("approve expired: %v", err)
	}
	out = c.call(2, "x", map[string]any{"id": 1})
	if approvalID(t, srv, out.text()) == id {
		t.Fatal("expired approval reused")
	}
	_ = srv.Approve(context.Background(), approvalID(t, srv, out.text()), "alice")
	time.Sleep(200 * time.Millisecond) // approved, then unused too long
	if out = c.call(3, "x", map[string]any{"id": 1}); !out.Result.IsError || cnt.count() != 0 {
		t.Fatalf("stale approval ran: %+v", out)
	}
}

func TestConfirmInPanelWithURLElicitation(t *testing.T) {
	var cnt counter
	var srv *Server
	srv, hs := confirmServer(t, Options{ApprovalURL: approvalURL},
		cnt.tool("payout_request", Annotations{}, ConfirmInPanel))

	decision := "approve"
	c := &client{t: t, base: hs.URL, token: rw, caps: urlCaps()}
	c.answer = func(method string, p map[string]any) any {
		if p["mode"] != "url" || !strings.HasPrefix(p["url"].(string), "https://example.test/app/ai-requests/") || p["elicitationId"] == "" {
			t.Errorf("params %+v", p)
		}
		id := p["elicitationId"].(string)
		if decision == "decline" {
			return map[string]any{"action": "decline"}
		}
		// The user opens the link and decides in the panel a moment later.
		go func() {
			time.Sleep(100 * time.Millisecond)
			if decision == "approve" {
				_ = srv.Approve(context.Background(), id, "alice")
			} else {
				_ = srv.Reject(context.Background(), id, "alice")
			}
		}()
		return map[string]any{"action": "accept"}
	}
	c.initialize()

	if out := c.call(1, "payout_request", map[string]any{"id": 1}); out.Result.IsError || cnt.count() != 1 {
		t.Fatalf("approved: %+v", out)
	}
	c.mu.Lock()
	if len(c.notifications) != 1 || c.notifications[0] != "notifications/elicitation/complete" {
		t.Fatalf("notifications %v", c.notifications)
	}
	c.mu.Unlock()

	decision = "reject"
	if out := c.call(2, "payout_request", map[string]any{"id": 2}); !strings.Contains(out.text(), "rejected") || cnt.count() != 1 {
		t.Fatalf("rejected: %+v", out)
	}
	decision = "decline"
	if out := c.call(3, "payout_request", map[string]any{"id": 3}); !strings.Contains(out.text(), "declined") || cnt.count() != 1 {
		t.Fatalf("declined: %+v", out)
	}
	// A declined link cannot be approved afterwards and run on retry.
	pending, _ := srv.Approvals().Pending(context.Background(), ApprovalFilter{})
	if len(pending) != 0 {
		t.Fatalf("still pending: %+v", pending)
	}
}

func TestConfirmInPanelNotConfigured(t *testing.T) {
	var cnt counter
	srv := newTestServer(Options{}, cnt.tool("x", Annotations{}, ConfirmInPanel))
	out := call(t, srv, rw, "x", map[string]any{"id": 1})
	if !out.Result.IsError || !strings.Contains(out.text(), "not set up") || cnt.count() != 0 {
		t.Fatalf("%+v", out)
	}
}

func TestElicitFromHandler(t *testing.T) {
	_, hs := confirmServer(t, Options{}, Tool{Name: "ask", Annotations: Annotations{ReadOnly: true},
		Handle: func(ctx context.Context, c *Caller, a Args) (Result, error) {
			ans, err := Elicit(ctx, "Which colour?", Object(map[string]Schema{"colour": String("")}, "colour"))
			if errors.Is(err, ErrElicitationUnsupported) {
				return Text("cannot ask"), nil
			}
			if err != nil {
				return Result{}, err
			}
			return Text(Args(ans.Content).String("colour")), nil
		}})
	c := &client{t: t, base: hs.URL, token: rw, caps: formCaps(), answer: func(string, map[string]any) any {
		return map[string]any{"action": "accept", "content": map[string]any{"colour": "teal"}}
	}}
	c.initialize()
	if out := c.call(1, "ask", nil); out.text() != "teal" {
		t.Fatalf("%+v", out)
	}
	plain := &client{t: t, base: hs.URL, token: rw}
	plain.initialize()
	if out := plain.call(1, "ask", nil); out.text() != "cannot ask" {
		t.Fatalf("%+v", out)
	}
}

func TestConfirmLevelResolution(t *testing.T) {
	s := NewServer(Options{Confirm: ConfirmPolicy{Default: ConfirmInChat, Destructive: ConfirmInPanel}})
	cases := []struct {
		t    Tool
		want Confirm
	}{
		{Tool{Annotations: Annotations{ReadOnly: true}}, ConfirmNone},
		{Tool{Annotations: Annotations{ReadOnly: true}, Confirm: ConfirmInPanel}, ConfirmInPanel},
		{Tool{}, ConfirmInChat},
		{Tool{Annotations: Annotations{Destructive: true}}, ConfirmInPanel},
		{Tool{Annotations: Annotations{Destructive: true}, Confirm: ConfirmByClient}, ConfirmByClient},
	}
	for i, c := range cases {
		if got := s.confirmLevel(&c.t); got != c.want {
			t.Errorf("%d: %v, want %v", i, got, c.want)
		}
	}
	if got := NewServer(Options{}).confirmLevel(&Tool{Annotations: Annotations{Destructive: true}}); got != ConfirmByClient {
		t.Errorf("zero policy: %v", got)
	}
	if NewServer(Options{}).fallbackLevel() != ConfirmByClient || NewServer(Options{ApprovalURL: approvalURL}).fallbackLevel() != ConfirmInPanel {
		t.Error("fallback defaults")
	}
}
