// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

/// Taps that reached the app's controls.
class Taps {
  int target = 0;
  int other = 0;
}

/// An 800x600 app with the marked button `a` at [targetAt] and an unmarked
/// button "Other" far from it, under a [GuideOverlay] showing [view].
Widget host(
  GuideMarks marks,
  ValueNotifier<GuideView?> view,
  Taps taps, {
  Offset targetAt = const Offset(16, 40),
  TextDirection direction = TextDirection.ltr,
  VoidCallback? onStop,
}) =>
    Directionality(
      textDirection: TextDirection.ltr,
      child: Stack(fit: StackFit.expand, children: [
        GuideMarksScope(
          marks: marks,
          child: MaterialApp(
            home: Scaffold(
              body: Stack(children: [
                Positioned(
                  left: targetAt.dx,
                  top: targetAt.dy,
                  child: GuideTarget.button(
                    key: 'a',
                    safe: true,
                    onPressed: () => taps.target++,
                    builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('A')),
                  ),
                ),
                Positioned(
                  left: 600,
                  top: 300,
                  child: TextButton(onPressed: () => taps.other++, child: const Text('Other')),
                ),
              ]),
            ),
          ),
        ),
        ValueListenableBuilder<GuideView?>(
          valueListenable: view,
          builder: (_, v, __) => GuideOverlay(
            view: v,
            stopLabel: 'Stop',
            onStop: onStop ?? () {},
            direction: direction,
          ),
        ),
      ]),
    );

Rect bubble(WidgetTester tester) => tester.getRect(find.byKey(const Key('guide-bubble')));

void main() {
  testWidgets('no view, nothing drawn, taps reach the app', (tester) async {
    final marks = GuideMarks();
    final taps = Taps();
    await tester.pumpWidget(host(marks, ValueNotifier(null), taps));

    expect(find.descendant(of: find.byType(GuideOverlay), matching: find.byType(Material)), findsNothing);
    expect(find.byKey(const Key('guide-stop')), findsNothing);
    await tester.tap(find.text('A'));
    await tester.tap(find.text('Other'));
    expect((taps.target, taps.other), (1, 1));
  });

  testWidgets('a target view lets taps through the hole only', (tester) async {
    final marks = GuideMarks();
    final taps = Taps();
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, taps));
    view.value = GuideView(target: marks.find('a'), count: 'Step 1 of 2', text: 'Press A');
    await tester.pump();

    expect(find.text('Step 1 of 2'), findsOneWidget);
    expect(find.text('Press A'), findsOneWidget);
    expect(find.byKey(const Key('guide-stop')), findsOneWidget);
    expect(
      tester.renderObject(find.byKey(const Key('guide-layer'))),
      paints..path(color: const Color(0x80000000)),
    );
    await tester.tap(find.text('A'));
    await tester.tap(find.text('Other'), warnIfMissed: false);
    expect((taps.target, taps.other), (1, 0));

    // The bubble sits below the hole.
    final a = tester.getRect(find.text('A'));
    expect(bubble(tester).top, greaterThanOrEqualTo(a.bottom));
  });

  testWidgets('dimAll blocks everything but the bubble', (tester) async {
    final marks = GuideMarks();
    final taps = Taps();
    var next = 0;
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, taps));
    view.value = GuideView(
      count: 'Planning',
      dimAll: true,
      buttons: [GuideButton(text: 'Next', role: 'next', run: () => next++)],
    );
    await tester.pump();

    expect(tester.renderObject(find.byKey(const Key('guide-layer'))), paints..rect(color: const Color(0x80000000)));
    await tester.tap(find.text('A'), warnIfMissed: false);
    await tester.tap(find.text('Other'), warnIfMissed: false);
    await tester.tap(find.byKey(const Key('guide-next')));
    expect((taps.target, taps.other, next), (0, 0, 1));
  });

  testWidgets('free view blocks nothing', (tester) async {
    final marks = GuideMarks();
    final taps = Taps();
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, taps));
    view.value = GuideView(target: marks.find('a'), text: 'Answer in the chat', free: true);
    await tester.pump();

    expect(find.text('Answer in the chat'), findsOneWidget);
    expect(find.byKey(const Key('guide-stop')), findsNothing);
    await tester.tap(find.text('A'));
    await tester.tap(find.text('Other'));
    expect((taps.target, taps.other), (1, 1));
  });

  testWidgets('buttons call run; Stop calls onStop', (tester) async {
    final marks = GuideMarks();
    final ran = <String>[];
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, Taps(), onStop: () => ran.add('stop')));
    view.value = GuideView(
      target: marks.find('a'),
      text: 'About to press:',
      list: const ['Name', 'Total'],
      after: 'Press it?',
      buttons: [
        GuideButton(text: 'Press it', role: 'press_it', run: () => ran.add('press_it')),
        GuideButton(text: 'I will do it myself', role: 'myself', run: () => ran.add('myself')),
      ],
    );
    await tester.pump();

    expect(find.text('• Name'), findsOneWidget);
    expect(find.text('• Total'), findsOneWidget);
    expect(find.text('Press it?'), findsOneWidget);
    await tester.tap(find.byKey(const Key('guide-press_it')));
    await tester.tap(find.byKey(const Key('guide-myself')));
    await tester.tap(find.byKey(const Key('guide-stop')));
    expect(find.text('Stop'), findsOneWidget);
    expect(ran, ['press_it', 'myself', 'stop']);
  });

  testWidgets('RTL lays the bubble out right to left', (tester) async {
    final marks = GuideMarks();
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, Taps(), targetAt: const Offset(600, 40), direction: TextDirection.rtl));
    view.value = GuideView(target: marks.find('a'), text: 'مرحبا');
    await tester.pump();

    expect(tester.renderObject<RenderParagraph>(find.text('مرحبا')).textDirection, TextDirection.rtl);
    // The bubble's end lines up with the target's end, as on the web.
    expect(bubble(tester).right, tester.getRect(find.byType(TextButton).first).right);
  });

  testWidgets('bubble flips above when the target is at the bottom', (tester) async {
    final marks = GuideMarks();
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(host(marks, view, Taps(), targetAt: const Offset(16, 540)));
    view.value = GuideView(target: marks.find('a'), text: 'Press A');
    await tester.pump();

    final a = tester.getRect(find.text('A'));
    expect(bubble(tester).bottom, lessThanOrEqualTo(a.top));
  });

  testWidgets('the hole follows the target when the app scrolls', (tester) async {
    final marks = GuideMarks();
    final scroll = ScrollController();
    final view = ValueNotifier<GuideView?>(null);
    await tester.pumpWidget(Directionality(
      textDirection: TextDirection.ltr,
      child: Stack(fit: StackFit.expand, children: [
        GuideMarksScope(
          marks: marks,
          child: MaterialApp(
            home: Scaffold(
              body: ListView(controller: scroll, children: [
                const SizedBox(height: 200),
                Align(
                  alignment: Alignment.centerLeft,
                  child: GuideTarget.button(
                    key: 'a',
                    onPressed: () {},
                    builder: (_, onPressed) => TextButton(onPressed: onPressed, child: const Text('A')),
                  ),
                ),
                const SizedBox(height: 2000),
              ]),
            ),
          ),
        ),
        ValueListenableBuilder<GuideView?>(
          valueListenable: view,
          builder: (_, v, __) => GuideOverlay(view: v, stopLabel: 'Stop', onStop: () {}, direction: TextDirection.ltr),
        ),
      ]),
    ));
    view.value = GuideView(target: marks.find('a'), text: 'Press A');
    await tester.pump();
    final before = tester.getCenter(find.text('A'));
    final layer = find.byKey(const Key('guide-layer'));
    expect(tester.renderObject(layer), paints..path(excludes: [before]));

    // A still frame asks for nothing more.
    await tester.pump();
    expect(tester.binding.hasScheduledFrame, isFalse);

    // The frame that scrolled the target asks for the overlay to paint
    // again (the paints matcher re-paints by itself, so it cannot tell).
    scroll.jumpTo(100);
    await tester.pump();
    expect(tester.renderObject(layer).debugNeedsPaint, isTrue);
    await tester.pump();
    expect(tester.renderObject(layer).debugNeedsPaint, isFalse);
    final after = tester.getCenter(find.text('A'));
    expect(after.dy, before.dy - 100);
    expect(tester.renderObject(layer), paints..path(includes: [before], excludes: [after]));
    await tester.pump();
    expect(tester.binding.hasScheduledFrame, isFalse);
  });
}
