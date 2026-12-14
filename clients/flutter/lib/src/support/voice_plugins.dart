// The VoiceRecorder and VoicePlayer SupportChat uses unless given others:
// the `record` and `audioplayers` plugins. The only file (with its
// voice_files_* helpers) that touches them.

import 'dart:async';
import 'dart:typed_data';

import 'package:audioplayers/audioplayers.dart' as ap;
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:record/record.dart' as rec;

import 'models.dart';
import 'voice.dart';
import 'voice_files_io.dart' if (dart.library.js_interop) 'voice_files_web.dart' as files;

/// One way to record: an encoder and the type of what it writes.
class _Format {
  const _Format(this.encoder, this.mimeType, this.extension, this.sampleRate);

  final rec.AudioEncoder encoder;
  final String mimeType;
  final String extension;
  final int sampleRate;
}

/// AAC-LC in MP4 where the platform encodes it, else Opus (in Ogg, or WebM
/// on the web).
const _formats = [
  _Format(rec.AudioEncoder.aacLc, 'audio/mp4', 'm4a', 44100),
  _Format(rec.AudioEncoder.opus, kIsWeb ? 'audio/webm' : 'audio/ogg', kIsWeb ? 'webm' : 'ogg', 48000),
];

/// Records with the `record` plugin, mono. Nothing touches the plugin until
/// [supported] is called; only [requestPermission] asks the user.
class PluginVoiceRecorder implements VoiceRecorder {
  rec.AudioRecorder? _recorder;
  _Format? _format;
  final _clock = Stopwatch();

  rec.AudioRecorder get _plugin => _recorder ??= rec.AudioRecorder();

  @override
  Future<bool> supported() async {
    try {
      final r = _plugin;
      for (final f in _formats) {
        if (await r.isEncoderSupported(f.encoder)) {
          _format = f;
          return true;
        }
      }
    } catch (_) {
      // No plugin on this platform, or no microphone.
    }
    return false;
  }

  @override
  Future<bool> requestPermission() async {
    // A plugin failure is an error, not a denial: the caller shows it and
    // keeps the mic. (No plugin at all is caught earlier, by [supported].)
    return _plugin.hasPermission();
  }

  @override
  Future<void> start() async {
    final f = _format ?? _formats.first;
    final path = await files.recordingPath(f.extension);
    await _plugin.start(rec.RecordConfig(encoder: f.encoder, sampleRate: f.sampleRate, numChannels: 1), path: path);
    _clock
      ..reset()
      ..start();
  }

  @override
  Future<RecordedAudio?> stop() async {
    final where = await _plugin.stop(); // a file path, or a blob URL on the web
    _clock.stop();
    final duration = _clock.elapsed;
    if (where == null || where.isEmpty) return null;
    final bytes = await files.readRecording(where);
    if (bytes.isEmpty) return null;
    // The type of the bytes themselves, so it always matches them.
    final sniffed = audioMimeType(bytes);
    return RecordedAudio(
      bytes: bytes,
      mimeType: sniffed.startsWith('audio/') ? sniffed : (_format ?? _formats.first).mimeType,
      duration: duration,
    );
  }

  @override
  Future<void> cancel() async {
    _clock.stop();
    await _recorder?.cancel();
  }

  @override
  void dispose() => unawaited(_recorder?.dispose());
}

/// Plays with the `audioplayers` plugin, from a temporary file (a blob URL
/// on the web) holding the bytes; never from a URL with credentials.
/// Nothing touches the plugin until the first [play].
class PluginVoicePlayer implements VoicePlayer {
  ap.AudioPlayer? _player;
  StreamSubscription<ap.PlayerState>? _sub;
  final _playing = StreamController<bool>.broadcast();

  /// The file or blob URL being played.
  String? _source;

  ap.AudioPlayer get _plugin => _player ??= _create();

  ap.AudioPlayer _create() {
    final p = ap.AudioPlayer();
    _sub = p.onPlayerStateChanged.listen(
      (s) => _playing.add(s == ap.PlayerState.playing),
      onError: (Object _) => _playing.add(false),
    );
    return p;
  }

  @override
  Future<void> play(Uint8List bytes, String mimeType) async {
    final p = _plugin;
    await p.stop();
    _release();
    final source = await files.playable(bytes, mimeType);
    _source = source;
    await p.play(kIsWeb ? ap.UrlSource(source) : ap.DeviceFileSource(source));
  }

  @override
  Future<void> stop() async {
    await _player?.stop();
  }

  @override
  Stream<bool> get playing => _playing.stream;

  @override
  void dispose() {
    unawaited(_sub?.cancel());
    unawaited(_player?.dispose());
    _release();
    unawaited(_playing.close());
  }

  void _release() {
    final s = _source;
    _source = null;
    if (s != null) files.release(s);
  }
}
