# AI Support Chat (pkg/support)

`pkg/support` is a support chat for your app. A user opens a chat on a web page, types or speaks, and gets a real AI reply. The AI can answer from your knowledge base, record a bug report or a feature request, and hand the conversation to your staff. Everything is saved in SQL.

It is built from:

- `pkg/ai` for the model, with a daily token budget per tenant (see [AI Providers](./ai.md));
- `support.NewSQLStore` for tickets, messages, recordings and intakes;
- `support.Mount` for the HTTP routes and the live updates;
- `support.Widget` for the chat widget (templ and plain JavaScript, no build step);
- an optional speech-to-text driver for voice messages;
- optionally, the [Request Queue](./requests.md), which turns the bugs and feature requests the chat records into an approval queue with GitHub issues and chat notices.

> **What has and has not been run.** The Anthropic driver's unit tests use a fake HTTP client. It was also run once against the live API with the default model (`TestLive`, opt-in): a plain reply and a tool round trip. The model returned no thinking blocks in that run, so passing thinking blocks back was not exercised live. The SQL store runs in the integration tests on SQLite, MySQL and PostgreSQL.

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

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/anthropic"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
	"github.com/hmmdlthf/golaravel/pkg/storage"
	"github.com/hmmdlthf/golaravel/pkg/support"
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

`Endpoint` is the prefix you gave `Mount`. `Guide` is the prefix you gave `guide.Mount`; set it to load the [guide overlay](./guide.md) (it is rendered as `data-guide-endpoint`), leave it empty for none. `Lang` picks the widget's texts (`en`, `si`, `ta`, `ar`, `es`, `de`; `ar` flips the widget to right-to-left). The widget loads `widget.css` and `widget.js` from the same prefix; both are embedded in the package and served by `Mount` without sign-in.

A new chat greets the user with `Hello`, the line `Intro` below it and `Suggestions`, questions to press. All of them, and the header's `Title`, have a default or may be left out; write them in the user's language:

```go
support.WidgetProps{
	Endpoint: "/support",
	Title:    "Help",
	Intro:    "I can explain a figure, find a screen, or show you the way.",
	Suggestions: []support.Suggestion{
		{Text: "Who still owes money?", Icon: "search"},
		{Text: "Show me how to close a month", Icon: "way"},
		{Text: "Something looks wrong", Icon: "flag"},
	},
}
```

The icons are `search`, `way`, `flag`, `book` and `chat` (the default).

### What the user sees

While the assistant works the chat lists what it is doing ("Thinking", "Looking for the right screen", ...), then shows the answer as it is written, with bold words and lists. The send button is a stop button until the answer is complete. Afterwards the steps fold into one line ("Worked for 6 seconds, 3 steps"), and the answer can be copied or asked again. The header starts a new chat, lists the earlier ones, and makes the window bigger. The chat opens on the conversation the user is in: one with a person, or one from the last 12 hours.

If the connection breaks during an answer the chat waits for the stored answer, up to two minutes, then says so and offers to try again.

### Colours

The widget's look is CSS variables on `#gl-support`. `widget.css` is linked inside the page's body, after your own style sheets, so override them with a more specific selector:

```css
body #gl-support {
  --gl-support-accent: #0f766e;       /* the button, the send button */
  --gl-support-accent-text: #ffffff;
  --gl-support-user-bg: #ccfbf1;      /* the user's messages */
  --gl-support-font: "Inter", sans-serif;
  --gl-support-width: 408px;
  --gl-support-width-big: 680px;
}
```

The others are `-link`, `-bg`, `-fg`, `-muted`, `-border`, `-field-border`, `-wash`, `-staff-bg`, `-done`, `-error`, `-read` and `-radius`. The widget is dark inside an element with the class `dark` or `data-theme="dark"`; set your dark colours there too (`body.dark #gl-support`, or `.dark body #gl-support`).

Call `support.Mount` once per service, or set `SkipBroadcast` on every further mount (see [App clients (Flutter)](#app-clients-flutter)).

### CSRF

If the routes sit behind `middleware.CSRF()`, the widget passes its check. On every request it sends a token in the `X-XSRF-TOKEN` header (`middleware.CSRFHeaderName`): the `content` of a `<meta name="csrf-token">` tag when the page has one, else the value of the `XSRF-TOKEN` cookie (`middleware.CSRFCookieName`) that the middleware sets. The cookie is set on any request that passes through the middleware, so a page served behind it is enough; a meta tag is only needed when the cookie is not readable by the page.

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
| `SetAnswerer(fn)` | A hook returning the name of who answers a handed-off ticket, for the notice "Kandy Computers will answer here." |
| `PassOn(ctx, id, panel, reason)` | Moves a ticket a person has to another panel, with its conversation, and tells the user who answers now. |
| `SetBoundaries(fn)` | A hook returning the request rules for a ticket: what the assistant must refuse to record. When it returns text, the rules join the system prompt and the assistant gets the `refuse_request` tool. Without the hook, or when it returns only whitespace, the chat is exactly as before. The [request queue](./requests.md) sets it for you with `Queue.Attach`. |
| `SetGuide(g)` | A [guide](./guide.md) (`pkg/guide`) that leads users through the pages of your app. Without one, or where it is switched off for a ticket, the chat is exactly as before. `BudgetKey(ticket)` returns the key a ticket's tokens are charged to; the guide uses it for its planning calls. |
| `SetDefaultPanel(panel)` | The hand-off panel when no parent answers. Default `super_admin` (`support.DefaultTargetPanel`). |
| `OnEvent(fn)`, `SetEventDispatcher(fn)` | Listen to [events](#events). |

Everything the user types is treated as untrusted. The tenant and user checks live in the HTTP handlers and the store, never in the instruction given to the AI.

---

## The conversation

1. The first message creates a ticket (`POST /tickets`). The AI answers.
2. The AI may call these tools, up to six provider calls per message:
   - `ask_user`: asks the user one to six questions with likely answers to choose from, and ends the turn. See [Questions with answers to choose](#questions-with-answers-to-choose).
   - `search_knowledge`: looks up the [knowledge base](#knowledge-base).
   - `report_bug`: records a bug (summary, steps, severity `low|normal|high|urgent`). The ticket becomes category `bug` with that priority.
   - `request_feature`: records a feature request (summary, details, size `small|medium|large`, `already_exists`). A request for something the app already does is noted on the ticket but not stored as an intake.
   - `hand_to_human`: hands the conversation to staff.
   - `refuse_request`: only when the boundaries hook returned rules. Records a request the assistant refused because it breaks a rule (summary, the rule as the reason). It is stored as an intake with status `refused`.
   - `find_screen`, `start_walk` and `continue_walk`: only when a [guide](./guide.md) is set and enabled for the ticket. They lead the user through a page of your app. With one, the assistant is also told which screens the app has, and may call `screen_details` to read what is on one, so it does not ask the user what the app already shows. See [What the assistant knows about your screens](./guide.md#what-the-assistant-knows-about-your-screens).
3. A call with missing or wrong arguments, or for a tool that does not exist, gets an error result fed back to the model. Nothing is stored for it.
4. Only the 40 most recent messages are sent to the provider, and the first one sent is from the user.
5. Two messages for the same ticket at the same time are handled one after the other: each gets its own reply, in order.

A resolved or closed ticket goes back to AI mode when the user writes again.

### Questions with answers to choose

When the assistant needs to know something only the user can tell, it calls `ask_user` with one to six questions, each with up to eight suggested answers. The questions are stored as the AI's message, as plain text every client can show:

```text
A few questions about the widget.

1. What should it show?
☐ Sales
☐ Stock

2. Who sees it?
- Owners
- Everyone
```

Options marked `☐` may be combined; of those marked `-` one is chosen. In the routes such a message also carries `intro` (the text before the questions) and `questions` (`[{"text", "options", "multiple"}]`), so a client can ask them one by one; `support.ParseQuestions(content)` gives the same in Go. The answer is an ordinary user message. The web widget and the Flutter `SupportChat` ask them in a card with buttons.

### The user's own requests

`GET /requests` lists the bugs and features the user asked for in the chat and how far each is. It answers `404 not_found`, and `/config` says `"requests": false`, until a hook is set with `svc.SetUserRequests(fn)`. The [request queue](./requests.md#what-the-requester-sees) sets it for you in `Attach`.

### Hand-off to staff

A ticket is handed off when the AI calls `hand_to_human`, when the user asks for a person (`POST /tickets/{id}/human`), or when no AI provider is available at all. The ticket then has `mode` `live`, `status` `escalated`, an `escalated_at` time, and a `target_panel`: the one `SetParent` returns, else `DefaultPanel()`.

- The user gets a system message, "A person from the support team will answer here.", in the ticket's language. It is stored at the moment of the hand-off (after the AI's reply when the AI handed it over), so it keeps its place and every later message comes after it.
- Handing off a ticket that is already in live mode (and not resolved or closed) changes nothing and sends no event, so pressing "Talk to a person" twice is harmless.
- In live mode the AI stops answering; the reply in the response is `null`.
- A user message in live mode leaves status `escalated` alone and turns `pending` (staff replied) into `open`.
- Staff reach a ticket only once it was handed to a person (`mode` live, or `escalated_at` set), and only when the ticket's target panel equals their panel (an empty target counts as the default panel) and, if their `TenantID` is set, the ticket's tenant matches. A conversation that only ever involved the AI is private to its user.
- Staff write (reply or resolve) only while the ticket is in live mode. Once the user reopens a resolved ticket it is back with the AI: staff can still read it by ID, but a reply or resolve answers `409 not_live`.
- Guessing another ticket's or recording's ID gives a 404 that looks the same as "does not exist".

### Sent, delivered and seen

Like in a messenger, a message in a handed-off conversation has ticks: one when it is stored, two when it reached the other side, two blue ones when the other side saw it.

A ticket's `Receipts` hold, for the user and for staff, when the newest message that reached them and the newest they saw were written; everything older counts too. `ticket.MessageState(&msg)` turns that into `sent`, `delivered` or `read` (`""` for the AI's messages and notices). A user's message that was answered, by the AI or a person, was read.

| Side | Delivered | Seen |
|---|---|---|
| User | `GET /tickets`, or the chat receives the message out of sight | The chat shows the open thread in front (`POST /tickets/{id}/receipt`) |
| Staff | `GET /staff/tickets` | `GET /staff/tickets/{id}` |

For your own staff screen call `svc.MarkSeen(ctx, ticket, support.SideStaff, read, time.Time{})` with the ticket you showed. It writes only when there is news, so it may run on every refresh. Changes are broadcast as a `receipts` event.

Receipts are kept by stores that implement the optional `ReceiptStore` (`SQLStore` and `MemorySupportStore` do; `SQLStore.Migrate` adds the four columns `user_delivered_at`, `user_read_at`, `staff_delivered_at` and `staff_read_at`, in Unix nanoseconds, to `support_tickets`). **If you create the tables with your own migration, add these columns before you update.** With another store the chat works the same without ticks.

### When the AI is unavailable

The user never sees text pretending to be the AI. In these cases they get a system message (sender type `system`, localized to the ticket's language) instead:

| Case | What the user sees |
|---|---|
| Provider returns an error, an empty answer, or a refusal (`StopReason` `refusal`) | "The assistant is unavailable right now. Please try again, or ask to talk to a person." No AI text is stored. |
| The reply hit the token limit (`StopReason` `max_tokens`) with tool calls | The same notice. The cut-off tool calls are never run. |
| The reply hit the token limit with text only | The text, stored as the AI reply, followed by "(reply cut short)". |
| Token budget used up for the tenant | The same unavailable notice. No provider call is made. |
| The model keeps calling tools and never answers (6 rounds) | The same unavailable notice. |
| No provider registered or set | The ticket is handed to staff and the user gets the hand-off notice. |
| No speech driver and the user sends a recording | `503 voice_unavailable` with a localized `notice` ("Voice messages are not set up. Please type your message."). |

When a turn fails after a tool already acted, the notice says what happened instead: the hand-off notice when the AI handed the ticket to staff in that turn, else "Your report was recorded, but the assistant cannot reply right now. ..." when it recorded a bug or feature request.

Notices exist in English, Sinhala, Tamil, Arabic, Spanish and German. Each failure is also reported to your code as an [`ErrorEvent`](#errors-for-the-operator).

---

## Routes

All paths are under the prefix you give `Mount` (`/support` here). Bodies are JSON unless noted. A route that needs an identity answers `401 {"error":"unauthenticated"}` without one.

| Method and path | Who | What |
|---|---|---|
| `GET /config` | user | The limits a client checks before sending: `{"max_message_len", "max_recording_bytes", "max_recording_seconds", "voice", "requests"}`, from `Options` after defaults; `voice` is `svc.VoiceAvailable()` and `requests` is whether `GET /requests` has something behind it. Sent with `Cache-Control: private, no-store`. |
| `POST /tickets` | user | Start a conversation. Body `{"message", "language"?}`. Returns `201 {"ticket", "reply"}`. |
| `GET /tickets` | user | The user's tickets (without messages). Staff messages in them count as delivered. |
| `GET /tickets/{id}` | user | One ticket with its messages. |
| `POST /tickets/{id}/messages` | user | Body `{"message"}`. Returns `{"message", "reply", "ticket"}`; `reply` is `null` in live mode, `ticket` is `{"mode", "status"}` after the turn. When the AI handed over, `notice` is the system message after its reply. |
| `POST /tickets/{id}/voice` | user | Multipart: `audio` (file, an `audio/*` type), `duration` (seconds), `language`. Returns `{"message", "reply", "ticket"}` as above. |
| `POST /tickets/{id}/human` | user | Hand the ticket to staff (does nothing when it already is). Returns `{"ticket"}`. Shares the message rate limit. |
| `POST /tickets/{id}/receipt` | user | Body `{"message_id", "read"}`: the messages up to this one arrived or, with `read`, were seen. `422 unknown_message` for an ID that is not in the ticket. |
| `GET /requests` | user | What the user asked for, newest first: `{"requests": [{"id", "ticket_id", "kind", "summary", "state", "step", "steps", "reason"?, "created_at", "updated_at"}]}`. See [the user's own requests](#the-users-own-requests). |
| `GET /events?channel=<channel>` | user or staff | Server-sent events for one ticket channel. `403` for a channel the caller may not see. |
| `GET /recordings/{id}` | user or staff | The recording's audio, served only to someone who may see its ticket. `Range` requests are answered (`206`), so players can seek. |
| `GET /widget.js`, `GET /widget.css` | public | The widget's assets. |
| `GET /staff/tickets` | staff | Tickets in live mode for the staff member's panel (and tenant, when set). A ticket that was handed off and later went back to AI mode is not listed, but staff can still open it by ID. User messages in them count as delivered. |
| `GET /staff/tickets/{id}` | staff | One ticket with its messages, which count as seen. |
| `POST /staff/tickets/{id}/messages` | staff | Body `{"message"}`. `409 not_live` unless the ticket is in live mode. |
| `POST /staff/tickets/{id}/resolve` | staff | Body `{"notes"?}`. `409 not_live` unless the ticket is in live mode. |

The staff routes exist only when `Options.Staff` is set.

Errors:

| Status | Codes |
|---|---|
| 400 | `invalid_json`, `invalid_form` |
| 401 | `unauthenticated` |
| 403 | `channel_forbidden` (events) |
| 404 | `not_found` |
| 409 | `not_live` (staff reply or resolve on a ticket that is back with the AI) |
| 413 | `body_too_large` (JSON over 1 MiB), `recording_too_large` |
| 422 | `empty_message`, `message_too_long`, `missing_audio`, `not_audio`, `recording_too_long`, `empty_transcript`, `unknown_message` |
| 429 | rate limit (messages, hand-off and voice) |
| 503 | `voice_unavailable`, `unavailable` (events: the ticket could not be checked; retry) |
| 500 | `server_error` (also reported as an `ErrorEvent` with `Op` `"http"`), including a store error while loading a ticket: only a missing ticket is a 404 |

An empty or oversized message, or a recording over the limits, is refused before anything is stored and before any provider call.

### Following an answer while it is made

`POST /tickets`, `POST /tickets/{id}/messages` and `POST /tickets/{id}/voice` answer in one piece, unless the request says `Accept: text/event-stream`. Then they answer `200` with server-sent events:

| Event | Data |
|---|---|
| `message` | `{"message", "ticket": {"id", "mode", "status"}}`: the user's message is stored. |
| `step` | `{"kind", "label"}`: what the assistant does now, `label` in the ticket's language. Kinds: `thinking` (always the first), `search`, `screen`, `notes`, `walk`, `record`, `hand_off`. |
| `text` | `{"text"}`: the next piece of the answer. |
| `clear` | `{}`: the text so far was not the answer yet; forget it. |
| `done` | What the route answers without streaming. The answer in it replaces the pieces. |
| `error` | `{"error": code}`: the turn failed after the stream began. |

Exactly one `done` or `error` ends the stream; a stream that ends without either broke on the way, and `GET /tickets/{id}` has what was stored. A comment every 15 seconds keeps the connection open. A request that is refused before the first event gets the status and JSON of the table above, so look at the response's content type.

The turn runs to its end and is stored even when the client goes away. `POST /tickets/{id}/stop` stops it: `{"stopped": true}`, or `false` when nothing was running. What was written until then is stored as the answer. In an app of several instances the stop must reach the instance that answers.

An answer lasts longer than most requests. Give the server a `WriteTimeout` of a few minutes, or extend the deadline for these routes with `http.ResponseController`, and turn off response buffering in a proxy in front (the routes send `X-Accel-Buffering: no`).

In your own Go code, `support.WithProgress` on the context reports the same steps and text of a turn you run yourself.

---

## Events

### Live updates in the browser

`Mount` broadcasts through `Options.Hub` (default `broadcast.DefaultHub()`) on the channel `support.TicketChannel(id)`, which is `private-support.ticket.<id>`:

| SSE event | Payload |
|---|---|
| `message` | The message as JSON: `id`, `ticket_id`, `sender_type` (`user`, `ai`, `agent`, `system`), `sender_name`, `content`, `created_at`, and when present `sender_role`, `original_language`, `translated_english`, `recording_id`, `audio_url`. Audio is never sent inline. `audio_url` is built from the `Mount` prefix; a client behind another path should build `<endpoint>/recordings/<recording_id>` itself, as the widget does. |
| `ticket` | `{"mode", "status"}`, after a hand-off, a resolve, or a reopen (the user wrote to a resolved ticket). |
| `receipts` | `user_delivered_at`, `user_read_at`, `staff_delivered_at`, `staff_read_at`, those that are set: a message arrived or was seen. A ticket's JSON has the same under `receipts`. |

These come beside the stream of [an answer being made](#following-an-answer-while-it-is-made), and reach every client that has the conversation open. The widget subscribes with `GET /events?channel=...` and shows messages as they come. Because of that, the user sees staff replies without reloading. When the stream drops and reconnects, the widget fetches the ticket and adds any messages it missed.

### Events for your code

Listen with `svc.OnEvent(fn)` (any number of listeners) or `svc.SetEventDispatcher(fn)`:

| Event | When |
|---|---|
| `*support.TicketCreatedEvent` | A ticket is opened. |
| `*support.MessageAddedEvent` | A message is stored on a ticket. |
| `*support.IntakeRecordedEvent` | The AI recorded a bug or feature request (`Intake` has the details). |
| `*support.IntakeRefusedEvent` | The AI refused a request that breaks the request rules, and the refusal was stored as an intake with status `refused` (`Ticket`, `Intake`, `Timestamp`). |
| `*support.FeatureRequestLoggedEvent` | The AI logged a feature request: original text, English summary, feasibility. |
| `*support.TicketEscalatedEvent` | A ticket was handed to staff (`Reason`, `TargetPanel`). |
| `*support.ErrorEvent` | Something failed that the user only sees as a notice or a `server_error`. See below. |

Use them to notify your team by mail, Slack or a push notification.

### Errors for the operator

A failed provider call, a budget error, a speech service error or a failed write during a tool call shows the user a notice, and a failed handler answers `500 server_error`. None of that reaches your logs by itself. Each one is dispatched as a `*support.ErrorEvent{TicketID, Op, Err}`, with `Op` one of `"provider"`, `"budget"` (including `ai.ErrOverBudget` when a tenant runs out), `"speech"` (not for `ErrVoiceNotConfigured`), `"store"` (a tool's write failed; the model is only told it "could not be recorded, please try again"), `"tool"` (a lookup of a website for visitors failed) and `"http"` (`TicketID` is empty for list routes). `Err` never contains a provider or speech key. `Mount` never sends it to browsers. Log it:

```go
svc.OnEvent(func(e any) {
	if ev, ok := e.(*support.ErrorEvent); ok {
		log.Printf("support %s error on %q: %v", ev.Op, ev.TicketID, ev.Err)
	}
})
```

### Bugs and feature requests

When the store supports it (`SQLStore` and `MemorySupportStore` do), each recorded bug or feature request is saved as an `support.Intake` with the summary and details in English written by the AI, the user's own latest message, the app name and version, and a `new` status. Read them with `store.ListIntakes(ctx, support.IntakeFilter{TenantID: "acme", Kind: support.IntakeBug})`. `IntakeStore` and `RecordingStore` are optional interfaces found by type assertion, so a custom `Store` can leave them out.

An intake also carries:

- `Status`: `new`, or `refused` (`support.IntakeStatusRefused`) for a request the boundaries turned away.
- `Reason`: why the intake has its status. For a refusal, the rule the assistant gave.
- `RecordingID`: the voice recording the report came from, if the user spoke it.

`support.IntakeFilter` has a `Since` field: when it is not zero, only intakes created at or after it are listed. The request queue uses it to catch up on intakes it missed.

### Notices from outside a turn

`svc.PostNotice(ctx, ticketID, text, key)` stores a system message on a ticket from outside a chat turn, for status updates (the request queue uses it to tell a user their request was approved). It waits for any turn running on the ticket, and does not change the ticket's mode or status. A non-empty `key` makes the call idempotent: the message ID derives from the key, and a message already stored with that ID is returned as it is. It returns `ErrTicketNotFound` for a ticket that does not exist.

**Never call it from a chat event listener (`svc.OnEvent`) for the ticket the event is about.** Those events fire inside the turn, which holds the ticket's lock; the lock is not re-entrant, so `PostNotice` would wait for the turn and the turn would never end. Post from elsewhere, as the request queue does from its worker.

### Walks: guide and do-it mode

With `svc.SetGuide(g)` the assistant can walk a user through the page they are on: it finds a screen of your app (`find_screen`), starts a walk (`start_walk`, mode `guide` or `do`) and continues it with values the user gives (`continue_walk`). The message, voice and create-ticket answers then carry the active walk under a `walk` key (`id`, `rev`, `screen`, `title`, `path`, `mode`, `state`), and the widget hands it to the overlay. When a walk ends, a notice is posted on the ticket in its language, and for ten minutes the next turn's instructions say how it ended. `pkg/support` only knows the small `support.Guide` interface; the package that implements it is [`pkg/guide`](./guide.md), which also documents what is sent to the AI provider, the markers a page needs and the routes.

---

## Limits and defaults

`support.Options` (zero values mean the default):

| Field | Default | Meaning |
|---|---|---|
| `MaxMessageLen` | 4000 | Characters (runes) per message. |
| `MaxRecordingBytes` | 10 MiB | Size of one recording. |
| `MaxRecordingSeconds` | 120 | Longest recording. |
| `MessagesPerMinute` | 20 | Per tenant and user key, shared by `POST /tickets`, `POST /tickets/{id}/messages` and `POST /tickets/{id}/human`. |
| `VoicePerMinute` | 5 | Per tenant and user key, on `POST /tickets/{id}/voice`. |
| `Hub` | `broadcast.DefaultHub()` | |
| `User` | required | `Mount` panics when it is nil. |
| `Staff` | nil | No staff routes. |
| `SkipBroadcast` | false | Serve the routes without sending the service's events to `Hub`. Set it on every `Mount` after the first for one service. |

Other defaults: 40 messages of history and 6 provider calls per user message; 200,000 tokens per tenant per UTC day (when you set a budget with the default limit); 4096 output tokens and a 60 second timeout per Anthropic call; JSON bodies up to 1 MiB.

`Identity` holds `UserKey`, `UserName`, `UserEmail`, `TenantID` and `PanelID`. A user sees only tickets with their `UserKey` and `TenantID`. `StaffIdentity` holds `ID`, `Name`, `Role`, `Panel` and `TenantID` (empty means all tenants). `ListTickets` matches `TenantID` and `PanelID` by strict equality; an empty filter field means no filter.

### Known limits

- The widget's microphone button is enabled only after the first text message has created the conversation.
- A recording's `duration` is the figure the browser reports. The size limit is the real bound.
- Each `Mount` adds an event listener to the service, so two mounts of one service broadcast every event twice. Set `SkipBroadcast: true` on every mount after the first; then each event is broadcast once, by the first mount.
- The default speech processor returns `ErrVoiceNotConfigured` (the service wraps it, so use `errors.Is`) until you set one with `svc.SetSpeechProcessor` (`NewHTTPSpeechProcessor` or your own). Until then a recording gets `503 voice_unavailable`.
- SQLite with several connections needs a busy timeout, for example `?_busy_timeout=5000` in the DSN.
- The widget is checked in headless Chrome only: run `go run ./pkg/support/browsertest -addr 127.0.0.1:18432` and `node pkg/support/browsertest/check.js http://127.0.0.1:18432` (needs Playwright).
- Event listeners run while the ticket's lock is held. A listener must not call back into the service for the same ticket synchronously (that waits for itself); start a goroutine for that.
- The ticket's lock is held for the whole AI turn, so a staff reply or "Talk to a person" pressed during a slow turn waits for the turn to finish. The lock is per process: several app instances on one database do not serialise work on a ticket.

---

## Visitors of public pages

The chat also works on a landing page or an online store, for people who are not signed in. The visitor never pays: the owner of
the page does. It is a service of its own, with its own store:

```go
store, _ := support.NewSQLStore(db, database.Postgres, "visitor_") // tables of its own; see Migrate
visitors := support.NewVisitorService(store)
visitors.SetProvider(provider)

support.MountVisitors(app.Router, "/chat", visitors, support.VisitorOptions{
	Site: func(c *gcontext.Context) (*support.VisitorSite, error) {
		shop := shopByHost(c.Request.Host)
		if shop == nil || !shop.ChatOn {
			return nil, nil // no chat here: every route answers 404
		}
		return &support.VisitorSite{
			ID:             shop.ID,
			Name:           shop.Name,
			About:          shop.Facts,  // what the assistant may answer from
			Rules:          shop.Rules,  // what the owner wants it to do and not to do
			Budget:         shopCredits, // who pays; from credits.Meter.Budget
			Account:        shop.ID,     // the account that budget is asked with
			Tools:          []support.VisitorTool{findProducts(shop)},
			Panel:          "app",
			MessagesPerDay: shop.ChatMessagesPerDay,
		}, nil
	},
})
```

On the page, outside of any CSRF middleware: `@support.Widget(support.WidgetProps{Endpoint: "/chat", Lang: lang, Visitor: true})`.

**Who pays.** Each request says which budget pays. For the app's own landing page use `Meter.PaidBy`, for a customer's page
`Meter.Budget` with the customer as `Account`. Without a budget the assistant does not answer. When the credits are gone,
visitors are not told about credits: they are asked for their contact details.

**What it can do.** Answer from `About` and `Tools`, ask questions with answers to press, and take a name with a phone number or
email address. `Tools` must only read, and only what every visitor may see. The assistant has none of the tools for signed-in
users, and is told to stay with the website, to promise no prices or delivery times that it was not given, and to ask for no
passwords or card numbers. Voice messages are off. It can link pages of the website, with addresses
from `About` or a tool; the chat never makes a link to another website.

**Limits**, all in `VisitorOptions`:

| Field | Default | Meaning |
|---|---|---|
| `MaxMessageLen` | 1000 | Characters per message. |
| `VisitorPerMinute`, `VisitorPerDay` | 6, 30 | Messages of one visitor. |
| `AddressPerMinute`, `AddressPerDay` | 12, 60 | Messages from one internet address, whatever the cookie. IPv6 counts per /64. |
| `SitePerMinute`, `SitePerDay` | 30, 200 | Messages on one website; `VisitorSite.MessagesPerDay` overrides the day. |
| `PerConversation` | 30 | The visitor's messages in one conversation. |
| `ContactsPerHour` | 5 | Contact details left from one internet address. |

An answer is at most 1,500 tokens, with 20 messages of history and 4 provider calls. A day is the last 24 hours. The days of a
visitor and a website are counted from the store, the others in `pkg/ratelimit`; a counter that fails refuses the message. The
limits of a day and a conversation answer `429 chat_limit`, those of a minute `429 rate_limited`. Behind a proxy, the limits per
address need `context.SetTrustedProxies`.

**A person.** Nobody may be there to take over, so "Talk to a person" shows a form for contact details; it works without the
assistant too. The ticket becomes `escalated` with the details in `EscalatedReason`, and listeners get a `TicketEscalatedEvent`.
The assistant keeps answering until somebody writes with `SendAgentMessage`; from then on only people do, until the ticket is
resolved.

**Privacy.** A page view sets no cookie. The first message sets `gl_visitor` (HttpOnly, 30 days), of which only a hash is stored,
and a conversation is found only with that cookie on the website it began on. Requests that change something must come from the
page's own origin. Delete old conversations with `SQLStore.DeleteBefore`, and mention the chat in your privacy page.

## App clients (Flutter)

The Flutter package (`clients/flutter`) talks to the same routes with the app's own bearer token. Those requests carry no CSRF token, so give the app a second `Mount` of the same service at its own prefix, inside the app's bearer-token API group and outside `middleware.CSRF()`:

```go
// The web mount, behind CSRF and the session, as above.
web := app.Router.Group("", middleware.CSRF())
support.Mount(web, "/support", svc, support.Options{User: sessionUser, Staff: sessionStaff})

// The app mount: bearer tokens only, no CSRF, no second broadcast.
api := app.Router.Group("/api")
support.Mount(api, "/support", svc, support.Options{
	User: func(c *gcontext.Context) (*support.Identity, error) {
		user, _, err := auth.AuthenticateBearer(c, jwtManager)
		if err != nil {
			return nil, nil // no valid bearer token: 401
		}
		return &support.Identity{UserKey: user.GetAuthIdentifier(), PanelID: "app"}, nil
	},
	SkipBroadcast: true,
})
```

**The app mount's `User` must return the same `UserKey` and `TenantID` that the web mount's `User` returns for the same person**, or the app and the web widget show that person different conversations.

**The app mount's `User` must accept bearer tokens only, never the session cookie.** A browser sends its cookie with every request, so a cookie accepted on a route outside `middleware.CSRF()` lets any site post messages as the signed-in user: it reopens CSRF for browser users.

- `SkipBroadcast: true` keeps each event to one broadcast. The first mount broadcasts for both, and the app mount's `GET /events` reads the same hub.
- A broadcast `message` event's `audio_url` is built from the first mount's prefix (`/support/recordings/...` here). An app client fetches `<its prefix>/recordings/<recording_id>` instead, with its own headers.
- Both mounts share rate-limit counters when their limits are the same: the `ratelimit` key is the limit, the window, the tenant and the user key, not the prefix, so a user's messages count once across web and app. With different `MessagesPerMinute` or `VoicePerMinute` the two mounts count separately, which doubles what a user may send. Use the same values on both.
- `GET /config` tells the app the limits of its own mount, so give both mounts the same `MaxMessageLen`, `MaxRecordingBytes` and `MaxRecordingSeconds`.

The Flutter side, `SupportClient` and the drop-in `SupportChat` widget, is described in [Flutter: Support chat](./flutter-multiplatform.md#5-support-chat).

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
- `EscalateToLive` now sets `TargetPanel` (the `SetParent` answer, else the default panel), and does nothing for a ticket that is already in live mode and not resolved or closed.
- The in-memory store's `ListTickets` now matches `TenantID` and `PanelID` by exact equality; an empty filter field still means no filter.
- Tests that expect the old keyword replies or sample transcriptions need a fake provider (`ai.NewFake`) and a speech processor (`svc.SetSpeechProcessor`).

### Upgrading to the request queue

The additions for the [request queue](./requests.md) are non-breaking: no exported name is removed, no signature changes, the `Store` interface is untouched, and with no boundaries hook the chat behaves as before. New are `Service.SetBoundaries`, `Service.PostNotice`, the `refuse_request` tool, `IntakeRefusedEvent`, `IntakeStatusRefused`, the `Reason` and `RecordingID` fields of `Intake`, and `IntakeFilter.Since`.

**Run `SQLStore.Migrate` again when you upgrade.** The intakes table gains the columns `reason` and `recording_id`. `Migrate` adds them when they are missing and is safe to run any number of times.
