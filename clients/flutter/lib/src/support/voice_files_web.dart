// Web: the recorder hands back a blob URL, and the player plays one; no
// files. Native: voice_files_io.dart.

import 'dart:js_interop';
import 'dart:typed_data';

import 'package:web/web.dart' as web;

/// Unused on the web: the recorder keeps the recording in a blob.
Future<String> recordingPath(String extension) async => '';

/// A finished recording's bytes, read from its blob URL, which is then
/// revoked.
Future<Uint8List> readRecording(String url) async {
  try {
    final resp = await web.window.fetch(url.toJS).toDart;
    final buf = await resp.arrayBuffer().toDart;
    return buf.toDart.asUint8List();
  } finally {
    web.URL.revokeObjectURL(url);
  }
}

/// A blob URL holding [bytes] (of type [mimeType]), for the player.
/// [release] it when done.
Future<String> playable(Uint8List bytes, String mimeType) async =>
    web.URL.createObjectURL(web.Blob([bytes.toJS].toJS, web.BlobPropertyBag(type: mimeType)));

/// Frees what [playable] made.
void release(String url) => web.URL.revokeObjectURL(url);
