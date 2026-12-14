// Voice notes behind two small interfaces, so SupportChat can record and
// play without knowing the audio plugins (voice_plugins.dart), and tests can
// use fakes.

import 'dart:typed_data';

import 'models.dart';

/// Records one voice note at a time.
abstract class VoiceRecorder {
  /// Whether this platform can record here (an encoder it supports). Never
  /// asks the user anything. False hides the mic.
  Future<bool> supported();

  /// Asks for microphone permission when not yet given; whether it is
  /// granted. Called when the user taps the mic, before [start].
  Future<bool> requestPermission();

  /// Starts recording.
  Future<void> start();

  /// Stops recording; the voice note, or null when nothing was recorded.
  Future<RecordedAudio?> stop();

  /// Stops recording and throws the audio away.
  Future<void> cancel();

  void dispose();
}

/// Plays one voice note at a time.
abstract class VoicePlayer {
  /// Plays [bytes] (of type [mimeType]), replacing whatever was playing.
  Future<void> play(Uint8List bytes, String mimeType);

  Future<void> stop();

  /// True when playing starts, false when it stops or ends.
  Stream<bool> get playing;

  void dispose();
}

/// The audio type of [bytes], read from their first bytes: `audio/mp4`,
/// `audio/aac` (ADTS), `audio/ogg`, `audio/webm`, `audio/wav` or
/// `audio/mpeg`; else `application/octet-stream`.
String audioMimeType(Uint8List bytes) {
  bool at(int offset, List<int> magic) {
    if (bytes.length < offset + magic.length) return false;
    for (var i = 0; i < magic.length; i++) {
      if (bytes[offset + i] != magic[i]) return false;
    }
    return true;
  }

  if (at(4, const [0x66, 0x74, 0x79, 0x70])) return 'audio/mp4'; // ftyp
  if (at(0, const [0x4F, 0x67, 0x67, 0x53])) return 'audio/ogg'; // OggS
  if (at(0, const [0x1A, 0x45, 0xDF, 0xA3])) return 'audio/webm'; // EBML
  if (at(0, const [0x52, 0x49, 0x46, 0x46]) && at(8, const [0x57, 0x41, 0x56, 0x45])) return 'audio/wav';
  if (at(0, const [0x49, 0x44, 0x33])) return 'audio/mpeg'; // ID3
  if (bytes.length >= 2 && bytes[0] == 0xFF) {
    if ((bytes[1] & 0xF6) == 0xF0) return 'audio/aac'; // ADTS: sync, layer 0
    if ((bytes[1] & 0xE0) == 0xE0) return 'audio/mpeg'; // MPEG audio frame sync
  }
  return 'application/octet-stream';
}
