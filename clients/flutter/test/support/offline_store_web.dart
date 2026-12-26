import 'package:golaravel/golaravel.dart';

var _n = 0;

Future<OfflineStore Function()> storeOpener() async {
  final name = 'test-${DateTime.now().microsecondsSinceEpoch}-${_n++}';
  return () => OfflineStore(name);
}
