import 'dart:convert';
import 'dart:io';

import 'package:path_provider/path_provider.dart';

import 'store.dart';

Stream<void> get connectionRestored => const Stream.empty();

bool isUnreachable(Object error) => error is SocketException || error is HandshakeException || error is HttpException;

/// One file per key in the app's own directory.
class PlatformOfflineStore implements OfflineStore {
  PlatformOfflineStore([this.name = 'golaravel-offline-data', this.directory]);

  final String name;

  /// Where the files go; the app's support directory by default.
  final Directory? directory;

  late final Future<Directory> _dir = () async {
    final base = directory ?? await getApplicationSupportDirectory();
    return Directory('${base.path}${Platform.pathSeparator}$name').create(recursive: true);
  }();

  int _written = 0;

  static String _file(String key) => Uri.encodeComponent(key).replaceAll('*', '%2A');

  Future<File> _at(String key) async => File('${(await _dir).path}${Platform.pathSeparator}${_file(key)}.txt');

  @override
  Future<String?> read(String key) async {
    final f = await _at(key);
    return await f.exists() ? f.readAsString() : null;
  }

  @override
  Future<Map<String, String>> readAll(String prefix) async {
    final out = <String, String>{};
    await for (final e in (await _dir).list()) {
      final base = e.uri.pathSegments.last;
      if (e is! File || !base.endsWith('.txt')) continue;
      final key = Uri.decodeComponent(base.substring(0, base.length - 4));
      if (key.startsWith(prefix)) out[key] = await e.readAsString();
    }
    return out;
  }

  @override
  Future<void> write(Map<String, String?> changes) async {
    for (final MapEntry(:key, :value) in changes.entries) {
      final f = await _at(key);
      if (value == null) {
        if (await f.exists()) await f.delete();
        continue;
      }
      // moved into place whole: power that fails halfway leaves the old text
      final tmp = File('${f.path}.${_written++}.tmp');
      await tmp.writeAsBytes(utf8.encode(value), flush: true);
      await tmp.rename(f.path);
    }
  }
}
