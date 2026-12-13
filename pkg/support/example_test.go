package support_test

import (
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
	"github.com/golaravel/golaravel/pkg/storage"
	"github.com/golaravel/golaravel/pkg/support"
)

// ExampleMount wires the whole support chat: an SQL store, the Anthropic
// provider with a token budget, speech to text, a disk for recordings, and
// the HTTP routes.
func ExampleMount() {
	ctx := context.Background()

	// Tickets, messages, recordings and intakes live in SQL. The busy timeout
	// matters when SQLite has more than one connection.
	db, err := sql.Open("sqlite3", "app.db?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	dialect, err := database.ParseDialect("sqlite3")
	if err != nil {
		log.Fatal(err)
	}
	store, err := support.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	// The AI provider. The first provider registered becomes the default.
	claude, err := anthropic.New(anthropic.Config{APIKey: os.Getenv("ANTHROPIC_API_KEY")})
	if err != nil {
		log.Fatal(err)
	}
	ai.Register("anthropic", claude)

	// Tokens per tenant per UTC day, shared by every process on this database.
	budget, err := ai.NewSQLBudget(db, dialect, ai.FixedLimit(200_000))
	if err != nil {
		log.Fatal(err)
	}
	if err := budget.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	// Speech to text for voice messages: any OpenAI-compatible endpoint.
	speech, err := support.NewHTTPSpeechProcessor(support.HTTPSpeechConfig{
		URL:    "https://api.openai.com/v1/audio/transcriptions",
		APIKey: os.Getenv("OPENAI_API_KEY"),
		Model:  "whisper-1",
	})
	if err != nil {
		log.Fatal(err)
	}

	// Recordings are written to this disk instead of the database.
	disk, err := storage.NewLocalDriver("storage/app", "/files")
	if err != nil {
		log.Fatal(err)
	}

	svc := support.NewService(store)
	svc.SetBudget(budget)
	svc.SetSpeechProcessor(speech)
	svc.SetDisk(disk)
	svc.SetApp("Acme Billing", "2.4.0")
	svc.SetAbout("Acme Billing sends invoices and collects payments for small shops.")
	// Tickets of a tenant are handed to its own panel; anything else goes to
	// svc.DefaultPanel().
	svc.SetParent(func(ctx context.Context, t *support.Ticket) string {
		if t.TenantID != "" {
			return "tenant-admin"
		}
		return ""
	})

	app := golaravel.New()
	support.Mount(app.Router, "/support", svc, support.Options{
		// Who is writing? Read your own session or token here.
		// WARNING: X-Demo-User and X-Demo-Staff are placeholders, not
		// authentication: any caller can send them. A real app must read its
		// own signed-in session and return nil when there is none.
		User: func(c *gcontext.Context) (*support.Identity, error) {
			key := c.Header("X-Demo-User")
			if key == "" {
				return nil, nil // not signed in: the routes answer 401
			}
			return &support.Identity{UserKey: key, UserName: "Demo", TenantID: "acme", PanelID: "app"}, nil
		},
		// Who answers handed-off tickets? Leave nil for no staff routes.
		Staff: func(c *gcontext.Context) (*support.StaffIdentity, error) {
			if c.Header("X-Demo-Staff") == "" {
				return nil, nil
			}
			return &support.StaffIdentity{ID: "s1", Name: "Sam", Role: "support_agent", Panel: "tenant-admin", TenantID: "acme"}, nil
		},
	})

	log.Fatal(app.Run(":8080"))
}

// ExampleWidget renders the chat widget; put the call in a layout.
func ExampleWidget() {
	page := func(w http.ResponseWriter, req *http.Request) {
		// In a templ layout this is: @support.Widget(support.WidgetProps{Endpoint: "/support"})
		_ = support.Widget(support.WidgetProps{Endpoint: "/support", Lang: "en"}).Render(req.Context(), w)
	}
	_ = page
}
