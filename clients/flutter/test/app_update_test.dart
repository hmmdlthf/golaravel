import 'dart:convert';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

/// A server whose answer the test changes.
class _Server {
  Map<String, Object?> answer = {'update_available': false};
  int status = 200;
  final asked = <Uri>[];

  late final client = MockClient((req) async {
    asked.add(req.url);
    if (status == 0) throw http.ClientException('offline');
    return http.Response(jsonEncode(answer), status, headers: {'content-type': 'application/json; charset=utf-8'});
  });
}

const _web = {'update_available': true, 'force_update': false, 'build_id': 'b2', 'latest_version': '2.0.0'};
const _required = {
  'update_available': true,
  'force_update': true,
  'latest_version': '2.0.0',
  'update_url': 'https://example.com/app',
};

void main() {
  late _Server server;
  late List<String> done;

  setUp(() {
    server = _Server();
    done = [];
  });

  AppUpdateController make({String platform = 'web', bool opens = true}) => AppUpdateController(
        url: Uri.parse('https://x.test/api/app-update'),
        platform: platform,
        version: '1.0.0',
        buildId: platform == 'web' ? 'b1' : '',
        client: server.client,
        reload: () async => done.add('reload'),
        openUrl: (url) async {
          done.add(url);
          return opens;
        },
      );

  Future<void> show(WidgetTester tester, AppUpdateController updates, {Widget? home}) async {
    await tester.pumpWidget(MaterialApp(
      navigatorObservers: [AppUpdateRouteObserver(updates)],
      builder: (context, child) => AppUpdateGate(updates: updates, child: child!),
      home: home ?? const Scaffold(body: TextField()),
    ));
    updates.start();
    await tester.pump();
    await tester.pump();
  }

  /// Unmounts and stops the timers before the test's own check for them.
  Future<void> end(WidgetTester tester, AppUpdateController updates) async {
    await tester.pumpWidget(const SizedBox());
    updates.dispose();
  }

  testWidgets('a new build is offered while the app is open, and reloads on a click', (tester) async {
    final updates = make();
    await show(tester, updates);
    expect(server.asked.single.queryParameters, {'platform': 'web', 'version': '1.0.0', 'build_id': 'b1'});
    expect(find.byType(AppNoticeBar), findsNothing);

    await tester.enterText(find.byType(TextField), 'typed');
    server.answer = _web;
    await tester.pump(const Duration(minutes: 5));
    await tester.pump();
    expect(find.text('A new version is ready'), findsOneWidget);
    expect(find.text('typed'), findsOneWidget, reason: 'the app keeps its state');
    expect(find.semantics.byLabel('Reload'), findsOne, reason: 'screen readers reach it');
    expect(done, isEmpty, reason: 'it never reloads by itself');

    updates.beforeReload = () => done.add('before');
    await tester.tap(find.text('Reload'));
    await tester.pump();
    expect(done, ['before', 'reload']);
    await end(tester, updates);
  });

  testWidgets('without the server nothing is reloaded', (tester) async {
    server.answer = _web;
    final updates = make();
    await show(tester, updates);
    server.status = 0;
    await tester.tap(find.text('Reload'));
    await tester.pump();
    await tester.pump();
    expect(done, isEmpty);
    expect(find.textContaining('No answer from the server'), findsOneWidget);
    server.status = 200;
    await tester.tap(find.text('Reload'));
    await tester.pump();
    expect(done, ['reload']);
    await end(tester, updates);
  });

  testWidgets('Later hides it, and it comes back', (tester) async {
    server.answer = _web;
    final updates = make();
    await show(tester, updates);
    await tester.tap(find.text('Later'));
    await tester.pump();
    expect(find.byType(AppNoticeBar), findsNothing);
    await tester.pump(const Duration(minutes: 30));
    expect(find.byType(AppNoticeBar), findsNothing);
    await tester.pump(const Duration(hours: 4));
    await tester.pump();
    expect(find.byType(AppNoticeBar), findsOneWidget);
    await end(tester, updates);
  });

  testWidgets('it waits for unfinished work, a required update too', (tester) async {
    server.answer = _required;
    final updates = make(platform: 'windows');
    final release = updates.hold(), other = updates.hold();
    await show(tester, updates);
    expect(updates.found, isNotNull);
    expect(find.text('Update to continue'), findsNothing);
    release();
    release(); // twice counts once
    await tester.pump(const Duration(seconds: 5));
    expect(find.text('Update to continue'), findsNothing);
    other();
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('Update to continue'), findsNothing);
    await tester.pump(const Duration(seconds: 2));
    expect(find.text('Update to continue'), findsOneWidget);
    await end(tester, updates);
  });

  testWidgets('a screen may hold it while it is being built', (tester) async {
    server.answer = _web;
    final updates = make();
    await show(tester, updates);
    expect(find.byType(AppNoticeBar), findsOneWidget);
    tester.state<NavigatorState>(find.byType(Navigator)).push(MaterialPageRoute<void>(builder: (_) => _Till(updates)));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.byType(AppNoticeBar), findsNothing);
    await end(tester, updates);
  });

  testWidgets('it waits while a dialog is open', (tester) async {
    final updates = make();
    await show(tester, updates,
        home: Builder(
            builder: (context) => TextButton(
                onPressed: () => showDialog<void>(context: context, builder: (_) => const Text('form')),
                child: const Text('open'))));
    await tester.tap(find.text('open'));
    await tester.pump(const Duration(seconds: 1));
    server.answer = _web;
    await tester.pump(const Duration(minutes: 5));
    await tester.pump();
    expect(find.byType(AppNoticeBar), findsNothing);
    tester.state<NavigatorState>(find.byType(Navigator)).pop();
    await tester.pump(const Duration(seconds: 3));
    expect(find.byType(AppNoticeBar), findsOneWidget);
    await end(tester, updates);
  });

  testWidgets('a required update closes the app off until it is installed or lifted', (tester) async {
    server.answer = _required;
    final updates = make(platform: 'android');
    await show(tester, updates);
    expect(find.text('Update to continue'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    expect(find.text('Later'), findsNothing);
    await tester.tap(find.text('Update'));
    await tester.pump();
    expect(done, ['https://example.com/app']);

    // the internet drops: still required
    server.status = 0;
    await tester.tap(find.text('Check again'));
    await tester.pump();
    expect(find.text('Update to continue'), findsOneWidget);

    server
      ..status = 200
      ..answer = {'update_available': false};
    await tester.tap(find.text('Check again'));
    await tester.pump();
    await tester.pump();
    expect(find.byType(TextField), findsOneWidget);
    await end(tester, updates);
  });

  testWidgets('the address is shown when the device cannot open it', (tester) async {
    server.answer = _required;
    final updates = make(platform: 'linux', opens: false);
    await show(tester, updates);
    await tester.tap(find.text('Update'));
    await tester.pump();
    expect(find.text('https://example.com/app'), findsOneWidget);
    expect(find.text('Copy address'), findsOneWidget);
    await end(tester, updates);
  });

  testWidgets('fits a phone', (tester) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    server.answer = _web;
    final updates = make();
    await show(tester, updates);
    expect(find.text('Reload'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await end(tester, updates);
  });

  test('an app that does not know its version never asks', () {
    TestWidgetsFlutterBinding.ensureInitialized();
    final updates = AppUpdateController(url: Uri.parse('https://x.test/u'), platform: 'web', client: server.client);
    updates.start();
    expect(server.asked, isEmpty);
    updates.dispose();
  });
}

class _Till extends StatefulWidget {
  const _Till(this.updates);

  final AppUpdateController updates;

  @override
  State<_Till> createState() => _TillState();
}

class _TillState extends State<_Till> {
  late final VoidCallback _release;

  @override
  void initState() {
    super.initState();
    _release = widget.updates.hold();
  }

  @override
  void dispose() {
    _release();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => const Placeholder();
}
