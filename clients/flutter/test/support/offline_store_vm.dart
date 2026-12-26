import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:golaravel/src/offline/store_io.dart';

Future<OfflineStore Function()> storeOpener() async {
  final dir = await Directory.systemTemp.createTemp('offline_store');
  addTearDown(() => dir.delete(recursive: true));
  return () => PlatformOfflineStore('data', dir);
}
