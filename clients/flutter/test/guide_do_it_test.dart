// Do-it mode: the walk runner writes and presses through real GuideTarget
// marks, stops at "Press it" before a commit, and gives the walk back to
// the user on a touch. A fake GuideClient and navigator, on the widget
// tester's fake time; the take-over tests run a real SupportGuide.

import 'dart:async';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

import 'support/fake_guide.dart';
import 'support/fake_support_client.dart';

const beat = Duration(milliseconds: 350);

/// The app's state the screen shows.
class App {
  final name = TextEditingController();
  final pw = TextEditingController();
  final note = TextEditingController();
  final code = TextEditingController();
  String? plan;
  int chooses = 0;
  bool paid = false;
  int saves = 0;
  int adds = 0;
  int saveGen = 0; // a new save button (a new identity) when it changes
  VoidCallback? onAdd;
  final rebuild = ValueNotifier<int>(0);
}

Widget invoiceScreen(App a) => ListenableBuilder(
      listenable: a.rebuild,
      builder: (context, _) => StatefulBuilder(
        builder: (context, setState) => SingleChildScrollView(
          child: Column(children: [
            GuideTarget.text(
              key: 'name',
              label: 'Customer',
              controller: a.name,
              child: TextField(controller: a.name),
            ),
            GuideTarget.text(
              key: 'pw',
              label: 'Password',
              controller: a.pw,
              child: TextField(key: const Key('pw-field'), controller: a.pw, obscureText: true),
            ),
            GuideTarget.text(
              key: 'note',
              label: 'Note',
              private: true,
              controller: a.note,
              child: TextField(controller: a.note),
            ),
            GuideTarget.text(
              key: 'code',
              label: 'Code',
              controller: a.code,
              onFill: (_) => false,
              child: TextField(controller: a.code),
            ),
            GuideTarget.choice(
              key: 'plan',
              label: 'Plan',
              choices: const ['Basic', 'Pro'],
              value: a.plan,
              onChoose: (v) => setState(() {
                a.chooses++;
                a.plan = v;
              }),
              child: Text('Plan: ${a.plan ?? '-'}'),
            ),
            GuideTarget.checkbox(
              key: 'paid',
              label: 'Paid',
              value: a.paid,
              onChanged: (v) => setState(() => a.paid = v),
              child: Checkbox(value: a.paid, onChanged: (v) => setState(() => a.paid = v ?? false)),
            ),
            GuideTarget.custom(key: 'sign', label: 'Signature', child: const Text('Sign here')),
            GuideTarget.button(
              key: 'add',
              safe: true,
              onPressed: () {
                a.adds++;
                a.onAdd?.call();
              },
              builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Add line')),
            ),
            KeyedSubtree(
              key: ValueKey(a.saveGen),
              child: GuideTarget.button(
                key: 'save',
                onPressed: () => a.saves++,
                builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Save')),
              ),
            ),
          ]),
        ),
      ),
    );

/// Everything one runner test drives.
class Rig {
  Rig(this.client, this.nav, this.marks, this.chat, this.app);

  final FakeGuideClient client;
  final FakeNav nav;
  final GuideMarks marks;
  final SupportChatController chat;
  final App app;
  late final GuideWalkRunner runner;

  GuideView get view => runner.view!;
  List<String> get roles => [for (final b in view.buttons) b.role];
  void tap(String role) => view.buttons.firstWhere((b) => b.role == role).run();
  List<String> get actions =>
      [for (final a in client.actionsSent) '${a.kind} ${a.control} ${a.verb} ${a.by} ${a.detail}'];
  List<String> get modes => [for (final c in client.calls) if (c.startsWith('mode ')) c];
}

Future<Rig> rig(
  WidgetTester tester, {
  SupportWalk? walk,
  GuideSwitch sw = GuideSwitch.all,
  List<Object> plans = const [],
}) async {
  final client = FakeGuideClient()
    ..state = GuideState(sw: sw, walk: walk, labels: const {}, lang: 'en')
    ..plans.addAll(plans);
  final nav = FakeNav('/invoices/new');
  final marks = GuideMarks()..navigator = nav;
  final chat = SupportChatController(client: FakeSupportClient());
  final r = Rig(client, nav, marks, chat, App());
  r.runner = GuideWalkRunner(client: client, marks: marks, navigator: nav, chat: chat);
  await tester.pumpWidget(GuideMarksScope(
    marks: marks,
    child: MaterialApp(home: Scaffold(body: invoiceScreen(r.app))),
  ));
  return r;
}

/// A runner test: the runner is disposed after [body], so no timer is left.
void doTest(String name, Future<void> Function(WidgetTester tester, List<Rig> rigs) body) {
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

/// Starts [r]'s runner and, unless [walk] is null, hands it a walk from the
/// chat (a do walk by default).
Future<void> begin(WidgetTester tester, Rig r, {SupportWalk? walk, bool chat = true}) async {
  await r.runner.start();
  await tester.pump();
  if (chat) {
    r.runner.onWalk(walk ?? aWalk(mode: 'do'));
    await tester.pump();
  }
}

final fillAll = steps([
  step('name', 'fill', value: 'Ann', say: 'Type the customer'),
  step('plan', 'choose', value: 'Pro'),
  step('paid', 'check'),
  step('save', 'press', say: 'Save it'),
]);

final nameThenSave = steps([
  step('name', 'fill', value: 'Ann', say: 'Type the customer'),
  step('save', 'press'),
]);

/// SupportGuide over a MaterialApp, for the touch and key take-overs.
class Harness {
  final client = FakeGuideClient();
  late final chat = SupportChatController(client: FakeSupportClient());
  final observer = GuideRouteObserver(initialPath: '/');
  final app = App();

  Widget build() => MaterialApp(
        navigatorObservers: [observer],
        builder: (context, child) => SupportGuide(client: client, chat: chat, navigator: observer, child: child!),
        routes: {'/': (_) => Scaffold(body: invoiceScreen(app))},
      );

  List<String> get modes => [for (final c in client.calls) if (c.startsWith('mode ')) c];
}

/// An adopted do walk (it runs as guide) switched to do by "Do it for me":
/// the name step's do-it beat is pending when this returns.
Future<Harness> doingInSupportGuide(WidgetTester tester) async {
  final h = Harness();
  h.client.state = GuideState(sw: GuideSwitch.all, walk: aWalk(path: '/', mode: 'do'), labels: const {}, lang: 'en');
  h.client.plans.add(nameThenSave);
  await tester.pumpWidget(h.build());
  await tester.pump();
  await tester.pump();
  expect(find.byKey(const Key('guide-do_it')), findsOneWidget);
  await tester.tap(find.byKey(const Key('guide-do_it'))); // on the bubble: not a take-over
  await tester.pump();
  expect(h.modes, ['mode w1 do']);
  expect(find.byKey(const Key('guide-do_it')), findsNothing); // do-it is acting
  return h;
}

void main() {
  doTest('do-it fills, chooses and ticks, then stops at Press it', (tester, rigs) async {
    final r = await rig(tester, plans: [fillAll]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.runner.mode, 'do');

    // Each step shows for a beat, with no buttons, before it is done.
    expect(r.view.target!.key, 'name');
    expect(r.view.count, 'Step 1 of 4');
    expect(r.view.text, 'Type the customer');
    expect(r.roles, isEmpty);
    expect(r.app.name.text, '');
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
    expect(r.view.target!.key, 'plan');
    await tester.pump(beat);
    expect(r.app.plan, 'Pro');
    await tester.pump(beat);
    expect(r.app.paid, isTrue);

    expect(r.view.target!.key, 'save');
    expect(r.view.count, 'About to press: Save');
    expect(r.view.list, ['Customer: Ann', 'Plan: Pro', 'Paid: ✓']);
    expect(r.roles, ['press_it', 'myself']);
    expect(r.app.saves, 0);
    expect(r.actions, ['step name fill ai done', 'step plan choose ai done', 'step paid check ai done']);
  });

  doTest('Press it presses and reports press by ai', (tester, rigs) async {
    final r = await rig(tester, plans: [fillAll]);
    rigs.add(r);
    await begin(tester, r);
    await tester.pump(beat);
    await tester.pump(beat);
    await tester.pump(beat);
    expect(r.roles, ['press_it', 'myself']);

    r.tap('press_it');
    await tester.pump();
    expect(r.app.saves, 1);
    expect(r.actions.last, 'press save press ai done');
    // Pressing it again does nothing: the step is over.
    r.tap('press_it');
    await tester.pump();
    expect(r.app.saves, 1);
    await tester.pump(const Duration(milliseconds: 1500));
    expect(r.client.planCount, 2); // the plan's last step: a fresh plan
  });

  doTest('no press without the Press it tap', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('save', 'press')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.view.count, 'About to press: Save');
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(r.app.saves, 0);
    expect(r.view.count, 'About to press: Save');
    expect(r.actions, isEmpty);
  });

  doTest('do-it stops at Press it inside a dialog', (tester, rigs) async {
    var deletes = 0;
    final r = await rig(tester, plans: [
      steps([step('add', 'press')]),
      steps([step('confirm', 'press')]),
    ]);
    rigs.add(r);
    final context = tester.element(find.text('Save'));
    r.app.onAdd = () => showDialog<void>(
          context: context,
          builder: (_) => AlertDialog(
            content: GuideTarget.button(
              key: 'confirm',
              onPressed: () => deletes++,
              builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Delete')),
            ),
          ),
        );
    await begin(tester, r);
    await tester.pump(beat); // do-it presses the safe button: the dialog opens
    expect(r.app.adds, 1);
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.client.planCount, 2);
    expect([for (final c in r.client.pages.last.controls) '${c.key} ${c.commit}'], ['confirm true']);

    expect(r.view.count, 'About to press: Delete');
    expect(r.roles, ['press_it', 'myself']);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(deletes, 0);

    r.tap('press_it');
    await tester.pump();
    expect(deletes, 1);
    expect(r.actions, ['step add press ai done', 'press confirm press ai done']);
  });

  doTest('press-it list skips private', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([
        step('name', 'fill', value: 'Ann'),
        step('pw', 'fill', value: 'secret'),
        step('save', 'press'),
      ]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    final pw = r.client.pages.first.controls.firstWhere((c) => c.key == 'pw');
    expect(pw.private, isTrue); // obscured, though not marked private

    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
    // The obscured field is the user's: handed over at once, never written.
    expect(r.view.target!.key, 'pw');
    expect(r.roles, ['next']);
    await tester.pump(const Duration(seconds: 2));
    expect(r.app.pw.text, '');
    await tester.enterText(find.byKey(const Key('pw-field')), 'hunter2');
    await tester.pump();
    r.tap('next');
    await tester.pump();

    expect(r.view.count, 'About to press: Save');
    expect(r.view.list, ['Customer: Ann']);
    expect(r.view.list.join(), isNot(contains('hunter2')));
    expect(r.view.list.join(), isNot(contains('secret')));
    expect(r.actions, ['step name fill ai done', 'step pw fill user skipped']);
  });

  doTest('a safe button is pressed by do-it', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('add', 'press'), step('name', 'fill', value: 'Ann')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.view.target!.key, 'add');
    expect(r.roles, isEmpty);
    await tester.pump(beat);
    expect(r.app.adds, 1);
    expect(r.actions, ['step add press ai done']);
    await tester.pump(const Duration(milliseconds: 300)); // the step settle
    expect(r.view.target!.key, 'name');
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
    expect(r.app.adds, 1);
  });

  testWidgets('a touch takes over and the step becomes guide', (tester) async {
    final h = await doingInSupportGuide(tester);
    await tester.pump(const Duration(milliseconds: 100));

    await tester.tapAt(const Offset(780, 580)); // the dimmed screen, not the bubble
    await tester.pump();
    expect(h.modes, ['mode w1 do', 'mode w1 guide']);
    // The same step, now the user's: "Do it for me" and Next show again.
    expect(find.byKey(const Key('guide-do_it')), findsOneWidget);
    expect(find.byKey(const Key('guide-next')), findsOneWidget);
    expect(find.text('Step 1 of 2'), findsOneWidget);
    await tester.pump(const Duration(seconds: 2));
    expect(h.app.name.text, '');
    expect(h.client.actionsSent, isEmpty);
  });

  testWidgets('a key press takes over', (tester) async {
    final h = await doingInSupportGuide(tester);
    await tester.sendKeyEvent(LogicalKeyboardKey.keyA);
    await tester.pump();
    expect(h.modes, ['mode w1 do', 'mode w1 guide']);
    await tester.pump(const Duration(seconds: 2));
    expect(h.app.name.text, '');
    expect(find.byKey(const Key('guide-do_it')), findsOneWidget);
  });

  doTest('myself takes over', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('save', 'press')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.roles, ['press_it', 'myself']);

    r.tap('myself');
    await tester.pump();
    expect(r.runner.mode, 'guide');
    expect(r.runner.local, 'guide');
    expect(r.modes, ['mode w1 guide']);
    expect(r.view.target!.key, 'save');
    expect(r.view.count, 'Step 1 of 1');
    expect(r.roles, ['do_it']);
    expect(r.app.saves, 0);

    await tester.tap(find.text('Save'));
    await tester.pump();
    expect(r.app.saves, 1);
    expect(r.actions, ['step save press user done']);
  });

  doTest('refused value hands the step to the user and reports refused', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('code', 'fill', value: '123', say: 'Type the code'), step('save', 'press')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    await tester.pump(beat);
    expect(r.actions, ['step code fill ai refused']);
    expect(r.view.target!.key, 'code');
    expect(r.view.text, 'Type the code');
    expect(r.roles, ['next']);
    expect(r.app.code.text, '');

    // A touch while the step is the user's own does not switch to guide.
    r.runner.userInput();
    await tester.pump();
    expect(r.runner.mode, 'do');

    r.tap('next');
    await tester.pump();
    expect(r.actions, ['step code fill ai refused', 'step code fill user skipped']);
    expect(r.view.count, 'About to press: Save');
    expect(r.view.list, isEmpty); // nothing was filled
  });

  doTest('private and custom steps are handed over with no value', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('note', 'fill', value: 'x'), step('sign', 'fill', value: 'y')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.view.target!.key, 'note');
    expect(r.roles, ['next']);
    await tester.pump(const Duration(seconds: 2));
    expect(r.app.note.text, '');
    expect(r.actions, isEmpty);

    r.tap('next');
    await tester.pump();
    expect(r.view.target!.key, 'sign');
    expect(r.roles, ['next']);
    await tester.pump(const Duration(seconds: 2));
    r.tap('next');
    await tester.pump();
    expect(r.actions, ['step note fill user skipped', 'step sign fill user skipped']);
  });

  doTest('do it for me switches to do and re-uses the plan', (tester, rigs) async {
    final r = await rig(tester, plans: [nameThenSave]);
    rigs.add(r);
    await begin(tester, r, walk: aWalk());
    expect(r.runner.mode, 'guide');
    expect(r.roles, ['do_it', 'next']);

    r.tap('do_it');
    await tester.pump();
    expect(r.modes, ['mode w1 do']);
    expect(r.runner.mode, 'do');
    expect(r.client.planCount, 1);
    expect(r.roles, isEmpty);
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
    expect(r.view.count, 'About to press: Save');
  });

  doTest('do it for me with a missing value plans again', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('name', 'fill'), step('save', 'press')]),
      nameThenSave,
    ]);
    rigs.add(r);
    await begin(tester, r, walk: aWalk());
    r.tap('do_it');
    await tester.pump();
    expect(r.runner.mode, 'do');
    expect(r.client.planCount, 2);
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
  });

  doTest('422 on do it for me falls back to guide', (tester, rigs) async {
    final r = await rig(tester, plans: [nameThenSave]);
    rigs.add(r);
    r.client.modes.add(GoLaravelHttpError(422, 'guide_only'));
    await begin(tester, r, walk: aWalk());
    r.tap('do_it');
    await tester.pump();
    expect(r.runner.mode, 'guide');
    expect(r.client.planCount, 1);
    expect(r.view.target!.key, 'name');
    expect(r.roles, ['next']); // the switch is guide now: no "Do it for me"
    await tester.pump(const Duration(seconds: 2));
    expect(r.app.name.text, '');
  });

  doTest('a touch while do it for me is on its way keeps guide', (tester, rigs) async {
    final r = await rig(tester, plans: [nameThenSave]);
    rigs.add(r);
    final answer = Completer<SupportWalk>();
    r.client.modes.add(answer.future);
    await begin(tester, r, walk: aWalk());
    r.tap('do_it');
    await tester.pump();
    r.runner.userInput(); // the user went on by hand
    answer.complete(aWalk(mode: 'do'));
    await tester.pump();
    expect(r.runner.mode, 'guide');
    expect(r.runner.local, 'guide');
    expect(r.modes, ['mode w1 do', 'mode w1 guide']);
    await tester.pump(const Duration(seconds: 2));
    expect(r.app.name.text, '');
  });

  doTest('adopted do walk runs as guide until do it for me', (tester, rigs) async {
    final r = await rig(tester, walk: aWalk(mode: 'do'), plans: [nameThenSave]);
    rigs.add(r);
    await begin(tester, r, chat: false);
    expect(r.runner.mode, 'guide');
    expect(r.runner.local, 'guide');
    expect(r.roles, ['do_it', 'next']);
    await tester.pump(const Duration(seconds: 2));
    expect(r.app.name.text, '');
    expect(r.actions, isEmpty);

    r.tap('do_it');
    await tester.pump();
    expect(r.runner.mode, 'do');
    expect(r.runner.local, '');
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
  });

  doTest('no action while in the background', (tester, rigs) async {
    final r = await rig(tester, plans: [nameThenSave]);
    rigs.add(r);
    await begin(tester, r);
    r.runner.setForeground(false);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(r.app.name.text, '');
    expect(r.actions, isEmpty);

    // Back in front: the step re-checks its control, waits a beat, acts.
    r.runner.setForeground(true);
    await tester.pump();
    expect(r.app.name.text, '');
    await tester.pump(beat);
    expect(r.app.name.text, 'Ann');
    expect(r.actions, ['step name fill ai done']);

    // "Press it" does nothing while the app is in the background.
    expect(r.roles, ['press_it', 'myself']);
    r.runner.setForeground(false);
    r.tap('press_it');
    await tester.pump();
    expect(r.app.saves, 0);
    r.runner.setForeground(true);
    await tester.pump();
    r.tap('press_it');
    await tester.pump();
    expect(r.app.saves, 1);
  });

  doTest('a do-it press that opens a popup without marks is done once', (tester, rigs) async {
    late NavigatorState popup;
    final r = await rig(tester, plans: [
      steps([step('add', 'press'), step('plan', 'choose', value: 'Pro')]),
    ]);
    rigs.add(r);
    final context = tester.element(find.text('Save'));
    r.app.onAdd = () {
      popup = Navigator.of(context);
      showDialog<void>(context: context, builder: (_) => const Text('Pick a date'));
    };
    await begin(tester, r);
    await tester.pump(beat);
    expect(r.app.adds, 1);
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    expect(r.runner.view, isNull);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(r.app.chooses, 0); // nothing done against the popup

    popup.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(r.view.target!.key, 'plan');
    await tester.pump(beat);
    expect(r.app.chooses, 1);
    expect(r.app.adds, 1);
    expect(r.actions, ['step add press ai done', 'step plan choose ai done']);
  });

  doTest('a do-it beat under a popup without marks waits and acts once', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('plan', 'choose', value: 'Pro'), step('save', 'press')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.view.target!.key, 'plan');
    await tester.pump(const Duration(milliseconds: 100));

    final context = tester.element(find.text('Save'));
    final popup = Navigator.of(context);
    showDialog<void>(context: context, builder: (_) => const Text('Menu'));
    await tester.pump();
    r.nav.bump();
    await tester.pump();
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(seconds: 1));
    }
    expect(r.app.chooses, 0);
    expect(r.client.planCount, 1);

    popup.pop();
    await tester.pumpAndSettle();
    r.nav.bump();
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pump(beat);
    expect(r.app.chooses, 1);
    expect(r.view.count, 'About to press: Save');
    await tester.pump(const Duration(seconds: 5));
    expect(r.app.chooses, 1);
    expect(r.actions, ['step plan choose ai done']);
  });

  doTest('Press it re-checks: a control that changed is not pressed', (tester, rigs) async {
    final r = await rig(tester, plans: [
      steps([step('save', 'press')]),
    ]);
    rigs.add(r);
    await begin(tester, r);
    expect(r.roles, ['press_it', 'myself']);

    r.app.saveGen++;
    r.app.rebuild.value++; // another save button, not the one planned
    await tester.pump();
    r.tap('press_it');
    await tester.pump();
    expect(r.app.saves, 0);
    await tester.pump(const Duration(seconds: 3));
    expect(r.actions, ['mismatch save press user changed']);
    expect(r.app.saves, 0);
  });
}
