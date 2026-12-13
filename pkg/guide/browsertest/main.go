// Command browsertest is the demo application the guide overlay's browser
// check (check.js) runs against. It mounts the support chat and the guide
// with memory stores, a signed-in user taken from a cookie (set by /login,
// so every check has its own user), and a scripted AI provider, so runs are
// repeatable. It prints "URL http://host:port" on the first line of stdout.
//
//	go run ./pkg/guide/browsertest -addr 127.0.0.1:18431
//	node pkg/guide/browsertest/check.js http://127.0.0.1:18431
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/broadcast"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/middleware"
	"github.com/golaravel/golaravel/pkg/support"
)

const (
	chatPrefix  = "/support"
	guidePrefix = "/support/guide"
	userCookie  = "demo_user"
)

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
	fmt.Printf("URL http://%s\n", ln.Addr().String())
	_ = os.Stdout.Sync()
	srv := &http.Server{Handler: app, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.Serve(ln))
}

// identity is the signed-in user: the demo_user cookie, else "demo".
func identity(c *gcontext.Context) (*support.Identity, error) {
	key, err := c.Cookie(userCookie)
	if err != nil || key == "" {
		key = "demo"
	}
	return &support.Identity{UserKey: key, UserName: "Demo", TenantID: "", PanelID: "client"}, nil
}

func newApp() (*golaravel.Engine, error) {
	svc := support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())
	provider := scripted{}
	svc.SetProvider(provider)
	g, err := guide.New(guide.Config{
		Support: svc,
		Screens: []guide.Screen{{
			Key: "products.create", Title: "Add a product", Path: "/products/new",
			About: "Create a product: name, price, category, then save.",
		}},
		Provider: func() ai.Provider { return provider },
	})
	if err != nil {
		return nil, err
	}
	svc.SetGuide(g)

	app := golaravel.New()
	app.Use(middleware.CSRF())
	support.Mount(app, chatPrefix, svc, support.Options{User: identity, Hub: broadcast.NewHub()})
	guide.Mount(app, guidePrefix, g, guide.Options{User: identity})

	app.GET("/login", login)
	app.GET("/", func(c *gcontext.Context) error {
		return page(c, "Dashboard", `<h1>Dashboard</h1><p>Welcome.</p>`)
	})
	app.GET("/other", func(c *gcontext.Context) error {
		return page(c, "Other", `<h1>Other page</h1>`)
	})
	app.GET("/products/new", productForm)
	app.POST("/products/new", func(c *gcontext.Context) error {
		if c.Query("slow") == "1" { // a slow save, for the slow-submit check
			time.Sleep(2500 * time.Millisecond)
		}
		return c.Redirect(http.StatusSeeOther, "/products/1")
	})
	app.GET("/products/1", func(c *gcontext.Context) error {
		return page(c, "Product", `<h1>Product</h1><p data-guide-status>Saved.</p>
<button type="button" data-guide="delete">Delete</button>`)
	})
	return app, nil
}

// login signs the browser in as ?as= and goes on to ?to= (a local path).
func login(c *gcontext.Context) error {
	as := c.Query("as")
	if as == "" {
		as = "demo"
	}
	c.SetCookie(userCookie, as, 3600, "/", "", false, true)
	to := c.Query("to")
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") {
		to = "/"
	}
	return c.Redirect(http.StatusSeeOther, to)
}

// productForm is the walk's screen. ?ticked=1 ticks Active, ?slow=1 makes
// the save slow, ?odd=1 adds a select with 60 options and a submit button
// whose kind is overridden as a link, ?ajax=1 makes the page's own script
// cancel the submit, save with fetch and then load the result page.
func productForm(c *gcontext.Context) error {
	token, _ := c.Get(middleware.CSRFContextKey)
	tok, _ := token.(string)
	action, ticked, odd, script := "/products/new", "", "", ""
	if c.Query("slow") == "1" {
		action += "?slow=1"
	}
	if c.Query("ticked") == "1" {
		ticked = " checked"
	}
	if c.Query("odd") == "1" {
		var opts strings.Builder
		for i := 1; i <= 60; i++ {
			fmt.Fprintf(&opts, "<option>Size %d</option>", i)
		}
		odd = `<p><label for="big">Size</label> <select id="big" data-guide="big">` + opts.String() + `</select>
<button type="submit" form="none" data-guide="odd-submit" data-guide-kind="link">Odd</button></p>`
	}
	if c.Query("ajax") == "1" { // test code for this demo only
		script = `<script>
document.querySelector("form").addEventListener("submit", function (e) {
  e.preventDefault();
  fetch(e.target.action, { method: "POST", body: new FormData(e.target), credentials: "same-origin" }).then(function () {
    setTimeout(function () { location.href = "/products/1"; }, 300);
  });
});
</script>`
	}
	return page(c, "New product", `<h1>New product</h1>`+odd+`
<form method="post" action="`+action+`">
<input type="hidden" name="_token" value="`+html.EscapeString(tok)+`">
<p><label for="name">Name &lt;b&gt;bold&lt;/b&gt;</label> <input id="name" name="name" data-guide="name"></p>
<p><label for="price">Price</label> <input id="price" name="price" type="number" data-guide="price"></p>
<p><label for="category">Category</label>
<select id="category" name="category" data-guide="category">
<option value="" disabled selected hidden>Choose one</option><option>Mugs</option><option>Plates</option>
</select></p>
<p><label><input type="checkbox" name="active" data-guide="active"`+ticked+`> Active</label></p>
<p><label for="secret">Secret</label> <input id="secret" name="secret" type="password" data-guide="secret"></p>
<div data-guide="notes" data-guide-kind="custom" data-guide-label="Notes"><div contenteditable="true">Draft notes</div></div>
<p><input data-guide="ghost" aria-label="Ghost" style="display:none">
<input data-guide="locked" aria-label="Locked" disabled>
<input data-guide="bad key!" aria-label="Bad key"></p>
<p><button type="button" data-guide="add-row" data-guide-safe>Add row</button>
<button type="submit" data-guide="save">Save</button></p>
</form>`+script)
}

// page renders body inside the layout: a nav with one marked link to the
// form and one unmarked link, and the chat widget in the ?lang= language.
func page(c *gcontext.Context, title, body string) error {
	var widget bytes.Buffer
	props := support.WidgetProps{Endpoint: chatPrefix, Lang: c.Query("lang"), Guide: guidePrefix}
	if err := support.Widget(props).Render(c.Context(), &widget); err != nil {
		return err
	}
	return c.HTML(http.StatusOK, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>`+html.EscapeString(title)+`</title></head>
<body style="font-family:sans-serif;margin:24px">
<nav><a href="/products/new" data-guide="nav-products">Products</a> | <a href="/other">Other</a></nav>
`+body+`
`+widget.String()+`
</body></html>`)
}

// scripted is the demo's AI provider. In a chat turn it starts a walk when
// the user asks to "add a product"; asked for a plan, it reads the controls
// of the DATA block and plans the next steps toward adding a product.
type scripted struct{}

func (scripted) Complete(_ context.Context, req ai.Request) (*ai.Response, error) {
	for _, t := range req.Tools {
		if t.Name == "plan" {
			return planFor(req), nil
		}
	}
	return chatFor(req), nil
}

func chatFor(req ai.Request) *ai.Response {
	last := req.Messages[len(req.Messages)-1]
	text := ""
	for _, p := range last.Parts {
		if p.ToolResult != nil {
			return &ai.Response{Text: "Follow the highlighted steps on the page.", StopReason: "end_turn"}
		}
		text += p.Text
	}
	if strings.Contains(strings.ToLower(text), "add a product") {
		return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{
			ID: "call-1", Name: "start_walk",
			Args: map[string]any{"screen": "products.create", "goal": "add a product", "mode": "guide"},
		}}}
	}
	return &ai.Response{Text: "Ask me how to add a product.", StopReason: "end_turn"}
}

type control struct{ key, kind, label string }

// readData reads the planning prompt: the controls, the done keys and the
// status line.
func readData(req ai.Request) (controls map[string]control, done map[string]bool, status string) {
	controls, done = map[string]control{}, map[string]bool{}
	var text string
	for _, p := range req.Messages[0].Parts {
		text += p.Text
	}
	inControls := false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "already done: "):
			for _, k := range strings.Split(strings.TrimPrefix(line, "already done: "), ", ") {
				done[k] = true
			}
		case strings.HasPrefix(line, "status: "):
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "status: ")), &status)
		case strings.HasPrefix(line, "controls, one per line"):
			inControls = true
		case strings.HasPrefix(line, "END DATA"):
			inControls = false
		case inControls:
			f := strings.Split(line, " | ")
			if len(f) < 3 {
				continue
			}
			c := control{key: f[0], kind: f[1]}
			_ = json.Unmarshal([]byte(f[2]), &c.label)
			controls[c.key] = c
		}
	}
	return controls, done, status
}

func planFor(req ai.Request) *ai.Response {
	controls, done, status := readData(req)
	answer := func(args map[string]any) *ai.Response {
		return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{ID: "plan-1", Name: "plan", Args: args}}}
	}
	if done["save"] || strings.Contains(status, "Saved") {
		return answer(map[string]any{"result": "done"})
	}
	if _, ok := controls["name"]; ok {
		var steps []any
		add := func(key, do, value, say string) {
			if _, ok := controls[key]; ok && !done[key] {
				steps = append(steps, map[string]any{"control": key, "do": do, "value": value, "say": say})
			}
		}
		add("name", "fill", "", "Type the product's name in "+controls["name"].label+".")
		add("price", "fill", "", "Type the price.")
		add("category", "choose", "Mugs", "Choose Mugs as the category.")
		add("active", "check", "", "Tick Active so the product is on sale.")
		add("notes", "fill", "", "Write a note about the product.")
		add("add-row", "press", "", "Add a row for a variant.")
		add("save", "press", "", "Press Save to add the product.")
		if len(steps) == 0 {
			return answer(map[string]any{"result": "done"})
		}
		return answer(map[string]any{"result": "steps", "steps": steps})
	}
	if _, ok := controls["nav-products"]; ok {
		return answer(map[string]any{"result": "steps", "steps": []any{
			map[string]any{"control": "nav-products", "do": "press", "say": "Open the product form."},
		}})
	}
	return answer(map[string]any{"result": "stuck", "say": "This page has no way to add a product."})
}
