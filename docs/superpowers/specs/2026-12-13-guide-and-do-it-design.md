# Guide and do-it mode: slice 3 of the AI support chatbot

Status: awaiting approval.
Parent design: `docs/superpowers/specs/2026-12-13-ai-support-chatbot-design.md`
(Part 1 describes the whole feature; this document is slice 3 of it).

## Intent

Slices 1 and 2 (released in v1.39.0 and v1.40.0) made the support chat answer
questions in text, record bugs and feature requests, and run a request queue.
For "how do I do X?" the chat can still only describe the app in words.

Slice 3 lets the chat work on the page the user is looking at:

- **Guide (default).** The page is dimmed, one control is highlighted, a
  short instruction is shown, and the user does the step. This is a "walk".
- **Do-it.** On request the AI fills the fields itself, visibly, and stops
  to ask before anything that saves, deletes or sends.

Why: users who get stuck would otherwise write to a person. The chat should
teach them the app, or get the task done, without a person.

## Goals

- A plain GoLaravel app gets both modes by registering its screens and
  marking its controls in HTML. No per-task scripting.
- GoFilament can later produce the screen list and the markers from its
  resources and forms (slice 5); nothing here may block that.
- The step format and routes are plain JSON so the Flutter overlay (slice 4)
  reuses them.
- The chat package changes as little as possible; GoFilament keeps compiling.
- The safety rules below hold whatever the AI answers.

## Non-goals

- Acting through server-side tools (`pkg/mcp`). Do-it mode acts in the page
  only. The parent design's "reusing `pkg/mcp` tools and confirm levels" is
  dropped for this slice: those confirmations are tied to an outside AI
  app's connection.
- Tasks that have no screen. The AI answers those in text, as today.
- Screens whose address needs an ID (edit product 12) as walk targets. A
  walk reaches them by steps from a registered screen (open the list, press
  the row's edit link), when those controls are marked.
- Hand-written guides per task. May come later as an override.
- A standing "always do it for me" preference. Do-it lasts one walk.
- The Flutter overlay (slice 4) and GoFilament's generated catalogue
  (slice 5).
- Reading the AI's instructions aloud.

## Anti-goals

- The AI pressing a control that saves, deletes or sends without the user
  confirming that press.
- What is typed in a field, or any page text outside the marked controls,
  reaching the AI provider.
- The AI filling a password, payment or file field.
- The AI pointing a user at a screen that user may not open.
- A walk carrying on over a page that no longer matches its plan.
- Text on the page (a label, a choice) steering the AI or the overlay.
- The overlay trapping the user: Stop and Esc always end the walk, and a
  script failure never leaves the page dimmed.

## Decisions made with the product owner

1. **Do-it mode acts in the page**, on the same controls guiding highlights.
   The user watches. The request that saves is the user's own, so the app's
   own permission checks apply and the AI cannot exceed the user's rights.
2. **The AI learns the app from two sources, split by job.**
   - The app registers a short list of screens in Go: name, address, one
     line on what it is for, who may open it. The AI uses it to pick the
     screen.
   - On the page, controls carry a marker in the HTML. The widget reads the
     marked controls of the live page and the AI plans the steps from them.
3. **Labels, not values.** The widget sends each control's label, kind and
   choices. It never sends what is typed in a control.
4. **The AI plans one page at a time; the browser runs the plan.** The
   widget asks for a plan when a walk starts on a page and when a new page
   loads during a walk. It runs the steps itself and returns to the AI only
   on a page change, a mismatch or missing information.
5. **Behaviour** (approved as a list):
   - A walk is offered when a registered screen fits and the user may open
     it; otherwise the AI answers in text.
   - A walk continues across page loads.
   - Guiding: one control at a time; the step advances when the user does
     it; Stop is always shown; Esc ends the walk.
   - A page that does not match the plan stops the walk and the AI says so.
   - Do-it is started per walk by "Do it for me" on the step bubble or by
     asking in the chat. It fills fields one by one using only what the user
     said; it asks in the chat for what is missing.
   - A control with no marker saying otherwise counts as one that saves,
     deletes or sends.
   - The user touching the page during do-it takes control back at once.
   - Every AI action and every confirmed press is logged as done by AI for
     that user, and reaches the app as an event.
   - Each panel can switch off do-it, or guiding and do-it both.

## Approaches

How the AI drives the steps:

- **A. Plan per page, run in the browser.** One AI call per page; steps
  advance instantly; rules enforced outside the AI. Chosen.
- **B. The AI decides every step.** Adapts to anything, but each step waits
  on the AI and spends from the tenant's usage limit. Rejected: slow and
  costly for ordinary forms.
- **C. Steps written by hand, the AI picks the guide.** Predictable and
  free of planning cost, but every task must be written and kept in step
  with the screens. Rejected for now; contradicts decision 2.

Where the code lives: a new package `pkg/guide`, per the parent design's
choice of several small packages. `pkg/support` gains a small hook and two
tools; it does not import `pkg/guide`.

## What exists today (for the builder)

- `pkg/support`: `Service.runTurn` runs the AI with four tools
  (`turnTools`; `refuse_request` is a fifth when boundaries are set) inside one
  HTTP request, under the ticket lock. `Service.instruction` builds the
  system text. `history` skips system messages, so the AI never sees
  notices.
- `support.Mount(r, prefix, svc, Options{User, Staff, Hub, ...})` serves
  the routes and the widget's assets. `Options.User` returns the
  `*Identity` of the request.
- `widget.templ` / `widget.js` / `widget.css`: one vanilla script, no build
  step, labels in six languages (en, si, ta, ar, es, de), RTL for Arabic.
  The ticket ID is kept in `sessionStorage`; the widget is rendered by
  every page that includes `support.Widget(props)`, and reuses the user's
  open ticket across pages and panels.
- A ticket's `PanelID` is fixed when it is created and a ticket carries no
  roles. The chat tools run inside `SendUserMessage`, which has no request
  identity. GoFilament implements `support.Store` itself, so that
  interface must not change.
- `pkg/ai`: `Provider.Complete(ctx, Request{System, Messages, Tools,
  MaxTokens})`, `Budget.Allow/Spend`, `ai.Fake` for tests.
- `pkg/requests` shows the house pattern for a store with a memory and a
  SQL implementation sharing one contract, run on SQLite, MySQL and
  PostgreSQL in `integration/`.

## The design

### 1. Screens (Go)

```go
type Screen struct {
    Key   string // "products.create"; unique
    Title string // "Add a product"
    Path  string // "/admin/products/new"; no parameters
    About string // one line: what the user does here
    Panel string // "" = every panel
}
```

- The app registers screens once (`guide.New(Config{Screens: ...})` or a
  `Register` call; builder's choice).
- `Config.CanOpen func(ctx, Viewer, Screen) bool` filters them for the
  asking user. `Viewer` carries the ticket (tenant, user key, panel) and,
  when the call comes from an HTTP request, that request's
  `*support.Identity`; inside a chat turn the identity is nil and the app
  decides from the ticket's tenant and user key. nil hook = every screen
  whose `Panel` is empty or equals the ticket's `PanelID`.
- It is asked twice: when the AI looks for screens (chat turn, ticket
  only), and again on the plan route (with the request's identity) before
  any plan for a registered screen is made. A refusal there ends the walk.
  A screen the hook refuses is never named to the AI.
- The app's own page remains the real gate: a user who may not open a
  screen is refused by the page itself, whatever the walk says.
- `Mode` (section 7) is read the same two ways: from the ticket in the
  turn, from the request on `GET {prefix}/walk`.
- A screen's `Title` and `About` are written by the developer and are
  trusted text.

### 2. Markers (HTML)

| Attribute | On | Meaning |
|---|---|---|
| `data-guide="price"` | any control | The control's key, unique on the page. Only marked controls exist for a walk. |
| `data-guide-kind="radio"` | optional | Kind override. Needed on the wrapper of a radio group (the marker goes on the wrapper, one key for the group) and for a control the widget cannot fill: `custom`. |
| `data-guide-label="Price"` | optional | Label override. Default: the control's `<label>`, then `aria-label`, then its text (buttons, links). |
| `data-guide-safe` | button | Pressing it only opens, closes or moves (a tab, a dialog, "Add row"). |
| `data-guide-commit` | link | This link saves, deletes or sends. |
| `data-guide-private` | any control | Never filled by the AI; its choices are never sent. |
| `data-guide-status` | one element | Its text (the page's success or error message) may be sent with the next plan request. |

Rules the widget applies when it reads the page:

- **Kind** comes from the element: text, number, date, textarea, select,
  checkbox, button, link; or from `data-guide-kind` (`radio` on a group's
  wrapper, `custom`).
- **Custom** controls (a rich-text editor, a tags input, a colour picker,
  anything driven by its own script) are reported with their label and are
  guide-only: the walk highlights the marked wrapper and the user fills
  it; do-it hands that step to the user and resumes after. A marked
  element that is not a form control, button or link and has no kind
  override is treated as custom. Filling such components is not in this
  slice.
- **Commit** = every button and submit input without `data-guide-safe`,
  and every link with `data-guide-commit`. Other links are navigation.
- **Private** = `type=password`, `type=file`, any `autocomplete` value
  starting `cc-`, `current-password`, `new-password`, `one-time-code`, and
  anything with `data-guide-private`.
- **Choices** of a select or radio group: the visible texts, at most 50 per
  control, 80 characters each. A control with more sends none and is
  guide-only for choosing.
- Hidden and disabled controls are not reported.
- Labels are cut to 80 characters; at most 150 controls per page are sent.
- The `data-guide-status` text is cut to 300 characters. This is the one
  piece of page text sent; it lets the AI say "saved" or "the price is
  required". My call; see "Calls made by the designer".

### 3. The walk, end to end

1. The user asks how to do something. The AI calls **`find_screen`**
   (query in English). The answer lists the matching screens this user may
   open: key, title, about.
2. The AI offers the walk in its reply. When the user agrees (or asked
   directly), the AI calls **`start_walk`** with `screen` (a key from
   `find_screen`), `goal` (one line, English), `mode` (`guide` or `do`) and
   `values` (what the user has said so far, as text; may be empty).
3. The reply to the widget carries the walk (ID, screen title, path, mode).
   The walk is stored on the server; one active walk per ticket, a new one
   ends the old.
4. **Getting there.** If the page's path is not the screen's path, the
   widget highlights a link on the page whose address is that path. With no
   such link the bubble offers "Take me there", which navigates. Moving to a
   registered screen is never a commit.
5. **Planning.** On the screen, the widget posts the page's path (no
   query string, no fragment), its controls and the status text, if
   marked, to the plan route. The server matches the path against the
   registered screens. The AI is given the matching screen's title and
   about, or "a page that is not a registered screen"; the path itself is
   never sent to the AI. The server asks the AI
   for the steps and checks the answer (section 5). The answer is one of:
   - `steps`: the ordered steps for this page;
   - `need`: keys of controls whose values the user has not given (do-it
     only);
   - `done`: the goal is reached;
   - `stuck`: the page does not offer what the goal needs, with one line
     for the user.
6. **Running.** The widget runs the steps (section 4).
7. **Page change.** Before a step that may load a page (a press, a link,
   "Take me there") the widget notes that it expects one. When a page then
   loads, the widget asks for a plan again, sending what it has done so
   far as control keys; the new page need not be a registered screen (the
   edit page shown after a save). A reload of the same path also plans
   again. A page load the walk did not expect, to a different path (back
   button, typed address, a link outside the walk), ends the walk as
   "left". At most 8 plans per walk; the ninth request ends the walk as
   stuck.
8. **Need.** The bubble lists the missing labels and says "tell me in the
   chat". The walk pauses. The user's next chat message is a normal turn;
   the AI is told the walk is paused and what it needs (section 6) and
   calls **`continue_walk`** with the added values and, optionally, a new
   `mode`. The widget then asks for a plan again.
9. **End.** `done`, `stuck`, Stop, Esc, a mismatch, or 30 minutes without
   a step end the walk. The chat gets one notice line ("Finished: Add a
   product", "Stopped", or the stuck line).

### 4. Steps and how the widget runs them

```json
{"control": "price", "do": "fill", "value": "25.00", "say": "Type the price here."}
```

- `do` is one of `fill` (text, number, date, textarea), `choose` (select,
  radio; `value` is one of the reported choices), `check` / `uncheck`,
  `press` (button, link).
- `say` is the instruction, in the user's language, at most 200 characters,
  shown as text only.
- At most 20 steps per plan.
- Plans carry values in both modes: in guide mode a `fill` step's value is
  what the user said ("Type 25.00 here") or empty when they have not said
  it ("Type the price here").

**Switching mode.** "Do it for me" reuses the current plan when every
remaining `fill` and `choose` step has a value; otherwise the widget asks
for a fresh plan in do mode (it counts toward the 8 and may answer
`need`). Asking in the chat does the same through `continue_walk`.

**Guiding.** For each step: scroll the control into view, dim the page,
highlight the control, show the bubble (step number, `say`, "Do it for
me" when allowed, Stop). The step is done when the user has done it:
a fill or choose when the control changes and loses focus, a check when it
toggles, a press when it is clicked. Only the highlighted control accepts
input; a click elsewhere does nothing.

**Do-it.** For `fill`, `choose`, `check`, `uncheck`: the widget sets the
value visibly, fires the same `input` and `change` events a person would,
waits a short beat, and moves on. For `press`:

- on a control that is not a commit: pressed directly;
- on a commit: the widget stops and shows what is about to happen: the
  control's label and the list of what the AI filled (label and value, read
  locally from the page; never sent). Buttons: "Press it", "I'll do it
  myself", Stop. Only "Press it" lets the widget click.
- A private control is never filled: the step becomes a guiding step and
  do-it resumes after the user has done it.
- Any key press or click by the user on the page (outside the bubble)
  during do-it switches the walk to guiding at the current step.

**Mismatch.** Before every step the widget checks that the control is
still there, visible and enabled, and of the kind planned. If not, it
waits up to 3 seconds (a dialog opening), then asks for one fresh plan for
this page. A second mismatch on the same page ends the walk.

**State.** The walk's ID, current plan and step index are kept in
`sessionStorage`, so a walk survives a page load in the same tab. On load
the widget also asks the server for the ticket's active walk; the server's
answer wins on whether a walk is active.

**Failure.** Every overlay action is wrapped: an exception removes the
overlay, ends the walk and reports it. The overlay script is separate from
`widget.js` and loaded by it only when the server says guiding is on.

### 5. What the server checks in a plan

The AI's plan is data. Before it is returned:

- every step's `control` is a key the widget reported in this request;
- `do` fits the control's kind; a `choose` value is one of its choices;
- no `fill`, `choose` or `check` targets a private control;
- step count, `say` length and `value` length (500) are within limits;
- `need` is valid only in do mode. The guide-mode prompt does not offer
  it; a `need` answer in guide mode fails the check like any other.
- `stuck` and `done` are always valid.

A plan that fails a check is asked for once more with the problem stated;
a second failure ends the walk as stuck. Whether a control is a commit is
decided by the widget from the markers, never by the plan.

The planning call is separate from the chat turn: its own system text, the
goal, the values, the screen's title and about, the controls, the keys done
so far, the status text, and one tool (`plan`) the model must answer with.
Control labels, choices and the status text are passed as data and the
system text says so. The call spends from the same budget as the chat
(same key); with no budget left or no provider, the walk ends with the
chat's usual "unavailable" notice.

### 6. Changes to `pkg/support`

- A hook, set with `Service.SetGuide(g Guide)`, where `Guide` is a small
  interface defined in `pkg/support` and implemented by `pkg/guide`:
  finding screens for a ticket, starting and continuing a walk, and one
  line of context for the AI's instructions ("A walk is paused; it needs:
  Price, Category" / "The last walk finished" / none).
- With the hook set and guiding on for the ticket's panel, the turn gains
  the tools `find_screen`, `start_walk` and `continue_walk`, and the
  instruction gains the context line and three rules: offer a walk when a
  screen fits; never describe a screen the tool did not return; use `do`
  mode only when the user asked for it.
- The JSON answer of every route that runs a turn (`POST /tickets`, the
  message route, the voice route) gains an optional `walk` object when the
  turn started or continued one. Stored messages do not change; no schema
  change in `pkg/support` and no change to `support.Store`.
- Without the hook nothing changes for an app or for GoFilament.

### 7. `pkg/guide`

- Types: `Screen`, `Control`, `Step`, `Walk`, `Action`.
- `Config`: `Screens`, `CanOpen`, `Mode func(ctx, *support.Ticket) Mode`
  (off / guide only / guide and do-it; default guide and do-it), the
  `ai.Provider` and `ai.Budget` (or the support service's, builder's
  choice), `Now`.
- A store with a memory and a SQL implementation and a shared contract,
  like `pkg/requests`: walks (ticket, screen, goal, mode, values, state,
  plan count, times) and actions.
- Routes, mounted next to the chat's with the same `User` hook; every
  route checks the walk belongs to the caller's ticket and answers 404
  otherwise:
  - `GET  {prefix}/walk` : the active walk of the caller's open ticket
    (found by user, since a new tab has no stored ticket ID), and the mode
    switches. A walk's steps do not follow into a new tab; the new tab
    plans the page afresh;
  - `POST {prefix}/walks/{id}/plan` : controls in, plan out;
  - `POST {prefix}/walks/{id}/actions` : the widget reports what happened;
  - `POST {prefix}/walks/{id}/mode` : switch to do-it or back;
  - `POST {prefix}/walks/{id}/end` : stop;
  - `GET  {prefix}/guide.js`, `guide.css` : the overlay's assets.
- Plan and action routes are rate limited per user.

### 8. The record

The widget reports each action: step done (control key, `do`, by `ai` or
`user`), commit confirmed and pressed (control key, by `ai`), mode
changes, mismatch, end and its reason. No values are reported.

- Actions are stored with the walk and emitted as `guide.ActionEvent`
  (walk, ticket, tenant, user key, screen, control key, `do`, by, time), so
  an app can write "done by AI for this user" into its own audit log.
- `guide.WalkStartedEvent` and `guide.WalkEndedEvent` carry the goal and
  the outcome.
- This record is reported by the browser. It is an account of what the
  overlay did, not a security control: the save itself is an ordinary
  request from the user's session, checked by the app as always. The docs
  must say this plainly.

### 9. The overlay's look

```
┌──────────────────────────────────────────────┐
│░░░░░░░░░░░░░ page dimmed ░░░░░░░░░░░░░░░░░░░░│
│░░░░░░░░░┌───────────────┐░░░░░░░░░░░░░░░░░░░░│
│░░░░░░░░░│ [ Price     ] │ ← highlighted      │
│░░░░░░░░░└───────────────┘░░░░░░░░░░░░░░░░░░░░│
│░░░░░░░ ┌─────────────────────────────┐░░░░░░░│
│░░░░░░░ │ Step 2 of 4                 │░░░░░░░│
│░░░░░░░ │ Type the price here.        │░░░░░░░│
│░░░░░░░ │ [Do it for me]   [Stop]     │░░░░░░░│
│░░░░░░░ └─────────────────────────────┘░░░░░░░│
└──────────────────────────────────────────────┘
```

- The bubble sits beside the control, flips to stay on screen, and works
  at 375 px wide.
- Labels in the widget's six languages; right-to-left for Arabic.
- The bubble takes focus when a step starts, is announced to screen
  readers, and every button is reachable by keyboard. Esc ends the walk.
- The chat panel minimises while a walk runs and returns when it ends or
  pauses for `need`.
- The overlay builds its markup with `createElement` and `textContent`
  only, as the chat widget does.

## Safety rules

1. A commit is pressed by the overlay only after the user chooses "Press
   it" for that press. The rule lives in the overlay and does not read the
   plan.
2. Values typed in the page never leave the browser. Only keys, labels,
   kinds, choices and the marked status text are sent.
3. Private controls are never filled and their choices never sent.
4. `find_screen` and `start_walk` only ever name screens `CanOpen` allows
   for that ticket; `start_walk` with any other key is an error result.
5. Every guide route answers 404 for a walk that is not the caller's.
6. Page text reaches the model only as data inside a plan request, and a
   plan can only name reported controls; nothing in a label can add a
   step the checks would not pass.
7. `say` and all labels are rendered as text.
8. An overlay failure removes the overlay.

## Calls made by the designer (not yet challenged)

- The marked status message (up to 300 characters) is sent with a plan
  request, as the one exception to "no page text". Without it the AI
  cannot tell a saved form from a rejected one. An app that shows personal
  data in that message should not mark it.
- Choices of selects are sent (agreed), capped at 50; a select listing
  customers will send those names to the AI provider unless marked
  `data-guide-private`. The docs must warn about this.
- Links are navigation unless marked `data-guide-commit`; buttons are
  commits unless marked `data-guide-safe`.
- In do-it mode the confirmation is a "Press it" button in the bubble, and
  the overlay then clicks the real control.
- Limits: 150 controls, 20 steps per plan, 8 plans per walk, 30 minutes
  idle, one fresh plan per mismatch.
- The planning call uses the chat's budget and key.
- The chat gets a notice line when a walk ends; the AI learns the outcome
  through the context line, since it does not read notices.
- No schema change in `pkg/support`; the walk travels in the route's JSON
  answer.
- Who may open a screen is asked twice (ticket in the turn, request on the
  plan route), because the chat turn has no request identity.
- Script-driven controls (rich text, tags, colour picker) are guide-only.
- The page's path goes to the server without its query string and never
  to the AI; a page load the walk did not cause ends the walk.

## Testing

- Go: screens and `CanOpen`; plan checks (every rule in section 5, each
  with a plan that breaks it); the three tools through `ai.Fake`; routes
  including the 404 rule; the store contract on SQLite, MySQL and
  PostgreSQL in `integration/`.
- Browser: a small demo page with marked controls, driven by a headless
  browser against a fake provider. It must show: a guided walk across two
  pages; do-it filling and stopping at a commit; "Press it" pressing;
  a private field left to the user; a mismatch ending the walk; Esc; the
  user's click taking control back; a label containing markup shown as
  text; Arabic right-to-left; 375 px.
- The typed-values rule is tested by capturing every request the overlay
  sends during a walk and asserting none contains the typed text.

## Left to the builder

- Exact Go names, the `Guide` interface's method set, and whether the
  guide's routes are mounted by `guide.Mount` or through `support.Mount`.
- The planning prompt's wording.
- How "the user has done the step" is detected for each kind.
- The highlight technique (cut-out, outline or raised element), timings,
  and the bubble's placement logic.
- Table names and DDL.
- Whether the browser test runs in CI or as a documented local check.

## Not in slice 3

- Flutter overlay (slice 4); GoFilament's generated screens and markers
  and its staff-side view of walks (slice 5).
- Server-side tools for tasks with no screen.
- Hand-written guides.
