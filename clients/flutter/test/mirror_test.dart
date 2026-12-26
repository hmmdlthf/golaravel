import 'package:fake_async/fake_async.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;

/// Answers as pkg/mirror does, with one part per ten ids.
class Server {
  bool off = false;
  Map<int, String> rows = {};
  int partsSent = 0, asked = 0;

  Future<Map<String, dynamic>> answer(Map<String, dynamic> req) async {
    asked++;
    if (off) throw http.ClientException('Failed to fetch');
    final have = req['have'] as Map;
    final parts = <String, List<Map<String, dynamic>>>{};
    rows.forEach((id, name) => (parts['${id ~/ 10}'] ??= []).add({'id': id, 'name': name}));
    final changed = {
      for (final e in parts.entries)
        if (have[e.key] != '${e.value}') e.key: {'digest': '${e.value}', 'rows': e.value}
    };
    partsSent = changed.length;
    return {'parts': parts.keys.toList(), 'changed': changed, 'at': '2026-01-01T00:00:00Z'};
  }
}

void main() {
  late MemoryOfflineStore store;
  late Server server;
  Mirror<(int, String)> open([String name = 'items-1']) =>
      Mirror(store: store, name: name, fetch: server.answer, fromJson: (m) => (m['id'] as int, m['name'] as String));
  Set<int> ids(Mirror<(int, String)> m) => {for (final r in m.rows) r.$1};

  setUp(() {
    store = MemoryOfflineStore();
    server = Server()..rows = {for (var i = 0; i < 50; i++) i: 'item $i'};
  });

  test('the copy works without the server, and catches up with it', () async {
    final a = open();
    await a.load();
    expect(a.isReady, isFalse);
    await a.refresh();
    expect(a.rows.length, 50);

    server.off = true;
    final b = open();
    await b.load();
    expect(b.isReady, isTrue);
    expect(ids(b), server.rows.keys.toSet());
    await expectLater(b.refresh(), throwsA(isA<http.ClientException>()));
    expect(b.rows.length, 50);
    expect(b.error, isNotNull);

    server
      ..off = false
      ..rows[7] = 'renamed'
      ..rows.removeWhere((id, _) => id >= 40)
      ..rows[99] = 'new';
    await b.refresh();
    expect(server.partsSent, 2);
    expect(ids(b), server.rows.keys.toSet());
    expect(b.error, isNull);

    final c = open();
    await c.load();
    expect(c.rows.firstWhere((r) => r.$1 == 7).$2, 'renamed');
    expect(ids(c), server.rows.keys.toSet());
  });

  test('a damaged part is fetched again', () async {
    final a = open();
    await a.refresh();
    store.values['mirror/items-1/2'] = 'not json';
    final b = open();
    await b.load();
    expect(b.rows.length, 40);
    await b.refresh();
    expect(server.partsSent, 1);
    expect(b.rows.length, 50);
  });

  test('clear removes one list and leaves the others', () async {
    final a = open(), other = open('items-10');
    await a.refresh();
    await other.refresh();
    await a.clear();
    expect(a.isReady, isFalse);
    final again = open('items-10');
    await again.load();
    expect(again.rows.length, 50);
    expect(store.values.keys.where((k) => k.contains('items-1/')), isEmpty);
  });

  test('refreshes by itself until stopped', () {
    fakeAsync((async) {
      final a = open()..start();
      async.elapse(const Duration(minutes: 11));
      expect(server.asked, 3);
      a.dispose();
      async.elapse(const Duration(minutes: 30));
      expect(server.asked, 3);
    });
  });
}
