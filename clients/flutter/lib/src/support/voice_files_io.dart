// Native: voice notes go through temporary files, which the record and
// audioplayers plugins read and write. Web: voice_files_web.dart.

import 'dart:io';
import 'dart:typed_data';

import 'package:path_provider/path_provider.dart';

/// Where the recorder writes a recording.
Future<String> recordingPath(String extension) => _tempPath(extension);

/// A finished recording's bytes; the file is deleted.
Future<Uint8List> readRecording(String path) async {
  final file = File(path);
  try {
    return await file.readAsBytes();
  } finally {
    _delete(path);
  }
}

/// A file holding [bytes] (of type [mimeType]), for the player. [release]
/// it when done.
Future<String> playable(Uint8List bytes, String mimeType) async {
  final path = await _tempPath(_extension(mimeType));
  await File(path).writeAsBytes(bytes, flush: true);
  return path;
}

/// Frees what [playable] made.
void release(String path) => _delete(path);

Future<String> _tempPath(String extension) async {
  final dir = await getTemporaryDirectory();
  return '${dir.path}${Platform.pathSeparator}golaravel-voice-${DateTime.now().microsecondsSinceEpoch}.$extension';
}

/// The file extension players expect for [mimeType], e.g. `m4a`.
String _extension(String mimeType) {
  final subtype = mimeType.split(';').first.split('/').last.trim().toLowerCase();
  return switch (subtype) {
    'mp4' => 'm4a',
    'mpeg' => 'mp3',
    'aac' || 'ogg' || 'webm' || 'wav' => subtype,
    _ => 'bin',
  };
}

/// Deletes [path] in the background; one already gone is fine.
void _delete(String path) => File(path).delete().ignore();
