// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

/// Puts [screen] in an app under a [GuideMarksScope] for [marks].
Widget app(GuideMarks marks, Widget screen) => GuideMarksScope(
      marks: marks,
      child: MaterialApp(home: Scaffold(body: ListView(children: [screen]))),
    );

List<Map<String, Object?>> controls(GuideMarks marks) =>
    [for (final c in marks.page('/x', const []).controls) c.toJson()];

List<String> keys(GuideMarks marks) => [for (final m in marks.current()) m.key];

GuideStep step(String control, String verb, [String value = '']) => GuideStep(control: control, verb: verb, value: value);

void main() {
  testWidgets('marks report key, kind, label, choices, commit', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        GuideTarget.text(
          key: 'name',
          controller: TextEditingController(text: 'typed by the user'),
          child: const TextField(decoration: InputDecoration(labelText: 'Customer\nname')),
        ),
        GuideTarget.text(
          key: 'notes',
          kind: 'textarea',
          label: 'Notes',
          controller: TextEditingController(),
          child: const TextField(maxLines: 3),
        ),
        GuideTarget.choice(
          key: 'plan',
          kind: 'radio',
          label: 'Plan',
          choices: const ['Basic', 'Pro'],
          value: 'Basic',
          onChoose: (_) {},
          child: const SizedBox(height: 20, width: 20),
        ),
        GuideTarget.checkbox(
          key: 'paid',
          value: false,
          onChanged: (_) {},
          child: Semantics(label: 'Paid already', child: const SizedBox(height: 20, width: 20)),
        ),
        GuideTarget.button(
          key: 'save',
          onPressed: () {},
          builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('Save')),
        ),
        GuideTarget.link(
          key: 'list',
          path: '/invoices',
          builder: (_, onTap) => TextButton(onPressed: onTap, child: const Text('All invoices')),
        ),
        GuideTarget.custom(key: 'sig', label: 'Signature', child: const SizedBox(height: 20, width: 20)),
      ]),
    ));

    expect(controls(marks), [
      {'key': 'name', 'label': 'Customer name', 'kind': 'text'},
      {'key': 'notes', 'label': 'Notes', 'kind': 'textarea'},
      {'key': 'plan', 'label': 'Plan', 'kind': 'radio', 'choices': ['Basic', 'Pro']},
      {'key': 'paid', 'label': 'Paid already', 'kind': 'checkbox'},
      {'key': 'save', 'label': 'Save', 'kind': 'button', 'commit': true},
      {'key': 'list', 'label': 'All invoices', 'kind': 'link'},
      {'key': 'sig', 'label': 'Signature', 'kind': 'custom'},
    ]);
    expect(marks.find('sig')!.custom, isTrue);
    expect(marks.find('save')!.rect(), isNotNull);
    expect(marks.find('nope'), isNull);
    final page = marks.page('/invoices/new', const ['name']).toJson();
    expect(page['path'], '/invoices/new');
    expect(page['done'], ['name']);
  });

  testWidgets('labels are cut to 80 with control characters as spaces', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(
      marks,
      GuideTarget.custom(key: 'c', label: 'a\u0007b${'x' * 100}', child: const SizedBox(height: 20, width: 20)),
    ));
    final label = marks.find('c')!.label;
    expect(label, startsWith('a bx'));
    expect(label.length, 80);
  });

  testWidgets('bad and repeated keys are skipped', (tester) async {
    final marks = GuideMarks();
    Widget c(String key, String label) => GuideTarget.custom(key: key, label: label, child: const SizedBox(height: 20, width: 20));
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        c('bad key', 'space'),
        c('', 'empty'),
        c('k' * 65, 'long'),
        c('a', 'first'),
        c('a', 'second'),
        c('b.c:d-e_9', 'ok'),
      ]),
    ));
    final printed = <String?>[];
    final print = debugPrint;
    debugPrint = (m, {wrapWidth}) => printed.add(m);
    try {
      expect(keys(marks), ['a', 'b.c:d-e_9']);
      expect(marks.find('a')!.label, 'first');
    } finally {
      debugPrint = print;
    }
    expect(printed, [
      'guide: skipped a GuideTarget whose key is not 1 to 64 of A-Z a-z 0-9 _ . : -',
      'guide: skipped a second GuideTarget with the key a',
    ]); // once each
  });

  testWidgets('at most 150 controls are reported, the first ones', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        for (var i = 0; i < 160; i++) GuideTarget.custom(key: 'c$i', label: 'C', child: const SizedBox(height: 2, width: 2)),
      ]),
    ));
    final k = keys(marks);
    expect(k.length, 150);
    expect(k.first, 'c0');
    expect(k.last, 'c149');
  });

  testWidgets('button is a commit unless safe; link only with commit', (tester) async {
    final marks = GuideMarks();
    Widget b(BuildContext _, VoidCallback? on) => TextButton(onPressed: on, child: const Text('B'));
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        GuideTarget.button(key: 'save', onPressed: () {}, builder: b),
        GuideTarget.button(key: 'more', onPressed: () {}, safe: true, builder: b),
        GuideTarget.link(key: 'go', path: '/a', builder: b),
        GuideTarget.link(key: 'pay', path: '/pay', commit: true, builder: b),
      ]),
    ));
    expect({for (final m in marks.current()) m.key: m.commit}, {'save': true, 'more': false, 'go': false, 'pay': true});
  });

  testWidgets('obscured field is private', (tester) async {
    final marks = GuideMarks();
    final ctrl = TextEditingController();
    await tester.pumpWidget(app(
      marks,
      GuideTarget.text(
        key: 'pw',
        controller: ctrl,
        child: TextField(controller: ctrl, obscureText: true, decoration: const InputDecoration(labelText: 'Password')),
      ),
    ));
    final m = marks.find('pw')!;
    expect(m.private, isTrue);
    expect(controls(marks).single, {'key': 'pw', 'label': 'Password', 'kind': 'text', 'private': true});
    expect(await m.write(step('pw', 'fill', 'secret')), 'user');
    expect(ctrl.text, '');
  });

  testWidgets('private choice sends no choices', (tester) async {
    final marks = GuideMarks();
    var chosen = '';
    await tester.pumpWidget(app(
      marks,
      GuideTarget.choice(
        key: 'card',
        label: 'Card',
        private: true,
        choices: const ['Visa 4242', 'Amex 0005'],
        value: null,
        onChoose: (l) => chosen = l,
        child: const SizedBox(height: 20, width: 20),
      ),
    ));
    expect(controls(marks).single, {'key': 'card', 'label': 'Card', 'kind': 'select', 'private': true});
    expect(await marks.find('card')!.write(step('card', 'choose', 'Visa 4242')), 'user');
    expect(chosen, '');
  });

  testWidgets('more than 50 choices sends none', (tester) async {
    final marks = GuideMarks();
    GuideTarget sel(String key, int n) => GuideTarget.choice(
          key: key,
          label: key,
          choices: [for (var i = 0; i < n; i++) 'o$i'],
          value: null,
          onChoose: (_) {},
          child: const SizedBox(height: 20, width: 20),
        );
    await tester.pumpWidget(app(marks, Column(children: [sel('fifty', 50), sel('many', 51)])));
    expect(marks.find('fifty')!.choices.length, 50);
    expect(marks.find('many')!.choices, isEmpty);
    expect(controls(marks)[1].containsKey('choices'), isFalse);
  });

  testWidgets('only the topmost route\'s marks count', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(
      marks,
      Builder(
        builder: (context) => GuideTarget.button(
          key: 'open',
          safe: true,
          onPressed: () => showDialog<void>(
            context: context,
            builder: (_) => Dialog(
              child: GuideTarget.button(
                key: 'confirm',
                onPressed: () {},
                builder: (_, on) => TextButton(onPressed: on, child: const Text('Confirm')),
              ),
            ),
          ),
          builder: (_, on) => TextButton(onPressed: on, child: const Text('Open')),
        ),
      ),
    ));
    expect(keys(marks), ['open']);
    await tester.tap(find.text('Open'));
    await tester.pumpAndSettle();
    expect(keys(marks), ['confirm']);
    expect(marks.find('open'), isNull);
  });

  testWidgets('hidden or disabled targets are not reported', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        GuideTarget.custom(key: 'zero', label: 'Z', child: const SizedBox.shrink()),
        Offstage(child: GuideTarget.custom(key: 'off', label: 'O', child: const SizedBox(height: 20, width: 20))),
        GuideTarget.button(
          key: 'disabled',
          onPressed: null,
          builder: (_, on) => TextButton(onPressed: on, child: const Text('D')),
        ),
        GuideTarget.custom(key: 'shown', label: 'S', child: const SizedBox(height: 20, width: 20)),
      ]),
    ));
    expect(keys(marks), ['shown']);
  });

  testWidgets('status reads the first GuideStatus, cut to 300', (tester) async {
    final marks = GuideMarks();
    await tester.pumpWidget(app(marks, const SizedBox(height: 10)));
    expect(marks.status(), '');
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        GuideStatus(child: Text('Saved\n${'s' * 400}')),
        const GuideStatus(child: Text('second')),
      ]),
    ));
    final s = marks.status();
    expect(s, startsWith('Saved s'));
    expect(s.length, 300);
    expect(marks.page('/x', const []).status, s);
  });

  testWidgets('user press fires userDone; programmatic press does not', (tester) async {
    final marks = GuideMarks();
    var presses = 0;
    await tester.pumpWidget(app(
      marks,
      GuideTarget.button(
        key: 'more',
        safe: true,
        onPressed: () => presses++,
        builder: (_, on) => TextButton(onPressed: on, child: const Text('More')),
      ),
    ));
    final m = marks.find('more')!;
    var done = 0;
    m.userDone.listen((_) => done++);
    expect(m.press(), isTrue);
    await tester.pump();
    expect(presses, 1);
    expect(done, 0);
    await tester.tap(find.text('More'));
    await tester.pump();
    expect(presses, 2);
    expect(done, 1);
  });

  testWidgets('link opens its path through the navigator', (tester) async {
    final marks = GuideMarks()..navigator = _Nav();
    await tester.pumpWidget(app(
      marks,
      GuideTarget.link(
        key: 'go',
        path: '/invoices',
        builder: (_, on) => TextButton(onPressed: on, child: const Text('Go')),
      ),
    ));
    final m = marks.find('go')!;
    var done = 0;
    m.userDone.listen((_) => done++);
    expect(m.press(), isTrue);
    await tester.tap(find.text('Go'));
    await tester.pump();
    expect((marks.navigator! as _Nav).opened, ['/invoices', '/invoices']);
    expect(done, 1);
  });

  testWidgets('onFill false is refused', (tester) async {
    final marks = GuideMarks();
    final ctrl = TextEditingController();
    final seen = <String>[];
    await tester.pumpWidget(app(
      marks,
      GuideTarget.text(
        key: 'qty',
        kind: 'number',
        label: 'Quantity',
        controller: ctrl,
        onFill: (v) {
          seen.add(v);
          return v == '3';
        },
        child: TextField(controller: ctrl),
      ),
    ));
    final m = marks.find('qty')!;
    expect(await m.write(step('qty', 'fill', 'three')), 'refused');
    expect(await m.write(step('qty', 'fill', '3')), '');
    expect(seen, ['three', '3']);
    expect(ctrl.text, '');
  });

  testWidgets('onFill writing the controller itself is not taken for the user', (tester) async {
    final marks = GuideMarks();
    final ctrl = TextEditingController();
    await tester.pumpWidget(app(
      marks,
      GuideTarget.text(
        key: 'qty',
        label: 'Quantity',
        controller: ctrl,
        onFill: (v) {
          ctrl.text = v;
          return true;
        },
        child: TextField(controller: ctrl),
      ),
    ));
    final m = marks.find('qty')!;
    var done = 0;
    m.userDone.listen((_) => done++);

    expect(await m.write(step('qty', 'fill', '3')), '');
    expect(ctrl.text, '3');
    // Focus comes and goes without the user typing: no userDone.
    await tester.tap(find.byType(TextField));
    await tester.pump();
    FocusManager.instance.primaryFocus!.unfocus();
    await tester.pump();
    expect(done, 0);
  });

  testWidgets('write fills, chooses and ticks without userDone', (tester) async {
    final marks = GuideMarks();
    final ctrl = TextEditingController();
    String? plan;
    var paid = false;
    await tester.pumpWidget(app(
      marks,
      StatefulBuilder(
        builder: (context, setState) => Column(children: [
          GuideTarget.text(key: 'name', label: 'Name', controller: ctrl, child: TextField(controller: ctrl)),
          GuideTarget.choice(
            key: 'plan',
            label: 'Plan',
            choices: const ['Basic', 'Pro', 'Pro'],
            value: plan,
            onChoose: (l) => setState(() => plan = l),
            child: const SizedBox(height: 20, width: 20),
          ),
          GuideTarget.checkbox(
            key: 'paid',
            label: 'Paid',
            value: paid,
            onChanged: (v) => setState(() => paid = v),
            child: const SizedBox(height: 20, width: 20),
          ),
          GuideTarget.custom(key: 'sig', label: 'Sig', child: const SizedBox(height: 20, width: 20)),
        ]),
      ),
    ));
    var done = 0;
    for (final m in marks.current()) {
      m.userDone.listen((_) => done++);
    }

    expect(await marks.find('name')!.write(step('name', 'fill', 'Acme')), '');
    expect(ctrl.text, 'Acme');
    expect(ctrl.selection, const TextSelection.collapsed(offset: 4));

    expect(await marks.find('plan')!.write(step('plan', 'choose', 'Pro')), 'user'); // two "Pro"s
    expect(await marks.find('plan')!.write(step('plan', 'choose', 'Gold')), 'user');
    expect(await marks.find('plan')!.write(step('plan', 'choose', 'Basic')), '');
    await tester.pump();
    expect(plan, 'Basic');

    expect(await marks.find('paid')!.write(step('paid', 'check')), '');
    await tester.pump();
    expect(paid, isTrue);
    expect(await marks.find('paid')!.write(step('paid', 'uncheck')), '');
    await tester.pump();
    expect(paid, isFalse);

    expect(await marks.find('sig')!.write(step('sig', 'fill', 'x')), 'user');
    expect(done, 0);
  });

  testWidgets('user changes fire userDone: a choice changed, a field left after typing', (tester) async {
    final marks = GuideMarks();
    final ctrl = TextEditingController();
    String? plan;
    await tester.pumpWidget(app(
      marks,
      StatefulBuilder(
        builder: (context, setState) => Column(children: [
          GuideTarget.text(key: 'name', label: 'Name', controller: ctrl, child: TextField(controller: ctrl)),
          GuideTarget.choice(
            key: 'plan',
            label: 'Plan',
            choices: const ['Basic', 'Pro'],
            value: plan,
            onChoose: (_) {},
            child: TextButton(onPressed: () => setState(() => plan = 'Pro'), child: const Text('Pick Pro')),
          ),
        ]),
      ),
    ));
    final events = <String>[];
    marks.find('name')!.userDone.listen((_) => events.add('name'));
    marks.find('plan')!.userDone.listen((_) => events.add('plan'));

    await tester.tap(find.byType(TextField));
    await tester.pump();
    FocusManager.instance.primaryFocus!.unfocus();
    await tester.pump();
    expect(events, isEmpty); // focus left without a change

    await tester.enterText(find.byType(TextField), 'Acme');
    await tester.pump();
    expect(events, isEmpty); // still typing
    FocusManager.instance.primaryFocus!.unfocus();
    await tester.pump();
    expect(events, ['name']);

    await tester.tap(find.text('Pick Pro'));
    await tester.pump();
    expect(events, ['name', 'plan']);
  });

  testWidgets('a choice never takes its shown value as its label', (tester) async {
    final marks = GuideMarks();
    Widget dropdown(String shown) => DropdownButton<String>(
          value: shown,
          onChanged: (_) {},
          items: [DropdownMenuItem(value: shown, child: Text(shown))],
        );
    await tester.pumpWidget(app(
      marks,
      Column(children: [
        GuideTarget.choice(
          key: 'card',
          private: true,
          choices: const ['Visa 4242'],
          value: 'Visa 4242',
          onChoose: (_) {},
          child: dropdown('Visa 4242'),
        ),
        GuideTarget.choice(
          key: 'country',
          choices: const ['Norway'],
          value: 'Norway',
          onChoose: (_) {},
          child: dropdown('Norway'),
        ),
        GuideTarget.choice(
          key: 'plan',
          choices: const ['Pro'],
          value: 'Pro',
          onChoose: (_) {},
          child: Semantics(label: 'Plan', child: const Text('Pro')),
        ),
        GuideTarget.checkbox(
          key: 'paid',
          value: true,
          onChanged: (_) {},
          child: const Text('Paid by Visa 4242'),
        ),
        GuideTarget.custom(key: 'sig', child: const Text('J. Smith')),
      ]),
    ));
    expect({for (final c in controls(marks)) c['key']: c['label']}, {
      'card': '',
      'country': '',
      'plan': 'Plan',
      'paid': '',
      'sig': '',
    });
  });

  testWidgets('marks disposed with their scope do not notify', (tester) async {
    late GuideMarks marks;
    var notified = 0;
    await tester.pumpWidget(_Owner(
      onMarks: (m) => marks = m..addListener(() => notified++),
      child: MaterialApp(
        home: GuideTarget.custom(key: 'a', label: 'A', child: const SizedBox(height: 20, width: 20)),
      ),
    ));
    expect(marks.current(), hasLength(1));
    final before = notified;
    // One frame: the target detaches (scheduling a notice), then the owner
    // disposes the marks; the notice must not reach a disposed notifier.
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
    expect(tester.takeException(), isNull);
    expect(notified, before);
  });

  testWidgets('marks register and unregister, and notify', (tester) async {
    final marks = GuideMarks();
    var notified = 0;
    marks.addListener(() => notified++);
    await tester.pumpWidget(app(marks, GuideTarget.custom(key: 'a', label: 'A', child: const SizedBox(height: 20, width: 20))));
    expect(keys(marks), ['a']);
    expect(notified, greaterThan(0));
    final before = notified;
    await tester.pumpWidget(app(marks, const SizedBox(height: 20)));
    expect(keys(marks), isEmpty);
    expect(notified, greaterThan(before));
  });
}

class _Nav implements GuideNavigator {
  final opened = <String>[];
  final _changes = ChangeNotifier();

  @override
  String get path => opened.isEmpty ? '/' : opened.last;

  @override
  Listenable get changes => _changes;

  @override
  Future<void> open(String path) async => opened.add(path);
}

/// Owns a [GuideMarks] the way SupportGuide will: made in initState,
/// disposed in dispose.
class _Owner extends StatefulWidget {
  const _Owner({required this.onMarks, required this.child});

  final void Function(GuideMarks) onMarks;
  final Widget child;

  @override
  State<_Owner> createState() => _OwnerState();
}

class _OwnerState extends State<_Owner> {
  final marks = GuideMarks();

  @override
  void initState() {
    super.initState();
    widget.onMarks(marks);
  }

  @override
  void dispose() {
    marks.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => GuideMarksScope(marks: marks, child: widget.child);
}
