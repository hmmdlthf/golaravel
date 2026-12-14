// Command e2eserver runs the support chat on an in-memory store, for the
// Flutter client's end-to-end tests (clients/flutter). It is a test fixture:
// identity comes from "Authorization: Bearer <user>", the AI is scripted and
// voice notes are "transcribed" to a fixed text.
//
//	go run ./pkg/support/internal/e2eserver -addr 127.0.0.1:0
//
// It serves a web mount at /support and an app mount at /api/support (with
// SkipBroadcast, as a second mount of one service must be), and one
// test-only route: POST /test/tickets/{id}/staff-reply hands the ticket to a
// person and adds that person's message. It prints
// "LISTENING http://host:port" once it accepts requests.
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

	"github.com/golaravel/golaravel/pkg/ai"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/support"
)

// Texts the Dart e2e test expects.
const (
	aiReply    = "Thanks, we are looking into it."
	transcript = "my printer jams on every receipt"
	staffReply = "Hi, I am Sam from support."
)

// endlessFake is an ai.Fake that never runs out: it queues aiReply before
// every call.
type endlessFake struct{ f *ai.Fake }

func (e endlessFake) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	e.f.Push(&ai.Response{Text: aiReply})
	return e.f.Complete(ctx, req)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	flag.Parse()

	svc := support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())
	svc.SetProvider(endlessFake{ai.NewFake()})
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
