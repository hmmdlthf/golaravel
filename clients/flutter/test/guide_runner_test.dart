// The walk runner (guide mode) over real GuideTarget widgets, a fake
// GuideClient and a fake navigator, on the widget tester's fake time.

import 'dart:async';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

import 'support/fake_guide.dart';
import 'support/fake_support_client.dart';

/// The app's state the screens show.
class Fields {
  final name = TextEditingController();
  bool paid = false;
  int saves = 0;
  VoidCallback? onSave;
}

/// Everything one test drives.
class Rig {
  Rig(this.client, this.nav, this.marks, this.chat, this.f);

  final FakeGuideClient client;
  final FakeNav nav;
  final GuideMarks marks;
  final SupportChatController chat;
  final Fields f;
  late final GuideWalkRunner runner;
  int opens = 0;
  int closes = 0;

  GuideView get view => runner.view!;
  List<String> get roles => [for (final b in view.buttons) b.role];
  void tap(String role) => view.buttons.firstWhere((b) => b.role == role).run();
  List<String> get keysPlanned => [for (final c in client.pages.last.controls) c.key];
  List<String> get actions =>
      [for (final a in client.actionsSent) '${a.kind} ${a.control} ${a.verb} ${a.by} ${a.detail}'];
}

Widget screen(Rig r, String path, bool link) {
  final f = r.f;
  switch (path) {
    case '/invoices/new':
      return StatefulBuilder(
        builder: (context, setState) => Column(children: [
          GuideTarget.text(
            key: 'name',
            controller: f.name,
            child: TextField(controller: f.name, decoration: const InputDecoration(labelText: 'Customer')),
          ),
          GuideTarget.checkbox(
            key: 'paid',
            label: 'Paid',
            value: f.paid,
            onChanged: (v) => setState(() => f.paid = v),
            child: Checkbox(value: f.paid, onChanged: (v) => setState(() => f.paid = v ?? false)),
          ),
          GuideTarget.button(
            key: 'save',
            onPressed: () {
              f.saves++;
              f.onSave?.call();
            },
            builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Save')),
          ),
          if (link)
            GuideTarget.link(
              key: 'all',
              path: '/home',
              builder: (_, onTap) => TextButton(onPressed: onTap, child: const Text('All invoices')),
            ),
        ]),
      );
    case '/home':
      return Column(children: [
        if (link)
          GuideTarget.link(
            key: 'go-new',
            path: '/invoices/new',
            builder: (_, onTap) => TextButton(onPressed: onTap, child: const Text('New invoice')),
          ),
        const Text('Home'),
      ]);
    default:
      return Text('Screen $path');
  }
}

Future<Rig> rig(
  WidgetTester tester, {
  String path = '/invoices/new',
  bool link = false,
  SupportWalk? walk,
  GuideSwitch sw = GuideSwitch.all,
  Map<String, String> labels = const {},
  String lang = 'en',
  List<String> ignore = const [],
  List<Object> plans = const [],
}) async {
  final client = FakeGuideClient()
    ..state = GuideState(sw: sw, walk: walk, labels: labels, lang: lang)
    ..plans.addAll(plans);
  final nav = FakeNav(path);
  final marks = GuideMarks()..navigator = nav;
  final chat = SupportChatController(client: FakeSupportClient());
  final r = Rig(client, nav, marks, chat, Fields());
  r.runner = GuideWalkRunner(
    client: client,
    marks: marks,
    navigator: nav,
    chat: chat,
    openChat: () => r.opens++,
    closeChat: () => r.closes++,
    ignorePaths: ignore,
  );
  await tester.pumpWidget(GuideMarksScope(
    marks: marks,
    child: MaterialApp(
      home: ListenableBuilder(
        listenable: nav.changes,
        builder: (context, _) => Scaffold(body: screen(r, nav.path, link)),
      ),
    ),
  ));
  return r;
}

/// A runner test: the runner is disposed after [body], so no timer is left.
void guideTest(String name, Future<void> Function(WidgetTester tester, List<Rig> rigs) body) {
  testWidgets(name, (tester) async {
    final rigs = <Rig>[];
    try {
      await body(tester, rigs);
    } finally {
      for (final r in rigs) {
        r.runner.dispose();
      }
    }
  });
}

/// Starts [r]'s runner (GET /walk) and lets the plan answer.
Future<void> start(WidgetTester tester, Rig r) async {
  await r.runner.start();
  await tester.pump();
}

final twoSteps = steps([
  step('name', 'fill', value: 'Ann', say: 'Type the customer'),
  step('save', 'press', say: 'Press Save'),
]);

void main() {
  guideTest('startup takes up an open walk', (tester, rigs) async {
    final r = await rig(
      tester,
      walk: aWalk(mode: 'do'),
      labels: const {'step': 'Etapa {n} de {m}', 'next': 'Seguinte'},
      lang: 'pt',
      plans: [twoSteps],
    );
    rigs.add(r);
    await start(tester, r);

    expect(r.client.calls.first, 'walk null en');
    expect(r.client.calls[1], 'plan w1 /invoices/new');
    expect(r.runner.walk!.id, 'w1');
    expect(r.runner.lang, 'pt');
    expect(r.runner.labels['stop'], 'Stop'); // English fallback kept
    expect(r.view.count, 'Etapa 1 de 2');
    expect(r.view.target!.key, 'name');
    // Adopted: a do walk runs as guide here, so "Do it for me" and Next show.
    expect(r.roles, ['do_it', 'next']);
    expect(r.view.buttons.last.text, 'Seguinte');
    expect(r.closes, 0); // nothing to close at startup
  });

  guideTest('walk from chat begins and closes the chat', (tester, rigs) async {
    final r = await rig(tester, plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);
    expect(r.client.planCount, 0);
    expect(r.runner.view, isNull);

    r.runner.onWalk(aWalk());
    await tester.pump();
    expect(r.closes, 1);
    expect(r.client.planCount, 1);
    expect(r.view.count, 'Step 1 of 2');

    // The same walk and rev again changes nothing.
    r.runner.onWalk(aWalk());
    await tester.pump();
    expect(r.client.planCount, 1);
  });

  guideTest('getThere offers take me there and opens the path', (tester, rigs) async {
    final r = await rig(tester, path: '/home', walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    expect(r.client.planCount, 0); // never on the wrong screen
    expect(r.view.dimAll, isTrue);
    expect(r.view.count, 'New invoice');
    expect(r.roles, ['take_me']);
    expect(r.view.buttons.single.text, 'Take me there');

    r.tap('take_me');
    await tester.pump();
    expect(r.nav.opened, ['/invoices/new']);
    expect(r.client.calls.last, 'plan w1 /invoices/new');
    await tester.pump();
    expect(r.view.count, 'Step 1 of 2');
    expect(r.client.ends, isEmpty);
  });

  guideTest('take me there that opens nothing leaves nothing pending', (tester, rigs) async {
    final r = await rig(tester, path: '/home', walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);
    r.nav.follow = false; // the app's router does not go there

    r.tap('take_me');
    await tester.pump(const Duration(milliseconds: 1500));
    expect(r.nav.opened, ['/invoices/new']);
    expect(r.client.ends, isEmpty);

    // Later the user goes elsewhere on their own: the walk ends as left.
    r.nav.go('/reports');
    await tester.pump();
    expect(r.client.ends, ['end w1 left']);
  });

  guideTest('getThere highlights a marked link', (tester, rigs) async {
    final r = await rig(tester, path: '/home', link: true, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    expect(r.client.planCount, 0);
    expect(r.view.target!.key, 'go-new');
    expect(r.view.text, 'Your turn');
    expect(r.view.dimAll, isFalse);

    await tester.tap(find.text('New invoice'));
    await tester.pump();
    await tester.pump();
    expect(r.client.calls.where((c) => c.startsWith('plan')), ['plan w1 /invoices/new']);
    expect(r.client.pages.single.done, ['go-new']);
    expect(r.actions, ['step go-new press user done']);
    expect(r.view.count, 'Step 1 of 2');
    expect(r.client.ends, isEmpty);
  });

  guideTest('plans on arrival and shows step 1 of 2', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await r.runner.start();
    // While the plan is on its way: planning, all dimmed.
    expect(r.view.text, 'Working out the next steps...');
    expect(r.view.dimAll, isTrue);
    await tester.pump();

    final page = r.client.pages.single;
    expect(page.path, '/invoices/new');
    expect(r.keysPlanned, ['name', 'paid', 'save']);
    expect(page.done, isEmpty);
    expect(r.view.count, 'Step 1 of 2');
    expect(r.view.text, 'Type the customer');
    expect(r.view.target!.key, 'name');
    expect(r.view.dimAll, isFalse);
    expect(r.view.free, isFalse);
    expect(r.roles, ['do_it', 'next']);
  });

  guideTest('no Do it for me when the switch is guide', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), sw: GuideSwitch.guide, plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);
    expect(r.roles, ['next']);
  });

  guideTest('user filling the field completes the step and reports it', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    await tester.enterText(find.byType(TextField), 'Ann');
    await tester.pump();
    expect(r.view.count, 'Step 1 of 2'); // still typing
    FocusManager.instance.primaryFocus?.unfocus();
    await tester.pump();

    expect(r.view.count, 'Step 2 of 2');
    expect(r.view.target!.key, 'save');
    expect(r.view.text, 'Press Save');
    expect(r.roles, ['do_it']); // no Next on a press
    expect(r.actions, ['step name fill user done']);
  });

  guideTest('next skips a fill step', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    r.tap('next');
    await tester.pump();
    expect(r.view.count, 'Step 2 of 2');
    expect(r.actions, ['step name fill user skipped']);
    expect(r.f.name.text, isEmpty);
  });

  guideTest('a press re-plans after the press settle', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('save', 'press')])
    ]);
    rigs.add(r);
    await start(tester, r);

    await tester.tap(find.text('Save'));
    await tester.pump();
    expect(r.f.saves, 1);
    expect(r.actions, ['step save press user done']);
    await tester.pump(const Duration(milliseconds: 1499));
    expect(r.client.planCount, 1);
    await tester.pump(const Duration(milliseconds: 1));
    expect(r.client.planCount, 2);
    expect(r.client.pages.last.done, ['save']);
  });

  guideTest('a slow save that navigates while the post-press plan is on its way plans on the new path', (tester, rigs) async {
    final stale = Completer<GuidePlan>();
    final r = await rig(tester, link: true, walk: aWalk(), plans: [
      steps([step('save', 'press')]),
      stale.future,
      steps([step('go-new', 'press', say: 'Back to a new one')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    // The app saves over a slow network, then leaves the screen.
    r.f.onSave = () => Timer(const Duration(seconds: 3), () => r.nav.go('/home'));

    await tester.tap(find.text('Save'));
    await tester.pump(const Duration(milliseconds: 1500));
    expect(r.client.planCount, 2); // the post-press plan is on its way
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pump();
    expect(r.nav.path, '/home');
    expect(r.client.ends, isEmpty);
    expect(r.client.calls.where((c) => c.startsWith('plan')),
        ['plan w1 /invoices/new', 'plan w1 /invoices/new', 'plan w1 /home']);
    expect(r.view.target!.key, 'go-new');

    // The old path's answer comes late: it is dropped, never shown here.
    stale.complete(steps([step('name', 'fill', value: 'Ann')]));
    await tester.pump();
    await tester.pump(const Duration(seconds: 5));
    expect(r.view.target!.key, 'go-new');
    expect(r.client.ends, isEmpty);
    expect(r.client.planCount, 3);
    expect(r.actions, ['step save press user done']);
  });

  guideTest('a post-press plan held by the chat stays the press\'s when it resumes', (tester, rigs) async {
    final stale = Completer<GuidePlan>();
    final r = await rig(tester, link: true, walk: aWalk(), plans: [
      steps([step('save', 'press')]),
      stale.future,
      steps([step('go-new', 'press', say: 'Back to a new one')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    // The app saves over a slow network, then leaves the screen.
    r.f.onSave = () => Timer(const Duration(seconds: 3), () => r.nav.go('/home'));

    await tester.tap(find.text('Save'));
    await tester.pump(const Duration(milliseconds: 1000));
    r.runner.setChatOpen(true); // the user opens the chat before the plan goes out
    await tester.pump(const Duration(milliseconds: 1000));
    expect(r.client.planCount, 1); // held
    r.runner.setChatOpen(false);
    await tester.pump();
    expect(r.client.planCount, 2); // the post-press plan, on its way
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(r.nav.path, '/home');
    expect(r.client.ends, isEmpty);
    expect(r.client.calls.where((c) => c.startsWith('plan')),
        ['plan w1 /invoices/new', 'plan w1 /invoices/new', 'plan w1 /home']);
    expect(r.view.target!.key, 'go-new');
  });

  guideTest('a navigation after the post-press plan answered still ends the walk as left', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('save', 'press')]),
      steps([step('name', 'fill', value: 'Ann', say: 'Type it')]),
    ]);
    rigs.add(r);
    await start(tester, r);

    await tester.tap(find.text('Save'));
    await tester.pump(const Duration(milliseconds: 1500));
    await tester.pump();
    expect(r.client.planCount, 2);
    expect(r.view.target!.key, 'name');

    r.nav.go('/reports');
    await tester.pump();
    expect(r.client.ends, ['end w1 left']);
    expect(r.runner.walk, isNull);
  });

  guideTest('a link step that changes the path plans on the new screen', (tester, rigs) async {
    final r = await rig(tester, link: true, walk: aWalk(), plans: [
      steps([step('all', 'press', say: 'Open the list')]),
      steps([step('go-new', 'press')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    expect(r.view.target!.key, 'all');

    await tester.tap(find.text('All invoices'));
    await tester.pump();
    await tester.pump();
    expect(r.nav.path, '/home');
    expect(r.client.ends, isEmpty);
    expect(r.client.calls.where((c) => c.startsWith('plan')), ['plan w1 /invoices/new', 'plan w1 /home']);
    expect(r.keysPlanned, ['go-new']);
    expect(r.client.pages.last.done, ['all']);
    expect(r.actions, ['step all press user done']);
    expect(r.view.target!.key, 'go-new');
  });

  guideTest('second mismatch on a path ends the walk', (tester, rigs) async {
    final ghost = steps([step('ghost', 'fill', value: 'x')]);
    final r = await rig(tester, walk: aWalk(), plans: [ghost, ghost]);
    rigs.add(r);
    await start(tester, r);

    // It waits for the control, up to 3 s.
    expect(r.view.text, 'Working out the next steps...');
    await tester.pump(const Duration(milliseconds: 2900));
    expect(r.actions, isEmpty);
    expect(r.client.planCount, 1);
    await tester.pump(const Duration(milliseconds: 100));
    await tester.pump();
    expect(r.actions, ['mismatch ghost fill user missing']);
    expect(r.client.planCount, 2); // the first miss asks for a fresh plan
    expect(r.client.ends, isEmpty);

    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(r.client.ends, ['end w1 mismatch']);
    expect(r.actions, ['mismatch ghost fill user missing', 'mismatch ghost fill user missing']);
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNull);
    expect(r.client.planCount, 2);
  });

  guideTest('path change not caused by the walk ends it as left', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps, twoSteps]);
    rigs.add(r);
    await start(tester, r);
    expect(r.view.count, 'Step 1 of 2');

    r.nav.go('/reports');
    await tester.pump();
    expect(r.client.ends, ['end w1 left']);
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNull);

    // Nothing runs afterwards: no plan on the wrong screen, no timer.
    await tester.pump(const Duration(seconds: 5));
    expect(r.client.planCount, 1);
    expect(r.opens, 0);
  });

  guideTest('ignored paths do not end it', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), ignore: ['/support'], plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    r.nav.go('/support');
    await tester.pump();
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNotNull);
    // Waiting there does not run out the mismatch wait.
    await tester.pump(const Duration(seconds: 5));
    expect(r.actions, isEmpty);

    r.nav.go('/invoices/new');
    await tester.pump();
    expect(r.client.ends, isEmpty);
    expect(r.view.count, 'Step 1 of 2');
    expect(r.client.planCount, 1);
  });

  guideTest('a popup route re-plans with its marks', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    final context = tester.element(find.text('Save'));
    showDialog<void>(
      context: context,
      builder: (_) => AlertDialog(
        content: GuideTarget.button(
          key: 'confirm',
          onPressed: () {},
          builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Delete')),
        ),
      ),
    );
    await tester.pump();
    r.nav.bump(); // the topmost route changed; the path did not
    await tester.pump();
    expect(r.client.planCount, 1);
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.client.planCount, 2);
    expect(r.keysPlanned, ['confirm']);
    expect(r.client.pages.last.path, '/invoices/new');

    Navigator.of(tester.element(find.text('Delete'))).pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.client.planCount, 3);
    expect(r.keysPlanned, ['name', 'paid', 'save']);
    expect(r.client.ends, isEmpty);
  });

  guideTest('a popup without marks hides the overlay and keeps the step', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    final nav = Navigator.of(tester.element(find.text('Save')));
    showDialog<void>(context: tester.element(find.text('Save')), builder: (_) => const Text('Menu'));
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    expect(r.runner.view, isNull);
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.client.planCount, 1);

    nav.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.client.planCount, 1); // the same marks as planned: no new plan
    expect(r.view.count, 'Step 1 of 2');
  });

  guideTest('a press that opens a popup without marks holds the walk until it closes', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('save', 'press'), step('name', 'fill', value: 'Ann')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    late NavigatorState popup;
    r.f.onSave = () {
      final context = tester.element(find.text('Save'));
      popup = Navigator.of(context);
      showDialog<void>(context: context, builder: (_) => const Text('Pick a date'));
    };

    await tester.tap(find.text('Save'));
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    expect(r.runner.view, isNull);
    await tester.pump(const Duration(seconds: 5));
    await tester.pump(const Duration(seconds: 5));
    expect(r.actions, ['step save press user done']); // no mismatch
    expect(r.client.planCount, 1); // no plan against the popup
    expect(r.client.ends, isEmpty);

    popup.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.view.count, 'Step 2 of 2');
    expect(r.view.target!.key, 'name');
    expect(r.client.planCount, 1);
  });

  guideTest('a plan answer that arrives under a popup without marks shows when it closes', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('save', 'press')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    final answer = Completer<GuidePlan>();
    r.client.plans.add(answer.future);

    // The press was the plan's last step: a fresh plan goes out after the
    // press settle; the user opens a menu while it is on its way.
    await tester.tap(find.text('Save'));
    await tester.pump(const Duration(milliseconds: 1500));
    expect(r.client.planCount, 2);
    final context = tester.element(find.text('Save'));
    final popup = Navigator.of(context);
    showDialog<void>(context: context, builder: (_) => const Text('Menu'));
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    expect(r.runner.view, isNull);
    answer.complete(steps([step('name', 'fill', value: 'Ann')]));
    await tester.pump(const Duration(seconds: 5));
    await tester.pump(const Duration(seconds: 5));
    expect(r.runner.view, isNull);
    expect(r.actions, ['step save press user done']); // no mismatch against the menu
    expect(r.client.planCount, 2);

    popup.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.view.count, 'Step 1 of 1');
    expect(r.view.target!.key, 'name');
    expect(r.client.planCount, 2);
  });

  guideTest('a need that comes under a popup without marks opens the chat when it closes', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('save', 'press')]),
    ]);
    rigs.add(r);
    await start(tester, r);
    final answer = Completer<GuidePlan>();
    r.client.plans.add(answer.future);

    await tester.tap(find.text('Save'));
    await tester.pump(const Duration(milliseconds: 1500));
    final context = tester.element(find.text('Save'));
    final popup = Navigator.of(context);
    showDialog<void>(context: context, builder: (_) => const Text('Menu'));
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    answer.complete(GuidePlan(result: 'need', need: const ['name']));
    await tester.pump();
    expect(r.runner.view, isNull);
    expect(r.opens, 0); // not over the popup

    popup.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.view.list, ['Customer']);
    expect(r.opens, 1);
  });

  guideTest('chat open hides the view; closing shows it again', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    r.runner.setChatOpen(true);
    expect(r.runner.view, isNull);
    await tester.pump(const Duration(seconds: 5));
    expect(r.actions, isEmpty);

    r.runner.setChatOpen(false);
    await tester.pump();
    expect(r.view.count, 'Step 1 of 2');
    expect(r.view.target!.key, 'name');
    expect(r.client.planCount, 1);
  });

  guideTest('new rev while the chat was open re-plans', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps, twoSteps]);
    rigs.add(r);
    await start(tester, r);

    r.runner.setChatOpen(true);
    r.runner.onWalk(aWalk(rev: 2));
    await tester.pump();
    expect(r.closes, 1); // the page has the walk again
    expect(r.client.planCount, 1);
    expect(r.runner.view, isNull);

    r.runner.setChatOpen(false);
    await tester.pump();
    expect(r.client.planCount, 2);
    expect(r.runner.walk!.rev, 2);
    expect(r.view.count, 'Step 1 of 2');
  });

  guideTest('need shows the labels and opens the chat', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      GuidePlan(result: 'need', need: const ['name', 'paid'])
    ]);
    rigs.add(r);
    await start(tester, r);

    expect(r.view.free, isTrue);
    expect(r.view.count, 'I need a little more from you.');
    expect(r.view.list, ['Customer', 'Paid']);
    expect(r.view.after, 'Tell me in the chat, then I will go on.');
    expect(r.opens, 1);
    expect(r.client.ends, isEmpty);
  });

  guideTest('a paused walk shows its need', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(state: 'paused', need: const ['name']));
    rigs.add(r);
    await start(tester, r);
    expect(r.client.planCount, 0);
    expect(r.view.list, ['Customer']);
    expect(r.view.free, isTrue);
  });

  guideTest('stuck shows the say line with Close', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [GuidePlan(result: 'stuck', say: 'This screen cannot do that.')]);
    rigs.add(r);
    await start(tester, r);

    expect(r.view.free, isTrue);
    expect(r.view.count, 'New invoice');
    expect(r.view.text, 'This screen cannot do that.');
    expect(r.roles, ['close']);
    expect(r.view.buttons.single.text, 'Close');
    expect(r.runner.walk, isNull);
    expect(r.client.ends, isEmpty); // the server ended it

    r.tap('close');
    expect(r.runner.view, isNull);
  });

  guideTest('done tears down without an end', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [GuidePlan(result: 'done')]);
    rigs.add(r);
    await start(tester, r);
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNull);
    expect(r.client.ends, isEmpty);
  });

  guideTest('404 on plan tears down', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [GoLaravelHttpError(404, 'not_found')]);
    rigs.add(r);
    await start(tester, r);
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNull);
    await tester.pump(const Duration(seconds: 5));
    expect(r.client.ends, isEmpty);
    expect(r.client.planCount, 1);
  });

  guideTest('503 on plan tears down; another failure ends it as failed', (tester, rigs) async {
    final a = await rig(tester, walk: aWalk(), plans: [GoLaravelHttpError(503, 'unavailable')]);
    rigs.add(a);
    await start(tester, a);
    expect(a.runner.walk, isNull);
    expect(a.client.ends, isEmpty);

    final b = await rig(tester, walk: aWalk(), plans: [GoLaravelNetworkError('offline')]);
    rigs.add(b);
    await start(tester, b);
    expect(b.runner.walk, isNull);
    expect(b.runner.view, isNull);
    expect(b.client.ends, ['end w1 failed']);
  });

  guideTest('Stop ends the walk as stopped', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [twoSteps]);
    rigs.add(r);
    await start(tester, r);

    r.tap('next');
    r.runner.stop();
    expect(r.runner.view, isNull);
    expect(r.runner.walk, isNull);
    await tester.pump();
    // The step's report goes before the end.
    expect(r.client.calls.skip(2), ['actions w1 1', 'end w1 stopped']);
    await tester.pump(const Duration(seconds: 5));
    expect(r.client.planCount, 1);
  });

  guideTest('actions are sent in batches of at most 50', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([for (var i = 0; i < 60; i++) step('name', 'fill', value: 'v$i')])
    ]);
    rigs.add(r);
    await start(tester, r);

    for (var i = 0; i < 60; i++) {
      r.tap('next');
    }
    await tester.pump();
    expect([for (final b in r.client.batches) b.length], [50, 10]);
    expect(r.client.actionsSent.every((a) => a.kind == 'step' && a.by == 'user' && a.detail == 'skipped'), isTrue);
  });

  guideTest('dispose cancels the timers', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(), plans: [
      steps([step('ghost', 'fill')])
    ]);
    await start(tester, r);
    r.runner.dispose();
    expect(r.runner.walk, isNull); // forgotten, without telling the server
    await tester.pump(const Duration(seconds: 10));
    expect(r.actions, isEmpty);
    expect(r.client.planCount, 1);
    expect(r.client.ends, isEmpty);
  });
}
