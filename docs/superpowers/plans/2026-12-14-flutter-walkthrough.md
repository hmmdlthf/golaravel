# Flutter Walkthrough Overlay Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Flutter apps run the support chat's guide and do-it walks: `SupportGuide` around the app, `GuideTarget` around controls, the same server routes and rules as the web overlay.

**Architecture:** A UI-free `GuideClient` talks to `guide.Mount`'s five routes. `GuideTarget` widgets register their controls with a `GuideMarks` registry provided by `SupportGuide`. A `GuideWalkRunner` (a `ChangeNotifier`, no widgets) is the port of `pkg/guide/assets/guide.js`'s walk logic and publishes a `GuideView` that the overlay widget draws. The app supplies a `GuideNavigator` (current path, path changes, open a path).

**Tech Stack:** Dart >=3.4 / Flutter >=3.22, `http`, `flutter_test`, `fake_async`; Go for the e2e fixture.

**Spec:** `docs/superpowers/specs/2026-12-14-flutter-walkthrough-design.md` (read it first). Reference behaviour: `pkg/guide/assets/guide.js` (its map at the top names every function this plan ports), `docs/guide.md`.

## Global Constraints

- Package `clients/flutter` (`package:golaravel`): Dart `>=3.4.0 <4.0.0`, Flutter `>=3.22.0`. No new dependency.
- New code lives in `clients/flutter/lib/src/guide/`; exports added to `clients/flutter/lib/golaravel.dart`.
- `flutter analyze` clean (flutter_lints 5; `package:flutter/material.dart` imports carry the existing `// ignore: deprecated_member_use` line with its comment, as in `lib/src/support/chat.dart`).
- Run Flutter as `export PATH=$HOME/flutter/bin:$PATH`; Go as `export PATH=/home/steadyahmad/sdk/go/bin:$PATH`. Do not install anything.
- Server limits, unchanged: 150 controls reported (first 150), key `^[A-Za-z0-9_.:-]{1,64}$` unique per screen, label cut to 80, at most 50 choices of 80 (none sent when more), status cut to 300, 50 actions per `/actions` request.
- Timings (constructor parameters with these defaults, so tests can shorten them): mismatch wait 3 s, do-it beat 350 ms, step settle 300 ms, press settle 1500 ms.
- Headers built per request through the app's `HeadersBuilder`; no token stored or put in a URL. Errors: `GoLaravelHttpError` / `GoLaravelNetworkError` as in `SupportClient`.
- Commit rule from the widget at the moment of acting: `button` is a commit unless `safe: true`; `link` only with `commit: true`. Do-it never presses a commit without the user's tap on "Press it".
- Private (`private: true`, or a descendant `EditableText` with `obscureText`) and `custom` controls: never read, written, sent with choices, or listed in "About to press"; a plan value for them is dropped.
- Action words only: kind `step|press|mode|mismatch|end`; do `''|fill|choose|check|uncheck|press`; by `ai|user`; detail `''|done|skipped|missing|changed|refused`.
- Overlay texts come from `GET /walk`'s `labels`; English fallbacks equal `guide.js`'s `labels` object.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; commit by path.

## Review Focus

1. A commit button inside a dialog opened mid-walk: do-it must stop at "Press it" there too, never press. (Task 6 test `do-it stops at Press it inside a dialog`.)
2. An obscured password field not marked private: never written, never in the plan request's choices or values, never listed in "About to press". (Task 3 test `obscured field is private`, Task 6 test `press-it list skips private`.)
3. The user taps the app's own navigation to another screen mid-walk: the walk ends `left` and the overlay disappears; it must not plan on the wrong screen. (Task 5 test `path change not caused by the walk ends it as left`.)
4. A plan step names a control that is not on screen: wait 3 s, re-plan once, end `mismatch` on the second miss on the same path. (Task 5 test `second mismatch on a path ends the walk`.)
5. A route answers 404 mid-walk (walk ended elsewhere, or the switch turned off): overlay tears down silently, no end call. (Task 5 test `404 on plan tears down`.)

---

### Task 1: Go fixture: guide routes for the app, scripted chat and planner

**Files:**
- Modify: `pkg/support/internal/e2eserver/main.go`

**Interfaces:**
- Produces (HTTP, used by Task 7): app guide mount `GET/POST /api/support/guide/...` (bearer identity, same as `/api/support`); screens `invoice.new` "New invoice" `/invoices/new` and `invoice.list` "Invoices" `/invoices`; test-only routes:
  - `POST /test/chat-script` body `{"screen": "invoice.new", "mode": "do", "values": "Price: 120"}` — the next chat turn calls `find_screen` then `start_walk` with these and answers "I started it for you.";
  - `POST /test/plan-script` body: one raw plan object (`{"result":"steps","steps":[...]}` etc.) — queued for the next plan call.
- Consumes: `guide.New`, `guide.Mount`, `svc.SetGuide`, `ai.Fake` (pattern in `pkg/guide/guidetest/e2e.go` lines 37-60, 136-140, 169-176).

- [ ] **Step 1:** Replace `endlessFake` with a queue provider `scripted` (mutex-guarded slice of `*ai.Response`; empty queue answers `aiReply` text) used for the chat, and a second `scripted` for the planner (empty queue answers an `ai.Response` whose tool call is `plan` with `{"result":"done"}`).
- [ ] **Step 2:** Build the guide (`guide.New` with `Store: guide.NewMemoryStore()`, `Support: svc`, the two screens, `Provider: func() ai.Provider { return planner }`), `svc.SetGuide(g)`, mount `guide.Mount(app.Router, "/api/support/guide", g, guide.Options{User: user})`, add the two test routes. Update the package comment.
- [ ] **Step 3: Verify by hand** (fixture is a `main`):
  `go run ./pkg/support/internal/e2eserver -addr 127.0.0.1:18432 &` then with `-H 'Authorization: Bearer u1'`: `POST /api/support/tickets {"message":"hi"}` → 201; `POST /test/chat-script {"screen":"invoice.new","mode":"do","values":"Price: 120"}`; `POST /api/support/tickets/{id}/messages {"message":"make an invoice"}` → 200 with `walk.screen == "invoice.new"`, `walk.path == "/invoices/new"`, `walk.mode == "do"`; `GET /api/support/guide/walk` → same walk id; `POST /test/plan-script` with a steps plan then `POST /api/support/guide/walks/{id}/plan` with a page → that plan. Stop the server.
- [ ] **Step 4:** `go vet ./pkg/support/internal/e2eserver/ && go test -count=1 ./pkg/support/... ./pkg/guide/...` pass.
- [ ] **Step 5: Commit** `test(support): e2e fixture serves the guide to apps, with scripted chat and planner`.

### Task 2: Guide models, `GuideClient`, walks from the chat

**Files:**
- Create: `clients/flutter/lib/src/guide/models.dart`, `clients/flutter/lib/src/guide/client.dart`
- Modify: `clients/flutter/lib/src/support/models.dart` (`SendResult.walk`), `clients/flutter/lib/src/support/controller.dart`, `clients/flutter/lib/src/support/chat_thread.dart` (walk notice), `clients/flutter/lib/golaravel.dart`
- Test: `clients/flutter/test/guide_client_test.dart`, `clients/flutter/test/support_controller_test.dart`

**Interfaces:**
- Produces:
  - `class SupportWalk { String id; int rev; String screen, title, path, mode, state; List<String> need; bool get isOpen /* active|paused */; factory SupportWalk.fromJson(Map<String, dynamic>) }` (in `lib/src/support/models.dart`, since the chat answer carries it; `need` defaults to `[]`).
  - `SendResult.walk` is `SupportWalk?` (was `bool`).
  - `SupportChatController`: `SupportWalk? get walk` (last walk an answer carried; cleared on `_reset`), `bool guideAttached` (settable; when true `walkNotice` stays false). Notifies on change.
  - `enum GuideSwitch { all, guide, off }`.
  - `class GuideState { GuideSwitch sw; SupportWalk? walk; Map<String, String> labels; String lang; }` (answer of `GET /walk`).
  - `class GuideControl { String key, label, kind; List<String> choices; bool commit, private; Map<String, Object?> toJson() }` (omits empty `choices`, false flags).
  - `class GuidePage { String path; List<GuideControl> controls; List<String> done; String status; Map<String, Object?> toJson() }`.
  - `class GuideStep { String control, verb /* json "do" */, value, say; }`, `class GuidePlan { String result; List<GuideStep> steps; List<String> need; String say; }`.
  - `class GuideAction { String kind, control, verb, by, detail; Map toJson() /* keys kind, control, do, by, detail */ }`.
  - `class GuideClient({required Uri baseUrl, HeadersBuilder? headers, http.Client? client, Duration timeout = 30 s})` with `Future<GuideState> walk({String? ticketId, String? lang})`, `Future<GuidePlan> plan(String walkId, GuidePage page)`, `Future<void> actions(String walkId, List<GuideAction> list)` (throws `ArgumentError` above 50), `Future<SupportWalk> mode(String walkId, String mode)`, `Future<void> end(String walkId, String state)`, `void close()`. Same error mapping and malformed-body handling as `SupportClient` (reuse its private helpers by moving them to a shared library-private file if cleaner).

- [ ] **Step 1: Write failing tests** in `guide_client_test.dart` (MockClient): `walk parses switch, walk, labels`; `walk passes ticket and lang as query`; `plan posts the page and parses steps` (assert body JSON equals `{"path":"/invoices/new","controls":[{"key":"price","label":"Price","kind":"number"},{"key":"save","label":"Save","kind":"button","commit":true}],"done":[]}` — no `status` when empty); `actions refuses more than 50 without a request`; `404 is GoLaravelHttpError not_found`; `headers are built per request`. In `support_controller_test.dart`: `an answer's walk is kept and cleared by newConversation`; `walkNotice stays off when a guide is attached`.
- [ ] **Step 2:** Run `flutter test test/guide_client_test.dart test/support_controller_test.dart` — FAIL (undefined).
- [ ] **Step 3:** Implement. The chat thread shows `walk_web` only when `controller.walkNotice` (unchanged condition).
- [ ] **Step 4:** Tests pass; whole suite `flutter test` passes; `flutter analyze` clean.
- [ ] **Step 5: Commit** `feat(flutter): GuideClient and walks from the chat (slice 4b, Task 2)`.

### Task 3: `GuideTarget`, `GuideStatus` and the `GuideMarks` registry

**Files:**
- Create: `clients/flutter/lib/src/guide/target.dart`, `clients/flutter/lib/src/guide/marks.dart`
- Test: `clients/flutter/test/guide_target_test.dart`

**Interfaces:**
- Produces:
  - `class GuideMarks extends ChangeNotifier` with `List<GuideMark> current()` — marks whose `BuildContext` is mounted, in the topmost route (`ModalRoute.of(context)?.isCurrent ?? true`), visible (has a laid-out `RenderBox` with non-zero size) and enabled, in tree order, valid unique keys only, at most 150; `GuideMark? find(String key)`; `String status()` (first mounted `GuideStatus` in the current route, text cut to 300); `GuidePage page(String path, List<String> done)`.
  - `class GuideMarksScope extends InheritedWidget { final GuideMarks marks; static GuideMarks? of(BuildContext) }` (provided by `SupportGuide`, Task 5).
  - `class GuideMark { String key; String kind; String label; bool commit; bool private; List<String> choices; Rect? rect(); bool get custom; Future<String> write(GuideStep step) /* '' ok, 'refused', 'user' */; bool press(); Stream<void> userDone /* guide-mode completion, see below */; Object identity /* stable per element, for "same control" */ }`.
  - `class GuideTarget extends StatefulWidget` constructors:
    - `GuideTarget.text({required String key, required TextEditingController controller, required Widget child, String kind = 'text' /* text|number|date|textarea */, String? label, bool private = false, bool Function(String value)? onFill})`
    - `GuideTarget.choice({required String key, required List<String> choices, required String? value, required void Function(String label) onChoose, required Widget child, String kind = 'select' /* select|radio */, String? label, bool private = false})`
    - `GuideTarget.checkbox({required String key, required bool value, required void Function(bool) onChanged, required Widget child, String? label, bool private = false})`
    - `GuideTarget.button({required String key, required VoidCallback? onPressed, required Widget Function(BuildContext context, VoidCallback? onPressed) builder, bool safe = false, String? label})` — the builder gets a wrapped `onPressed` to give the button, so the target sees every user press and `press()` runs the same handler; a null `onPressed` means disabled (not reported).
    - `GuideTarget.link({required String key, required String path, required Widget Function(BuildContext context, VoidCallback onTap) builder, bool commit = false, String? label})` — `onTap` opens `path` through `GuideMarks.navigator` (set by `SupportGuide`, Task 5; `GuideMarks` has a `GuideNavigator? navigator` field).
    - `GuideTarget.custom({required String key, required Widget child, String? label})`
  - `class GuideStatus extends StatelessWidget { const GuideStatus({required Widget child}) }` — status text is the child's `Text` data (read via the element tree).
- Label fallback: `label` argument, else the first `Semantics` label or `Text` data under the child; cut to 80; control characters become spaces.
- Kind mapping on the wire: `text|number|date|textarea|select|radio|checkbox|button|link|custom`.
- `userDone` (guide mode): text — the controller changed and then focus left the field or `onSubmitted`/`onEditingComplete` fired (listen to the descendant `FocusNode` via `Focus` wrapper `onFocusChange`); choice/checkbox — the value passed to the target changed between builds by the user (not by `write`); button/link — the builder's callback ran by a user tap (not by `press()`).
- `write`: text — `onFill(value)` when given (false → `'refused'`), else `controller.text = value` (with selection at end); choice — `onChoose(label)` only when `value` equals exactly one choice, else `'user'`; checkbox — `onChanged(step.verb == 'check')`; custom/private → `'user'`.

- [ ] **Step 1: Write failing widget tests:** `marks report key, kind, label, choices, commit`; `bad and repeated keys are skipped`; `button is a commit unless safe; link only with commit`; `obscured field is private` (a `TextField(obscureText: true)` under `GuideTarget.text(private: false)` reports `private: true` and `write` returns `'user'` leaving the text empty); `private choice sends no choices`; `more than 50 choices sends none`; `only the topmost route's marks count` (push a dialog with its own target: `current()` lists only the dialog's); `hidden or disabled targets are not reported` (button with null `onPressed` is disabled); `status reads the first GuideStatus, cut to 300`; `user press fires userDone; programmatic press does not`; `onFill false is refused`.
- [ ] **Step 2:** `flutter test test/guide_target_test.dart` — FAIL.
- [ ] **Step 3:** Implement (`target.dart` widgets, `marks.dart` registry; marks register in `initState`/unregister in `dispose`, update on `didUpdateWidget`).
- [ ] **Step 4:** Pass; `flutter analyze` clean.
- [ ] **Step 5: Commit** `feat(flutter): GuideTarget marks and their registry (slice 4b, Task 3)`.

### Task 4: The overlay view

**Files:**
- Create: `clients/flutter/lib/src/guide/view.dart` (the data), `clients/flutter/lib/src/guide/overlay.dart` (the widget)
- Test: `clients/flutter/test/guide_overlay_test.dart`

**Interfaces:**
- Produces:
  - `class GuideButton { String text; VoidCallback run; String role /* do_it|next|take_me|press_it|myself|close */ }`.
  - `class GuideView { GuideMark? target; String count; String text; List<String> list; String after; List<GuideButton> buttons; bool dimAll; bool free /* nothing dimmed or blocked: need / closing */; }`.
  - `class GuideOverlay extends StatelessWidget { const GuideOverlay({required GuideView? view, required String stopLabel, required VoidCallback onStop, required TextDirection direction}) }` — null view draws nothing and blocks nothing.
- Look: a `CustomPaint` dims the screen (black at 0.5 opacity) with a rounded hole around `target.rect()` inflated by 6 px; a Material card bubble below the hole (above when no room) with `count` (labelMedium), `text`, `list` as bullet lines, `after`, the buttons, and a Stop button (always, except when `free`). While a view with a target shows (not `free`), pointer events outside the hole and the bubble are absorbed; inside the hole they pass through. `dimAll` dims with no hole and absorbs all but the bubble. The bubble's buttons get `Key('guide-<role>')` and Stop `Key('guide-stop')` for tests.
- Before showing a target, `Scrollable.ensureVisible(targetContext, alignment: 0.5)` (the runner calls it; the overlay only paints).

- [ ] **Step 1: Write failing widget tests:** `no view, nothing drawn, taps reach the app`; `a target view lets taps through the hole only` (a button under the hole gets its tap; one elsewhere does not); `dimAll blocks everything but the bubble`; `free view blocks nothing`; `buttons call run; Stop calls onStop`; `RTL lays the bubble out right to left` (direction rtl → bubble text `TextDirection.rtl`); `bubble flips above when the target is at the bottom`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** Pass; analyze clean.
- [ ] **Step 5: Commit** `feat(flutter): the guide overlay view (slice 4b, Task 4)`.

### Task 5: `SupportGuide`, the navigator and the walk runner (guide mode)

**Files:**
- Create: `clients/flutter/lib/src/guide/navigator.dart`, `clients/flutter/lib/src/guide/runner.dart`, `clients/flutter/lib/src/guide/support_guide.dart`
- Test: `clients/flutter/test/guide_runner_test.dart` (runner with fakes, `fakeAsync`), `clients/flutter/test/support_guide_test.dart` (widget wiring)

**Interfaces:**
- Produces:
  - `abstract class GuideNavigator { String get path; Listenable get changes; Future<void> open(String path); }` and `class GuideRouteObserver extends NavigatorObserver implements GuideNavigator` (path = top named route's name; unnamed popup routes do not change the path; `open` = `navigator.pushNamed(path)`; constructor takes `initialPath`).
  - `class GuideWalkRunner extends ChangeNotifier` — `GuideWalkRunner({required GuideClient client, required GuideMarks marks, required GuideNavigator navigator, required SupportChatController chat, VoidCallback? openChat, VoidCallback? closeChat, List<String> ignorePaths = const [], Duration mismatchWait, Duration doBeat, Duration stepSettle, Duration pressSettle})`; `GuideView? get view`; `Map<String,String> get labels`; `String get lang`; `SupportWalk? get walk`; `Future<void> start()` (GET `/walk`, takes up an open walk as adopted); `void stop()` (end `stopped`); `void setChatOpen(bool open)`; `void setForeground(bool fg)`; `void routeChanged()` (topmost route changed without a path change); `@override dispose()`.
  - `class SupportGuide extends StatefulWidget { const SupportGuide({required GuideClient client, required SupportChatController chat, required GuideNavigator navigator, required Widget child, VoidCallback? openChat, VoidCallback? closeChat, ValueListenable<bool>? chatOpen, List<String> ignorePaths = const []}) }` — provides `GuideMarksScope`, owns the runner, sets `chat.guideAttached = true`, listens to `chat` for a new walk (`id` new or `rev` higher → runner), to `navigator.changes`, to `chatOpen`, to `AppLifecycleState`, and stacks `GuideOverlay` over `child` in an `Overlay`-free `Stack` (it sits in `MaterialApp.builder`, above the Navigator).
- Runner behaviour (port of `guide.js` `startup`, `onWalk`, `arrive`, `begin`, `getThere`, `showNeed`, `plan`, `runNext`, `afterPress`, `checkControl`, `mismatch`, `perform`→`guideStep`, `stepDone`, `end`, `closing`, `teardown`, reporting with `flush` batching ≤50):
  - samePath: compare without trailing slash.
  - Walk from chat: new id → `begin` (calls `closeChat`); same id, higher rev → re-plan (or `showNeed` when paused).
  - getThere: a mark of kind `link` whose `path` is the walk's path → highlight it ("Your turn"), else `dimAll` view with `take_me` button → `navigator.open(path)` with `expecting = true`.
  - Path change: expected (after a press, take_me, link) → plan; on the walk's path while getting there → plan; otherwise and not in `ignorePaths` → end `left`. A route change with the same path (popup opened/closed) → plan again.
  - Chat open: view hidden (null) and no actions; on close: re-show the current step, or re-plan if the walk's rev changed meanwhile.
  - Plan result `404` or `503` → teardown without `end`; other failure → end `failed`; `done` → teardown; `stuck` → free view with `say` and a Close button; `need` → free view (`need` label, the needed controls' labels, `tell_me`) and `openChat`.
  - Guide step: view with target, count `step` label with `{n}`/`{m}`, `say`; buttons `do_it` (when mode guide and switch all; Task 6 wires it), `next` (not for press) → detail `skipped`; completion from `mark.userDone` → detail `done`.
- [ ] **Step 1: Write failing runner tests** (fake `GuideClient`, fake navigator, `GuideMarks` built from test marks or real widgets): `startup takes up an open walk`; `walk from chat begins and closes the chat`; `getThere offers take me there and opens the path`; `getThere highlights a marked link`; `plans on arrival and shows step 1 of 2`; `user filling the field completes the step and reports it`; `next skips a fill step`; `a press re-plans after the press settle`; `second mismatch on a path ends the walk` (Review Focus 4); `path change not caused by the walk ends it as left` (Review Focus 3); `ignored paths do not end it`; `a popup route re-plans with its marks`; `chat open hides the view; closing shows it again`; `new rev while the chat was open re-plans`; `need shows the labels and opens the chat`; `stuck shows the say line with Close`; `404 on plan tears down` (Review Focus 5); `Stop ends the walk as stopped`; `actions are sent in batches of at most 50`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement runner, navigator, `SupportGuide`. **Step 4:** Pass; whole suite and analyze clean.
- [ ] **Step 5: Commit** `feat(flutter): SupportGuide and the walk runner, guide mode (slice 4b, Task 5)`.

### Task 6: Do-it mode

**Files:**
- Modify: `clients/flutter/lib/src/guide/runner.dart`
- Test: `clients/flutter/test/guide_do_it_test.dart`

**Interfaces:**
- Consumes: `GuideMark.write/press/commit/private/custom/identity` (Task 3), `GuideClient.mode` (Task 2), `GuideView` (Task 4).
- Produces: runner modes: `String get mode` (`guide` or `do`), local override (`local == 'guide'`), adopted walks start in guide.
- Behaviour (port of `doStep`, `userOnly`, `recheck`, `handOver`, `act`, `confirmPress`, `filledPairs`, `postMode`, `takeOver`, `onTouch`, `reusable`, `doItForMe`):
  - `modeOf(serverMode, local)` = `do` only when server says do, switch is `all`, and no local override.
  - userOnly: private, custom, fill/choose with empty value, press on a link the runner may not open.
  - act: show the step (no buttons) for `doBeat`, re-check the mark is the same `identity` and kind, then write (`check`/`uncheck` pass true/false); `'refused'` → report detail `refused` and hand over; `'user'` → hand over; ok → step done by `ai`. A non-commit press → `mark.press()` by `ai`.
  - confirmPress: view count `about_to_press` with `{label}`, list = `label: value` for each control filled by do-it on this path that is not private or custom (values read from the marks now, cut to 80; checkbox ✓/✗), buttons `press_it` (re-check, still commit → report kind `press` by `ai`, `mark.press()`) and `myself` (take over).
  - takeOver: any pointer down outside the bubble or a key press while a do-it step is pending → mode guide, local override, `POST mode guide` (errors ignored), the current step continues as a guide step.
  - doItForMe: `POST mode do`; 422 → switch becomes guide, carry on; touched meanwhile → stay guide (and `POST mode guide`); else mode do, re-use the plan when every remaining fill/choose has a value (or is userOnly), otherwise plan again.
  - Background (`setForeground(false)`): no write or press happens; on resume the pending step re-checks before acting.
- [ ] **Step 1: Write failing tests:** `do-it fills, chooses and ticks, then stops at Press it`; `Press it presses and reports press by ai`; `no press without the Press it tap` (wait 10 s fake time: commit `onPressed` never ran); `do-it stops at Press it inside a dialog` (Review Focus 1); `press-it list skips private` (Review Focus 2); `a safe button is pressed by do-it`; `a touch takes over and the step becomes guide`; `myself takes over`; `refused value hands the step to the user and reports refused`; `private and custom steps are handed over with no value`; `do it for me switches to do and re-uses the plan`; `do it for me with a missing value plans again`; `422 on do it for me falls back to guide`; `adopted do walk runs as guide until do it for me`; `no action while in the background`.
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** Pass; suite and analyze clean.
- [ ] **Step 5: Commit** `feat(flutter): do-it mode for app walks (slice 4b, Task 6)`.

### Task 7: End-to-end test, docs

**Files:**
- Create: `clients/flutter/test/guide_e2e_test.dart`
- Modify: `docs/guide.md` (section "App clients (Flutter)"), `docs/flutter-multiplatform.md` (section "Walkthroughs"; replace the "works in the web app" line), `clients/flutter/README.md`, `CHANGELOG.md` (`[Unreleased]`)

**Interfaces:**
- Consumes: Task 1's fixture and test routes; `GoServer.start(package: './pkg/support/internal/e2eserver')` from `test/support/go_server.dart`; `SupportClient`, `GuideClient`.

- [ ] **Step 1: Write the e2e test** (plain `test`, skipped unless `GOLARAVEL_E2E=1`, like `support_e2e_test.dart`): open a ticket; `POST /test/chat-script` (do, `Price: 120`); send a message → `SendResult.walk` has screen `invoice.new`, mode `do`, state `active`; `GuideClient.walk()` returns it; script a plan (fill `price` 120, press `save`); `plan()` with a page of `price` (number) and `save` (button, commit) → 2 steps, the first value `120`; `actions()` reports `step price fill ai done` and `press save press ai done` → 204; script `{"result":"done"}`; `plan()` → `done`; `walk()` → no open walk; another user's `plan()` on that walk → 404.
- [ ] **Step 2:** `GOLARAVEL_E2E=1 flutter test test/guide_e2e_test.dart` passes (Go on PATH).
- [ ] **Step 3: Docs.** `docs/guide.md`: the bearer-only second mount (with the chat's warning), and that a Flutter app's screens are its route paths. `docs/flutter-multiplatform.md`: wiring `SupportGuide` in `MaterialApp.builder`, a `GuideNavigator` for go_router (`path: router.routerDelegate.currentConfiguration.uri.path`, `changes: router.routerDelegate`, `open: router.go`) and `GuideRouteObserver` for named routes; one `GuideTarget` of each kind; the commit and private rules and the three privacy warnings from `docs/guide.md`; dialogs, picker dates (`onFill` or `custom`), chat and background behaviour; known limits from the spec. A paste-ready example screen. README: one paragraph. CHANGELOG: Added (guide for Flutter), Changed (`SendResult.walk` is a `SupportWalk?`).
- [ ] **Step 4:** Full checks: `go build ./... && go vet ./... && go test -count=1 ./...`; `flutter analyze`; `GOLARAVEL_E2E=1 flutter test` (the offline-sync cross-client test needs `npm ci` in `clients/offline`; if `tsc` is missing locally, note it and do not install).
- [ ] **Step 5: Commit** `test(flutter): app walks end to end; docs (slice 4b, Task 7)`.
