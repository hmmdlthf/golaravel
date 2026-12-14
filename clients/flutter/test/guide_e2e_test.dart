// End-to-end: an app walk against the real guide (pkg/guide) and support
// chat (pkg/support), served by pkg/support/internal/e2eserver with a
// scripted chat and planner. SupportClient uses the app mount
// (/api/support), GuideClient the guide's app mount (/api/support/guide).
// The fixture's script queues are global (the next chat turn, the next
// plan), so the steps run in order in one test. Needs Go; runs when
// GOLARAVEL_E2E=1. GOLARAVEL_GO overrides the go binary.
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;

import 'support/go_server.dart';

final enabled = Platform.environment['GOLARAVEL_E2E'] == '1';

void main() {
  late GoServer server;
  final closers = <void Function()>[];

  setUpAll(() async {
    if (!enabled) return;
    server = await GoServer.start(package: './pkg/support/internal/e2eserver');
  });

  tearDownAll(() async {
    if (enabled) await server.stop();
  });

  tearDown(() {
    for (final close in closers) {
      close();
    }
    closers.clear();
  });

  Map<String, String> bearer(String user) => {'Authorization': 'Bearer $user'};

  SupportClient chat(String user) {
    final c = SupportClient(baseUrl: server.base.resolve('/api/support'), headers: () => bearer(user), polling: false);
    closers.add(c.close);
    return c;
  }

  GuideClient guide(String user) {
    final c = GuideClient(baseUrl: server.base.resolve('/api/support/guide'), headers: () => bearer(user));
    closers.add(c.close);
    return c;
  }

  Future<void> script(String route, Map<String, Object?> body) async {
    final r = await http.post(server.base.resolve(route),
        headers: {'Content-Type': 'application/json'}, body: jsonEncode(body));
    expect(r.statusCode, 204, reason: '$route: ${r.body}');
  }

  // The walk's state and action log as the server stored them.
  Future<(String, List<String>)> stored(String walkId) async {
    final r = await http.get(server.base.resolve('/test/walks/$walkId'));
    expect(r.statusCode, 200, reason: r.body);
    final json = jsonDecode(r.body) as Map<String, dynamic>;
    return (
      json['state'] as String,
      [
        for (final a in json['actions'] as List)
          [
            for (final k in ['kind', 'control', 'do', 'by', 'detail']) (a as Map)[k]
          ].join(' '),
      ],
    );
  }

  // The new-invoice screen as the app reports it.
  final page = GuidePage(path: '/invoices/new', controls: const [
    GuideControl(key: 'price', label: 'Price', kind: 'number'),
    GuideControl(key: 'save', label: 'Save', kind: 'button', commit: true),
  ]);

  group('app walk against the Go server', () {
    test('the chat starts a do-it walk; plan, actions, done; another user gets 404', () async {
      final c = chat('u1');
      final g = guide('u1');
      final ticket = (await c.createTicket('I need an invoice')).ticket!;

      // The chat's next turn starts a do-it walk on the new-invoice screen.
      await script('/test/chat-script', {'screen': 'invoice.new', 'mode': 'do', 'values': 'Price: 120'});
      final sent = await c.sendMessage(ticket.id, 'Make an invoice for 120');
      final walk = sent.walk!;
      expect(walk.screen, 'invoice.new');
      expect(walk.path, '/invoices/new');
      expect(walk.mode, 'do');
      expect(walk.state, 'active');

      // The guide routes show the same walk.
      final state = await g.walk(lang: 'en');
      expect(state.sw, GuideSwitch.all);
      expect(state.walk?.id, walk.id);
      expect(state.walk?.mode, 'do');
      expect(state.walk?.state, 'active');
      expect(state.labels, isNotEmpty);

      // The planner fills the price, then presses save.
      await script('/test/plan-script', {
        'result': 'steps',
        'steps': [
          {'control': 'price', 'do': 'fill', 'value': '120', 'say': 'Enter the price.'},
          {'control': 'save', 'do': 'press', 'say': 'Save the invoice.'},
        ],
      });
      final plan = await g.plan(walk.id, page);
      expect(plan.result, 'steps');
      expect(plan.steps.map((s) => (s.control, s.verb)), [('price', 'fill'), ('save', 'press')]);
      expect(plan.steps.first.value, '120');

      // What happened: the guide filled the price, the save was pressed.
      // A refused action would throw; the server answers 204.
      await g.actions(walk.id, const [
        GuideAction(kind: 'step', control: 'price', verb: 'fill', by: 'ai', detail: 'done'),
        GuideAction(kind: 'press', control: 'save', verb: 'press', by: 'ai', detail: 'done'),
      ]);
      final (during, logged) = await stored(walk.id);
      expect(during, 'active');
      // One batch shares one At, and the server orders ties by random ID.
      expect(logged, unorderedEquals(['step price fill ai done', 'press save press ai done']));

      // The next plan says the goal is reached: the walk ends on the server.
      await script('/test/plan-script', {'result': 'done'});
      expect(
          (await g.plan(
                  walk.id, GuidePage(path: '/invoices/new', controls: page.controls, done: const ['price', 'save'])))
              .result,
          'done');
      final after = await g.walk(lang: 'en');
      expect(after.walk, isNull);
      final (end, log) = await stored(walk.id);
      expect(end, 'done');
      // The end is written later, so it sorts after the batch.
      expect(log, hasLength(3));
      expect(log.take(2), unorderedEquals(['step price fill ai done', 'press save press ai done']));
      expect(log.last, 'end   ai done');

      // The walk is not another user's to plan.
      await expectLater(
          guide('u2').plan(walk.id, page), throwsA(isA<GoLaravelHttpError>().having((e) => e.status, 'status', 404)));
    });
  }, skip: enabled ? false : 'set GOLARAVEL_E2E=1 to run');
}
