// Command e2eserver runs the support chat and its guide on in-memory stores,
// for the Flutter client's end-to-end tests (clients/flutter). It is a test
// fixture: identity comes from "Authorization: Bearer <user>", the chat and
// the walk planner are scripted and voice notes are "transcribed" to a fixed
// text.
//
//	go run ./pkg/support/internal/e2eserver -addr 127.0.0.1:0
//
// It serves a web mount at /support, an app mount at /api/support (with
// SkipBroadcast, as a second mount of one service must be) and the guide's
// app mount at /api/support/guide, with two screens: invoice.new
// (/invoices/new) and invoice.list (/invoices). Test-only routes:
//
//   - POST /test/tickets/{id}/staff-reply hands the ticket to a person and
//     adds that person's message;
//   - POST /test/chat-script {"screen", "mode", "values"} makes the next chat
//     turn call find_screen, then start_walk with these, and answer
//     "I started it for you.";
//   - POST /test/plan-script queues its body, one raw plan object such as
//     {"result":"steps","steps":[...]}, as the next plan.
//   - GET /test/walks/{id} answers the walk's state and its action log,
//     {"state", "actions": [{"kind", "control", "do", "by", "detail"}]},
//     read from the guide's store.
//
// Without a script the chat answers a fixed text and the planner says the
// goal is reached ({"result":"done"}). It prints "LISTENING http://host:port"
// once it accepts requests.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/golaravel/golaravel/pkg/ai"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/support"
)

// Texts the Dart e2e test expects.
const (
	aiReply    = "Thanks, we are looking into it."
	transcript = "my printer jams on every receipt"
	staffReply = "Hi, I am Sam from support."
	walkReply  = "I started it for you."
	walkGoal   = "do what the user asked on this screen"
)

// scripted is an ai.Provider that serves queued replies in order and, when
// the queue is empty, the reply idle builds.
type scripted struct {
	mu    sync.Mutex
	queue []*ai.Response
	idle  func() *ai.Response
}

func (s *scripted) push(rs ...*ai.Response) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, rs...)
}

func (s *scripted) Complete(context.Context, ai.Request) (*ai.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return s.idle(), nil
	}
	r := s.queue[0]
	s.queue = s.queue[1:]
	return r, nil
}

// call is a reply holding one tool call.
func call(id, name string, args map[string]any) *ai.Response {
	return &ai.Response{ToolCalls: []ai.ToolCall{{ID: id, Name: name, Args: args}}}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	flag.Parse()

	svc := support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())
	chat := &scripted{idle: func() *ai.Response { return &ai.Response{Text: aiReply} }}
	planner := &scripted{idle: func() *ai.Response {
		return call("plan-idle", "plan", map[string]any{"result": "done"})
	}}
	svc.SetProvider(chat)
	speech := support.NewDefaultSpeechProcessor()
	speech.SetCustomHandler(func(_ context.Context, _ []byte, _, hint string) (string, string, string, error) {
		return transcript, "", hint, nil
	})
	svc.SetSpeechProcessor(speech)

	user := func(c *gcontext.Context) (*support.Identity, error) {
		key, ok := strings.CutPrefix(c.Header("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, nil // requireUser answers 401
		}
		return &support.Identity{UserKey: key, UserName: key}, nil
	}

	app := golaravel.New()
	support.Mount(app.Router, "/support", svc, support.Options{User: user})
	support.Mount(app.Router, "/api/support", svc, support.Options{User: user, SkipBroadcast: true})

	walks := guide.NewMemoryStore()
	g, err := guide.New(guide.Config{
		Store:   walks,
		Support: svc,
		Screens: []guide.Screen{
			{Key: "invoice.new", Title: "New invoice", Path: "/invoices/new", About: "Create an invoice for a customer."},
			{Key: "invoice.list", Title: "Invoices", Path: "/invoices", About: "See all invoices."},
		},
		Provider: func() ai.Provider { return planner },
	})
	if err != nil {
		log.Fatal(err)
	}
	svc.SetGuide(g)
	guide.Mount(app.Router, "/api/support/guide", g, guide.Options{User: user})

	app.Router.POST("/test/chat-script", func(c *gcontext.Context) error {
		var body struct{ Screen, Mode, Values string }
		if err := c.BindJSON(&body); err != nil || body.Screen == "" || body.Mode == "" {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "screen and mode are required"})
		}
		chat.push(
			call("chat-find", "find_screen", map[string]any{"query": body.Screen}),
			call("chat-start", "start_walk", map[string]any{
				"screen": body.Screen, "goal": walkGoal, "mode": body.Mode, "values": body.Values,
			}),
			&ai.Response{Text: walkReply},
		)
		return c.NoContent(http.StatusNoContent)
	})
	app.Router.POST("/test/plan-script", func(c *gcontext.Context) error {
		var plan map[string]any
		if err := c.BindJSON(&plan); err != nil || plan == nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "a plan object is required"})
		}
		planner.push(call("plan-scripted", "plan", plan))
		return c.NoContent(http.StatusNoContent)
	})

	app.Router.GET("/test/walks/{id}", func(c *gcontext.Context) error {
		id := c.Param("id")
		w, err := walks.Walk(c.Context(), id)
		if errors.Is(err, guide.ErrNotFound) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "not_found"})
		}
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		list, err := walks.Actions(c.Context(), id)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		actions := make([]map[string]string, 0, len(list))
		for _, a := range list {
			actions = append(actions, map[string]string{
				"kind": a.Kind, "control": a.Control, "do": a.Do, "by": a.By, "detail": a.Detail,
			})
		}
		return c.JSON(http.StatusOK, map[string]any{"state": w.State, "actions": actions})
	})

	app.Router.POST("/test/tickets/{id}/staff-reply", func(c *gcontext.Context) error {
		id := c.Param("id")
		if err := svc.EscalateToLive(c.Context(), id, "e2e"); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, support.ErrTicketNotFound) {
				status = http.StatusNotFound
			}
			return c.JSON(status, map[string]string{"error": err.Error()})
		}
		msg, err := svc.SendAgentMessage(c.Context(), id, "staff-1", "Sam", "", staffReply)
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return c.JSON(http.StatusOK, map[string]string{"id": msg.ID})
	})

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("LISTENING http://%s\n", ln.Addr())
	log.Fatal(http.Serve(ln, app))
}
