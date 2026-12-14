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

```go
import "github.com/golaravel/golaravel/pkg/flutter"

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
        appBar: AppBar(title: const Text('Help')),
        // language: 'ar' to choose; by default the app's locale.
        body: SupportChat(client: support),
      );
}
```

- **Headers are built per request.** `headers` is called afresh for every request, so a refreshed token is used at once. The package never stores the token and never puts it in a URL; voice notes are fetched as bytes with the same headers.
- **Live updates.** On Android, iOS and desktop the chat streams the ticket's events (`GET {prefix}/events`) and re-reads the ticket each time it connects (the first time too) and every 60 s while connected, so no reply is lost, even on a connection that died without closing. It reconnects when the stream drops. With no answer within 10 s it polls instead. On the web it always polls (`pollInterval`, default 5 s). A 401, 403 or 404 ends the updates; nothing is retried with a token that no longer works. A server error (500, 503) is retried, so a passing database outage does not stop them.
- **Without the widget.** `SupportClient` has `config()`, `tickets()`, `ticket(id)`, `createTicket`, `sendMessage`, `sendVoice`, `requestHuman`, `recording(id)` and `events(id)`; `SupportChatController` holds all the chat's state for your own UI. Errors are `GoLaravelHttpError` (with the server's `error` code) or `GoLaravelNetworkError`.
- **Walkthroughs.** When the assistant starts a [guide](./guide.md) walk, the app shows one line saying the walkthrough works in the web app.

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
