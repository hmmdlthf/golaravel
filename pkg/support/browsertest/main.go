// Command browsertest is the page the chat widget's browser check (check.js)
// runs against: the support chat with memory stores, a signed-in user taken
// from the page's ?as=, and a scripted assistant that thinks and writes at a
// steady pace, so every moment of an answer can be looked at. It prints
// "URL http://host:port" on the first line of stdout.
//
// What the assistant does depends on a word in the message: "owes" looks up a
// screen and answers with lists, "slow" writes for a long time, "wrong" asks
// one question, "several" asks more, "person" hands over, "broken" fails, and
// "cut" loses the connection once while it writes. GET /demo/staff?ticket=
// answers as a person. The page takes ?lang=, ?dark=1 and ?big=1 (text that
// makes the page itself long).
//
//	go run ./pkg/support/browsertest -addr 127.0.0.1:18432
//	node pkg/support/browsertest/check.js http://127.0.0.1:18432
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
	"github.com/hmmdlthf/golaravel/pkg/guide"
	"github.com/hmmdlthf/golaravel/pkg/middleware"
	"github.com/hmmdlthf/golaravel/pkg/support"
)

const (
	chatPrefix  = "/support"
	guidePrefix = "/support/guide"
	userCookie  = "demo_user"
	pace        = 45 * time.Millisecond // between two words
	thinks      = 500 * time.Millisecond
)

const owes = `Open **Who owes**. It lists every student with money outstanding on the last day of your dates, how late each amount is, and what to do next.

Two related screens may also help:

- **What is owed, by age** groups the same money by how late it is.
- **Students** shows what each student owes, with their deferred revenue.

1. Set your date range.
2. Check the total.

Check your date range first, because the list uses its last day.`

// scripted is the assistant.
type scripted struct{}

func (s scripted) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	return s.Stream(ctx, req, func(string) {})
}

func (scripted) Stream(ctx context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	if err := sleep(ctx, thinks); err != nil {
		return nil, err
	}
	asked, results := "", 0
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			if p.ToolResult != nil {
				results++
			} else if m.Role == "user" && p.Text != "" {
				asked, results = strings.ToLower(p.Text), 0
			}
		}
	}
	call := func(name string, args map[string]any) (*ai.Response, error) {
		return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{ID: fmt.Sprintf("call-%d", results), Name: name, Args: args}}}, nil
	}
	write := func(text string) (*ai.Response, error) {
		for _, word := range strings.SplitAfter(text, " ") {
			if err := sleep(ctx, pace); err != nil {
				return nil, err
			}
			onText(word)
		}
		return &ai.Response{Text: text, StopReason: "end_turn"}, nil
	}
	ask := func(questions ...any) (*ai.Response, error) {
		return call("ask_user", map[string]any{"intro": "I can write this down for the team.", "questions": questions})
	}
	switch {
	case strings.Contains(asked, "owes") && results == 0:
		return call("find_screen", map[string]any{"query": "who owes money"})
	case strings.Contains(asked, "owes") && results == 1:
		return call("screen_details", map[string]any{"screen": "owes"})
	case strings.Contains(asked, "owes"):
		return write(owes)
	case strings.Contains(asked, "slow"):
		return write(strings.Repeat("This is one more line of a long answer.\n\n", 40))
	case strings.Contains(asked, "wrong"):
		return ask(map[string]any{"question": "Where did you see it?", "options": []any{"Revenue", "Who owes", "Somewhere else"}})
	case strings.Contains(asked, "several"):
		return ask(
			map[string]any{"question": "What should it show?", "options": []any{"Sales", "Stock"}, "multiple": true},
			map[string]any{"question": "Who sees it?", "options": []any{"Owners", "Everyone"}},
			map[string]any{"question": "By when?"},
		)
	case strings.Contains(asked, "person") && results == 0:
		return call("hand_to_human", map[string]any{"reason": "asked for a person"})
	case strings.Contains(asked, "broken"):
		return nil, errors.New("the model is down")
	}
	return write("I read: " + asked)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func identity(c *gcontext.Context) (*support.Identity, error) {
	key, err := c.Cookie(userCookie)
	if err != nil || key == "" {
		return nil, nil
	}
	return &support.Identity{UserKey: key, UserName: "Demo"}, nil
}

// cut loses the connection of a user's first turn whose name holds "cut",
// after a few events.
var cut = struct {
	sync.Mutex
	users map[string]bool
}{users: map[string]bool{}}

type cutWriter struct {
	http.ResponseWriter
	left int
}

func (w *cutWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *cutWriter) Write(b []byte) (int, error) {
	if w.left--; w.left < 0 {
		return 0, errors.New("cut")
	}
	return w.ResponseWriter.Write(b)
}

func cutOnce(c *gcontext.Context) error {
	id, _ := identity(c)
	if id == nil || c.Request.Method != http.MethodPost || !strings.Contains(id.UserKey, "cut") {
		return c.Next()
	}
	cut.Lock()
	first := !cut.users[id.UserKey]
	cut.users[id.UserKey] = true
	cut.Unlock()
	if first {
		c.Response.ResponseWriter = &cutWriter{ResponseWriter: c.Response.ResponseWriter, left: 5}
	}
	return c.Next()
}

func page(c *gcontext.Context) error {
	if as := c.Query("as"); as != "" {
		c.SetCookie(userCookie, as, 3600, "/", "", false, true)
	}
	var widget bytes.Buffer
	if err := support.Widget(support.WidgetProps{
		Endpoint: chatPrefix, Lang: c.Query("lang"), Title: c.Query("title"), Guide: guidePrefix,
		Suggestions: []support.Suggestion{
			{Text: "Which student owes money?", Icon: "search"},
			{Text: "Something looks wrong", Icon: "flag"},
			{Text: "What is deferred revenue?", Icon: "book"},
		},
	}).Render(c.Context(), &widget); err != nil {
		return err
	}
	class, style := "", "margin:24px;font-family:sans-serif"
	if c.Query("dark") == "1" {
		class, style = "dark", style+";background:#020617;color:#fff"
	}
	body := "<h1>Overview</h1>"
	if c.Query("big") == "1" {
		body += strings.Repeat("<p>One line of the page.</p>", 100)
	}
	return c.HTML(http.StatusOK, `<!DOCTYPE html>
<html lang="en" class="`+class+`"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>`+html.EscapeString("Chat")+`</title></head><body style="`+style+`">`+body+widget.String()+`</body></html>`)
}

func newApp() (http.Handler, error) {
	svc := support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())
	provider := scripted{}
	svc.SetProvider(provider)
	g, err := guide.New(guide.Config{
		Store: guide.NewMemoryStore(), Support: svc, Provider: func() ai.Provider { return provider },
		Screens: []guide.Screen{{Key: "owes", Title: "Who owes", Path: "/", About: "Students who owe money."}},
	})
	if err != nil {
		return nil, err
	}
	svc.SetGuide(g)
	app := golaravel.New()
	app.Use(cutOnce)
	app.Use(middleware.CSRF())
	support.Mount(app, chatPrefix, svc, support.Options{User: identity, Hub: broadcast.NewHub(), MaxMessageLen: 2000})
	guide.Mount(app, guidePrefix, g, guide.Options{User: identity})
	app.GET("/", page)
	app.GET("/demo/staff", func(c *gcontext.Context) error {
		msg, err := svc.SendAgentMessage(c.Context(), c.Query("ticket"), "staff-1", "Sam", "", "Hi, I am Sam. I will look into it.")
		if err != nil {
			return err
		}
		return c.JSON(http.StatusOK, map[string]string{"id": msg.ID})
	})
	return app, nil
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "address to listen on")
	flag.Parse()
	app, err := newApp()
	if err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("URL http://%s\n", ln.Addr())
	srv := &http.Server{Handler: app, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}
