# Request Queue (pkg/requests)

`pkg/requests` turns the bug reports and feature requests that the [AI support chat](./support-chat.md) records into a queue. A feature climbs an approval ladder you define (for example the tenant's owner, then your super admin). A bug goes straight to the developer. Similar requests are merged, the developer gets a GitHub issue, and the person who asked is told in their own chat, in their own language, what happens next.

It is built from:

- `requests.New` and `Queue.Attach`: the queue, listening to the chat;
- `requests.NewSQLStore` (or `NewMemoryStore` for tests): the queue's own tables;
- `Queue.Run` and `Queue.Sync`: the worker and the scheduled sync you start;
- `requests.Mount` and `requests.Page`: JSON routes and a requests page (templ, plain JavaScript and CSS);
- `pkg/requests/github`: the GitHub driver. Without it the developer decides on the requests page.

> **What was not verified.** Be aware of these before you depend on it:
>
> - MySQL and PostgreSQL were exercised by CI only, never run locally. Everything here was run on SQLite.
> - The live GitHub test (`TestLive` in `pkg/requests/github`, opt-in) has **not** been run against real GitHub. The driver's unit tests use a fake HTTP client.
> - The Sinhala, Tamil, Arabic, Spanish and German texts (the chat notices and the page labels) were not reviewed by native speakers.
> - The requests page was checked in one browser (Chrome) only. Retrying a failed job, following an issue link and playing a recording were not exercised in the browser.
> - Pricing has routes but no screens in this release.

---

## Wiring it up

This is `ExampleMount` in `pkg/requests/example_test.go`, which `go test` compiles. It uses the chat's service, an SQL store in the same database, the GitHub tracker, a three-level ladder, the worker and the scheduled sync.

```go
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

func main() {
	ctx := context.Background()

	db, err := sql.Open("sqlite3", "app.db?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	dialect, err := database.ParseDialect("sqlite3")
	if err != nil {
		log.Fatal(err)
	}

	// The chat store and service, as in the support chat docs.
	chatStore, err := support.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := chatStore.Migrate(ctx); err != nil { // run again on every upgrade
		log.Fatal(err)
	}
	svc := support.NewService(chatStore)
	svc.SetApp("Acme Billing", "2.4.0")

	// The queue's own tables, in the same database.
	store, err := requests.NewSQLStore(db, dialect)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		log.Fatal(err)
	}

	tracker, err := github.New(github.Config{
		Repo:          "acme/billing",
		Token:         os.Getenv("GITHUB_TOKEN"),
		WebhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
	})
	if err != nil {
		log.Fatal(err)
	}

	q, err := requests.New(requests.Config{
		Store:    store,
		Support:  svc,
		Tracker:  tracker,
		Provider: ai.Default(), // the duplicate check; nil for none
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
	q.Attach()

	// The worker. Nothing is sent from a request handler: notices, issue
	// calls and the duplicate check all run here.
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

	app := golaravel.New()
	requests.Mount(app.Router, "/requests", q, requests.Options{
		// WARNING: X-Demo-Stage is a placeholder, not authentication. Read
		// your own signed-in session and return nil when there is none.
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
```

What each call does:

- `Attach` sets the chat's boundaries hook and listens for every recorded or refused intake. It runs inside a chat turn, so it only writes to the queue's store; it never calls the chat service and never calls GitHub.
- `Run(ctx, every)` calls `Work` every `every` until `ctx` ends. **Your app must start it**, or nothing is ever sent: no notice, no issue, no duplicate check. `Work` also catches up with intakes the live listener missed (for example while the app was down), so a restart loses nothing.
- `Sync(ctx)` reads the issues that could have changed without telling you and applies them. **Call it on a schedule** (every few minutes is plenty) as the fallback for missed webhooks. It looks only at items updated in the last 90 days.
- Run `Migrate` on both stores at start-up. It is safe to run again, and **it must be run again when you upgrade**: the support tables gain columns (intake `reason`, `recording_id`), and the request tables are new.
- `Mount` panics when `Options.Approver` is nil.

### Config

| Field | Meaning |
|---|---|
| `Store` | Required. `NewSQLStore` or `NewMemoryStore`. |
| `Support` | Required. The chat service. |
| `Ladder` | A hook returning the stages a feature must pass for a ticket. Nil or empty: features go straight to the developer. |
| `Provider`, `Budget` | The duplicate check. Nil `Provider`: no duplicate check. `Budget` is charged per tenant (one shared key at a shared stage). |
| `Tracker` | The issue tracker. Nil: the developer decides on the requests page. |
| `Pricing` | `{Enabled, Currency}`. Off by default; currency defaults to `USD`. |
| `AcceptedLabel` | The tracker label that means "accepted". Default `accepted`. |
| `Now` | The clock. Default `time.Now`. |

---

## The life of a request

The states are `pending`, `with_developer`, `accepted`, `quoted`, `agreed`, `done`, `rejected` and `merged`.

1. A user asks in the chat. The AI calls `report_bug` or `request_feature`, and the chat records an intake.
2. The queue turns the intake into an item and tells the requester "received".
3. A **bug** goes to `with_developer`. A **feature** starts `pending` at the first stage of the ladder, or goes to `with_developer` when the ladder is empty.
4. At each stage, an approver approves (the item moves to the next stage and the requester is told) or rejects with a reason (the item ends as `rejected` and the requester is told the reason).
5. After the last stage the item is `with_developer`. With a tracker, an issue is created. The developer then decides (see below).

Notices are posted into the requester's own ticket with `support.Service.PostNotice`, in the ticket's language (`en`, `si`, `ta`, `ar`, `es`, `de`; English is the fallback). They are posted once even when a job is retried.

### The ladder hook

`Config.Ladder` is called once per intake, with the ticket the request came from. It returns `[]requests.Stage`. Each stage has a `Name` and a `TenantID`:

```go
Ladder: func(ctx context.Context, t *support.Ticket) []requests.Stage {
	return []requests.Stage{
		{Name: "owner", TenantID: t.TenantID},                // the tenant's owner
		{Name: "reseller", TenantID: resellerOf(t.TenantID)}, // the tenant's reseller
		{Name: "super_admin"},                                // you
	}
},
```

Stages with an empty name, the name `developer` and repeats are dropped before the item is created, so a careless hook cannot break the ladder. The developer is always the last step and is never on the ladder.

### The approver hook

`Options.Approver` says who is acting. It reads your own session and returns a `*requests.Approver`: `ID`, `Name`, `Stage`, `TenantID` and `Developer`. Return `nil` (or an empty `ID`) when nobody is signed in; the routes answer `401`.

An approver acts on an item when the item waits at a stage with the same `Stage` name and the same `TenantID`.

> **Warning: an empty `TenantID` acts for every tenant.** An `Approver{Stage: "owner", TenantID: ""}` can approve the `owner` stage of **every** tenant. That is right for a stage like `super_admin`, which has no tenant, and a data leak for a tenant's owner. Fill `TenantID` from the signed-in user's own tenant, never from a request header or a form field.
>
> An approver with an empty `Stage`, and one whose stage is `developer`, matches no stage. The developer is told apart only by `Developer: true`.

### Who sees what

- An approver sees an item only when it waits at their stage, when their stage has decided on it, or (for a developer) when it has reached the developer. Anything else answers the same `404` as an unknown ID, so an ID cannot be probed.
- An approver sees the full history of **their own level's** decisions. For other levels' steps the history shows only that a step happened (from, to, when), not who or why.
- A requester's original words and recording are shown only to a stage that is on that requester's ladder. **The developer never sees original words or recordings**, only the English summary and details the AI wrote.
- Only the developer sees the raw quote.
- Once an item has a price (`quoted` or `agreed`), any approver on one of its requesters' ladders may open it, to see the price they are asked about. Opening is all that grants.

### Duplicates

When an item enters a stage, the worker looks for an open item of the same kind to merge it with: at a stage below the developer, items waiting at the same stage with the same remaining ladder; at the developer, items that are `with_developer` or `accepted` (never ones that are priced, done or rejected). It narrows the candidates by keywords, then asks the AI provider one question: is this the same request as one of these?

On a match the newer item becomes `merged`, its requesters move to the older item and are told, and the older item's issue (if any) gets a `+1` and its count updated. With no provider, a provider error or a used-up budget, nothing is merged and the item carries on. A person can also merge by hand (`POST /items/{id}/merge`) under the same rules. There is no way to split a wrong merge in this release.

---

## The developer

### With GitHub

The issue decides. For an item at the developer stage:

| On the issue | The item becomes |
|---|---|
| Closed as completed | `done` |
| Closed as not planned | `rejected` (with the text of the closer's last `/reason`, if any) |
| Label `accepted` (`Config.AcceptedLabel`) | `accepted` |
| Reopened | back `with_developer` |

The developer's buttons on the page (Accept, Done, Reopen, and Reject at the developer stage) answer "decided in the tracker" and change nothing.

#### Setting up GitHub

1. **A token** for an account that is itself an **owner, member or collaborator of the repository**. A fine-grained token needs *Issues: read and write* on that one repository. If the account is not an owner, member or collaborator, the queue will not recognise its own issues.
2. **The label** `accepted` on the repository (or the name you set in `Config.AcceptedLabel`), so the developer can apply it to say "we will do this". With pricing on, the queue itself adds the label `agreed` to an issue whose price was agreed.
3. **A webhook** on the repository: payload URL `https://your-app/requests/github/webhook`, content type `application/json`, a secret (the same as `Config.WebhookSecret`), and the events **Issues** and **Issue comments**. Calls are checked by their `X-Hub-Signature-256` signature; with an empty secret every call is refused. The webhook route answers `202` even when the sync it triggered fails, so GitHub never redelivers; your scheduled `Sync` catches up.
4. **`BaseURL`** (default `https://api.github.com`) must be `https`; plain `http` is accepted only for `localhost`.

```go
tracker, err := github.New(github.Config{
	Repo:          "acme/billing", // "owner/name"
	Token:         os.Getenv("GITHUB_TOKEN"),
	WebhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
})
```

Tokens and secrets never appear in an error, an event, a log line or an HTTP response.

#### Commands on an issue

Two comment commands are read from the issue. They count only from people GitHub calls an **owner, member or collaborator** of the repository.

- `/reason <text>`: the reason shown to the requester when the issue is closed as not planned. It counts only from the person who closed the issue.
- `/quote <amount>` or `/quote free`: pricing (see below). The amount is in **major units**: `/quote 500` means 500.00 and `/quote 12.50` means 12.50. `/quote free` (or `/quote 0`) accepts at no charge. It takes **exactly one argument**: `/quote 500 USD` is ignored, and so are negative amounts, text, more than two decimals and amounts over a billion.

### Without GitHub

Leave `Config.Tracker` nil. No issue is created and nothing leaves your app. The developer decides on the requests page, or with these calls: `Accept`, `Done`, `DeveloperReject` (a reason is required and is shown to the requester) and `Reopen`. They are also routes (below). `TestNoTrackerNoProvider` runs the whole feature path this way.

### What is sent to GitHub, and to the AI

Sent to GitHub: the item's **summary** and **details** (written in English by the chat's AI), its kind, level, app name and version, and the number of requesters. Sent to the AI for the duplicate check: the summary and details of the new item and of up to 20 open candidates.

**Never** sent to GitHub or to the duplicate check: tenant or user names or IDs, a requester's original words, recordings.

Text sent to GitHub is neutralised, because a requester's words must not steer your repository:

- `@name`, `#12`, `GH-12`, `http://`, `https://` and `www.` are broken with an invisible character, so nobody is mentioned, no issue is linked, and links in issues are **not clickable**;
- HTML comments are removed, so a summary cannot forge the `<!-- golaravel-request:... -->` marker the queue uses to find its own issues.

---

## Boundaries

Boundaries are the rules for what may be requested: `Allowed` and `Refused` (short rules) and `Notes` (free text). Only the developer reads or changes them (`GET`/`PUT /boundaries`, or `SetBoundaries` and `GetBoundaries`).

With rules saved, the chat's AI is told the rules and gets the `refuse_request` tool: when a request breaks a rule it refuses in the chat, gives the rule as the reason, and calls the tool. A refusal is stored in a log the developer reads (`GET /refusals`), with the summary, the reason, the tenant and the time. **A refusal never becomes an item**: nothing is queued, no tracker is called and the requester gets no notice (they were told in the chat). With no rules saved, the chat behaves exactly as without the queue.

---

## Pricing

Off by default (`Config.Pricing.Enabled`). Pricing applies to features only; a bug is never priced. With pricing off, the pricing routes do not exist and `quoted` and `agreed` are never reached.

When it is on, `/quote <amount>` on the issue (or `POST /items/{id}/quote`) starts a walk down each requester's ladder, from the developer's price to the requester:

- No level may go **below the price from above**. A level may **pass** the price down (at that price or higher), **pay** it itself, or **decline**.
- When a level passes, the next level down decides. When every level passed, the requester sees the final price in their chat and accepts or declines.
- A requester who declines, or who sits below a level that declined, drops out and is told. The item becomes `agreed` when every remaining requester has a payer, and `rejected` when none remains.
- When **every requester declines**, the item is rejected, the issue gets one comment and is closed, and **only a `/quote` with a different amount reopens pricing**.
- **A new price is offered again to everyone**, including those who declined.
- `/quote free` accepts at no charge. `agreed` adds the label `agreed` to the issue.
- **Nothing is charged.** The queue records who agreed to pay; taking the money is yours.
- **Pricing has routes but no screens in this release.** The requests page does not show prices or the price decisions; call the routes from your own screens.

---

## Routes

`Mount(r, prefix, q, opts)` registers these under `prefix`. They all answer JSON.

| Method and path | Who | What |
|---|---|---|
| `GET /page.js`, `GET /page.css` | public | The requests page's assets. |
| `GET /items?view=waiting\|decided\|developer\|price&state=` | approver | Lists, 200 items at most. `developer` (and `state`) is for the developer; `price` needs pricing on. |
| `GET /items/{id}` | approver who may open it | One item with its history and sources. |
| `GET /items/{id}/sources/{sid}/recording` | approver whose stage may hear it | The recording's audio. |
| `POST /items/{id}/approve` | stage approver | Approve at the item's stage. |
| `POST /items/{id}/reject` | stage approver, or the developer | Body `{"reason"}`. |
| `POST /items/{id}/merge` | approver | Body `{"into"}`. |
| `POST /items/{id}/accept`, `/done`, `/reopen` | the developer | `409 tracker_decides` with a tracker. |
| `GET`, `PUT /boundaries` | the developer | Body `{"allowed":[],"refused":[],"notes":""}`. |
| `GET /refusals` | the developer | The refusal log. |
| `GET /outbox`, `POST /outbox/{id}/retry` | the developer | Jobs that failed too often and were parked. |
| `POST /items/{id}/quote` | the developer | Pricing on. Body `{"amount"}` (minor units) or `{"free":true}`. `409 tracker_decides` with a tracker. |
| `GET`, `POST /items/{id}/price` | a stage | Pricing on. Body `{"choice":"pass\|pay\|decline","amount"}`. |
| `POST /mine/{id}/accept`, `/decline` | the requester | Pricing on and `Options.User` set. |
| `POST /github/webhook` | nobody; the signature decides | Only when the tracker reads webhooks. |

Errors: `401 unauthenticated`; `404 not_found` (one body for an unknown item and one you may not open); `409 conflict` (someone already decided) and `409 tracker_decides`; `413 body_too_large`; `422 invalid`, `invalid_move`, `below_floor`, `reason_required`, `invalid_body`, `invalid_view`, `invalid_state`; `429` rate limit; `500 server_error` (also an `ErrorEvent` with `Op` `"http"`; the error text is never sent).

Decisions are limited to 60 a minute per approver (`Options.DecisionsPerMinute`); the webhook body to 1 MiB (`Options.MaxWebhookBytes`); JSON bodies to 64 KiB. `Options.User` is optional and used only by the requester's pricing routes.

### The requests page

`requests.Page(requests.PageProps{Prefix: "/requests", Lang: "en", Developer: false})` is a templ component. Render it in a page of yours, like the chat widget; it loads `page.js` and `page.css` from the prefix. It lists what waits for the approver and what they decided, shows an item with its history and the requesters' words and recordings (at the levels allowed), and has approve, reject and merge. With `Developer: true` it adds the boundaries editor, the refusal log, the items with the developer and the parked jobs. The server enforces access either way; `Developer` only shows the tabs. Labels exist in `en`, `si`, `ta`, `ar`, `es` and `de`.

---

## The worker and the outbox

Every state change is one transaction that also writes jobs: chat notices, the duplicate check, and issue calls (create, update, comment, label, close). The worker runs them in order per item and retries a failed job after 30 seconds, 2 minutes, 10 minutes, 1 hour and 6 hours; after that the job is **parked**. The developer sees parked jobs in the outbox (`GET /outbox`) and retries one with `POST /outbox/{id}/retry`. A job is safe to run twice (an issue is found by its marker before it is created again, and a notice has a key), so a crash between an action and its record repeats nothing visible. A notice for a ticket that no longer exists finishes the job instead of retrying.

Finished jobs are **kept** in the jobs table; nothing prunes them yet.

---

## Events

Listen with `q.OnEvent(fn)`. Listeners run after the transaction that caused the event has committed.

| Event | When |
|---|---|
| `*requests.ItemArrivedEvent` (`Item`, `Stage`) | An item first waits at a stage. |
| `*requests.ItemChangedEvent` (`Item`, `From`, `To`) | An item changes state. |
| `*requests.ErrorEvent` (`ItemID`, `Op`, `Err`) | An error the queue cannot return. `Op` is `ingest`, `job`, `tracker`, `provider`, `store` or `http`. |

```go
q.OnEvent(func(e any) {
	if ev, ok := e.(*requests.ErrorEvent); ok {
		log.Printf("requests %s error on %q: %v", ev.Op, ev.ItemID, ev.Err)
	}
})
```

---

## Testing your wiring

- `requests.NewMemoryStore()` and `support.NewMemorySupportStore()` need no database.
- `requests.NewFakeTracker()` is a tracker in memory. `tracker.Set(n, func(*requests.Issue) {...})` changes an issue as a person on GitHub would; then call `q.SyncIssue(ctx, n)`. `tracker.Calls()` lists every call.
- `ai.NewFake(...)` scripts the chat's AI and the duplicate check.
- `q.Work(ctx)` runs the due jobs once, so a test can step through the path.
- `pkg/requests/e2e_test.go` and `requeststest.RunFeatureFromChatToDone` are worked examples. The same scenario runs on SQL in `integration/` (`TestRequestsQueueOnSQL`).

## Known limits

- Finished jobs are never pruned.
- A wrong merge cannot be split.
- Pricing has no screens, and nothing is charged.
- A tracker has one driver (GitHub); other trackers implement `requests.Tracker` (and optionally `requests.WebhookTracker`).
- The Sinhala, Tamil, Arabic, Spanish and German texts have not been reviewed by native speakers.
