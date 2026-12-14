// SupportGuide's wiring: the overlay over a MaterialApp's routes, the chat,
// chatOpen, the app's lifecycle, and GuideRouteObserver.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

import 'support/fake_guide.dart';
import 'support/fake_support_client.dart';

class Harness {
  final client = FakeGuideClient();
  final srv = FakeSupportClient();
  late final chat = SupportChatController(client: srv);
  final observer = GuideRouteObserver(initialPath: '/');
  final chatOpen = ValueNotifier<bool>(false);
  final name = TextEditingController();
  int closes = 0;
  int opens = 0;

  Widget app({List<String> ignore = const []}) => MaterialApp(
        navigatorObservers: [observer],
        builder: (context, child) => SupportGuide(
          client: client,
          chat: chat,
          navigator: observer,
          chatOpen: chatOpen,
          openChat: () {
            opens++;
            chatOpen.value = true;
          },
          closeChat: () {
            closes++;
            chatOpen.value = false;
          },
          ignorePaths: ignore,
          child: child!,
        ),
        routes: {
          '/': (context) => Scaffold(
                body: TextButton(
                  onPressed: () => Navigator.of(context).pushNamed('/reports'),
                  child: const Text('Reports'),
                ),
              ),
          '/reports': (_) => const Scaffold(body: Text('Reports screen')),
          '/invoices/new': (_) => Scaffold(
                body: Column(children: [
                  GuideTarget.text(
                    key: 'name',
                    controller: name,
                    child: TextField(controller: name, decoration: const InputDecoration(labelText: 'Customer')),
                  ),
                  GuideTarget.button(
                    key: 'save',
                    onPressed: () {},
                    builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Save')),
                  ),
                ]),
              ),
        },
      );
}

final oneStep = steps([step('name', 'fill', value: 'Ann', say: 'Type the customer')]);

void main() {
  testWidgets('SupportGuide attaches to the chat and takes the walk there', (tester) async {
    final h = Harness();
    h.client.state = GuideState(sw: GuideSwitch.guide, walk: aWalk(), labels: const {}, lang: 'en');
    h.client.plans.add(oneStep);
    await tester.pumpWidget(h.app());
    await tester.pump();

    expect(h.chat.guideAttached, isTrue);
    expect(h.observer.path, '/');
    expect(find.byKey(const Key('guide-take_me')), findsOneWidget);
    expect(h.client.planCount, 0);

    await tester.tap(find.byKey(const Key('guide-take_me')));
    await tester.pumpAndSettle();
    expect(h.observer.path, '/invoices/new');
    expect(h.client.calls.last, 'plan w1 /invoices/new');
    expect(find.text('Step 1 of 1'), findsOneWidget);
    expect(find.text('Type the customer'), findsOneWidget);

    await tester.tap(find.byKey(const Key('guide-stop')));
    await tester.pump();
    expect(h.client.ends, ['end w1 stopped']);
    expect(find.byKey(const Key('guide-bubble')), findsNothing);
  });

  testWidgets('a walk in a chat answer starts it and closes the chat', (tester) async {
    final h = Harness();
    h.client.plans.add(oneStep);
    h.srv.stored = aTicket();
    await tester.pumpWidget(h.app());
    await h.chat.start();
    await h.chat.open('T1');
    await tester.pump();
    h.chatOpen.value = true;
    await tester.pump();

    Navigator.of(tester.element(find.text('Reports'))).pushNamed('/invoices/new');
    await tester.pumpAndSettle();

    h.srv.answers.add(sent(msg('m1', 'user'), walk: aWalk()));
    await h.chat.send('help me');
    await tester.pumpAndSettle();
    expect(h.closes, 1);
    expect(h.client.planCount, 1);
    expect(find.text('Step 1 of 1'), findsOneWidget);

    // Another answer carrying the same walk does not start it again.
    h.srv.answers.add(sent(msg('m2', 'user', minute: 1), walk: aWalk()));
    await h.chat.send('thanks');
    await tester.pumpAndSettle();
    expect(h.client.planCount, 1);
    h.chat.dispose();
  });

  testWidgets('chatOpen hides the overlay; leaving by the app ends the walk', (tester) async {
    final h = Harness();
    h.client.state = GuideState(sw: GuideSwitch.guide, walk: aWalk(path: '/'), labels: const {}, lang: 'en');
    h.client.plans.add(steps([step('save', 'press')]));
    await tester.pumpWidget(h.app());
    await tester.pump();
    await tester.pump();
    // '/' has no save: it waits for it.
    h.chatOpen.value = true;
    await tester.pump();
    expect(find.byKey(const Key('guide-bubble')), findsNothing);
    h.chatOpen.value = false;
    await tester.pump();
    expect(find.byKey(const Key('guide-bubble')), findsOneWidget);

    // The bubble is up but nothing dims the planning bubble's page: tap the
    // app's own navigation.
    Navigator.of(tester.element(find.text('Reports'))).pushNamed('/reports');
    await tester.pumpAndSettle();
    expect(h.client.ends, ['end w1 left']);
    expect(find.byKey(const Key('guide-bubble')), findsNothing);
  });

  testWidgets('the app going to the background and back keeps the walk', (tester) async {
    final h = Harness();
    h.client.state = GuideState(sw: GuideSwitch.guide, walk: aWalk(), labels: const {}, lang: 'en');
    await tester.pumpWidget(h.app());
    await tester.pump();
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pump();
    expect(h.client.ends, isEmpty);
    expect(find.byKey(const Key('guide-take_me')), findsOneWidget);
  });

  testWidgets('removing SupportGuide detaches it from the chat', (tester) async {
    final h = Harness();
    await tester.pumpWidget(h.app());
    await tester.pump();
    expect(h.chat.guideAttached, isTrue);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
    expect(h.chat.guideAttached, isFalse);
  });

  testWidgets('GuideRouteObserver: named routes set the path, unnamed popups do not', (tester) async {
    final observer = GuideRouteObserver(initialPath: '/start');
    expect(observer.path, '/start');
    var changes = 0;
    observer.changes.addListener(() => changes++);
    await tester.pumpWidget(MaterialApp(
      navigatorObservers: [observer],
      onGenerateRoute: (settings) => MaterialPageRoute<void>(
        settings: settings,
        builder: (_) => Text(settings.name == '/' ? 'Home' : 'A'),
      ),
    ));
    await tester.pump();
    expect(observer.path, '/');

    await observer.open('/a?tab=2');
    await tester.pumpAndSettle();
    expect(observer.path, '/a');
    final before = changes;

    showDialog<void>(context: tester.element(find.text('A')), builder: (_) => const Text('Dialog'));
    await tester.pumpAndSettle();
    expect(observer.path, '/a');
    expect(changes, greaterThan(before)); // the route changed, the path did not

    Navigator.of(tester.element(find.text('Dialog'))).pop();
    await tester.pumpAndSettle();
    Navigator.of(tester.element(find.text('A'))).pop();
    await tester.pumpAndSettle();
    expect(observer.path, '/');
  });
}
