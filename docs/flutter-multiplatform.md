# Flutter Multiplatform & Hybrid Serving 📱💻

GoLaravel offers native integration with **Flutter**, allowing developers to build cross-platform client applications for **Web, Windows, macOS, Linux, Android, and iOS** from a single codebase, served directly by the GoLaravel backend.

---

## 1. The Presentation Architecture Problem

Developers typically face an architectural tradeoff:
1. **Interactive Client Applications (Flutter / SPAs)**: Fluid, rich, multi-platform UX, but large initial asset bundle downloads.
2. **Server-Side Rendering (Templ / Blade)**: Zero bundle size, instant TTFB (< 1ms), but limited offline/native desktop capabilities.

### GoLaravel's Hybrid Solution:
- **Core Application**: Powered by **Flutter Multiplatform** for the interactive dashboard and native desktop/mobile apps.
- **Fast-Path Micro-SSR**: Powered by **Templ** for customer-facing documents (invoices, receipts, legal notices, token links, email landing pages).

---

## 2. The Hybrid Micro-SSR Pattern in Action

### Use Case: Public Invoices & Receipts
When an invoice is issued to a client, an email or SMS is sent with a public security link:
`https://app.com/invoice/3f8a92bc`

If this were served through the Flutter SPA:
- The customer would have to download megabytes of Flutter Web JavaScript/Wasm runtime just to view a single static document.
- On mobile connections, this wastes data and introduces seconds of loading latency.

In GoLaravel, the invoice is rendered via **Templ Micro-SSR**:
```go
// Public invoice link opened by customers
app.GET("/invoice/:token", func(c *golaravel.Context) error {
	token := c.Param("token")
	inv, err := client.Invoice.Query().
		Where(invoice.TokenEQ(token)).
		WithItems().
		Only(c.Context())
	if err != nil {
		return c.String(404, "Invoice not found")
	}

	// Delivered in < 45 nanoseconds! 0 client JS bundle needed.
	return c.Templ(200, views.PublicInvoiceView(inv))
})
```

---

## 3. Serving Flutter Web from GoLaravel

GoLaravel includes `flutter.ServeWeb()`, which:
- Serves precompiled static Flutter Web assets (`main.dart.js`, `assets/`, `canvaskit/`).
- Automatically resolves SPA client-side routing to `index.html`.
- Dynamically adjusts `<base href="...">` to match your mount prefix.
- Sends code and fonts compressed, and lets browsers keep each version of the app, so a reload does not download it again.
- Shows a loading screen (`LoadingConfig`) until the app's first frame. If your app still fetches data then, call
  `AppLoading.hold()` before the first frame and `AppLoading.release()` when there is something to show
  (`package:golaravel`, `clients/flutter`), and the same screen stays until that moment.
- Lets the app open without a connection when you set `Options.Offline`: see [Apps That Work Offline](./offline-apps.md).
- Serves a build compiled into the binary when you set `Options.FS` instead of `DistDir`.

```go
import "github.com/hmmdlthf/golaravel/pkg/flutter"

// Host Flutter Web app at /app with SPA fallback
flutter.ServeWeb(app.Router, flutter.Options{
	MountPath:   "/app",
	DistDir:     "client/build/web",
	FallbackSPA: true,
})
```

---

## 4. Building & Running Flutter

Build the Flutter Web release bundle using Artisan:
```bash
artisan flutter:build
```

Run Flutter locally for Desktop (Windows/macOS/Linux) or Mobile:
```bash
cd client
flutter run -d windows # Or macos, linux, chrome, android, ios
```

---

## 5. Support chat

The Flutter package (`clients/flutter`, `package:golaravel`) has the support chat of [`pkg/support`](./support-chat.md) for apps: `SupportClient` talks to the routes, and `SupportChat` is a drop-in widget built on it (the ticket list, a thread, the composer and voice notes, in `en`, `si`, `ta`, `ar`, `es` and `de`; Arabic is laid out right to left).

On the server, give the app its own bearer-token mount of the same service, next to the web mount, with `SkipBroadcast: true`: see [App clients (Flutter)](./support-chat.md#app-clients-flutter).

```dart
import 'package:flutter/material.dart';
import 'package:golaravel/golaravel.dart';

class HelpScreen extends StatefulWidget {
  const HelpScreen({super.key, required this.token});

  /// Returns the signed-in user's current access token (your auth code).
  final Future<String> Function() token;

  @override
  State<HelpScreen> createState() => _HelpScreenState();
}

class _HelpScreenState extends State<HelpScreen> {
  late final support = SupportClient(
    baseUrl: Uri.parse('https://pos.example.com/api/support'),
    headers: () async => {'Authorization': 'Bearer ${await widget.token()}'},
  );

  @override
  void dispose() {
    support.close();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        body: SafeArea(
          child: SupportChat(
            client: support, // language: 'ar' to choose; by default the app's locale
            title: 'Help',
            suggestions: const [
              SupportSuggestion('Who still owes money?', icon: Icons.search),
              SupportSuggestion('Something looks wrong', icon: Icons.flag_outlined),
            ],
            onClose: () => Navigator.of(context).pop(),
          ),
        ),
      );
}
```

- **Headers are built per request.** `headers` is called afresh for every request, so a refreshed token is used at once. The package never stores the token and never puts it in a URL; voice notes are fetched as bytes with the same headers.
- **Its own header.** The chat draws the title, "New chat", the earlier chats and the user's requests itself, so it needs no app bar. `onClose` adds a close button; `onResize` with `big` adds one that makes the window you show it in bigger or smaller. It opens on the conversation the user is in (one with a person, or one from the last 12 hours), else on a new one with `hello`, `intro` and `suggestions`.
- **Colours** are your theme's: `primary`, `surface`, `onSurface`, `onSurfaceVariant`, `outlineVariant` and `error`.
- **The answer while it is made.** The chat lists the assistant's steps and shows the answer as it is written, with a stop button; see [the stream](./support-chat.md#following-an-answer-while-it-is-made). A server that does not stream still works: the answer then comes in one piece.
- **Live updates.** On Android, iOS and desktop the chat streams the ticket's events (`GET {prefix}/events`) and re-reads the ticket each time it connects (the first time too) and every 60 s while connected, so no reply is lost, even on a connection that died without closing. It reconnects when the stream drops. With no answer within 10 s it polls instead. On the web it always polls (`pollInterval`, default 5 s). A 401, 403 or 404 ends the updates; nothing is retried with a token that no longer works. A server error (500, 503) is retried, so a passing database outage does not stop them.
- **Ticks.** In a conversation with a person, the user's messages show one tick (sent), two (delivered) or two blue ones (seen), and the support team sees the same for its replies: see [Sent, delivered and seen](./support-chat.md#sent-delivered-and-seen). A reply counts as seen only while its thread is on screen and the app is in front. `SupportTickMark(tick, label: ...)` draws the same ticks on a screen of your own.
- **Questions.** When the assistant asks [questions with suggested answers](./support-chat.md#questions-with-answers-to-choose), the chat asks them one at a time in a card: tap an answer, choose several where that is allowed, type your own, skip, or go back. All answers go out as one message.
- **Requests.** When `GET {prefix}/config` answers `"requests": true`, "Requests" in the header lists what the user asked for, with its steps from sent to done and a link to the conversation.
- **Enter sends, Shift+Enter starts a new line** on a hardware keyboard. On a phone the keyboard's own key sends.
- **Without the widget.** `SupportClient` has `config()`, `requests()`, `tickets()`, `ticket(id)`, `createTicket`, `sendMessage`, `sendVoice`, `stopReply`, `requestHuman`, `recording(id)` and `events(id)`; `createTicket`, `sendMessage` and `sendVoice` report the steps and the text to `onProgress` when you give one. `SupportChatController` holds all the chat's state for your own UI. Errors are `GoLaravelHttpError` (with the server's `error` code) or `GoLaravelNetworkError`.
- **Walkthroughs.** When the assistant starts a [guide](./guide.md) walk, `SupportGuide` runs it over the app: see [Walkthroughs](#6-walkthroughs). In an app without a `SupportGuide`, the chat shows one line saying the walkthrough works in the web app.

### Voice notes and the microphone

The mic shows only when the server accepts voice notes (`GET {prefix}/config` answers `"voice": true`), the platform can record (the `record` plugin has an encoder there; elsewhere the mic is hidden) and the conversation exists. **Microphone permission is asked for only when the user taps the mic**, never when the chat opens; a denial hides the mic for the rest of that chat.

An app that shows the chat declares microphone use, or recording fails on the platforms that require it:

- **Android**: in `android/app/src/main/AndroidManifest.xml`:

  ```xml
  <uses-permission android:name="android.permission.RECORD_AUDIO" />
  ```

- **iOS and macOS**: in `ios/Runner/Info.plist` and `macos/Runner/Info.plist`, the text the system shows when it asks:

  ```xml
  <key>NSMicrophoneUsageDescription</key>
  <string>Record voice notes for support.</string>
  ```

- **macOS** also needs the audio-input entitlement in `macos/Runner/DebugProfile.entitlements` and `Release.entitlements`:

  ```xml
  <key>com.apple.security.device.audio-input</key>
  <true/>
  ```

## 6. Walkthroughs

The support chat's [guide and do-it mode](./guide.md) runs in Flutter apps too, on Android, iOS, desktop and the web. The user asks the chat for something ("make an invoice for 120"); the assistant starts a walk on the matching screen; the app then dims everything else, highlights one control at a time and says what to do. In **guide mode** the user does each step. In **do-it mode** the app fills the fields itself and stops in front of anything that saves, sends, pays or deletes: the user taps "Press it".

It is built from:

- `GuideClient`: the guide's five routes (`walk()`, `plan()`, `actions()`, `mode()`, `end()`), with the app's headers built per request, as `SupportClient` does;
- `SupportGuide`: wraps the app, takes up the user's walk, starts or continues the walk a chat answer carries, and draws the overlay over every route;
- `GuideTarget`: marks one control, as `data-guide` does on the web; `GuideStatus` marks the screen's result message;
- a `GuideNavigator`: the app's current route path, a signal when it changes, and a way to open a path. `GuideRouteObserver` is one for `Navigator` named routes; for go_router, write the few lines below.

On the server, give the guide a bearer-token mount next to the chat's: see [App clients (Flutter)](./guide.md#app-clients-flutter). A `guide.Screen.Path` is the app's route path. A chat answer's walk is `SendResult.walk`, a `SupportWalk` (`id`, `rev`, `screen`, `title`, `path`, `mode`, `state`).

### Wiring it up

`SupportGuide` goes in `MaterialApp.builder`, above the `Navigator`, so its overlay draws over every route. It needs the `SupportChatController` the chat uses, so it hears the walks the chat's answers carry. Here the chat is its own route, `/help`:

```dart
import 'package:flutter/material.dart';
import 'package:golaravel/golaravel.dart';

/// Returns the signed-in user's current access token (your auth code).
Future<String> token() async => throw UnimplementedError();

Future<Map<String, String>> bearer() async => {'Authorization': 'Bearer ${await token()}'};

final support = SupportClient(baseUrl: Uri.parse('https://pos.example.com/api/support'), headers: bearer);
final guide = GuideClient(baseUrl: Uri.parse('https://pos.example.com/api/support/guide'), headers: bearer);
final chat = SupportChatController(client: support);

final navigatorKey = GlobalKey<NavigatorState>();
final routes = GuideRouteObserver(initialPath: '/invoices');

// The chat is open while /help is on top.
final chatOpen = ValueNotifier(false);

void main() {
  routes.changes.addListener(() => chatOpen.value = routes.path == '/help');
  runApp(MaterialApp(
    navigatorKey: navigatorKey,
    navigatorObservers: [routes],
    initialRoute: '/invoices',
    routes: {
      '/invoices': (_) => const InvoicesScreen(),
      '/invoices/new': (_) => const NewInvoiceScreen(), // below
      '/help': (_) => Scaffold(
            body: SafeArea(
              child: SupportChat(
                client: support,
                controller: chat,
                title: 'Help',
                onClose: () => navigatorKey.currentState?.pop(),
              ),
            ),
          ),
    },
    builder: (context, child) => SupportGuide(
      client: guide,
      chat: chat,
      navigator: routes,
      openChat: () => navigatorKey.currentState?.pushNamed('/help'),
      closeChat: () {
        if (routes.path == '/help') navigatorKey.currentState?.pop();
      },
      chatOpen: chatOpen,
      ignorePaths: const ['/help'],
      child: child!,
    ),
  ));
}

class InvoicesScreen extends StatelessWidget {
  const InvoicesScreen({super.key});

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(title: const Text('Invoices'), actions: [
          IconButton(icon: const Icon(Icons.help_outline), onPressed: () => Navigator.of(context).pushNamed('/help')),
        ]),
        body: Center(
          child: GuideTarget.link(
            key: 'new_invoice',
            path: '/invoices/new',
            builder: (context, onTap) => FilledButton(onPressed: onTap, child: const Text('New invoice')),
          ),
        ),
      );
}
```

- **`openChat` and `closeChat`.** The app shows the chat however it likes: a route, a sheet, a side panel. `closeChat` is called when a walk starts or goes on from the chat, so the screen is visible; `openChat` when a do-it walk needs a value only the user can give.
- **`chatOpen`.** Pass it (a `ValueListenable<bool>`) whenever the app can show the chat itself, as the help button above does. While the chat is open the overlay hides and takes no action; when it closes, the current step shows again, or the walk plans again if a chat turn changed it. Without `chatOpen`, `SupportGuide` knows only what its own `openChat` and `closeChat` calls did: a chat shown as a popup route hides the overlay anyway, but on the screen that offers "Take me there", a chat sheet the app opened by itself is dimmed with the rest.
- **`ignorePaths`.** A path change the walk did not cause (the user taps the app's own navigation) ends the walk as `left`. Paths in `ignorePaths`, such as a chat route, do not: the walk waits there and goes on when the user comes back.
- With a `SupportGuide` attached, the chat no longer shows its "works in the web app" line.
- **Start and restart.** On start `SupportGuide` calls `GET /walk` for the switch, the overlay's texts in the chat's language and the user's open walk, and takes that walk up. After an app restart a walk comes back that way, like a new browser tab: a do walk runs as guide until the user taps "Do it for me" or asks the chat for do-it again.
- **The background.** Sending the app to the background does not end a walk. No field is written and nothing is pressed while it is there; back in front, a do-it step checks its control again before it acts. The server's 30-minute idle rule ends a walk nobody comes back to.

#### go_router

A `GuideNavigator` is three members. The router's delegate reports pages, but not popups: a dialog, a sheet, a dropdown's menu or a date picker opened with `showDialog`, `showModalBottomSheet`, `DropdownButton`, `showMenu` or `showDatePicker` is not a go_router page. So the navigator also listens to a `GuideRouteObserver` given to the router, and its `changes` merges the two. Without the observer the walk never sees a menu open: in guide mode the overlay keeps dimming the screen, and a dropdown's items outside the highlighted control cannot be tapped (see [Dialogs, sheets and menus](#dialogs-sheets-and-menus)).

```dart
import 'package:flutter/material.dart';
import 'package:go_router/go_router.dart';
import 'package:golaravel/golaravel.dart';

class GoRouterGuideNavigator implements GuideNavigator {
  GoRouterGuideNavigator(this.router, this.popups);

  final GoRouter router;
  final GuideRouteObserver popups;

  @override
  String get path => router.routerDelegate.currentConfiguration.uri.path;

  @override
  late final Listenable changes = Listenable.merge([router.routerDelegate, popups.changes]);

  @override
  Future<void> open(String path) async => router.go(path);
}

// Once, at the top level (or in a State's fields), never in `builder`.
final popups = GuideRouteObserver();
final router = GoRouter(observers: [popups], routes: [/* ... */]);
final guideNavigator = GoRouterGuideNavigator(router, popups);

// MaterialApp.router(
//   routerConfig: router,
//   builder: (context, child) => SupportGuide(navigator: guideNavigator, client: guide, chat: chat, child: child!),
// )
```

**Create the navigator once**, as above, not inside `MaterialApp.router(builder: ...)`: `builder` runs again on every rebuild (a theme or locale change, a hot reload). `SupportGuide` moves a walk over to a new navigator instance, but a new `client` or `chat` instance starts its walk runner again, which takes the walk up afresh from `GET /walk` and loses the current step. Keep `client`, `chat` and the navigator the same instances across rebuilds.

go_router is not a dependency of the `golaravel` package, so this recipe is not compiled by the package's tests; a widget test there runs the same shape (a page signal merged with a `GuideRouteObserver`'s) against a dropdown.

#### Named routes

`GuideRouteObserver` goes in `MaterialApp.navigatorObservers`, as above. Its `path` is the name of the topmost named route (`initialPath` before there is one), without query or fragment, so unnamed popups keep the page's path; `open` calls `pushNamed`.

### Marking the screen

The overlay sees only the controls you mark. Each `GuideTarget` has a `key` for the server: 1 to 64 characters of `A-Z a-z 0-9 _ . : -`, unique on the screen (a bad or repeated key is skipped, with a message in the debug console). Only marks of the topmost route count; the first 150 are reported.

| Constructor | Kind | The overlay |
|---|---|---|
| `GuideTarget.text(key:, controller:, child:, kind:, onFill:)` | `text` (default), `number`, `date`, `textarea` | writes the plan's value through the `TextEditingController` as it is (as on the web, a date is `yyyy-mm-dd`, a number plain digits). `onFill(value)` replaces that write: store the value your own way and return false to refuse it; the step goes back to the user and is reported as `refused`. |
| `GuideTarget.choice(key:, choices:, value:, onChoose:, child:, kind:)` | `select` (default), `radio` | calls `onChoose` with one of `choices`, given as their visible labels; `value` is the chosen one. |
| `GuideTarget.checkbox(key:, value:, onChanged:, child:)` | `checkbox` | calls `onChanged(true)` or `onChanged(false)`. |
| `GuideTarget.button(key:, onPressed:, builder:, safe:)` | `button` | `builder(context, onPressed)` gets a wrapped `onPressed`: give that one to your button, so the walk sees the user's presses. A null `onPressed` means disabled, and the control is not reported. |
| `GuideTarget.link(key:, path:, builder:, commit:)` | `link` | `builder(context, onTap)` gets an `onTap` that opens `path` through the `GuideNavigator`. It needs a `SupportGuide` above it. |
| `GuideTarget.custom(key:, child:)` | `custom` | never writes: it points at the control and the user does it. |

All take `label:`, cut to 80 characters. Without one, a button, a link or a text field uses the first `Semantics` label or `Text` under it (never what is typed in a field). **A choice, a checkbox and a custom control take their label only from `label:` or an explicit `Semantics` label**, never from the text they show, which can be their value: pass `label:` for them. `GuideStatus(child: ...)` marks the screen's short result message ("Saved."); the planner may read its text, cut to 300 characters.

In guide mode the overlay notices when the user did the step: a text field when focus leaves it after a change; a choice or a checkbox when its value changes; a button or a link when its own handler runs. Fill, choose and tick steps also have a "Next" button, for when the screen already has what the step wants.

### The commit rule

A `GuideTarget.button` is a **commit** unless it has `safe: true`; a `GuideTarget.link` is one only with `commit: true`. The overlay reads this from the widget at the moment it acts, never from the plan. **Do-it never presses a commit without the user's own tap on "Press it"**; the bubble then lists "About to press: Save" and the values it filled, on the device only. "I will do it myself" hands the walk back.

**WARNING: never set `safe: true` on a button that saves, sends, pays or deletes.** Do-it presses a safe button without asking.

**WARNING: if a control saves or submits when it changes (an `onChanged` that saves), mark it `GuideTarget.custom`** so the user does it. Otherwise do-it triggers the save without "Press it".

The user takes the walk back from do-it by touching the app anywhere outside the bubble, or by pressing a key on a hardware keyboard: do-it stops and the walk goes on in guide mode from the current step. "Do it for me" in the bubble starts do-it again, where the server's switch allows it.

### Private and custom controls

A control is private when its mark has `private: true`, or when an `EditableText` inside it is obscured (`obscureText`, as in a password field), whatever the mark says. A private or custom control is never read or written by the overlay, is sent with no choices, and is never listed in "About to press". A plan value for one is dropped: the overlay highlights it, the user fills it in, and do-it carries on afterwards. Mark card numbers, one-time codes and other secrets `private: true` when they are not obscured. **A password field with a show/hide toggle** stops being obscured while it is revealed, and so stops being private: mark it `private: true` too.

**A date that only opens a picker** has no text to write: give it an `onFill` that parses the plan's `yyyy-mm-dd` and stores the date, or mark it `GuideTarget.custom`.

**A field whose state lives somewhere other than the controller or callback you give the mark** must be `custom`: do-it writes only through the mark.

### What reaches the AI provider

The plan request carries each marked control's key, kind and label, the commit and private flags, the choices of choice controls (none for private ones, none for a control with more than 50), the keys already done, the `GuideStatus` text and the route path. **It never carries a value typed into the app.** On the server, the planner gets what it gets from the web (see [What reaches the AI provider](./guide.md#what-reaches-the-ai-provider)); the path is not sent to it.

**Three warnings:**

- **Choices are sent.** Do not mark a `GuideTarget.choice` whose choices are people's names or other personal data, or mark it `private: true`.
- **The `GuideStatus` text is sent.** Mark only a plain result message ("Saved."), never a widget that can show a customer's data.
- **Labels are sent too:** `label:`, and for buttons, links and text fields without one, their `Semantics` label or `Text`. Do not mark a button or link whose text is personal data, or give it a neutral `label:`.

### Dialogs, sheets and menus

A dialog or bottom sheet with marked controls, opened on top of the walk's screen, is planned like a new screen: the walk keeps its path and plans with the popup's marks, and a commit inside it (a confirm dialog's "Delete") still stops at "Press it". When the popup closes, the walk plans again on the screen beneath. A popup with no marks (a dropdown's menu, a date picker) pauses the walk: the overlay hides and waits until it closes, and the user can finish the step in it. With `GuideRouteObserver` this works as it is; with go_router, the observer merge in [go_router](#go_router) is what makes it work.

### A screen to copy

The new-invoice screen of the example, at `/invoices/new` (`guide.Screen{Key: "invoice.new", Path: "/invoices/new"}`), with one mark of each kind:

```dart
import 'package:flutter/material.dart';
import 'package:golaravel/golaravel.dart';

class NewInvoiceScreen extends StatefulWidget {
  const NewInvoiceScreen({super.key});

  @override
  State<NewInvoiceScreen> createState() => _NewInvoiceScreenState();
}

class _NewInvoiceScreenState extends State<NewInvoiceScreen> {
  static const _terms = ['7 days', '30 days', '60 days'];

  final _customer = TextEditingController();
  final _price = TextEditingController();
  final _pin = TextEditingController();
  String _term = '30 days';
  bool _emailCopy = false;
  DateTime? _due;
  int _rows = 1;
  String _status = '';

  @override
  void dispose() {
    _customer.dispose();
    _price.dispose();
    _pin.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    // Your own save. Your server route checks who may save what.
    setState(() => _status = 'Saved.');
  }

  Future<void> _pickDue() async {
    final now = DateTime.now();
    final picked = await showDatePicker(
      context: context,
      initialDate: _due ?? now,
      firstDate: now,
      lastDate: now.add(const Duration(days: 365)),
    );
    if (picked != null) setState(() => _due = picked);
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(title: const Text('New invoice')),
        body: ListView(
          padding: const EdgeInsets.all(16),
          children: [
            GuideTarget.text(
              key: 'customer',
              controller: _customer,
              label: 'Customer',
              child: TextField(controller: _customer, decoration: const InputDecoration(labelText: 'Customer')),
            ),
            GuideTarget.text(
              key: 'price',
              kind: 'number',
              controller: _price,
              label: 'Price',
              child: TextField(
                controller: _price,
                keyboardType: TextInputType.number,
                decoration: const InputDecoration(labelText: 'Price'),
              ),
            ),
            // Choices and checkboxes take their label only from `label:`.
            GuideTarget.choice(
              key: 'terms',
              label: 'Payment terms',
              choices: _terms,
              value: _term,
              onChoose: (v) => setState(() => _term = v),
              child: DropdownButton<String>(
                value: _term,
                items: [for (final t in _terms) DropdownMenuItem(value: t, child: Text(t))],
                onChanged: (v) => setState(() => _term = v ?? _term),
              ),
            ),
            GuideTarget.checkbox(
              key: 'email_copy',
              label: 'Email a copy to the customer',
              value: _emailCopy,
              onChanged: (v) => setState(() => _emailCopy = v),
              child: CheckboxListTile(
                title: const Text('Email a copy to the customer'),
                value: _emailCopy,
                onChanged: (v) => setState(() => _emailCopy = v ?? false),
              ),
            ),
            // A date from a picker only: the user picks it.
            GuideTarget.custom(
              key: 'due',
              label: 'Due date',
              child: ListTile(
                title: const Text('Due date'),
                subtitle: Text(_due == null ? 'Not set' : MaterialLocalizations.of(context).formatMediumDate(_due!)),
                onTap: _pickDue,
              ),
            ),
            // Private: never read, written or sent.
            GuideTarget.text(
              key: 'pin',
              controller: _pin,
              label: 'Approval PIN',
              private: true,
              child: TextField(
                controller: _pin,
                obscureText: true,
                decoration: const InputDecoration(labelText: 'Approval PIN'),
              ),
            ),
            Text('Rows: $_rows'),
            // Safe: adds a row and saves nothing, so do-it may press it.
            GuideTarget.button(
              key: 'add_row',
              safe: true,
              onPressed: () => setState(() => _rows++),
              builder: (context, onPressed) => TextButton(onPressed: onPressed, child: const Text('Add a row')),
            ),
            // A commit: do-it stops at "Press it".
            GuideTarget.button(
              key: 'save',
              onPressed: _save,
              builder: (context, onPressed) => FilledButton(onPressed: onPressed, child: const Text('Save')),
            ),
            GuideTarget.link(
              key: 'all_invoices',
              path: '/invoices',
              builder: (context, onTap) => TextButton(onPressed: onTap, child: const Text('All invoices')),
            ),
            GuideStatus(child: Text(_status)),
          ],
        ),
      );
}
```

### Without the overlay

`GuideClient` is UI-free: `walk(ticketId:, lang:)` answers a `GuideState` (`sw`, the `walk`, the `labels`, `lang`); `plan(walkId, GuidePage(...))` a `GuidePlan` (`result`, `steps`, `need`, `say`); `actions(walkId, [GuideAction(kind:, by:, ...)])` reports at most 50 actions in the server's fixed words (`by` is `ai` or `user`); `mode(walkId, 'guide' | 'do')` and `end(walkId, state)`. Errors are `GoLaravelHttpError` (a `404 not_found` for a walk that ended, or a switch turned off) or `GoLaravelNetworkError`. `GuideWalkRunner` holds the walk logic without widgets and `GuideOverlay` draws its `GuideView`, for an overlay of your own.

### Known limits

- Script-driven controls, and fields whose state lives outside the controller or callback the mark gets, are `custom`: the user does them.
- A walk over several Navigators (nested routers, tabs that keep their own stacks) sees only the marks in the current route of the navigator the marks report through; a `GuideRouteObserver` sees only the navigator it is attached to.
- Typing on a soft keyboard into a field that already has focus does not by itself take do-it back; a touch outside the bubble or a hardware key does. Tap the screen, or "I will do it myself", to take it back.
- Screens with parameters in the path (`/invoices/17/edit`) are not registered screens, as on the web: a walk can run there, but the chat cannot offer it.
- The overlay's labels come from the server in the ticket's language; the `si`, `ta`, `ar`, `es` and `de` texts were not reviewed by native speakers.
- The action log is reported by the app, within the fixed words: a record, not a security control. Your server routes stay the gate.
- The overlay is covered by widget tests over a fake `GuideClient` and `GuideClient` by an end-to-end test against the Go server (`test/guide_e2e_test.dart`); it has not been run on a device.
