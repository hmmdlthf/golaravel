package requests_test

import (
	"context"
	"database/sql"
	"log"
	"os"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/ai"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/requests/github"
	"github.com/golaravel/golaravel/pkg/support"
)

// ExampleMount wires the request queue to the support chat: both SQL stores
// in one database, the GitHub tracker, a three-level ladder, the worker, the
// scheduled sync and the routes. It is compiled by go test, not run.
func ExampleMount() {
	ctx := context.Background()

	db, err := sql.Open("sqlite3", "app.db?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	dialect, err := database.ParseDialect("sqlite3")
	if err != nil {
		log.Fatal(err)
	}

	// The chat store, with an AI provider already registered (see the support
	// chat docs). Run Migrate again on every upgrade.
	chatStore, err := support.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := chatStore.Migrate(ctx); err != nil {
		log.Fatal(err)
	}
	svc := support.NewService(chatStore)
	svc.SetApp("Acme Billing", "2.4.0")

	// The queue's own store, in the same database.
	store, err := requests.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	// The tracker. Leave it out to decide on the requests page instead.
	tracker, err := github.New(github.Config{
		Repo:          "acme/billing",
		Token:         os.Getenv("GITHUB_TOKEN"),
		WebhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
	})
	if err != nil {
		log.Fatal(err)
	}

	q, err := requests.New(requests.Config{
		Store:   store,
		Support: svc,
		Tracker: tracker,
		// The duplicate check. Leave Provider nil for none; set Budget to
		// count its tokens (the chat's budget works). ai.Default() is the
		// provider registered with ai.Register for the chat; it is nil until
		// one is registered, so register it before this line.
		Provider: ai.Default(),
		// A feature climbs this ladder before it reaches the developer. A
		// bug goes straight to the developer.
		Ladder: func(ctx context.Context, t *support.Ticket) []requests.Stage {
			return []requests.Stage{
				{Name: "owner", TenantID: t.TenantID},
				{Name: "reseller", TenantID: resellerOf(t.TenantID)},
				{Name: "super_admin"}, // TenantID empty: one stage for the whole app
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	q.Attach() // boundaries for the chat, and every recorded intake into the queue

	// The worker: notices, issue calls and the duplicate check run here, never
	// in a request handler.
	workerCtx, stop := context.WithCancel(ctx)
	defer stop()
	go q.Run(workerCtx, 5*time.Second)

	// The fallback for webhooks that never arrived.
	go func() {
		for range time.Tick(10 * time.Minute) {
			if _, err := q.Sync(workerCtx); err != nil {
				log.Printf("requests sync: %v", err)
			}
		}
	}()

	q.OnEvent(func(e any) {
		if ev, ok := e.(*requests.ErrorEvent); ok {
			log.Printf("requests %s error on %q: %v", ev.Op, ev.ItemID, ev.Err)
		}
	})

	app := golaravel.New()
	requests.Mount(app.Router, "/requests", q, requests.Options{
		// Who is acting? Read your own signed-in session and return nil when
		// there is none.
		// WARNING: X-Demo-Stage is a placeholder, not authentication: any
		// caller can send it. An Approver with an empty TenantID acts for
		// every tenant at that stage name.
		Approver: func(c *gcontext.Context) (*requests.Approver, error) {
			stage := c.Header("X-Demo-Stage")
			if stage == "" {
				return nil, nil
			}
			return &requests.Approver{ID: "demo", Name: "Demo", Stage: stage, TenantID: c.Header("X-Demo-Tenant")}, nil
		},
	})

	log.Fatal(app.Run(":8080"))
}

// resellerOf stands for your own lookup of the tenant that resold this
// tenant's account. When a tenant has no reseller, leave that stage out of
// the ladder: a stage with an empty TenantID is one stage for every tenant.
func resellerOf(tenantID string) string { return "reseller-of-" + tenantID }
