// Fake VoiceRecorder and VoicePlayer for the widget tests: no plugin, every
// call logged.
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:golaravel/golaravel.dart';

/// A [VoiceRecorder] that records nothing; [stop] answers [audio].
class FakeVoiceRecorder implements VoiceRecorder {
  FakeVoiceRecorder({this.isSupported = true, this.permitted = true, RecordedAudio? audio})
      : audio = audio ??
            RecordedAudio(
              bytes: Uint8List.fromList(utf8.encode('fake-aac-bytes')),
              mimeType: 'audio/mp4',
              duration: const Duration(seconds: 1),
            );

  bool isSupported;

  /// What [requestPermission] answers.
  bool permitted;
  RecordedAudio? audio;

  /// When set, [stop] waits for it before answering.
  Future<void>? stopGate;
  final calls = <String>[];

  @override
  Future<bool> supported() async {
    calls.add('supported');
    return isSupported;
  }

  @override
  Future<bool> requestPermission() async {
    calls.add('permission');
    return permitted;
  }

  @override
  Future<void> start() async => calls.add('start');

  @override
  Future<RecordedAudio?> stop() async {
    calls.add('stop');
    final gate = stopGate;
    if (gate != null) await gate;
    return audio;
  }

  @override
  Future<void> cancel() async => calls.add('cancel');

  @override
  void dispose() => calls.add('dispose');
}

/// A [VoicePlayer] that plays nothing; [played] logs what it was given.
class FakeVoicePlayer implements VoicePlayer {
  final played = <(Uint8List, String)>[];
  int stops = 0;
  final _playing = StreamController<bool>.broadcast(sync: true);

  @override
  Future<void> play(Uint8List bytes, String mimeType) async {
    played.add((bytes, mimeType));
    _playing.add(true);
  }

  @override
  Future<void> stop() async {
    stops++;
    _playing.add(false);
  }

  /// The recording played to its end.
  void finish() => _playing.add(false);

  @override
  Stream<bool> get playing => _playing.stream;

  @override
  void dispose() => unawaited(_playing.close());
}
