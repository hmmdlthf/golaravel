# Flutter walkthrough overlay (AI support chatbot, slice 4b) — design

Status: draft, waiting for approval
Parent designs: `docs/superpowers/specs/2026-12-13-ai-support-chatbot-design.md` (slice 4),
`docs/superpowers/specs/2026-12-13-guide-and-do-it-design.md` (the web overlay, `pkg/guide`),
`docs/superpowers/specs/2026-12-14-flutter-chat-design.md` (slice 4, which split this off).

## Intent

Slice 3 gave web pages guide and do-it mode: the support chat's assistant starts a "walk", and an
overlay in the page dims everything else, highlights one marked control at a time and says what to
do. In do-it mode it fills the fields itself and stops in front of anything that saves, sends, pays
or deletes. Slice 4 gave Flutter apps the chat screen, but a walk there only shows a line saying
walkthroughs work in the web app.

Slice 4b brings walks to Flutter apps. The user's app is **one Flutter app** that runs as the web
app, the desktop app and the mobile app; its route paths are the paths the server's screen list
uses. On Flutter web the app draws on a canvas, so the web overlay (`guide.js`) cannot see its
controls: the Flutter overlay is the only overlay these users get, on every platform.
GoFilament's Flutter admin app reuses it later.

## Decisions taken with the user

- Routes match web paths: a `guide.Screen.Path` is the app's route path. No app-only screen names.
- Approach 1 (below): controls are marked with a `GuideTarget` widget; the app gives the overlay
  its current path and a way to open a path. Any router works.
- Both modes, guide and do-it, from the start, with the web's rules.

## Goals

- A Flutter app adds walks by wrapping its app in `SupportGuide` and its controls in `GuideTarget`.
- The same walk as on the web, driven by the same server routes and plans:
  - getting to the walk's screen ("Take me there", or highlighting a marked link to it);
  - dim and highlight one control at a time, with the step's line, "Step n of m", Stop;
  - guide mode: the user does each step; the overlay notices and moves on; "Next" on fill, choose
    and tick steps;
  - do-it mode: the overlay fills text fields, chooses options, ticks boxes and presses safe
    buttons; before a commit it stops with "About to press: Save" and the filled values, and only
    the user's tap on "Press it" presses it; "I will do it myself" and any touch hand the walk back;
  - "Do it for me" in guide mode where the switch allows it;
  - `need` (do-it lacks a value): the bubble lists the fields and the chat is opened to answer;
  - re-planning after a press changes the screen, the mismatch rule, the end states and the stuck
    line, the action log, Stop;
  - the overlay's texts in the ticket's language (the server's `labels`).
- A walk survives an app restart (taken up again like a new browser tab: do becomes guide until the
  user asks for do-it again).
- Works on Android, iOS, desktop and Flutter web alike.

## Non-goals

- Finding controls without marks (from text or the accessibility tree).
- App-only screen names, or screens with parameters in the path (as on the web, a walk can run on
  such a screen but `find_screen` cannot offer it).
- Changing how the server plans, checks plans, ends walks or logs actions.
- New translations: the overlay's labels and the walk notices come from `pkg/guide` as they are.

## Anti-goals (failure even if it works)

- The overlay presses a commit without the user's own tap on "Press it".
- A private control's value is read, written, sent or logged, or a typed value leaves the device
  other than as the web already allows (the plan request carries no values; "About to press" shows
  values on screen only).
- The commit/private/custom decision is taken from the plan instead of from the marked widget at
  the moment the overlay acts.
- A walk that keeps running after the user said Stop or left the screen.
- Wiring that only works with one router package.

## Constraints

- `clients/flutter`: Dart `>=3.4`, Flutter `>=3.22`; no new dependency beyond what slice 4 added
  unless the plan argues one. CI runs `flutter analyze` with `flutter_lints` and `flutter test`
  (and `GOLARAVEL_E2E=1` end-to-end against a Go fixture). Flutter is now available locally.
- The server limits apply unchanged: 150 controls, keys `^[A-Za-z0-9_.:-]{1,64}$` unique per
  screen, labels cut to 80, 50 choices of 80, status 300, 20 steps, `say` 200, 50 actions a
  request, 8 plans a walk, 30 minutes idle.
- Same token rules as the chat: headers built per request, never stored, never in a URL.

## Approaches considered

1. **Marked controls plus a navigation callback (chosen).** `GuideTarget` wrappers say what each
   control is; `SupportGuide` reads them, runs the overlay and acts through them. The app supplies
   "what path am I on" and "open this path". Precise, works with any router; developers mark their
   controls as they mark `data-guide` on the web.
2. **Find controls from the accessibility (Semantics) tree.** No marking, but keys would come from
   visible text (changes with language and wording), commit/safe/private could not be told reliably,
   and filling a field safely is not possible. Rejected: the safety rules would rest on guesses.
3. **Option 1 wired into `go_router`.** Saves two lines of wiring but only works with `go_router`
   and ties the package to it. Rejected; a go_router recipe goes in the docs instead.

## Design

### Server

No change to the routes or the planner. The app needs the guide routes outside the web's CSRF group,
with its bearer identity, exactly as slice 4 did for the chat:

```go
guide.Mount(app.Router, "/support/guide", g, guide.Options{User: sessionUser}) // web, behind CSRF
guide.Mount(api, "/api/support/guide", g, guide.Options{User: bearerUser})    // app, bearer only
```

Rate limits are keyed by tenant and user, not by mount, so two mounts share them. `guide.Mount`
keeps serving `guide.js`/`guide.css` on the second mount (harmless). The docs (`docs/guide.md`,
`docs/flutter-multiplatform.md`) get an "App clients (Flutter)" section with the same bearer-only
warning as the chat's. The e2e fixture (`pkg/support/internal/e2eserver`) gains a guide with two
screens and the scripted planner from `pkg/guide/guidetest`.

The plan request's `path` is the app's current route path without query or fragment. A path the
server does not know is "a page that is not a registered screen", as on the web.

### Package API (`package:golaravel`)

Names are proposals; the plan may refine them.

- **`GuideClient`** — the five routes (`walk`, `plan`, `actions`, `mode`, `end`) under a base URL,
  same `headers`, `timeout` and error types as `SupportClient`.
- **`SupportWalk`** — `id, rev, screen, title, path, mode, state`, and `need` (only `GET /walk`
  carries it; a chat answer's walk has none, and a plan's `need` gives the keys). `SendResult.walk` becomes a
  `SupportWalk?` (slice 4 is unreleased, so the `bool` can change); `SupportChatController` exposes
  the latest walk its answers carried (`walks`, a stream or listenable) and stops showing the
  "works in the web app" line when a `SupportGuide` is attached.
- **`GuideNavigator`** — what the app gives: `String get path`, `Listenable get changes`,
  `Future<void> open(String path)`. The docs show it for go_router
  (`router.routerDelegate` / `router.go`) and for `Navigator` named routes (a provided
  `GuideRouteObserver`).
- **`SupportGuide`** — wraps the app (typically in `MaterialApp.builder`), above every route, so the
  overlay draws over all screens. Takes the `GuideClient`, the `SupportChatController` the chat
  uses, the `GuideNavigator`, and `openChat` / `closeChat` callbacks (the app shows the chat however
  it likes: a route, a sheet, a side panel). Holds the walk's state, the registry of marked
  controls on the current screen, and the overlay layer.
- **`GuideTarget`** — marks one control. A constructor per kind, because Flutter cannot infer the
  kind or reach the value from an arbitrary child:
  - `GuideTarget.text(key:, controller:, child:, onFill:)` — `text`, `number`, `date` or
    `textarea` (a `kind:` argument), written through the `TextEditingController`. The value is
    the plan's string as it is (on the web a date is `yyyy-mm-dd`, a number plain digits). The
    optional `onFill(String value) -> bool` replaces the plain write: the app parses and stores
    the value its own way and returns false to refuse it, which hands the step to the user and
    reports it with the detail `refused`, as on the web. *(My call.)* A date field that only opens
    a picker and has no `onFill` must be marked `custom`; the docs say so;
  - `GuideTarget.choice(key:, choices:, value:, onChoose:, child:)` — `select` or `radio` (`kind:`),
    choices as their visible labels, `onChoose(label)` writes;
  - `GuideTarget.checkbox(key:, value:, onChanged:, child:)`;
  - `GuideTarget.button(key:, onPressed:, child:, safe: false)` — a commit unless `safe: true`
    (`safe` must never be set on something that saves, sends, pays or deletes);
  - `GuideTarget.link(key:, path:, child:, commit: false)` — navigation to `path` through the
    `GuideNavigator`, a commit only with `commit: true`;
  - `GuideTarget.custom(key:, child:)` — the user does it, the overlay never writes;
  - common arguments: `label` (else the overlay uses the child's semantics label or text),
    `private: true`. A field whose `EditableText` is obscured (`obscureText`) is private whatever
    the mark says.
  - `GuideStatus(child:)` marks the screen's short result message (the web's `data-guide-status`).
  Keys follow the server's rule; a bad or repeated key is skipped with a debug-mode assertion
  message (the web warns in the console).
- **Commit rule, from the widget at the moment of acting:** a `button` is a commit unless `safe`; a
  `link` only with `commit`. The plan never decides it.

### How a walk goes in the app

Mirrors `guide.js` (`startup`, `onWalk`, `arrive`, `getThere`, `plan`, `runNext`, `guideStep`,
`doStep`, `confirmPress`, `takeOver`, `doItForMe`); the builder should read it as the reference
behaviour and keep its timings (mismatch wait 3 s, do-it beat 350 ms, step settle 300 ms, press
settle 1.5 s).

1. **Start.** On launch `SupportGuide` calls `GET /walk` (with the controller's open ticket when it
   has one) for the switch, the labels and any active or paused walk, and takes that walk up. A walk
   in a chat answer (`walk` with a new `id`, or a known `id` with a new `rev`) starts or continues
   it. When a walk starts from the chat, `closeChat` is called so the screen is visible.
2. **Getting there.** On the walk's path it plans. Elsewhere it highlights a marked `link` to that
   path if the screen has one, else a bubble offers "Take me there", which calls
   `GuideNavigator.open(path)`.
3. **Plan.** It reads the marked controls of the current screen (visible, enabled, in the topmost
   route only: not controls of routes underneath), posts `{path, controls, done, status}` and gets
   `steps`, `need`, `done` or `stuck`.

   **Dialogs and sheets** *(my call)*. A popup route (dialog, bottom sheet, menu) opened on top of
   the walk's screen keeps the walk and the path: it is the web's "modal in the same page". When
   the topmost route changes the overlay treats it like a press that changed the page: it plans
   again with the marks of the new topmost route (so a confirm dialog's "Delete" button, marked as
   a `GuideTarget.button`, gets the commit stop like any other). When the popup closes, it plans
   again on the screen beneath. `GuideNavigator.path` keeps reporting the page's path while a
   popup is open; the provided `GuideRouteObserver` ignores unnamed popup routes for the path.
4. **Steps.** For each step it finds the control (waiting up to 3 s; a second mismatch on the same
   screen ends the walk as `mismatch`), scrolls it into view (`Scrollable.ensureVisible`), dims
   the rest and shows the bubble. Touches outside the highlighted control and the bubble are
   blocked while a step shows. Guide mode waits for the user: a fill is done when the field changed
   and lost focus or was submitted; a choose or tick when the value changed; a press when the
   marked button's or link's own handler ran. Do-it writes through the mark (after the beat and a
   re-check that it is still the same control) and, for a commit, stops at "Press it".
5. **Screen changes.** A path change the walk caused (a press, "Take me there", a link step) plans
   again on the new screen. A path change it did not cause ends the walk as `left`, except paths the
   app lists in `SupportGuide.ignorePaths` (for example a chat route).

   **The chat and the app's lifecycle** *(my calls, following the web)*. Opening the chat, by the
   user or for a `need`, does not end the walk: on the web the chat sits over the page. While the
   chat is open the overlay hides its bubble and dim and takes no action; when the chat closes it
   shows the current step again (or plans, if a chat turn changed the walk's `rev`). Sending the app
   to the background does not end the walk either: it pauses do-it (no write while backgrounded)
   and, on resume, re-checks the current step's control before acting. The server's 30-minute idle
   rule ends a walk nobody comes back to. `SupportGuide` learns that the chat is open from the app
   (`chatOpen`, a `ValueListenable<bool>`, or the `openChat`/`closeChat` callbacks it calls itself
   plus a `chatClosed()` the app calls).
6. **Ends.** `done` and `stuck` come from the plan (stuck shows its line with Close); Stop ends it
   as `stopped`; the overlay ends it as `left`, `mismatch` or `failed` as on the web; 404 or 503 on
   a route tears the overlay down. The chat posts its notices as today.
7. **Reporting.** Each step, press, mismatch and mode change is reported to `/actions` in batches of
   at most 50, with the web's fixed words and by `ai` or `user`.
8. **Restart.** The walk's local state (steps, index, done keys, local guide override, expecting a
   path change) is kept in memory; after an app restart `GET /walk` brings the walk back and it is
   taken up as "adopted" (a do walk runs as guide until the user asks for do-it).

### Privacy (same as the web)

The plan request carries keys, kinds, labels, choices (none for private controls or more than 50),
done keys, status text, path. Never a value the user typed in the app. Labels and choices are sent
to the AI provider: the docs carry the web's three warnings (choices, status text, labels).
"About to press" shows filled values on the device only, never for private or custom controls.

### Testing

- Widget tests with a fake `GuideClient` and a fake navigator: every step kind in both modes, the
  commit rule (a safe button pressed, a commit stopped at "Press it"; no press without the tap),
  private and obscured fields never written or listed, take-over by touch, "Do it for me", need,
  mismatch twice, left, stuck, Stop, restart adoption, a walk from a chat answer, the RTL bubble.
- End-to-end against the Go fixture (`GOLARAVEL_E2E=1`), as a plain `test` like slice 4's (the
  widget test binding blocks real HTTP and runs on fake time) *(my call)*: a chat turn starts a
  walk (scripted AI); `GuideClient` reads it (`GET /walk`), posts a real page report to `/plan`
  and gets the scripted steps, reports the actions and ends the walk; the server's action log and
  end state agree. The overlay itself is covered by the widget tests over a fake `GuideClient`,
  fed recorded real server answers so the JSON shapes match. No device `integration_test` and no
  CI change.
- Go: the fixture's guide mount; docs example compiled as an `Example` where possible.

## Left to the builder

- Exact names, whether `GuideClient` is separate from `SupportClient` or shares its plumbing.
- The overlay's look (Material 3, theme colours), the bubble's placement and the dim painter.
- How the registry finds the current route's marks (`ModalRoute.of(context)` and `isCurrent` is the
  likely way).
- Persisting walk state across restarts beyond what `GET /walk` gives (not required).
- A `GoRouter` helper in the docs only, not in the package.

## Known limits to document

- Script-driven controls are `custom`: the user does them.
- A walk over several Navigators (nested routers, tabs keeping their own stacks) sees only the
  marks in the current route of the innermost navigator the marks report through; the docs say so.
- Do-it fills through the controller or callback the app gives; a field whose state lives
  elsewhere must be `custom`.
