// OfflineStore on this platform: files in the VM, IndexedDB in Chrome.
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;

import 'support/offline_store_vm.dart' if (dart.library.js_interop) 'support/offline_store_web.dart';

void main() {
  test('text survives a restart', () async {
    final open = await storeOpener();
    final a = open();
    await a.write({'sale/1': '{"total":"1 200/="}', 'sale/2': 'two', 'other': 'x'});
    final b = open();
    expect(await b.read('sale/1'), '{"total":"1 200/="}');
    expect(await b.read('sale/3'), isNull);
    expect(await b.readAll('sale/'), {'sale/1': '{"total":"1 200/="}', 'sale/2': 'two'});
    await b.write({'sale/1': null, 'sale/2': 'තුන', 'sale/9': null});
    expect(await a.readAll('sale/'), {'sale/2': 'තුන'});
  });

  test('a part of the store can be cleared by itself', () async {
    final store = (await storeOpener())();
    final mine = store.under('user-1/');
    await mine.write({'a': '1', 'b': '2'});
    await store.under('user-2/').write({'a': '3'});
    expect(await mine.read('a'), '1');
    expect(await mine.readAll(''), {'a': '1', 'b': '2'});
    await mine.clear();
    expect(await store.readAll(''), {'user-2/a': '3'});
  });

  test('two tabs keep each other\'s entries', () async {
    final open = await storeOpener();
    final a = open(), b = open();
    await Future.wait([
      for (var i = 0; i < 20; i++) (i.isEven ? a : b).write({'q/$i': '$i'})
    ]);
    expect((await a.readAll('q/')).length, 20);
  });

  group('lastKnown', () {
    late MemoryOfflineStore store;
    setUp(() => store = MemoryOfflineStore());
    Future<Map<String, dynamic>> offline() async => throw http.ClientException('Failed to fetch');

    test('gives the last answer when the server is gone', () async {
      final first = await store.lastKnown('boot', () async => {'brand': 'A'});
      expect(first.isOld, isFalse);
      final then = await store.lastKnown('boot', offline);
      expect(then.data, {'brand': 'A'});
      expect(then.isOld, isTrue);
    });

    test('does not hide a refusal, and has nothing before the first answer', () async {
      expect(store.lastKnown('boot', offline), throwsA(isA<http.ClientException>()));
      await store.lastKnown('boot', () async => {'brand': 'A'});
      expect(store.lastKnown('boot', () async => throw GoLaravelHttpError(403, 'forbidden')),
          throwsA(isA<GoLaravelHttpError>()));
    });

    test('does not wait for a connection that leads nowhere', () async {
      await store.lastKnown('boot', () async => {'brand': 'A'});
      final then = await store.lastKnown('boot', () => Future.delayed(const Duration(minutes: 5), () => {'brand': 'B'}),
          patience: const Duration(milliseconds: 20));
      expect(then.data, {'brand': 'A'});
    });
  });
}
