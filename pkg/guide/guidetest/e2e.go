package guidetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/ai"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

const (
	e2eUser   = "user-e2e-5521"
	e2eTenant = "tenant-e2e-9034"
	e2ePath   = "/invoices/new"
)

// RunChatToWalk runs one conversation from a chat message to a finished
// walk through the real HTTP routes of pkg/support and pkg/guide, with
// scripted AI providers: the chat turn finds a screen and starts a do-it
// walk; the browser asks for a plan, reports what it did and asks for a plan
// on the next page, which says the goal is reached; the ticket then holds
// the finished notice, a later chat turn hears of the ended walk, and the
// events came in order. walks and tickets are fresh, empty stores (memory or
// SQL, already migrated).
func RunChatToWalk(t *testing.T, walks guide.Store, tickets support.Store) {
	t.Helper()
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	ctx := context.Background()

	chatAI, planAI := ai.NewFake(), ai.NewFake()
	svc := support.NewService(tickets, support.NewKnowledgeBase())
	svc.SetProvider(chatAI)

	var mu sync.Mutex
	var events []any
	g, err := guide.New(guide.Config{
		Store:   walks,
		Support: svc,
		Screens: []guide.Screen{
			{Key: "invoice.new", Title: "New invoice", Path: e2ePath, About: "Create an invoice for a customer."},
			{Key: "invoice.list", Title: "Invoices", Path: "/invoices", About: "See all invoices."},
		},
		Provider: func() ai.Provider { return planAI },
		OnEvent:  func(e any) { mu.Lock(); events = append(events, e); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetGuide(g)

	user := func(c *gcontext.Context) (*support.Identity, error) {
		key := c.Header("X-User")
		if key == "" {
			return nil, errors.New("not signed in")
		}
		return &support.Identity{UserKey: key, UserName: "Ann", TenantID: c.Header("X-Tenant"), PanelID: "client"}, nil
	}
	r := router.New()
	support.Mount(r, "/support", svc, support.Options{User: user})
	guide.Mount(r, "/support/guide", g, guide.Options{User: user})

	owner := map[string]string{"X-User": e2eUser, "X-Tenant": e2eTenant}
	do := func(method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rd = bytes.NewReader(data)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		c := gcontext.NewContext()
		c.Reset(w, req)
		handlers := r.Match(req.Method, req.URL.Path, c)
		if handlers == nil {
			http.NotFound(w, req)
			return w
		}
		c.SetHandlers(handlers)
		if err := c.Next(); err != nil {
			t.Errorf("%s %s: handler error: %v", method, path, err)
		}
		return w
	}
	decode := func(w *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			t.Fatalf("body %q: %v", w.Body.String(), err)
		}
		return m
	}
	status := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status %d (%s), want %d", w.Code, w.Body.String(), want)
		}
	}
	call := func(id, name string, args map[string]any) *ai.Response {
		return &ai.Response{ToolCalls: []ai.ToolCall{{ID: id, Name: name, Args: args}}}
	}

	// 1. A first message opens the ticket.
	chatAI.Push(&ai.Response{Text: "Hello, how can I help?"})
	w := do("POST", "/support/tickets", owner, map[string]any{"message": "hi"})
	status(w, http.StatusCreated)
	if _, has := decode(w)["walk"]; has {
		t.Fatalf("a walk before any was started: %s", w.Body.String())
	}
	ticketID, _ := decode(w)["ticket"].(map[string]any)["id"].(string)
	if ticketID == "" {
		t.Fatalf("no ticket id: %s", w.Body.String())
	}

	// 2. The chat turn: find the screen, start a do-it walk, answer.
	chatAI.Push(call("c1", "find_screen", map[string]any{"query": "invoice"}))
	chatAI.Push(call("c2", "start_walk", map[string]any{
		"screen": "invoice.new", "goal": "make an invoice for Acme", "mode": "do", "values": "Price: 120",
	}))
	chatAI.Push(&ai.Response{Text: "I started it on the page for you."})
	w = do("POST", "/support/tickets/"+ticketID+"/messages", owner, map[string]any{"message": "make me an invoice for Acme, price 120"})
	status(w, http.StatusOK)
	walk, _ := decode(w)["walk"].(map[string]any)
	if walk == nil {
		t.Fatalf("the message answer has no walk: %s", w.Body.String())
	}
	walkID, _ := walk["id"].(string)
	if walkID == "" || walk["screen"] != "invoice.new" || walk["path"] != e2ePath || walk["mode"] != "do" || walk["state"] != "active" || walk["rev"] != float64(1) {
		t.Fatalf("walk in the answer: %v", walk)
	}
	if len(chatAI.Requests()) != 4 {
		t.Fatalf("chat provider calls: %d, want 4", len(chatAI.Requests()))
	}

	// The overlay finds the walk again after a page load.
	w = do("GET", "/support/guide/walk", owner, nil)
	status(w, http.StatusOK)
	if got, _ := decode(w)["walk"].(map[string]any); got == nil || got["id"] != walkID {
		t.Fatalf("GET walk: %s", w.Body.String())
	}

	// 3. The page reports its controls and gets steps.
	planAI.Push(&ai.Response{ToolCalls: []ai.ToolCall{{ID: "p1", Name: "plan", Args: map[string]any{
		"result": "steps",
		"steps": []any{
			map[string]any{"control": "price", "do": "fill", "value": "120", "say": "Type the price."},
			map[string]any{"control": "save", "do": "press", "say": "Save the invoice."},
		},
	}}}})
	page := map[string]any{
		"path": e2ePath,
		"controls": []any{
			map[string]any{"key": "price", "kind": "number", "label": "Price"},
			map[string]any{"key": "save", "kind": "button", "label": "Save", "commit": true},
		},
	}
	w = do("POST", "/support/guide/walks/"+walkID+"/plan", owner, page)
	status(w, http.StatusOK)
	plan := decode(w)
	steps, _ := plan["steps"].([]any)
	if plan["result"] != "steps" || len(steps) != 2 {
		t.Fatalf("plan: %s", w.Body.String())
	}
	if first, _ := steps[0].(map[string]any); first["control"] != "price" || first["value"] != "120" {
		t.Fatalf("first step: %v", first)
	}
	// What the planner was given: the goal, the values, the labels; never
	// the page path, the user, the tenant or the ticket.
	reqs := planAI.Requests()
	if len(reqs) != 1 {
		t.Fatalf("plan provider calls: %d", len(reqs))
	}
	prompt := reqs[0].Messages[0].Parts[0].Text
	for _, want := range []string{"make an invoice for Acme", "Price: 120", "New invoice", "Price"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("plan prompt lacks %q", want)
		}
	}
	for _, secret := range []string{e2ePath, e2eUser, e2eTenant, ticketID, "Ann"} {
		if strings.Contains(prompt, secret) || strings.Contains(reqs[0].System, secret) {
			t.Errorf("plan request holds %q", secret)
		}
	}

	// Someone else's walk is the same 404 as an unknown one.
	other := map[string]string{"X-User": "somebody-else", "X-Tenant": e2eTenant}
	wo := do("POST", "/support/guide/walks/"+walkID+"/plan", other, page)
	wu := do("POST", "/support/guide/walks/W-unknown/plan", other, page)
	status(wo, http.StatusNotFound)
	if wo.Body.String() != wu.Body.String() {
		t.Errorf("foreign walk %q differs from unknown walk %q", wo.Body.String(), wu.Body.String())
	}

	// 4. The overlay reports its actions: the fill by the AI, the press by
	// the user (the "Press it" button).
	w = do("POST", "/support/guide/walks/"+walkID+"/actions", owner, map[string]any{"actions": []any{
		map[string]any{"kind": "step", "control": "price", "do": "fill", "by": "ai", "detail": "done"},
		map[string]any{"kind": "step", "control": "save", "do": "press", "by": "user", "detail": "done"},
	}})
	status(w, http.StatusNoContent)
	stored, err := walks.Actions(ctx, walkID)
	if err != nil || len(stored) != 2 {
		t.Fatalf("stored actions: %d, %v", len(stored), err)
	}
	// Both rows carry the same time, so their order is not fixed.
	by := map[string]string{}
	for _, a := range stored {
		by[a.Control] = a.By
	}
	if by["price"] != guide.ActorAI || by["save"] != guide.ActorUser {
		t.Fatalf("stored actions by control: %v", by)
	}

	// 5. The next page says the goal is reached.
	planAI.Push(call("p2", "plan", map[string]any{"result": "done"}))
	w = do("POST", "/support/guide/walks/"+walkID+"/plan", owner, map[string]any{
		"path":     "/invoices/17",
		"controls": []any{map[string]any{"key": "back", "kind": "link", "label": "All invoices"}},
		"done":     []any{"price", "save"},
		"status":   "Invoice saved.",
	})
	status(w, http.StatusOK)
	if decode(w)["result"] != "done" {
		t.Fatalf("second plan: %s", w.Body.String())
	}
	if last := planAI.Requests()[1].Messages[0].Parts[0].Text; !strings.Contains(last, "Invoice saved.") || !strings.Contains(last, "already done: price, save") {
		t.Errorf("second plan prompt: %s", last)
	}

	// The walk is over: the walk route and the plan route say so.
	w = do("GET", "/support/guide/walk", owner, nil)
	status(w, http.StatusOK)
	if decode(w)["walk"] != nil {
		t.Errorf("walk after done: %s", w.Body.String())
	}
	status(do("POST", "/support/guide/walks/"+walkID+"/plan", owner, page), http.StatusNotFound)

	// 6. The ticket holds the finished notice, once.
	tk, err := tickets.GetTicket(ctx, ticketID)
	if err != nil {
		t.Fatal(err)
	}
	notices := 0
	for _, m := range tk.Messages {
		if m.SenderType == "system" && m.Content == "Finished: New invoice" {
			notices++
		}
	}
	if notices != 1 {
		t.Errorf("finished notices: %d, want 1", notices)
	}

	// 7. The next chat turn hears of the ended walk, and no walk comes back.
	chatAI.Push(&ai.Response{Text: "You are welcome."})
	w = do("POST", "/support/tickets/"+ticketID+"/messages", owner, map[string]any{"message": "thanks"})
	status(w, http.StatusOK)
	if _, has := decode(w)["walk"]; has {
		t.Errorf("walk in the answer after done: %s", w.Body.String())
	}
	creqs := chatAI.Requests()
	if sys := creqs[len(creqs)-1].System; !strings.Contains(sys, "The last walk ended: done.") {
		t.Errorf("system text lacks the ended walk: %s", sys)
	}

	// 8. Events, in order: started, the two reported actions, the end, and the
	// end's log entry.
	mu.Lock()
	defer mu.Unlock()
	var got []string
	for _, e := range events {
		switch ev := e.(type) {
		case guide.WalkStartedEvent:
			got = append(got, "started")
		case guide.WalkEndedEvent:
			got = append(got, "ended:"+ev.Walk.State)
		case guide.ActionEvent:
			got = append(got, ev.Action.Kind+":"+ev.Action.By+":"+ev.Action.Detail)
		default:
			t.Errorf("unexpected event %T", e)
		}
	}
	want := "started step:ai:done step:user:done ended:done end:ai:done"
	if strings.Join(got, " ") != want {
		t.Errorf("events: %s\nwant:   %s", strings.Join(got, " "), want)
	}
}
