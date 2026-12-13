# AI support chatbot: overview and slice 1 design

Date: 2026-12-13
Status: draft, waiting for approval

This document has two parts. Part 1 records every decision made for the whole
feature, so later slices start from it. Part 2 is the buildable design for
slice 1 only. Slices 2 to 5 each get their own design document before they are
built.

---

## Part 1: The whole feature

### Intent

Every panel of an app built on GoLaravel or GoFilament gets one support
chatbot. It is AI first, takes voice from the start, and does four jobs:

1. **Answers questions.** For "how do I do X?" it guides the user through the
   app itself (screen dimmed, control highlighted, instruction shown) and, when
   the user asks, does the task for them.
2. **Takes feature requests.** It asks clarifying questions, refuses what is out
   of bounds, and queues the rest for approval.
3. **Flags bugs.** Technical errors are recorded separately and ranked by how
   critical they are.
4. **Hands over to a human** when the user asks or the AI cannot help.

Why: end users get help and can shape the product without the team triaging
every message by hand, and approved work can later be built by AI.

### Goals

- The base lives in GoLaravel. GoFilament inherits it and adds the staff side.
- Works on web and Flutter.
- Flexible at every step: each stage, price and mode can be switched off.

### Non-goals (for now)

- AI building and releasing approved items. The queue ends at "approved by the
  developer"; the build hook comes later.
- Collecting money for quoted features. Quotes are recorded; payment connects
  to `pkg/payment` later.
- A central developer hub of our own. GitHub issues play that role.
- Reading AI replies aloud.

### Anti-goals

- The AI answering with invented facts or canned filler when it has no real
  answer. With no AI provider set up, messages go to a human.
- The AI seeing or changing anything the user themself could not.
- Tenant names, user names or recordings appearing in public GitHub issues.
- Anything being built or fixed automatically without the developer's go.

### Decisions made with the product owner

**Where the chatbot appears.** Every panel: tenant panels, partner and
affiliate panels, and the super admin panel.

**Human support goes one level up.**

- A user of a tenant, partner or affiliate panel reaches the super admin's
  support staff.
- Where a panel owner has their own users (a SaaS owner with customers), those
  users reach that owner's support staff first.
- A super admin user reaches the developer, who has an account in the super
  admin panel.

**Feature requests** always end at the developer, through approvals:

```
user asks -> AI clarifies -> tenant/owner approves -> super admin approves
          -> developer approves -> (AI builds, later)
```

- A request made at a higher level skips the stages below it.
- Anyone in the chain can reject; the requester is told in their chat.

**Bug reports** skip the tenant and super admin approvals and go straight to
the developer's queue, ranked by severity.

**Boundaries.** Small additions (a report, a button) are allowed. Changes to
the core, anything critical, and things that cannot be built or deployed are
refused. The developer edits these rules on a settings page; the settings shape
the AI's instructions. The AI refuses in the chat, with the reason, before
anything is queued.

**Pricing** (built in slice 2, off by default).

- Off: no prices anywhere.
- On: the request travels up with no price. The developer answers "can be
  done, costs X" or "no charge". The quote travels back down; each level may
  add a margin and may never go below the price from above. At each level the
  person either passes the price down or pays it themself. The build starts
  only when the payer has accepted.

**Guide and do-it mode** (slice 3).

- Default is guiding: the user clicks.
- On request the AI does the task as far as it can.

**Where the developer works.** Inside each app, in its super admin panel. Each
item carries the app's name and version. Developer-stage items become GitHub
issues on that app's repository; closing the issue marks the item done and
tells the requester. GoPlesk may read the same queue later.

### Calls made by the designer (not yet challenged)

- Duplicate bug reports and feature requests merge into one item with a count.
- Bugs still wait for the developer's go before any fix.
- Approvers see the AI's summary plus the original words or recording, not the
  raw chat.
- The AI labels each request small, medium or large.
- Do-it mode: same permissions as the user; fills the form visibly; asks
  before saving, deleting or sending; every action logged as "done by AI for
  this user"; each panel can switch it off; falls back to guiding.
- AI provider is pluggable, Claude by default; one key set by the developer or
  super admin; a usage limit per tenant.
- Voice: speech is transcribed, the recording is kept, the AI replies in text
  in the user's language.
- GitHub: only the AI's summary is posted; issues go to the app's repository
  and the developer moves framework issues by hand.
- GoLaravel's Flutter package gains a chat screen and the walkthrough overlay;
  GoFilament's Flutter admin app reuses them.

### Approaches considered

- **A. Grow `pkg/support` into everything.** One place to look, but one very
  large package, and every change risks breaking GoFilament, which re-exports
  it today.
- **B. Several small GoLaravel packages, built as slices that each work on
  their own.** Chosen.
- **C. Build it all as a GoFilament plugin.** Quicker, since GoFilament knows
  its screens, but plain GoLaravel apps get nothing. Rejected: the base must
  live in GoLaravel.

### Slices, in order

1. **AI core and real chat** (this document, part 2).
2. **Request queue:** boundaries, approval chain, quotes and margins (off),
   duplicate merging, GitHub sync.
3. **Guide and do-it mode:** catalogue of screens, walkthrough overlay, AI
   acting with the user's permissions (reusing `pkg/mcp` tools and confirm
   levels).
4. **Flutter chat screen and overlay** in `clients/flutter`.
5. **GoFilament agent desk plugin** in its own repository: assignment, load
   balancing, approval and quote screens.

---

## Part 2: Slice 1, AI core and real chat

### What exists today

- `pkg/support` (added 2026-11-09): `Ticket`, `SupportMessage`,
  `VoiceRecording`, a `Store` interface with only `MemorySupportStore`, a
  `KnowledgeBase` of features, `Service` with `SendUserMessage`,
  `SubmitVoiceFeatureRequest`, `EscalateToLive`, `EscalateToSuperAdmin`,
  `SendAgentMessage`, `ResolveTicket`, and three events.
- Its "AI" is keyword matching (`shouldEscalateToLive`,
  `evaluateRequestComplexity`, `KnowledgeBase.FindMatching`) with canned
  replies in six languages. `DefaultSpeechProcessor.ProcessVoice` returns a
  hard-coded sample sentence per language.
- No HTTP routes and no chat screen in GoLaravel.
- GoFilament v1.68.0 re-exports the package (`type Service = gsupport.Service`),
  has its own SQL ticket store that implements `support.Store`, and a tickets
  resource that reads `Ticket` fields.

### What slice 1 delivers

A user opens a chat on a web page, types or speaks in their language, and gets
a real AI reply. The AI asks clarifying questions, and when it has enough it
records the conversation as a question answered, a bug, a feature request, or a
hand-off to a human. A staff member can see handed-off conversations and reply.
Everything is saved in the database.

### Constraints

- **Do not break GoFilament v1.68.0.** Exported names and method signatures in
  `pkg/support` stay. The `Store` interface gets no new methods; new storage
  needs are separate optional interfaces found by type assertion.
- **No new heavy dependencies.** Call AI and speech providers over HTTP with
  `pkg/http`, as the payment and notification drivers do.
- **PostgreSQL and SQLite**, like the rest of the framework.
- Follow existing patterns: a driver interface plus a registry (`pkg/mail`,
  `pkg/storage`), and an SQL store built as `oauth.SQLStore` is
  (`NewSQLStore(db, dialect, prefix...)`, `Migrate(ctx)`).

### New package: `pkg/ai`

The pluggable AI provider. Nothing in it knows about support.

- `Provider` interface with one required call: send a system instruction, a
  list of messages and a list of tool definitions; get back text and/or tool
  calls, plus token usage.
- Message parts: text, tool call, tool result.
- A registry: `ai.Register(name, provider)`, `ai.Use(name)`, `ai.Default()`.
- Drivers:
  - `anthropic`: Claude over HTTPS. The model name is configurable. The
    builder picks the current default model and request shape from Anthropic's
    documentation at build time.
  - `fake`: scripted replies and tool calls for tests, in the spirit of
    `pkg/http`'s `Faker`.
- `Budget` interface: `Allow(ctx, key) error` and `Spend(ctx, key, usage)`,
  keyed by tenant. Ships with a memory implementation and an SQL one (tokens
  per day). When a tenant is over budget the support service behaves as if AI
  were off for that message.
- Streaming is not in slice 1. The interface leaves room for an optional
  streaming provider later.

### Changes to `pkg/support`

**The AI turn.** `SendUserMessage` keeps its signature. In AI mode it now runs
a short loop with the provider instead of matching keywords:

1. Build the instruction from: what the app is (`Options.About`), the
   knowledge base entries, the user's language, the panel, and
   `Options.Instructions(ctx, ticket)` (the hook slice 2 uses for boundaries).
2. Send the conversation so far.
3. The AI may reply in text (an answer or a clarifying question) or call one of
   these tools:
   - `search_knowledge(query)`: look up features in the knowledge base.
   - `report_bug(summary, steps, severity)`: severity is low, normal, high or
     urgent.
   - `request_feature(summary, details, size)`: size is small, medium or large.
   - `hand_to_human(reason)`.
4. Tool results go back to the AI, which then writes the reply the user sees.
   The loop stops after a small fixed number of rounds.

The AI decides when it has asked enough; there is no separate classifier.

**Intake records.** `report_bug` and `request_feature` set the ticket's
`Category` and `Priority` and save an `Intake`: ticket ID, kind (bug or
feature), summary, details or steps, severity or size, English translation,
app name and version, status `new`. Slice 2 reads these. Stored through an
optional `IntakeStore` interface.

**No AI available.** If no provider is registered, the budget refuses, or the
provider errors: the user's message is saved, the ticket moves to human mode,
and the user sees a short system notice in their language. No invented reply.

**Hand-off.** `hand_to_human` and the user's own "talk to a person" button call
`EscalateToLive`. The target panel comes from a new hook,
`Options.Parent(ctx, ticket) string`, which returns the panel one level up.
Without the hook the target is the super admin panel, as today. GoFilament
supplies the real hierarchy later.

**Removed behaviour** (functions stay only if exported): keyword escalation,
keyword complexity rating, canned AI replies, the hard-coded speech samples.
`KnowledgeBase.FindMatching` stays and backs `search_knowledge`.

**Voice.** `SpeechProcessor` keeps its interface. The default now returns a
clear "voice is not set up" error. One real driver ships: an HTTP driver for
OpenAI-compatible transcription endpoints (URL, key and model configurable).
Translation to English is done by the AI provider, not the speech driver.
`SubmitVoiceFeatureRequest` keeps its signature and now transcribes, then
passes the text through the same AI turn as typed messages. A new
`SendVoiceMessage` does the same for any voice message, not only feature
requests. Recordings are saved to a `pkg/storage` disk; the database holds the
path, not the audio.

**Storage.** `support.NewSQLStore(db, dialect, prefix...)` with `Migrate`.
Tables: tickets, messages, recordings, intakes. It implements `Store` and
`IntakeStore`. Every query takes the tenant ID where the ticket has one.
`MemorySupportStore` stays for tests and also implements `IntakeStore`.

**Events.** Existing three stay. Added: `MessageAddedEvent`,
`IntakeRecordedEvent`.

### HTTP routes

`support.Mount(router, support.Options{...})`, in the manner of `mcp.Mount`.

Hooks in `Options`: `User(ctx)` (who is asking, their tenant and panel),
`Staff(ctx)` (may this person answer tickets, and for which panel), `About`,
`Instructions`, `Parent`, `Disk`, limits.

For users, each limited to their own tickets:

- start a conversation; list my conversations; read one
- send a text message; send a voice message (multipart upload)
- ask for a human
- live updates for one conversation over server-sent events, using
  `pkg/broadcast` with its private-channel check

For staff, limited to tickets targeted at their panel:

- list handed-off conversations; read one; reply; resolve

Rate limits use `pkg/ratelimit`. Limits on message length, recording size and
recording duration are set in `Options` with safe defaults.

### Web chat screen

`support.Widget(...)`: a templ component plus one small plain-JavaScript file,
with no framework, so it works in templ and Inertia apps alike.

```
                                   +----------------------------+
                                   | Support               _  x |
                                   +----------------------------+
                                   | AI  Hi, how can I help?    |
                                   |                            |
                                   |      How do I export my    |
                                   |      sales report?     You |
                                   |                            |
                                   | AI  Which month do you     |
                                   |     need?                  |
                                   +----------------------------+
                                   | [mic] Type a message  [>]  |
                                   | Talk to a person           |
                                   +----------------------------+
                                                        ( chat )
```

- A floating button opens the panel.
- Text box, send button, microphone button (hold or tap to record, using the
  browser's recorder), and a "Talk to a person" link.
- AI, staff and system messages are labelled as such.
- Language follows the existing `ResolveSupportLanguage`; right-to-left
  languages lay out right to left.
- A "typing" indicator while the AI works.

### Safety rules

- User messages and transcripts are untrusted text. The AI's tools in slice 1
  can only search the knowledge base and act on the current ticket.
- Tenant and user checks happen in the handlers and the store, never in the
  AI's instructions.
- The provider key is read from config, never sent to the browser or logged.
- Budget per tenant, rate limits per user.

### Settled details (designer's calls after a builder review)

**Ticket states when the AI cannot answer.**

- No provider registered at all: the message is saved and the ticket is truly
  escalated (`EscalateToLive`, status `escalated`, event fired, target panel
  set), so it lands in the staff queue.
- A provider error or a spent budget is temporary: the message is saved, the
  user sees a notice ("the assistant is unavailable, try again or talk to a
  person"), and the ticket stays in AI mode. It is not escalated, so an outage
  does not flood the staff queue. The user can still press "Talk to a person".
- A ticket returns to AI mode when staff resolve it: the user's next message
  reopens it with status `open` and mode `ai`.

**Where the hooks live.** The provider, budget, speech driver, disk, `About`,
`Instructions` and `Parent` are set on `Service` (setters, like the existing
`SetSpeechProcessor`). `Mount` takes a `Service` plus the HTTP-only options
(`User`, `Staff`, limits). This lets GoFilament, which builds its own `Service`
and never calls `Mount`, reach everything.

**GoFilament v1.68.0 compatibility.** Checked against its code: it calls
`SendUserMessage`, `SubmitVoiceFeatureRequest`, `EscalateToLive`,
`EscalateToSuperAdmin`, and reads `Feasibility`, `Voice.AudioData`,
`Voice.AudioBase64` and `TargetPanel`.

- It keeps compiling with no changes.
- Accepted behaviour change until it sets a provider: every message becomes a
  hand-off to staff, and `SubmitVoiceFeatureRequest` returns the "voice is not
  set up" error. This follows from the rule against invented replies.
- With no disk set on the `Service`, recordings stay in `Voice.AudioData` and
  `AudioBase64` as today. With a disk, the audio goes to the disk, `Voice.URL`
  is set, and the two byte fields are left empty.
- `Feasibility` is still filled for feature requests: size small maps to
  `simple`, medium and large to `complex`; `request_feature` takes an optional
  `already_exists` flag that maps to `existing_feature`.
  `FeatureRequestLoggedEvent` still fires.

**Who may see a handed-off ticket.**

- `Staff(ctx)` returns the panel the person answers for and a tenant ID. An
  empty tenant ID means all tenants (super admin staff). Staff see a ticket
  only if its `TargetPanel` equals their panel and, when their tenant ID is
  set, the ticket's tenant matches.
- `EscalateToLive` now sets `TargetPanel` from `Parent`, or from
  `Service.DefaultPanel` (default `"super_admin"`, exported as a constant) when
  there is no hook.
- Old tickets with an empty `TargetPanel` are treated as targeted at the
  default panel.

**Intakes.**

- "Question answered" stores nothing extra; it is the absence of an intake and
  a hand-off.
- One ticket can hold several intakes. `Category` and `Priority` on the ticket
  reflect the latest one.
- `request_feature` leaves `Priority` at normal. `report_bug` sets it from the
  severity.

**Budget.**

- The limit is tokens per tenant per day, set in config with an optional
  per-tenant override hook. The default is a modest cap, not unlimited; zero
  means unlimited and must be chosen on purpose.
- Tickets with no tenant share one budget key for the app.
- The SQL budget stores usage only.

**Voice details.**

- Recordings can be played back in slice 1: one route serves a recording to
  the ticket's own user and to staff allowed to see the ticket. The widget
  shows a small player on voice messages.
- The English text is whatever the AI writes into the tool arguments. There is
  no extra provider call per voice message. If the speech driver returns an
  English text it is stored; otherwise the message's English field stays empty.

### Testing

- `pkg/ai`: the Anthropic driver against `pkg/http`'s faker; budget tests.
- `pkg/support`: the AI turn with the fake provider (answer, clarifying
  question, bug, feature, hand-off, provider down, over budget); SQL store on
  SQLite; handlers for access rules (another user's ticket, another tenant's,
  staff of the wrong panel).
- Existing tests that assert canned replies are rewritten against the fake
  provider.

### Not in slice 1

Approval chain, boundaries settings page, pricing, duplicate merging, GitHub
sync, guiding and do-it mode, Flutter screens, staff assignment and load
balancing, streamed replies, read-aloud.

### Left to the builder

- Exact Go type shapes in `pkg/ai` and the table columns.
- The default Claude model and request format, from current Anthropic docs.
- The instruction wording given to the AI.
- The widget's styling, matching the framework's existing templ components.
- Documentation pages (`docs/ai.md`, `docs/support-chat.md`) and CHANGELOG
  entries in the repository's existing style.
