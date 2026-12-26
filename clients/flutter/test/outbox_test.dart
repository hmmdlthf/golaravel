import 'dart:async';
import 'dart:math';

import 'package:fake_async/fake_async.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;

/// A server that can be off, slow to agree, or against it.
class Server {
  bool off = false, signedOut = false;
  final Map<String, Object> says = {};
  final List<String> got = [];

  Future<void> send(OutboxEntry e) async {
    if (off) throw http.ClientException('Failed to fetch');
    if (signedOut) throw GoLaravelHttpError(401, 'unauthenticated');
    final no = says[e.id];
    if (no != null) throw no;
    got.add(e.id);
  }
}

void main() {
  late MemoryOfflineStore store;
  late Server server;
  Outbox open() => Outbox(store: store, name: 'sales', send: server.send, random: Random(1));

  setUp(() {
    store = MemoryOfflineStore();
    server = Server();
  });

  Future<void> fill(Outbox o, [int n = 3]) async {
    for (var i = 1; i <= n; i++) {
      await o.add('$i', {'n': i}, createdAt: DateTime(2026, 1, 1, 10, i));
    }
  }

  test('what could not be sent is sent after a restart, oldest first', () async {
    server.off = true;
    final a = open();
    await fill(a);
    final r = await a.sync();
    expect((r.sent, r.remaining), (0, 3));

    final b = open();
    await b.load();
    expect(b.entries.map((e) => e.payload['n']), [1, 2, 3]);
    server.off = false;
    expect((await b.sync()).sent, 3);
    expect(server.got, ['1', '2', '3']);
    expect(store.values, isEmpty);
  });

  test('a refusal is kept with its reason and does not hold up the rest', () async {
    server.says['2'] = GoLaravelHttpError(422, 'http_error', 'No such customer');
    final o = open();
    await fill(o);
    final r = await o.sync();
    expect((r.sent, r.refused, r.remaining), (2, 1, 1));
    expect(o.entries.single.error, 'No such customer');

    server.says.clear();
    expect((await o.sync()).sent, 0, reason: 'not again by itself');
    expect((await o.sync(refused: true)).sent, 1);
    expect(o.isEmpty, isTrue);
  });

  test('an entry the server chokes on does not hold up the rest', () async {
    server.says['1'] = GoLaravelHttpError(500, 'http_error');
    final o = open();
    await fill(o);
    expect((await o.sync()).sent, 2);
    expect(o.entries.single.refused, isFalse);
    server.says.clear();
    expect((await o.sync()).sent, 1);
  });

  test('signed out: everything waits, nothing is refused', () async {
    server.signedOut = true;
    final o = open();
    await fill(o);
    final r = await o.sync();
    expect((r.sent, r.refused, r.remaining), (0, 0, 3));
    expect(o.needsSignIn, isTrue);
    server.signedOut = false;
    expect((await o.sync()).sent, 3);
    expect(o.needsSignIn, isFalse);
  });

  test('another tab sent it already', () async {
    final a = open(), b = open();
    await fill(a);
    await b.load();
    await a.sync();
    await b.sync();
    expect(server.got, ['1', '2', '3']);
    expect(b.isEmpty, isTrue);
  });

  test('not kept: the caller hears about it', () async {
    final o = Outbox(store: _FullStore(), name: 'x', send: server.send);
    await expectLater(o.add('1', {}), throwsStateError);
    expect(o.isEmpty, isTrue);
  });

  test('it keeps trying by itself until the server is back', () {
    fakeAsync((async) {
      server.off = true;
      final o = open()..start();
      o.add('1', {});
      async.elapse(const Duration(minutes: 30));
      expect(o.length, 1);
      server.off = false;
      async.elapse(const Duration(minutes: 2));
      expect(server.got, ['1']);
      expect(async.pendingTimers, isEmpty, reason: 'nothing left to do');

      o.add('2', {});
      async.elapse(const Duration(seconds: 5));
      expect(server.got, ['1', '2']);
      o.dispose();
    });
  });

  test('added while a round is running', () async {
    final gate = Completer<void>();
    final sent = <String>[];
    final o = Outbox(
        store: store,
        name: 'sales',
        send: (e) async {
          await gate.future;
          sent.add(e.id);
        });
    await o.add('1', {});
    final round = o.sync();
    await o.add('2', {});
    gate.complete();
    await round;
    expect(o.entries.map((e) => e.id), sent.contains('2') ? <String>[] : ['2']);
    await o.sync();
    expect(sent, ['1', '2']);
  });
}

class _FullStore extends MemoryOfflineStore {
  @override
  Future<void> write(Map<String, String?> changes) async => throw StateError('full');
}
