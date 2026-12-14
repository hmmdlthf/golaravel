import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

final base = Uri.parse('https://api.test/app/guide');

/// Answers every request with [respond] and records it.
class FakeGuide {
  FakeGuide(this.respond);

  final FutureOr<http.Response> Function(http.Request req) respond;
  final requests = <http.Request>[];

  late final client = MockClient((req) async {
    requests.add(req);
    return respond(req);
  });
}

http.Response answer(Object? body, [int status = 200, Map<String, String> headers = const {}]) =>
    http.Response(jsonEncode(body), status, headers: {'content-type': 'application/json', ...headers});

http.Response noContent() => http.Response('', 204);

GuideClient open(FakeGuide srv, {HeadersBuilder? headers, Duration timeout = const Duration(seconds: 30)}) =>
    GuideClient(baseUrl: base, client: srv.client, headers: headers, timeout: timeout);

Map<String, Object?> walkJson({String state = 'active', List<String>? need}) => {
      'id': 'w1',
      'rev': 2,
      'screen': 'invoices.new',
      'title': 'New invoice',
      'path': '/invoices/new',
      'mode': 'guide',
      'state': state,
      if (need != null) 'need': need,
    };

void main() {
  test('walk parses switch, walk, labels', () async {
    final srv = FakeGuide((_) => answer({
          'switch': 'all',
          'walk': walkJson(need: ['price']),
          'labels': {'next': 'Next', 'stop': 'Stop'},
          'lang': 'en',
        }));
    final s = await open(srv).walk();

    final req = srv.requests.single;
    expect(req.method, 'GET');
    expect(req.url.toString(), 'https://api.test/app/guide/walk');
    expect(req.headers['Accept'], 'application/json');

    expect(s.sw, GuideSwitch.all);
    expect(s.lang, 'en');
    expect(s.labels, {'next': 'Next', 'stop': 'Stop'});
    final w = s.walk!;
    expect([w.id, w.rev, w.screen, w.title, w.path, w.mode, w.state], ['w1', 2, 'invoices.new', 'New invoice', '/invoices/new', 'guide', 'active']);
    expect(w.need, ['price']);
    expect(w.isOpen, isTrue);

    final off = await open(FakeGuide((_) => answer({'switch': 'off', 'walk': null, 'labels': {}, 'lang': 'ar'}))).walk();
    expect(off.sw, GuideSwitch.off);
    expect(off.walk, isNull);
    expect(off.lang, 'ar');

    final guide = await open(FakeGuide((_) => answer({'switch': 'guide', 'walk': walkJson(state: 'paused'), 'labels': {}, 'lang': 'en'}))).walk();
    expect(guide.sw, GuideSwitch.guide);
    expect(guide.walk!.isOpen, isTrue);
    expect(guide.walk!.need, isEmpty);
    expect(SupportWalk.fromJson(walkJson(state: 'done')).isOpen, isFalse);
  });

  test('walk passes ticket and lang as query', () async {
    final srv = FakeGuide((_) => answer({'switch': 'guide', 'walk': null, 'labels': {}, 'lang': 'si'}));
    await open(srv).walk(ticketId: 'T 1', lang: 'si');
    final url = srv.requests.single.url;
    expect(url.path, '/app/guide/walk');
    expect(url.queryParameters, {'ticket': 'T 1', 'lang': 'si'});
  });

  test('plan posts the page and parses steps', () async {
    final srv = FakeGuide((_) => answer({
          'result': 'steps',
          'steps': [
            {'control': 'price', 'do': 'fill', 'value': '12', 'say': 'Enter the price'},
            {'control': 'save', 'do': 'press', 'say': 'Save it'},
          ],
        }));
    final page = GuidePage(path: '/invoices/new', controls: const [
      GuideControl(key: 'price', label: 'Price', kind: 'number'),
      GuideControl(key: 'save', label: 'Save', kind: 'button', commit: true),
    ]);
    final p = await open(srv).plan('w/1', page);

    final req = srv.requests.single;
    expect(req.method, 'POST');
    expect(req.url.toString(), 'https://api.test/app/guide/walks/w%2F1/plan');
    expect(req.headers['Content-Type'], startsWith('application/json'));
    expect(jsonDecode(req.body), {
      'path': '/invoices/new',
      'controls': [
        {'key': 'price', 'label': 'Price', 'kind': 'number'},
        {'key': 'save', 'label': 'Save', 'kind': 'button', 'commit': true},
      ],
      'done': [],
    });

    expect(p.result, 'steps');
    expect(p.need, isEmpty);
    expect(p.say, '');
    expect([for (final s in p.steps) [s.control, s.verb, s.value, s.say]], [
      ['price', 'fill', '12', 'Enter the price'],
      ['save', 'press', '', 'Save it'],
    ]);

    // Choices, private, done and status go when set.
    const choice = GuideControl(key: 'unit', label: 'Unit', kind: 'select', choices: ['kg', 'g'], private: true);
    expect(choice.toJson(), {'key': 'unit', 'label': 'Unit', 'kind': 'select', 'choices': ['kg', 'g'], 'private': true});
    expect(GuidePage(path: '/x', controls: const [], done: const ['price'], status: 'Saved').toJson(),
        {'path': '/x', 'controls': [], 'done': ['price'], 'status': 'Saved'});

    final stuck = await open(FakeGuide((_) => answer({'result': 'stuck', 'need': ['price'], 'say': 'Fill the price first'})))
        .plan('w1', page);
    expect([stuck.result, stuck.need, stuck.say, stuck.steps], ['stuck', ['price'], 'Fill the price first', isEmpty]);
  });

  test('actions posts the list; mode and end post their word', () async {
    final srv = FakeGuide((req) => req.url.path.endsWith('/mode') ? answer({...walkJson(), 'mode': 'do', 'need': <String>[]}) : noContent());
    final c = open(srv);
    await c.actions('w1', const [
      GuideAction(kind: 'step', control: 'price', verb: 'fill', by: 'ai', detail: 'done'),
      GuideAction(kind: 'end', by: 'user', detail: 'stopped'),
    ]);
    final w = await c.mode('w1', 'do');
    await c.end('w1', 'done');

    expect([for (final r in srv.requests) '${r.method} ${r.url.path}'], [
      'POST /app/guide/walks/w1/actions',
      'POST /app/guide/walks/w1/mode',
      'POST /app/guide/walks/w1/end',
    ]);
    expect(jsonDecode(srv.requests[0].body), {
      'actions': [
        {'kind': 'step', 'control': 'price', 'do': 'fill', 'by': 'ai', 'detail': 'done'},
        {'kind': 'end', 'control': '', 'do': '', 'by': 'user', 'detail': 'stopped'},
      ],
    });
    expect(jsonDecode(srv.requests[1].body), {'mode': 'do'});
    expect(jsonDecode(srv.requests[2].body), {'state': 'done'});
    expect(w.mode, 'do');
  });

  test('actions refuses more than 50 without a request', () async {
    final srv = FakeGuide((_) => noContent());
    final c = open(srv);
    final list = List.filled(51, const GuideAction(kind: 'press', control: 'save', verb: 'press', by: 'user'));
    await expectLater(c.actions('w1', list), throwsArgumentError);
    expect(srv.requests, isEmpty);
    await c.actions('w1', list.sublist(1));
    expect(srv.requests, hasLength(1));
  });

  test('404 is GoLaravelHttpError not_found', () async {
    final srv = FakeGuide((_) => answer({'error': 'not_found'}, 404));
    final c = open(srv);
    final notFound = isA<GoLaravelHttpError>().having((e) => e.status, 'status', 404).having((e) => e.code, 'code', 'not_found');
    await expectLater(c.plan('w1', GuidePage(path: '/', controls: const [])), throwsA(notFound));
    await expectLater(c.end('w1', 'stopped'), throwsA(notFound));
    await expectLater(c.actions('w1', const [GuideAction(kind: 'end', by: 'user', detail: 'stopped')]), throwsA(notFound));
  });

  test('errors, malformed bodies and timeouts map as in SupportClient', () async {
    late http.Response next;
    Object? thrown;
    final srv = FakeGuide((_) {
      final t = thrown;
      if (t != null) throw t;
      return next;
    });
    final c = open(srv);

    next = answer({'error': 'rate_limited'}, 429, {'retry-after': '4'});
    await expectLater(c.walk(), throwsA(isA<GoLaravelHttpError>().having((e) => e.retryAfter, 'retryAfter', 4)));

    next = answer({'switch': 'all', 'walk': {'id': 7}, 'labels': {}, 'lang': 'en'});
    await expectLater(c.walk(), throwsA(isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'bad_response')));

    next = answer({'result': 'steps', 'steps': 'none'});
    await expectLater(c.plan('w1', GuidePage(path: '/', controls: const [])),
        throwsA(isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'bad_response')));

    next = http.Response('[]', 200);
    await expectLater(c.mode('w1', 'do'), throwsA(isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'bad_response')));

    thrown = http.ClientException('connection refused');
    await expectLater(c.end('w1', 'done'), throwsA(isA<GoLaravelNetworkError>()));

    final slow = open(FakeGuide((_) => Completer<http.Response>().future), timeout: const Duration(milliseconds: 20));
    await expectLater(slow.walk(), throwsA(isA<GoLaravelNetworkError>().having((e) => e.cause, 'cause', isA<TimeoutException>())));
  });

  test('headers are built per request', () async {
    final srv = FakeGuide((req) => req.method == 'GET' ? answer({'switch': 'guide', 'walk': null, 'labels': {}, 'lang': 'en'}) : noContent());
    var calls = 0;
    final c = open(srv, headers: () async {
      calls++;
      return {'Authorization': 'Bearer t$calls'};
    });
    await c.walk();
    await c.end('w1', 'done');
    expect(calls, 2);
    expect(srv.requests[0].headers['Authorization'], 'Bearer t1');
    expect(srv.requests[1].headers['Authorization'], 'Bearer t2');
    for (final r in srv.requests) {
      expect(r.url.toString(), isNot(contains('Bearer')));
    }
  });
}
