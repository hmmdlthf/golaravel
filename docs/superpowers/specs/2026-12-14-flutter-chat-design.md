# Flutter support chat screen (AI support chatbot, slice 4)

Date: 2026-12-14. Status: approved in conversation (scope split and design), written up for planning.
Parent design: `docs/superpowers/specs/2026-12-13-ai-support-chatbot-design.md` (slice list, item 4).

## Intent

GoLaravel apps reach their users through web pages and through Flutter apps (Android, iOS, desktop,
web). Slices 1-3 gave the web pages a support chat (`pkg/support` widget) and a guided walkthrough
(`pkg/guide`). A Flutter app has neither: its users cannot reach the AI support chat at all. Slice 4
gives the GoLaravel Flutter package (`clients/flutter`) a drop-in chat screen that talks to the same
`support.Mount` routes, so an app adds support chat to its mobile or desktop client with one widget.
GoFilament's Flutter admin app will reuse it later.

## Scope decision (the user's)

The parent design put "a chat screen and the walkthrough overlay" in one slice. It is split:

- **Slice 4 (this design): the chat screen.**
- **Slice 4b (later, own design): the Flutter walkthrough overlay.** It needs widget-level control
  marks and route names in place of the web's `data-guide` attributes and URL paths, and a way for
  `pkg/guide` to match Flutter routes as screens. Nothing in slice 4 may block it.

## Goals

- A `SupportChat` widget in `package:golaravel` an app drops into any screen or route.
- Everything the web widget does for the user, on Flutter:
  - list the user's tickets and open one; start a new conversation;
  - the message thread with user, AI, staff ("agent") and system messages, sender names;
  - send a text message; see the AI reply and staff replies arrive live;
  - "talk to a person" (the `/human` route);
  - voice notes: record, send, and play back recordings in the thread;
  - six languages (en, si, ta, ar, es, de) for the screen's own texts, right-to-left for Arabic;
  - the same limits the server enforces (message length, recording size and seconds), shown before
    sending rather than discovered as errors.
- Sign-in through the app's own credentials, the same way the package's sync and features clients do
  it: the app passes a headers callback (for example `Authorization: Bearer …`).
- Works on Android, iOS, desktop and Flutter web.
- Docs for wiring the server side for app clients (see Constraints, CSRF).

## Non-goals

- The walkthrough overlay (slice 4b).
- Staff/agent screens (slice 5, GoFilament).
- Push notifications when the app is closed.
- Reading AI replies aloud (a non-goal of the parent design).
- Offline sending (queueing messages while offline). The chat needs the network; it says so.

## Anti-goals

- The Flutter screen must never need a change in `pkg/support`'s behaviour for web users. Any server
  change is additive and invisible to the web widget.
- No credentials stored by the package: the app owns sign-in and tokens.
- No silent failure: a refused or failed send is visible on the message and can be retried.

## Constraints

- **Package:** `clients/flutter` (`package:golaravel`, Dart SDK >=3.4, Flutter >=3.22). Follow its
  existing style: `HeadersBuilder`, `http.Client` injection, timeouts, `retry-after` handling, error
  types in `errors.dart`.
- **Server API is the contract:** `support.Mount` routes: `POST/GET /tickets`, `GET /tickets/{id}`,
  `POST /tickets/{id}/messages`, `/voice`, `/human`, `GET /events` (server-sent events, ticket
  channel `TicketChannel(id)`), `GET /recordings/{id}`. JSON shapes are those in `pkg/support`
  (`Ticket`, `SupportMessage`, `VoiceRecording`, the message route's answer including `walk`).
- **CSRF:** the web widget passes `middleware.CSRF()` with a browser token. A token-authenticated app
  client has no CSRF cookie. Docs must show mounting the support routes for app clients outside the
  CSRF group (bearer-token auth is not exposed to CSRF), and the package must not try to fake a token.
  Any server-side change here is additive and needs its own Go tests.
- **Live replies over SSE:** the package has no SSE client today. It needs one that sends the app's
  headers, reconnects with backoff, and falls back to re-reading the ticket when the stream cannot be
  held (for example a proxy that buffers). Flutter web's `EventSource` cannot send headers, so on web
  the builder must choose between a streaming `fetch` and polling; the user sees the same thing.
- **Walks:** when the message route's answer carries a `walk`, the screen shows one plain line that
  the walkthrough works in the web app (slice 4b will replace this). It never shows the walk's path.
- **Tests:** Flutter is not installed on the development machine and must not be installed there.
  Dart tests run only in CI ("Flutter client (Dart)" job). Tests use a fake HTTP server or
  `http.Client` mock and Flutter widget tests; the e2e test style in `clients/flutter/test` (a Go
  server under test) is used if it already exists for this package.
- **Dependencies:** adding pub dependencies (for audio recording and playback) is allowed in
  `pubspec.yaml`; nothing is downloaded on the development machine. Prefer maintained packages that
  support Android, iOS, desktop and web; where a platform cannot record, the mic button is hidden.
- Languages: the six existing ones. Non-English texts are marked unreviewed by native speakers.

## Approaches

- **A. Drop-in widget in `clients/flutter` over a small Dart client for the support routes.**
  `SupportClient` (HTTP + SSE, no UI) and `SupportChat` (Material widgets built on it). Apps that want
  their own look use the client alone. **Chosen**: matches how the package already splits client and
  UI-free logic, lets GoFilament reuse either layer.
- B. A WebView showing the existing web widget. Least code, but sign-in through cookies inside a
  WebView, no native look, poor voice support on mobile, and no path to slice 4b's native overlay.
  Rejected.
- C. A separate package (`golaravel_support`). Cleaner dependency footprint for apps that do not want
  audio plugins, but a second package to version and publish for one screen. Rejected for now; the
  audio dependency question is noted for the builder.

## Design (as decided)

- `SupportClient`: constructed with the support base URL, an optional `http.Client`, a
  `HeadersBuilder`, a timeout. Methods mirror the routes (list/create/show tickets, send message,
  send voice, ask for a person, recording URL/bytes) and a `Stream` of ticket events.
- `SupportChat`: a widget taking a `SupportClient` and an optional language; shows the ticket list,
  then the thread; composer with text and mic; "talk to a person" action; message states (sending,
  sent, failed with retry); live updates; RTL for Arabic.
- **Limits come from the server** (my call): a new read-only route `GET {prefix}/config` (behind
  the same `User` check) returns the app's `MaxMessageLen`, `MaxRecordingBytes`,
  `MaxRecordingSeconds` and whether voice is configured. The client loads it before enabling the
  composer, enforces the limits before sending, and hides the mic when voice is off. Additive: the web
  widget does not call it. Why: apps can change these limits in `support.Options`, so hard-coded
  defaults would be wrong, and asking the app to pass them by hand drifts from its Go settings.
- **App routes and CSRF** (my call): the app mounts `support.Mount` a second time at its own prefix
  outside the CSRF group, for bearer-token clients. Today each `Mount` registers its broadcast
  listener on the `Service`, so two mounts would broadcast every event twice and web users would see
  duplicates. An additive `Options` field makes a mount serve routes without registering the
  listener (both mounts still read the same hub). Docs warn that the app mount's `User` function must
  accept bearer tokens only, never the session cookie, or it reopens CSRF for browser users. Why not
  skipping CSRF when an `Authorization` header is present: it changes a security middleware for every
  app, and the default CORS settings allow that header.
- Errors map to the package's error types; rate limits honour `retry-after`.
- The screen's texts live in a Dart map for the six languages, like the web widget's.

## Left to the builder

- Exact Dart API names beyond `SupportClient` and `SupportChat`, and their constructor options.
- The SSE parsing and reconnect details, and the Flutter web transport choice.
- Which audio packages to add, and the recording format (must be one `pkg/support`'s voice route
  accepts).
- Widget structure, theming hooks, and how the ticket list and thread are laid out.
- The name of the new `Options` field and the exact JSON of `GET /config`.
- Docs: a section in `docs/support-chat.md` and `docs/flutter-multiplatform.md`, the package README,
  and `CHANGELOG.md` under `[Unreleased]`.
