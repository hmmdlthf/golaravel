// The support chat's voice notes, without widgets: whether the mic shows,
// the recording in progress, and playback. It lives as long as the
// SupportChat, so a refusal and fetched recordings outlast a thread.

import 'dart:async';

import 'package:flutter/foundation.dart';

import '../errors.dart';
import 'client.dart';
import 'controller.dart';
import 'models.dart';
import 'voice.dart';

/// Voice notes for one SupportChat. Listeners run on every change.
class SupportVoice extends ChangeNotifier {
  SupportVoice({required this.client, required this.recorder, required this.player}) {
    _playingSub = player.playing.listen(_onPlaying);
  }

  final SupportClient client;
  final VoiceRecorder recorder;
  final VoicePlayer player;

  /// A recording stops itself this long before the server's limit, so the
  /// recorder's own measure of its length stays within it.
  static const stopMargin = Duration(milliseconds: 250);

  bool? _supported;
  bool _checking = false;
  bool _refused = false;
  bool _denied = false;

  bool _starting = false;
  bool _recording = false;
  bool _stopping = false;
  int _elapsed = 0;
  String? _problem;
  SupportChatController? _recordingFor;
  Timer? _tick;
  Timer? _limit;

  /// Bumped when a recording is cancelled, so its late steps are dropped.
  int _session = 0;

  /// Fetched recordings, by recording id.
  final _bytes = <String, Uint8List>{};
  String? _playingId;

  /// [_playingId] was just asked to play: a "stopped" now is the previous
  /// recording's, not this one's.
  bool _awaitingStart = false;
  final _failed = <String>{};
  late final StreamSubscription<bool> _playingSub;
  bool _disposed = false;

  /// The server refused a voice note with `voice_unavailable`: no mic for
  /// the rest of this chat's life.
  bool get refused => _refused;

  /// The user denied microphone permission: no mic for the rest of this
  /// chat's life.
  bool get denied => _denied;

  /// The recorder is starting, or a stopped recording is being read and
  /// handed to the controller: the mic waits.
  bool get busy => _starting || _stopping;

  /// A recording is in progress.
  bool get recording => _recording;

  /// Whole seconds recorded so far.
  int get elapsed => _elapsed;

  /// Why the last recording was not made or sent, as a text key
  /// (`mic_denied`, `recording_too_large`, `recording_too_long` or `error`).
  String? get problem => _problem;

  /// Recording [recordingId] is playing (or about to).
  bool isPlaying(String recordingId) => _playingId == recordingId;

  /// Recording [recordingId] could not be fetched or played.
  bool playFailed(String recordingId) => _failed.contains(recordingId);

  /// Whether the mic shows in [c]'s thread: the server takes voice notes,
  /// the conversation exists, voice was not refused, microphone permission
  /// was not denied, and the recorder is supported. The recorder is asked
  /// (once) only when the rest holds; that never asks the user anything.
  bool micFor(SupportChatController c) {
    final cfg = c.config;
    if (cfg == null || !cfg.voice || c.current == null || _refused || _denied) return false;
    final known = _supported;
    if (known != null) return known;
    if (!_checking) {
      _checking = true;
      unawaited(_check());
    }
    return false;
  }

  /// Asks for microphone permission, then starts recording for [c]'s open
  /// ticket. It stops itself at the server's length limit. A denial sets
  /// [problem] to `mic_denied` and hides the mic for good.
  Future<void> startRecording(SupportChatController c) async {
    final cfg = c.config;
    if (busy || _recording || cfg == null) return;
    final session = _session;
    _starting = true;
    _problem = null;
    _notify();
    try {
      final granted = await recorder.requestPermission();
      if (session != _session) return;
      if (!granted) {
        _starting = false;
        _denied = true;
        _problem = 'mic_denied';
        _notify();
        return;
      }
      await recorder.start();
    } catch (_) {
      if (session != _session) return;
      _starting = false;
      _problem = 'error';
      _notify();
      return;
    }
    if (session != _session) {
      // Cancelled (or disposed) while the recorder started.
      _cancelRecorder();
      return;
    }
    _starting = false;
    _recording = true;
    _recordingFor = c;
    _elapsed = 0;
    _tick = Timer.periodic(const Duration(seconds: 1), (_) {
      _elapsed++;
      _notify();
    });
    final limit = Duration(milliseconds: (cfg.maxRecordingSeconds * 1000).round()) - stopMargin;
    _limit = Timer(limit.isNegative ? Duration.zero : limit, () => unawaited(stopRecording()));
    _notify();
  }

  /// Stops recording, then sends the voice note, or sets [problem] when it
  /// is over a limit or nothing was recorded. The mic waits ([busy]) until
  /// the voice note is handed to the controller.
  Future<void> stopRecording() async {
    final c = _recordingFor;
    if (!_recording || c == null) return;
    final session = _session;
    _endRecording();
    _stopping = true;
    _notify();
    try {
      await _finish(c, session);
    } finally {
      if (session == _session) {
        _stopping = false;
        _notify();
      }
    }
  }

  Future<void> _finish(SupportChatController c, int session) async {
    RecordedAudio? audio;
    try {
      audio = await recorder.stop();
    } catch (_) {
      audio = null;
    }
    if (session != _session) return;
    if (audio == null) {
      _problem = 'error';
      return;
    }
    final limit = c.checkAudio(audio);
    if (limit != null) {
      _problem = limit == LimitProblem.recordingTooLarge ? 'recording_too_large' : 'recording_too_long';
      return;
    }
    await c.sendVoice(audio);
    if (_disposed) return;
    noteResult(c.thread.where((e) => identical(e.audio, audio)).firstOrNull);
  }

  /// Looks at a voice note's send: a `voice_unavailable` refusal hides the
  /// mic for good.
  void noteResult(ChatEntry? e) {
    if (e == null || e.state != EntryState.failed || _refused) return;
    final err = e.error;
    if (err is GoLaravelHttpError && err.code == 'voice_unavailable') {
      _refused = true;
      _notify();
    }
  }

  /// The thread goes away: playback stops, a recording in progress (or
  /// being stopped) is thrown away and the [problem] cleared, so nothing
  /// from this thread shows in the next. Does not notify (the thread's
  /// widgets are going).
  void leaveThread() {
    _problem = null;
    if (_playingId != null) {
      _playingId = null;
      unawaited(_quietly(player.stop()));
    }
    if (!_starting && !_recording && !_stopping) return;
    _session++;
    _starting = false;
    _stopping = false;
    _endRecording();
    _cancelRecorder();
  }

  /// Plays recording [recordingId], fetched with the client's headers and
  /// kept for next time; stops it when it is the one playing. One plays at
  /// a time.
  Future<void> toggle(String recordingId) async {
    if (_playingId == recordingId) {
      _playingId = null;
      _notify();
      await _quietly(player.stop());
      return;
    }
    _failed.remove(recordingId);
    _playingId = recordingId;
    _awaitingStart = true;
    _notify();
    try {
      final bytes = _bytes[recordingId] ??= await client.recording(recordingId);
      if (_disposed || _playingId != recordingId) return;
      await player.play(bytes, audioMimeType(bytes));
    } catch (_) {
      if (_disposed || _playingId != recordingId) return;
      _playingId = null;
      _failed.add(recordingId);
      _notify();
    }
  }

  @override
  void dispose() {
    leaveThread();
    _disposed = true;
    unawaited(_playingSub.cancel());
    super.dispose();
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  Future<void> _check() async {
    bool ok;
    try {
      ok = await recorder.supported();
    } catch (_) {
      ok = false;
    }
    _supported = ok;
    _notify();
  }

  void _endRecording() {
    _tick?.cancel();
    _limit?.cancel();
    _tick = null;
    _limit = null;
    _recording = false;
    _recordingFor = null;
  }

  void _cancelRecorder() => unawaited(_quietly(recorder.cancel()));

  void _onPlaying(bool on) {
    if (_playingId == null) return;
    if (on) {
      _awaitingStart = false;
    } else if (!_awaitingStart) {
      _playingId = null;
      _notify();
    }
  }

  /// Awaits [f], ignoring its failure: stopping something already gone.
  static Future<void> _quietly(Future<void> f) async {
    try {
      await f;
    } catch (_) {
      // Nothing left to stop.
    }
  }
}
