package guide_test

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/ai/anthropic"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/middleware"
	"github.com/golaravel/golaravel/pkg/support"
)

// ExampleMount wires the guide next to the support chat: SQL stores for both,
// the screens a walk may lead to, the hooks, the routes behind the app's CSRF
// middleware, and the widget on a page.
func ExampleMount() {
	ctx := context.Background()

	// One database for the chat and the walks. The busy timeout matters when
	// SQLite has more than one connection.
	db, err := sql.Open("sqlite3", "app.db?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	dialect, err := database.ParseDialect("sqlite3")
	if err != nil {
		log.Fatal(err)
	}
	chatStore, err := support.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := chatStore.Migrate(ctx); err != nil {
		log.Fatal(err)
	}
	walkStore, err := guide.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := walkStore.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	// The AI provider; the chat and the guide both use the default one.
	claude, err := anthropic.New(anthropic.Config{APIKey: os.Getenv("ANTHROPIC_API_KEY")})
	if err != nil {
		log.Fatal(err)
	}
	ai.Register("anthropic", claude)
	budget, err := ai.NewSQLBudget(db, dialect, ai.FixedLimit(200_000))
	if err != nil {
		log.Fatal(err)
	}
	if err := budget.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	svc := support.NewService(chatStore)
	svc.SetBudget(budget)
	svc.SetApp("Acme Billing", "2.4.0")

	g, err := guide.New(guide.Config{
		Store:   walkStore,
		Support: svc,
		// The pages a walk may lead to. Paths have no query string and no
		// parameters.
		Screens: []guide.Screen{
			{Key: "invoice.new", Title: "New invoice", Path: "/invoices/new", About: "Create an invoice for a customer."},
			{Key: "invoice.list", Title: "Invoices", Path: "/invoices", About: "See and search all invoices."},
			{Key: "settings.billing", Title: "Billing settings", Path: "/settings/billing", About: "Change the company's tax number and payment terms.", Panel: "tenant-admin"},
		},
		// Asked when the chat looks for screens and again on every plan
		// request. Nil means: a screen with a Panel is for that panel only.
		CanOpen: func(ctx context.Context, v guide.Viewer, s guide.Screen) bool {
			panel := ""
			switch {
			case v.Ticket != nil:
				panel = v.Ticket.PanelID
			case v.Identity != nil:
				panel = v.Identity.PanelID
			}
			return s.Panel == "" || s.Panel == panel
		},
		// All (the default), guide only, or off, per panel, tenant or user.
		Switch: func(ctx context.Context, v guide.Viewer) guide.Switch {
			if v.Ticket != nil && v.Ticket.PanelID == "tenant-admin" {
				return guide.GuideOnly
			}
			return guide.All
		},
		Provider: ai.Default,
		Budget:   budget,
		// Write "done by AI" into your audit log. The events are values, not
		// pointers. Do not call svc.PostNotice for the walk's ticket from here:
		// WalkStartedEvent fires inside the chat turn.
		OnEvent: func(event any) {
			if e, ok := event.(guide.ActionEvent); ok && e.Action.By == guide.ActorAI &&
				(e.Action.Kind == guide.ActionStep || e.Action.Kind == guide.ActionPress) {
				log.Printf("audit: tenant %q user %q: AI %s %q (walk %s)",
					e.Walk.TenantID, e.Walk.UserKey, e.Action.Do, e.Action.Control, e.Walk.ID)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	svc.SetGuide(g)

	// Who is asking? Read your own signed-in session. WARNING: X-Demo-User is
	// a placeholder, not authentication.
	user := func(c *gcontext.Context) (*support.Identity, error) {
		key := c.Header("X-Demo-User")
		if key == "" {
			return nil, nil // not signed in: the routes answer 401
		}
		return &support.Identity{UserKey: key, UserName: "Demo", TenantID: "acme", PanelID: "app"}, nil
	}

	app := golaravel.New()
	// The guide's POST routes need the same CSRF token as the chat's.
	app.Use(middleware.CSRF())
	support.Mount(app.Router, "/support", svc, support.Options{User: user})
	guide.Mount(app.Router, "/support/guide", g, guide.Options{User: user})

	// A page with the chat widget and the guide overlay. In a templ layout:
	//   @support.Widget(support.WidgetProps{Endpoint: "/support", Guide: "/support/guide"})
	app.GET("/invoices/new", func(c *gcontext.Context) error {
		var widget bytes.Buffer
		props := support.WidgetProps{Endpoint: "/support", Guide: "/support/guide"}
		if err := support.Widget(props).Render(c.Context(), &widget); err != nil {
			return err
		}
		return c.HTML(http.StatusOK, `<form method="post" action="/invoices">
<label>Price <input name="price" data-guide="price"></label>
<button type="submit" data-guide="save">Save</button>
</form>`+widget.String())
	})

	log.Fatal(app.Run(":8080"))
}
