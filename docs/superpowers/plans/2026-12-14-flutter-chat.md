# Flutter Support Chat Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give `package:golaravel` (clients/flutter) a drop-in `SupportChat` widget, built on a UI-free `SupportClient`, that talks to `support.Mount` routes with the app's own bearer credentials.

**Architecture:** Two additive server changes in `pkg/support` (a `GET /config` route and an `Options.SkipBroadcast` flag for a second, CSRF-free mount). On the Dart side: models + `SupportClient` (HTTP), a ticket event stream (SSE with reconnect, polling fallback, polling on web), a `SupportChatController` (`ChangeNotifier`, all chat state, no widgets), then the `SupportChat` widget, then voice notes behind small recorder/player interfaces. A Go e2e fixture lets a Dart e2e test drive the real server.

**Tech Stack:** Go (pkg/support, pkg/broadcast); Dart >=3.4, Flutter >=3.22, `package:http`, Material widgets, `record` (recording), `audioplayers` (playback).

**Spec:** `docs/superpowers/specs/2026-12-14-flutter-chat-design.md`

## Global Constraints

- Go is not on PATH: start every shell command with `export PATH=/home/steadyahmad/sdk/go/bin:$PATH`.
- Do not run `flutter`, `dart` or `pub` on this machine (an SDK exists at `~/flutter`, but running it may download artifacts and new dependencies would be downloaded; downloading is not allowed). Dart tests and `flutter analyze` run only in CI job "Flutter client (Dart)". Implementers write Dart tests and code without running them; each Dart task's "run" step names the CI command. The controller asks the user before every push.
- Do not install or download anything; tests never call real outside services.
- Server changes are additive: the web widget (`widget.js`, `widget.templ`) and every existing route behave exactly as before. Every Go change has Go tests.
- New `support.Options` field: `SkipBroadcast bool`. New route: `GET {prefix}/config` behind `requireUser`, answering exactly `{"max_message_len":int,"max_recording_bytes":int,"max_recording_seconds":number,"voice":bool}` with `Cache-Control: private, no-store`.
- Dart follows `clients/flutter` style: `HeadersBuilder` (from `features.dart`) called afresh for every request, injectable `http.Client` (closed only if the package created it), `timeout` (default 30 s), errors as `GoLaravelHttpError(status, code, message, retryAfter)` / `GoLaravelNetworkError`, `retry-after` honoured.
- The package never stores credentials and never puts a token in a URL (recordings are fetched as bytes through `SupportClient` with headers).
- Message length is counted the way the server counts it: Unicode code points (`text.runes.length`), limit `config.maxMessageLen`.
- Languages: `en, si, ta, ar, es, de`; `ar` is right-to-left. Non-English strings that are new (not copied from `pkg/support/widget.templ`'s `widgetTexts`) carry a `// unreviewed` comment.
- A walk in a send answer shows one plain line that the walkthrough works in the web app; the walk's path is never shown.
- Commits end with the trailer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; commit by path.

## Review Focus

1. **The same message arriving twice** (send answer, then SSE, then a resync) must show once. → Task 4 test `dedupes by message id across answer, event and resync`.
2. **A dropped or buffered stream** (proxy, phone sleep, network change) must not lose replies: reconnect, then re-read the ticket; no `connected` within 10 s means polling. → Task 3 tests `resyncs after reconnect`, `falls back to polling when connected never arrives`.
3. **Emoji and combining scripts at the length limit** (Sinhala, Tamil) must be judged like the server (code points), neither refused early nor sent to be refused. → Task 4 test `length limit counts runes`.
4. **An expired token mid-session** must not loop: 401/403/404 ends the event stream with an error and no retry; a failed send keeps its text with Retry, and the next request rebuilds headers. → Task 2 test `builds headers per request`, Task 3 test `stops on 401 without retrying`, Task 4 test `failed send keeps text and retries`.
5. **`audio_url` in a broadcast carries the other mount's prefix** (the web mount broadcasts for both): the client plays by `recording_id` under its own base URL. → Task 2 test `recording uses own base url, not audio_url`.

---

### Task 1: Server — `GET /config`, `Options.SkipBroadcast`, `Service.VoiceAvailable`, server docs

**Files:**
- Modify: `pkg/support/http.go` (Options field, route, handler, skip `svc.OnEvent`)
- Modify: `pkg/support/voice.go` or `multilingual.go` (`VoiceAvailable`)
- Modify: `pkg/support/http_test.go`, `pkg/support/voice_test.go`
- Modify: `docs/support-chat.md` (Routes table, Known limits, new section "App clients (Flutter)"), `CHANGELOG.md` `[Unreleased]`

**Interfaces:**
- Produces: `Options.SkipBroadcast bool` — "Mount serves the routes but does not send the service's events to Hub; set it on every Mount after the first for one Service." `func (s *Service) VoiceAvailable() bool`. Route `GET {prefix}/config` (JSON per Global Constraints).

- [ ] **Step 1: Write failing Go tests** in `http_test.go`:
  - `TestHTTP_Config`: no `X-User` → 401 `unauthenticated`; default app → 200 with `max_message_len` 4000, `max_recording_bytes` 10485760, `max_recording_seconds` 120, `voice` false, header `Cache-Control: private, no-store`; app with `opts{MaxMessageLen: 50, MaxRecordingBytes: 1000, MaxRecordingSeconds: 30}` → those values; app whose setup sets a speech processor with a custom handler → `voice` true.
  - `TestMount_SkipBroadcast`: one `Service`, one `broadcast.NewHub()`, `Mount(r, "/support", svc, opts)` and `Mount(r, "/api/support", svc, opts2)` with `opts2.SkipBroadcast = true`; subscribe to `TicketChannel(id)`; post one message through `/api/support`; exactly one `message` event per stored message (user + reply = 2 events, not 4). Same setup without `SkipBroadcast` gives 4 (documents the old behaviour).
  - `voice_test.go` `TestService_VoiceAvailable`: new service → false; `SetSpeechProcessor(nil)` → false; default processor with `SetCustomHandler` → true; any other `SpeechProcessor` implementation → true.
- [ ] **Step 2: Run** `go test ./pkg/support -run 'Config|SkipBroadcast|VoiceAvailable' -count=1` — expect FAIL (undefined).
- [ ] **Step 3: Implement.** `VoiceAvailable` reads `speechProcessor` under `s.mu.RLock`; a `*DefaultSpeechProcessor` counts only with a custom handler. `Mount` wraps `svc.OnEvent(h.broadcast)` in `if !opts.SkipBroadcast`. Register `r.GET(prefix+"/config", h.requireUser, h.config)` next to the ticket routes; update `Mount`'s doc comment route list.
- [ ] **Step 4: Run** `go test ./pkg/support -count=1 && go vet ./pkg/support && gofmt -l pkg/support` — PASS, gofmt prints nothing.
- [ ] **Step 5: Docs.** `docs/support-chat.md`: add `GET /config` to Routes; replace the Known-limits line "Calling `Mount` twice…" with the `SkipBroadcast` rule; new section "App clients (Flutter)" showing a second `support.Mount` at an app prefix inside the app's bearer-token API group (outside `middleware.CSRF()`), `SkipBroadcast: true`, and a warning in bold that this mount's `User` must accept bearer tokens only, never the session cookie, or it reopens CSRF for browser users; note both mounts share rate-limit counters (same limits → same `ratelimit` key) and that a broadcast's `audio_url` uses the first mount's prefix. CHANGELOG `[Unreleased]` → `### Added` lines for the route, the option and `VoiceAvailable`.
- [ ] **Step 6: Commit** `feat(support): GET /config and Options.SkipBroadcast for app clients`.

### Task 2: Dart models and `SupportClient` (HTTP)

**Files:**
- Create: `clients/flutter/lib/src/support/models.dart`, `clients/flutter/lib/src/support/client.dart`
- Modify: `clients/flutter/lib/golaravel.dart` (export; library doc mentions support chat)
- Test: `clients/flutter/test/support_client_test.dart`

**Interfaces:**
- Consumes: Task 1 JSON; `HeadersBuilder` from `src/features.dart`; error types from `src/errors.dart`.
- Produces:
  - `class SupportConfig { int maxMessageLen; int maxRecordingBytes; double maxRecordingSeconds; bool voice; factory SupportConfig.fromJson(Map) }`
  - `class SupportMessage { String id, ticketId, senderType, senderName, content; String? senderRole, recordingId; DateTime createdAt; bool get isUser/isAi/isAgent/isSystem; bool get hasAudio; factory fromJson }` (`audio_url` is ignored.)
  - `class SupportTicket { String id, subject, mode, status; DateTime createdAt, updatedAt; List<SupportMessage> messages; bool get isLive => mode == 'live'; bool get isClosed => status == 'resolved' || status == 'closed'; factory fromJson }`
  - `class SendResult { SupportMessage? message; SupportMessage? reply; String mode; String status; SupportTicket? ticket; bool walk }` — `walk` is true when the answer has a non-null `walk` key; nothing else of the walk is kept.
  - `class RecordedAudio { Uint8List bytes; String mimeType; Duration duration }`
  - `class SupportClient { SupportClient({required Uri baseUrl, HeadersBuilder? headers, http.Client? client, Duration timeout = const Duration(seconds: 30), Duration pollInterval = const Duration(seconds: 5), bool? polling}); Future<SupportConfig> config(); Future<List<SupportTicket>> tickets(); Future<SupportTicket> ticket(String id); Future<SendResult> createTicket(String message, {String? language}); Future<SendResult> sendMessage(String ticketId, String message); Future<SendResult> sendVoice(String ticketId, RecordedAudio audio, {String? language}); Future<SupportTicket> requestHuman(String ticketId); Future<Uint8List> recording(String recordingId); Uri recordingUrl(String recordingId); void close(); }` — `polling` defaults to `kIsWeb`; `pollInterval`/`polling` are used by Task 3.

- [ ] **Step 1: Write failing tests** with `MockClient` (style of `test/features_test.dart`), base `https://api.test/app/support`:
  - `config parses limits` → fields match a JSON fixture.
  - `createTicket posts message and language` → `POST …/tickets` body `{"message":"hi","language":"ar"}`, answer `{"ticket":{…messages},"reply":{…},"walk":{"id":"w1"}}` → `result.ticket.messages.length`, `result.reply.isAi`, `result.walk == true`.
  - `sendMessage parses message, reply and ticket state` → `mode`/`status` from `answer.ticket`.
  - `sendVoice sends multipart` → field `audio` with the given content type, fields `duration` (seconds, e.g. `"3.5"`) and `language`.
  - `builds headers per request` → a `HeadersBuilder` counting calls returns a new token each time; two requests carry `Bearer t1` then `Bearer t2`.
  - `maps errors` → 422 `{"error":"message_too_long"}` → `GoLaravelHttpError(422,'message_too_long')`; 429 with `retry-after: 7` → `retryAfter == 7`, `transient`; 503 `{"error":"voice_unavailable","notice":"Voice is off"}` → `code == 'voice_unavailable'`, `message == 'Voice is off'`; thrown `ClientException` and a timeout → `GoLaravelNetworkError`.
  - `recording uses own base url, not audio_url` → a message JSON with `audio_url: "/support/recordings/r1"`; `client.recording('r1')` requests `https://api.test/app/support/recordings/r1` with the headers; `recordingUrl('r1')` equals that URI.
- [ ] **Step 2: Run (CI)** `flutter test test/support_client_test.dart` — expect FAIL.
- [ ] **Step 3: Implement** in `models.dart` and `client.dart`; paths are appended to `baseUrl` (no trailing-slash doubling); JSON requests send `Content-Type: application/json` and `Accept: application/json`.
- [ ] **Step 4: Run (CI)** the same test — PASS; `flutter analyze` clean.
- [ ] **Step 5: Commit** `feat(flutter): SupportClient for the support chat routes`.

### Task 3: Ticket event stream

**Files:**
- Create: `clients/flutter/lib/src/support/events.dart`
- Modify: `clients/flutter/lib/src/support/client.dart` (add `events`)
- Test: `clients/flutter/test/support_events_test.dart`

**Interfaces:**
- Produces:
  - `sealed class TicketEvent`; `class MessageEvent(SupportMessage message)`; `class TicketStateEvent(String mode, String status)`; `class ResyncEvent(SupportTicket ticket)`; `class ConnectionEvent(bool live)`.
  - `Stream<SseEvent> parseSse(Stream<List<int>> bytes)` with `class SseEvent { String event; String data; }` (UTF-8, `\n` or `\r\n`, multi-line `data:` joined with `\n`, `:` comments ignored, default event `message`).
  - `Stream<TicketEvent> SupportClient.events(String ticketId)` — single-subscription; work starts on listen, stops on cancel (closes the response).
- Behaviour (decided here): streaming mode `GET {base}/events?channel=private-support.ticket.<id>` with headers and `Accept: text/event-stream`. `connected` → `ConnectionEvent(true)`; `message` → `MessageEvent`; `ticket` → `TicketStateEvent`; unknown events ignored. Stream end or error → `ConnectionEvent(false)`, wait backoff 1, 2, 4, 8, 16, 30 s (cap 30, reset after a `connected`), reconnect, and after each reconnect's `connected` emit `ResyncEvent(await ticket(id))`. No `connected` within 10 s, or 3 failed attempts in a row without one → polling mode. Polling mode (and `polling == true`, default on web): every `pollInterval` emit `ResyncEvent(await ticket(id))`; network errors keep polling. HTTP 401, 403 or 404 in either mode → `addError(GoLaravelHttpError)` and close; no retry. Backoff/poll timers are injectable for tests (e.g. a `Duration Function(int attempt)` or `fake_async`).

- [ ] **Step 1: Write failing tests** using `MockClient.streaming` and `fake_async` (from `flutter_test`'s transitive `fake_async`; add it to `dev_dependencies` if analyze requires):
  - `parses sse framing` (CRLF, multi-line data, comment lines, split chunks mid-line).
  - `emits message and ticket events`.
  - `resyncs after reconnect` → first stream ends; second sends `connected`; events: `ConnectionEvent(true)`, `ConnectionEvent(false)`, `ConnectionEvent(true)`, `ResyncEvent`.
  - `falls back to polling when connected never arrives` → after 10 s fake time, requests switch to `GET …/tickets/<id>` every `pollInterval`.
  - `polls on web setting` → `polling: true` never requests `/events`.
  - `stops on 401 without retrying` → one request, stream errors with status 401, then done.
  - `cancel closes the connection` → no requests after cancel.
- [ ] **Step 2: Run (CI)** `flutter test test/support_events_test.dart` — FAIL.
- [ ] **Step 3: Implement** in `events.dart`.
- [ ] **Step 4: Run (CI)** — PASS; analyze clean.
- [ ] **Step 5: Commit** `feat(flutter): live ticket events over SSE with polling fallback`.

### Task 4: `SupportChatController`

**Files:**
- Create: `clients/flutter/lib/src/support/controller.dart`
- Test: `clients/flutter/test/support_controller_test.dart`

**Interfaces:**
- Consumes: Tasks 2-3.
- Produces:
  - `enum EntryState { sending, sent, failed }`; `class ChatEntry { String key; SupportMessage? message; String? text; RecordedAudio? audio; EntryState state; Object? error; }` (`key` = server id once known, else a local id).
  - `enum LimitProblem { empty, tooLong, recordingTooLarge, recordingTooLong }`
  - `class SupportChatController extends ChangeNotifier { SupportChatController({required SupportClient client, String language = 'en'}); SupportConfig? config; List<SupportTicket> tickets; SupportTicket? current; List<ChatEntry> thread; bool loading; Object? error; bool live; bool walkNotice; Future<void> start(); Future<void> open(String ticketId); void newConversation(); void closeThread(); LimitProblem? checkText(String text); LimitProblem? checkAudio(RecordedAudio a); Future<void> send(String text); Future<void> sendVoice(RecordedAudio audio); Future<void> retry(ChatEntry e); Future<void> talkToPerson(); @override void dispose(); }`
- Rules: `start` loads `config` then `tickets` (composer disabled until `config` is set). `send` with no `current` calls `createTicket` (with `language`), sets `current`, adds it to `tickets`, subscribes to `events`; otherwise `sendMessage`. A send adds a `sending` entry at once; on success it becomes the server message and the reply is added; on error it becomes `failed`, keeping `text`/`audio` and the error (a 429's `retryAfter` is kept for the UI). `retry` resends the same text/audio. Thread entries are keyed by message id: adding an id already present is a no-op; `ResyncEvent` replaces all `sent` entries with the server's messages (ordered by `createdAt`) and keeps `sending`/`failed` entries after them. `TicketStateEvent`/send answers update `current.mode`/`status`. `walkNotice` becomes true when a `SendResult.walk` is true, reset on `open`/`newConversation`. Event-stream errors set `error` and `live = false`. `checkText`: trimmed empty → `empty`; `runes.length > maxMessageLen` → `tooLong`. `checkAudio`: `bytes.length > maxRecordingBytes` → `recordingTooLarge`; `duration.inMilliseconds / 1000 > maxRecordingSeconds` → `recordingTooLong`. `send`/`sendVoice` do nothing when the check fails.

- [ ] **Step 1: Write failing tests** with a fake `SupportClient` (subclass or a `MockClient` server):
  - `start loads config then tickets`.
  - `first send creates ticket and subscribes`.
  - `dedupes by message id across answer, event and resync` → the reply arrives in the answer, as a `MessageEvent` and in a `ResyncEvent`: thread holds it once.
  - `failed send keeps text and retries` → first `sendMessage` throws network error → entry `failed` with text; `retry` → `sent`.
  - `length limit counts runes` → with `maxMessageLen: 3`, `'👍👍👍'` passes (3 code points, 6 UTF-16 units), `'👍👍👍👍'` is `tooLong`; `'   '` is `empty`.
  - `walk sets notice once and never exposes path`.
  - `talk to a person sets live mode`.
  - `stream error marks not live`.
- [ ] **Step 2: Run (CI)** `flutter test test/support_controller_test.dart` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run (CI)** — PASS.
- [ ] **Step 5: Commit** `feat(flutter): SupportChatController`.

### Task 5: Texts and the `SupportChat` widget (text chat)

**Files:**
- Create: `clients/flutter/lib/src/support/texts.dart`, `clients/flutter/lib/src/support/chat.dart` (split into `chat_thread.dart` / `chat_list.dart` if it passes ~400 lines)
- Modify: `clients/flutter/lib/golaravel.dart` (export `SupportChat`, `SupportChatController`, `supportLanguages`)
- Test: `clients/flutter/test/support_chat_test.dart`

**Interfaces:**
- Consumes: Task 4.
- Produces: `const supportLanguages = ['en','si','ta','ar','es','de']`; `String supportText(String lang, String key)` (falls back to `en`); `bool isRtlLanguage(String lang)`; `class SupportChat extends StatefulWidget { const SupportChat({super.key, required SupportClient client, String? language, SupportChatController? controller}); }` (Task 6 adds `VoiceRecorder? recorder, VoicePlayer? player`).
- Texts: copy every key and translation of `widgetTexts` in `pkg/support/widget.templ`; add keys `conversations`, `new_conversation`, `no_conversations`, `back`, `retry`, `failed`, `too_long` (with `{max}`), `rate_limited` (with `{seconds}`), `walk_web` ("The step-by-step guide for this works in the web app."), `handed_off` ("A person from the support team will answer here."), `resolved`, `offline` ("No connection. Messages will not send until you are back online."), `reconnecting`, `recording_too_large`, `recording_too_long`, `play`, `pause`, `voice_unavailable` — English exact as given here, others translated and marked `// unreviewed`.
- Behaviour: language = `language` param, else the ambient locale's language code if in `supportLanguages`, else `en`; the whole widget sits in `Directionality(rtl)` for `ar`. With no `current`: the ticket list (subject, status) and a "new conversation" action. With a thread: back action, messages with sender label (`you`/`ai`/`staff`+`sender_name`/`system`), failed entries show `failed` and a Retry button (and `rate_limited` with seconds when known), a "talk to a person" action hidden once live, `handed_off` line when live, `resolved` line when closed, `walk_web` line when `walkNotice`, a `reconnecting` hint when not live, a composer disabled until `config` loads with a counter when within 10 % of `maxMessageLen` and sending blocked on `checkText`. Owns and disposes its controller only when it created it.

- [ ] **Step 1: Write failing widget tests** (`testWidgets`, fake client):
  - `shows list then opens thread`.
  - `sends text and shows reply`.
  - `failed message shows retry` and tapping it resends.
  - `blocks over-long text` → Send disabled and `too_long` shown.
  - `arabic is rtl` → `Directionality.of` inside equals `TextDirection.rtl`, Arabic `send` label shown.
  - `walk shows web line without path`.
  - `talk to a person hides action and shows handed_off`.
  - `every language has every key` (unit test over `texts.dart`).
- [ ] **Step 2: Run (CI)** `flutter test test/support_chat_test.dart` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run (CI)** — PASS; analyze clean.
- [ ] **Step 5: Commit** `feat(flutter): SupportChat widget`.

### Task 6: Voice notes

**Files:**
- Create: `clients/flutter/lib/src/support/voice.dart` (interfaces), `clients/flutter/lib/src/support/voice_plugins.dart` (plugin adapters)
- Modify: `clients/flutter/pubspec.yaml` (`record`, `audioplayers`, and `path_provider` if the recorder needs a file path; caret on the current stable major), `chat.dart` (add `recorder`, `player` parameters; `sendVoice` passes the controller's language), `golaravel.dart` exports
- Test: `clients/flutter/test/support_voice_test.dart`

**Interfaces:**
- Consumes: Tasks 2, 4, 5.
- Produces:
  - `abstract class VoiceRecorder { Future<bool> supported(); Future<void> start(); Future<RecordedAudio?> stop(); Future<void> cancel(); void dispose(); }`
  - `abstract class VoicePlayer { Future<void> play(Uint8List bytes, String mimeType); Future<void> stop(); Stream<bool> get playing; void dispose(); }`
  - `class PluginVoiceRecorder implements VoiceRecorder`, `class PluginVoicePlayer implements VoicePlayer` (the only files importing the audio plugins); `SupportChat` defaults to them.
- Rules: mic shown only when `config.voice`, `await recorder.supported()` (false where the plugin cannot record or permission is denied), and a conversation exists (same as the web widget). Recording stops itself at `config.maxRecordingSeconds`; stop → `checkAudio` → send or show `recording_too_large`/`recording_too_long`. A 503 `voice_unavailable` shows the server's `notice` (else `voice_unavailable` text) and hides the mic for the session. Recording format: AAC-LC in `audio/mp4` where the platform encoder supports it, else Opus (`audio/ogg`, or `audio/webm` on web); the MIME sent must start with `audio/` and match the bytes. Playback fetches bytes with `client.recording(recordingId)` (cached per id for the session) and plays them; never a URL with credentials. Messages with `hasAudio` show a play/pause control.

- [ ] **Step 1: Write failing widget tests** with fake recorder/player:
  - `mic hidden when voice is off`, `mic hidden when recorder unsupported`, `mic hidden before the conversation exists`.
  - `records and sends voice` → multipart request posted, entry shown.
  - `stops at max seconds` → with `maxRecordingSeconds: 2`, fake time 2 s → `stop()` called.
  - `refuses too-large recording without sending`.
  - `voice unavailable shows notice and hides mic`.
  - `plays recording through client bytes` → `player.play` gets the bytes from `GET …/recordings/<id>`.
- [ ] **Step 2: Run (CI)** `flutter test test/support_voice_test.dart` — FAIL.
- [ ] **Step 3: Implement** interfaces, adapters, widget wiring, pubspec deps.
- [ ] **Step 4: Run (CI)** full `flutter test` and `flutter analyze` — PASS (the web-Chrome step of the CI job must still pass: the plugins must compile for web).
- [ ] **Step 5: Commit** `feat(flutter): voice notes in SupportChat`.

### Task 7: End-to-end against the Go server, Flutter docs

**Files:**
- Create: `pkg/support/internal/e2eserver/main.go`
- Modify: `clients/flutter/test/support/go_server.dart` (`GoServer.start({String package = './pkg/offline/internal/e2eserver'})`, callers unchanged)
- Create: `clients/flutter/test/support_e2e_test.dart`
- Modify: `docs/flutter-multiplatform.md`, `clients/flutter/README.md`, `CHANGELOG.md` `[Unreleased]`, `docs/support-chat.md` (link to the Flutter section)

**Interfaces:**
- Consumes: Task 1 server; Tasks 2-3 client.
- Produces: fixture binary printing `LISTENING http://host:port` (same contract as `pkg/offline/internal/e2eserver`). It runs `support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())` with `ai.NewFake` replies, a speech processor whose custom handler returns a fixed transcript, a "web" mount at `/support` and an "app" mount at `/api/support` with `SkipBroadcast: true`; identity from `Authorization: Bearer <user>` (missing → 401) on both; one test-only route `POST /test/tickets/{id}/staff-reply` that escalates the ticket and adds an agent message through the service.

- [ ] **Step 1: Write the Dart e2e test** (skipped unless `GOLARAVEL_E2E=1`, like `e2e_test.dart`): config loads; create ticket → AI reply; open `events` → `connected`; `sendMessage` → each new message id is seen exactly once on the stream within 3 s; staff-reply route → `MessageEvent` with `isAgent`; voice upload (`audio/ogg`, a few bytes) → transcript message; `recording(id)` returns the uploaded bytes; wrong bearer → 404 on the ticket, 403 on its events channel.
- [ ] **Step 2: Implement the fixture**; run `go build ./pkg/support/internal/e2eserver && go vet ./pkg/support/...` — PASS; start it and `curl -s -H 'Authorization: Bearer u1' http://<addr>/api/support/config` returns the config JSON; stop it by PID.
- [ ] **Step 3: Run (CI)** `GOLARAVEL_E2E=1 flutter test test/support_e2e_test.dart` — PASS.
- [ ] **Step 4: Docs.** `docs/flutter-multiplatform.md`: a "Support chat" section (server wiring link, `SupportClient` + `SupportChat` example with a bearer `HeadersBuilder`, platform notes: polling on web, mic permission entries for Android/iOS/macOS, mic hidden where unsupported). README: short section. CHANGELOG `[Unreleased]`: Flutter `SupportChat`/`SupportClient` line; note translations unreviewed.
- [ ] **Step 5: Full local Go check** `go build ./... && go vet ./... && go test -count=1 ./...` and in `integration/` `go vet ./... && go test -count=1 ./...` — PASS; `gofmt -l pkg/support` empty.
- [ ] **Step 6: Commit** `test(flutter): support chat end-to-end; docs`.
