# App updates

People leave web apps open for days, and installed apps are updated late or never. `pkg/appupdate` answers one
question, "is there a newer version of me?", and the Flutter client shows the answer:

- **In a browser**: a bar across the top, "A new version is ready", with **Reload** and **Later**. The page never reloads
  by itself.
- **In an installed app** (Android, iOS, Windows, macOS, Linux): the same bar with **Update**. Below the minimum version
  the whole app is replaced by "Update to continue" until the new version is installed.

## Server

```go
updates := appupdate.New().
	SetWeb(appupdate.WebRule{Version: version, BuildID: buildID}).
	SetMobile("android", appupdate.AppRule{
		LatestVersion:  "1.4.0",
		MinimumVersion: "1.2.0", // older ones can't be used
		UpdateURL:      "https://play.google.com/store/apps/details?id=com.example.till",
	})
updates.RegisterRoutes(r) // GET /api/app-update, open to everyone
```

Give `flutter.ServeWeb` the same `Version` and `BuildID`: it writes them into the page, which is how a web app knows
which build it is. Stamp them at build time (`-ldflags "-X main.buildID=$GIT_SHA"`), so each release has its own.
`WebRule.ForceReload` replaces the bar with a screen that has only a Reload button.

Rules of installed apps are per app and platform. For the app `till` on Android the first of these that exists is used:
`till:android`, `till`, `android`, `default`. `LoadEnv("APP_UPDATE_")` reads them from the environment:

| Variable | Meaning |
|---|---|
| `APP_UPDATE_ANDROID_LATEST` | the newest version |
| `APP_UPDATE_ANDROID_MINIMUM` | older versions must update before they can be used |
| `APP_UPDATE_ANDROID_URL` | where to get it: a store page or a download |
| `APP_UPDATE_ANDROID_NOTES` | what is new (optional) |

and the same for `IOS`, `WINDOWS`, `MACOS`, `LINUX` and `DEFAULT`.

A required update is a matter for the app's own screen: it stops people, not requests. Refuse old clients in your routes
too if they could do damage.

## Flutter

```dart
final updates = AppUpdateController(
  url: Uri.parse('https://shop.example.com/api/app-update'),
  openUrl: (url) => launchUrl(Uri.parse(url)), // installed apps, e.g. with url_launcher
);

MaterialApp(
  navigatorObservers: [AppUpdateRouteObserver(updates)],
  builder: (context, child) => AppUpdateGate(updates: updates, child: child!),
);

updates.start();
```

An installed app says which version it is: `version:` and `build:`, or
`flutter build apk --dart-define=APP_VERSION=1.4.0 --dart-define=APP_BUILD=14`.

It asks when it starts, every five minutes (`WebRule.CheckInterval`), and when the user comes back to it. Without
internet nothing changes.

**Unfinished work.** A reload loses what is on the screen, so hold the message back meanwhile, a required update too:

```dart
final release = updates.hold(); // a sale was started
release();                      // paid or cleared; the message may show now
```

`AppUpdateRouteObserver` does it for open dialogs, sheets and menus.

**Offline.** Reload asks the server once more first and does nothing without an answer: an app kept on the device for
offline use would come back in its old version. An installed app that starts offline can be used; it learns of a required
update when the server answers. Below the "Update to continue" screen the app keeps running, so work saved on the device
is still sent.

**Other news.** `AppNoticeBar(title, message, action, others)` is the bar without the update part.
