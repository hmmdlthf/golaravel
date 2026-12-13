# AI Support Chat (pkg/support)

`pkg/support` is a support chat for your app. A user opens a chat on a web page, types or speaks, and gets a real AI reply. The AI can answer from your knowledge base, record a bug report or a feature request, and hand the conversation to your staff. Everything is saved in SQL.

It is built from:

- `pkg/ai` for the model, with a daily token budget per tenant (see [AI Providers](./ai.md));
- `support.NewSQLStore` for tickets, messages, recordings and intakes;
- `support.Mount` for the HTTP routes and the live updates;
- `support.Widget` for the chat widget (templ and plain JavaScript, no build step);
- an optional speech-to-text driver for voice messages.

> **What has and has not been run.** The Anthropic driver was tested with a fake HTTP client only; it has not been run against the live API. The SQL store was run on SQLite only. It is written for PostgreSQL as well (statements go through `database.Dialect`), but it was not run there.

---

## Wiring it up

This is the whole setup: an SQL store, the provider, a budget, speech to text, a disk for recordings, the service settings and the routes. It is `ExampleMount` in `pkg/support/example_test.go`, which `go test` compiles.

```go
import (
	"context"
	"database/sql"
	"log"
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

func main() {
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
```

**The `X-Demo-User` and `X-Demo-Staff` headers in this example are placeholders, not authentication.** Any caller can send them, so copied as is, anyone can become a user or staff. In your app, both hooks must read the application's own signed-in session (a verified cookie or token) and return nil when there is none.

Then render the widget in a layout. In a templ file:

```templ
templ Layout() {
	<html>
		<body>
			{ children... }
			@support.Widget(support.WidgetProps{Endpoint: "/support", Lang: "en"})
		</body>
	</html>
}
```

`Endpoint` is the prefix you gave `Mount`. `Lang` picks the widget's texts (`en`, `si`, `ta`, `ar`, `es`, `de`; `ar` flips the widget to right-to-left) and `Title` overrides the header text. The widget loads `widget.css` and `widget.js` from the same prefix; both are embedded in the package and served by `Mount` without sign-in.

Call `support.Mount` once per service (see [Known limits](#known-limits)).

### Service settings

| Method | Effect |
|---|---|
| `SetProvider(p)` | The AI provider. When unset, `ai.Default()` is used. |
| `SetBudget(b)` | Checked before each AI turn, charged after each provider call. Key: the ticket's tenant ID, or `"app"`. |
| `SetSpeechProcessor(sp)` | Speech to text for voice messages. |
| `SetDisk(d)` | A `storage.Driver` for recordings. Without it, audio stays in the database. |
| `SetAbout(text)` | Free text about your product, given to the assistant. |
| `SetApp(name, version)` | Recorded on each bug or feature intake, and told to the assistant. |
| `SetInstructions(fn)` | A hook returning extra instructions for a ticket (for example the user's plan). |
| `SetParent(fn)` | A hook returning the panel a ticket is handed to. |
| `SetDefaultPanel(panel)` | The hand-off panel when no parent answers. Default `super_admin` (`support.DefaultTargetPanel`). |
| `OnEvent(fn)`, `SetEventDispatcher(fn)` | Listen to [events](#events). |

Everything the user types is treated as untrusted. The tenant and user checks live in the HTTP handlers and the store, never in the instruction given to the AI.

---

## The conversation

1. The first message creates a ticket (`POST /tickets`). The AI answers.
2. The AI may call these tools, up to four provider calls per message:
   - `search_knowledge`: looks up the [knowledge base](#knowledge-base).
   - `report_bug`: records a bug (summary, steps, severity `low|normal|high|urgent`). The ticket becomes category `bug` with that priority.
   - `request_feature`: records a feature request (summary, details, size `small|medium|large`, `already_exists`). A request for something the app already does is noted on the ticket but not stored as an intake.
   - `hand_to_human`: hands the conversation to staff.
3. A call with missing or wrong arguments, or for a tool that does not exist, gets an error result fed back to the model. Nothing is stored for it.
4. Only the 40 most recent messages are sent to the provider, and the first one sent is from the user.
5. Two messages for the same ticket at the same time are handled one after the other: each gets its own reply, in order.

A resolved or closed ticket goes back to AI mode when the user writes again.

### Hand-off to staff

A ticket is handed off when the AI calls `hand_to_human`, when the user asks for a person (`POST /tickets/{id}/human`), or when no AI provider is available at all. The ticket then has `mode` `live`, `status` `escalated`, an `escalated_at` time, and a `target_panel`: the one `SetParent` returns, else `DefaultPanel()`.

- In live mode the AI stops answering; the reply in the response is `null`.
- A user message in live mode leaves status `escalated` alone and turns `pending` (staff replied) into `open`.
- Staff reach a ticket only once it was handed to a person (`mode` live, or `escalated_at` set), and only when the ticket's target panel equals their panel (an empty target counts as the default panel) and, if their `TenantID` is set, the ticket's tenant matches. A conversation that only ever involved the AI is private to its user.
- Guessing another ticket's or recording's ID gives a 404 that looks the same as "does not exist".

### When the AI is unavailable

The user never sees text pretending to be the AI. In these cases they get a system message (sender type `system`, localized to the ticket's language) instead:

| Case | What the user sees |
|---|---|
| Provider returns an error, or an empty answer | "The assistant is unavailable right now. Please try again, or ask to talk to a person." |
| Token budget used up for the tenant | The same notice. No provider call is made. |
| The model keeps calling tools and never answers (4 rounds) | The same notice, or the hand-off notice when it did hand off. |
| No provider registered or set | The ticket is handed to staff and the user gets the hand-off notice. |
| No speech driver and the user sends a recording | `503 voice_unavailable` with a localized `notice` ("Voice messages are not set up. Please type your message."). |

Notices exist in English, Sinhala, Tamil, Arabic, Spanish and German.

---

## Routes

All paths are under the prefix you give `Mount` (`/support` here). Bodies are JSON unless noted. A route that needs an identity answers `401 {"error":"unauthenticated"}` without one.

| Method and path | Who | What |
|---|---|---|
| `POST /tickets` | user | Start a conversation. Body `{"message", "language"?}`. Returns `201 {"ticket", "reply"}`. |
| `GET /tickets` | user | The user's tickets (without messages). |
| `GET /tickets/{id}` | user | One ticket with its messages. |
| `POST /tickets/{id}/messages` | user | Body `{"message"}`. Returns `{"message", "reply"}`; `reply` is `null` in live mode. |
| `POST /tickets/{id}/voice` | user | Multipart: `audio` (file, an `audio/*` type), `duration` (seconds), `language`. Returns `{"message", "reply"}`. |
| `POST /tickets/{id}/human` | user | Hand the ticket to staff. Returns `{"ticket"}`. |
| `GET /events?channel=<channel>` | user or staff | Server-sent events for one ticket channel. `403` for a channel the caller may not see. |
| `GET /recordings/{id}` | user or staff | The recording's audio, served only to someone who may see its ticket. |
| `GET /widget.js`, `GET /widget.css` | public | The widget's assets. |
| `GET /staff/tickets` | staff | Tickets in live mode for the staff member's panel (and tenant, when set). A ticket that was handed off and later went back to AI mode is not listed, but staff can still open it by ID. |
| `GET /staff/tickets/{id}` | staff | One ticket with its messages. |
| `POST /staff/tickets/{id}/messages` | staff | Body `{"message"}`. |
| `POST /staff/tickets/{id}/resolve` | staff | Body `{"notes"?}`. |

The staff routes exist only when `Options.Staff` is set.

Errors:

| Status | Codes |
|---|---|
| 400 | `invalid_json`, `invalid_form` |
| 401 | `unauthenticated` |
| 403 | `channel_forbidden` (events) |
| 404 | `not_found` |
| 413 | `body_too_large` (JSON over 1 MiB), `recording_too_large` |
| 422 | `empty_message`, `message_too_long`, `missing_audio`, `not_audio`, `recording_too_long`, `empty_transcript` |
| 429 | rate limit (messages and voice) |
| 503 | `voice_unavailable` |
| 500 | `server_error` |

An empty or oversized message, or a recording over the limits, is refused before anything is stored and before any provider call.

---

## Events

### Live updates in the browser

`Mount` broadcasts through `Options.Hub` (default `broadcast.DefaultHub()`) on the channel `support.TicketChannel(id)`, which is `private-support.ticket.<id>`:

| SSE event | Payload |
|---|---|
| `message` | The message as JSON: `id`, `ticket_id`, `sender_type` (`user`, `ai`, `agent`, `system`), `sender_name`, `content`, `created_at`, and when present `sender_role`, `original_language`, `translated_english`, `recording_id`, `audio_url`. Audio is never sent inline. |
| `ticket` | `{"mode", "status"}`, after a hand-off or a resolve. |

The widget subscribes with `GET /events?channel=...` and shows messages as they come. Because of that, the user sees staff replies without reloading.

### Events for your code

Listen with `svc.OnEvent(fn)` (any number of listeners) or `svc.SetEventDispatcher(fn)`:

| Event | When |
|---|---|
| `*support.TicketCreatedEvent` | A ticket is opened. |
| `*support.MessageAddedEvent` | A message is stored on a ticket. |
| `*support.IntakeRecordedEvent` | The AI recorded a bug or feature request (`Intake` has the details). |
| `*support.FeatureRequestLoggedEvent` | The AI logged a feature request: original text, English summary, feasibility. |
| `*support.TicketEscalatedEvent` | A ticket was handed to staff (`Reason`, `TargetPanel`). |

Use them to notify your team by mail, Slack or a push notification.

### Bugs and feature requests

When the store supports it (`SQLStore` and `MemorySupportStore` do), each recorded bug or feature request is saved as an `support.Intake` with the summary and details in English written by the AI, the user's own latest message, the app name and version, and a `new` status. Read them with `store.ListIntakes(ctx, support.IntakeFilter{TenantID: "acme", Kind: support.IntakeBug})`. `IntakeStore` and `RecordingStore` are optional interfaces found by type assertion, so a custom `Store` can leave them out.

---

## Limits and defaults

`support.Options` (zero values mean the default):

| Field | Default | Meaning |
|---|---|---|
| `MaxMessageLen` | 4000 | Characters (runes) per message. |
| `MaxRecordingBytes` | 10 MiB | Size of one recording. |
| `MaxRecordingSeconds` | 120 | Longest recording. |
| `MessagesPerMinute` | 20 | Per user key, on `POST /tickets` and `POST /tickets/{id}/messages`. |
| `VoicePerMinute` | 5 | Per user key, on `POST /tickets/{id}/voice`. |
| `Hub` | `broadcast.DefaultHub()` | |
| `User` | required | `Mount` panics when it is nil. |
| `Staff` | nil | No staff routes. |

Other defaults: 40 messages of history and 4 provider calls per user message; 200,000 tokens per tenant per UTC day (when you set a budget with the default limit); 60 second timeout per Anthropic call; JSON bodies up to 1 MiB.

`Identity` holds `UserKey`, `UserName`, `UserEmail`, `TenantID` and `PanelID`. A user sees only tickets with their `UserKey` and `TenantID`. `StaffIdentity` holds `ID`, `Name`, `Role`, `Panel` and `TenantID` (empty means all tenants). `ListTickets` matches `TenantID` and `PanelID` by strict equality; an empty filter field means no filter.

### Known limits

- The widget's microphone button is enabled only after the first text message has created the conversation.
- A recording's `duration` is the figure the browser reports. The size limit is the real bound.
- Calling `Mount` twice on one service broadcasts every event twice, because each call adds an event listener.
- The default speech processor returns `ErrVoiceNotConfigured` (the service wraps it, so use `errors.Is`) until you set one with `svc.SetSpeechProcessor` (`NewHTTPSpeechProcessor` or your own). Until then a recording gets `503 voice_unavailable`.
- SQLite with several connections needs a busy timeout, for example `?_busy_timeout=5000` in the DSN.
- The widget was checked in headless Chrome only.
- Only the SQLite behavior of `SQLStore` has been run. Check your PostgreSQL setup before relying on it.

---

## Voice messages

`svc.SendVoiceMessage(ctx, support.VoiceFeatureRequest{...})` transcribes a recording with the speech processor, stores the audio (on the disk when `SetDisk` was called, else in the database) and the transcript as a user message, and passes the transcript through the same AI turn as a typed message. It returns the stored message and the reply. A recording with no speech returns `ErrEmptyTranscript`.

`support.NewHTTPSpeechProcessor(support.HTTPSpeechConfig{URL, APIKey, Model})` posts the audio as a multipart form to any OpenAI-compatible transcription endpoint (for example `https://api.openai.com/v1/audio/transcriptions` with `whisper-1`) and reads `text` and `language` from the answer. `URL` and `Model` are required. Errors never contain the key. It returns no English translation; the AI writes tool arguments in English itself.

To use another service, implement `support.SpeechProcessor`:

```go
type SpeechProcessor interface {
	ProcessVoice(ctx context.Context, audioBytes []byte, mimeType string, hintLang string) (originalText, englishText, detectedLang string, err error)
}
```

`svc.SubmitVoiceFeatureRequest` is the older entry point: the same flow, but a new ticket starts as a feature request and it returns the ticket.

---

## Knowledge base

The assistant knows your product from three places: `SetAbout`, the knowledge base, and `SetInstructions`.

```go
kb := support.NewKnowledgeBase()
kb.Register(support.FeatureKnowledge{
	Key:             "bulk_invoices",
	Title:           "Bulk invoice sending",
	Description:     "Send up to 500 invoices at once from the Invoices page.",
	VersionReleased: "v2.3.0",
	Status:          "active", // active | beta | planned | deprecated
	DocsURL:         "/help/bulk-invoices",
	Keywords:        []string{"bulk", "send many invoices", "batch"},
})
svc := support.NewService(store, kb)
```

Every feature is listed in the assistant's instruction, and the `search_knowledge` tool returns one feature whose title or key appears in the query, or whose keywords match it (two keywords must match, or the one keyword when a feature has only one). Give each feature several keywords. `NewKnowledgeBase()` starts with a seed of GoLaravel framework features; `Register` adds yours (the same `Key` replaces an entry). `support.SetDefaultKnowledgeBase` changes the default one used when you pass none.

---

## Upgrading from the keyword concierge

If you used `pkg/support` before this version (GoFilament included), the exported names and signatures are unchanged. What changed:

- Keyword replies and sample transcriptions are gone. Replies now come from the AI provider.
- With no AI provider registered, every message is handed to staff.
- With no speech driver, `SubmitVoiceFeatureRequest` fails with an error that wraps `ErrVoiceNotConfigured` (`speech processing failed: ...`); check it with `errors.Is`.
- `EscalateToLive` now sets `TargetPanel` (the `SetParent` answer, else the default panel).
