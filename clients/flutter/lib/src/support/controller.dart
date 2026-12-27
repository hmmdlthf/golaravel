// The support chat's state, without widgets: the ticket list, the open
// thread, sends in flight and live updates. SupportChat is built on it.

import 'dart:async';
import 'dart:collection';

import 'package:flutter/foundation.dart';

import '../errors.dart';
import 'client.dart';
import 'events.dart';
import 'models.dart';
import 'texts.dart';
import 'turn.dart';

/// Where a thread entry's send stands.
enum EntryState { sending, sent, failed }

/// Why a text or voice note cannot be sent.
enum LimitProblem { empty, tooLong, recordingTooLarge, recordingTooLong }

/// One line of the thread: a server message, or the user's text or voice
/// note being sent or failed.
class ChatEntry {
  ChatEntry._(this._key, this._state, {SupportMessage? message, this.text, this.audio}) : _message = message;

  /// Something the server does not have: the start of an answer the user
  /// stopped ([sender] `ai`), or the line that says so (`system`).
  ChatEntry._local(String key, String sender, String text)
      : this._(key, EntryState.sent,
            message: SupportMessage(
                id: key, ticketId: '', senderType: sender, senderName: '', content: text, createdAt: DateTime.now()));

  String _key;
  SupportMessage? _message;
  EntryState _state;
  Object? _error;

  /// The message id once the server stored it, else a local id.
  String get key => _key;

  /// The stored message; null until the server stored it. A send still
  /// waiting for its answer has it once its copy arrived by event or resync.
  SupportMessage? get message => _message;

  /// The text the user sent, kept so a failed send can be retried.
  final String? text;

  /// The voice note the user sent, kept so a failed send can be retried.
  final RecordedAudio? audio;

  EntryState get state => _state;

  /// What the assistant did for this answer, when it was written while the
  /// chat was open.
  SupportWork? get work => _work;
  SupportWork? _work;

  /// Why the send failed.
  Object? get error => _error;

  /// Seconds to wait before retrying, when the server rate-limited the send.
  int? get retryAfter {
    final e = _error;
    return e is GoLaravelHttpError ? e.retryAfter : null;
  }

  void _sent(SupportMessage? m) {
    if (m != null) {
      _key = m.id;
      _message = m;
    }
    _state = EntryState.sent;
    _error = null;
  }

  /// The server stored this entry as [m], seen by event or resync before
  /// (or after a failed) send answer: it takes [m]'s id, and a failed entry
  /// is sent.
  void _stored(SupportMessage m) {
    _key = m.id;
    _message = m;
    if (_state == EntryState.failed) _sent(m);
  }

  /// Gives up the server message it took for its own: takes [other]'s
  /// instead, or none (back to [localKey]) when [other] has none.
  void _swapStored(ChatEntry other, String localKey) {
    _message = other._message;
    _key = _message?.id ?? localKey;
  }
}

/// A turn of the assistant and what it answers.
class _Turn {
  _Turn({required this.shown, this.entry, this.question, this.ticketId});

  final SupportTurn shown;

  /// The send that waits for the answer; null when it was sent elsewhere.
  final ChatEntry? entry;

  /// The stored question; null until the server stored it.
  SupportMessage? question;
  String? ticketId;

  /// No send waits for this answer any more: it comes with the live updates.
  bool waiting = false;
  Timer? timer;
  final _abort = Completer<void>();

  /// Drops the connection the answer comes over.
  void leave() {
    timer?.cancel();
    if (!_abort.isCompleted) _abort.complete();
  }
}

/// How long a stored question waits for an answer whose connection broke.
const _awaitAnswer = Duration(minutes: 2);

/// How long after its last message a conversation is still the current one.
const _resumeWithin = Duration(hours: 12);

/// The support chat's state for one user. Listeners run on every change.
///
/// [start] loads the limits and the ticket list; [open] shows a ticket and
/// follows its live updates; [send] starts a ticket when none is open.
/// Failures never throw: they land in [error], or on the failed
/// [ChatEntry].
class SupportChatController extends ChangeNotifier {
  SupportChatController({required this.client, this.language = 'en'});

  final SupportClient client;

  /// The language new tickets and voice notes are in, e.g. `ar`.
  final String language;

  /// The server's limits; null until [start] loads them. The composer stays
  /// disabled until then.
  SupportConfig? get config => _config;
  SupportConfig? _config;

  /// The user's tickets, newest first.
  List<SupportTicket> get tickets => _tickets;
  List<SupportTicket> _tickets = const [];

  /// What the user asked for, newest first; empty until [loadRequests].
  List<SupportRequest> get requests => _requests;
  List<SupportRequest> _requests = const [];

  /// [loadRequests] is loading, or its last run failed.
  bool get requestsLoading => _requestsLoading;
  bool _requestsLoading = false;
  Object? get requestsError => _requestsError;
  Object? _requestsError;

  /// The open ticket; null for a new conversation. Its `isLive` tells
  /// whether a person answers.
  SupportTicket? get current => _current;
  SupportTicket? _current;

  /// The conversation to go on with when the chat opens: the newest that a
  /// person still answers in or that is less than 12 hours old, if any.
  SupportTicket? get recent {
    final now = DateTime.now();
    final open = _tickets
        .where((t) =>
            t.status != 'closed' &&
            ((t.isLive && t.status != 'resolved') || now.difference(t.updatedAt) < _resumeWithin))
        .toList()
      ..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
    return open.firstOrNull;
  }

  /// The answer being written; null when none is, and while a person
  /// answers. [thread] has the stored answer once it is `answered`.
  SupportTurn? get turn => _turn?.shown;
  _Turn? _turn;

  /// The question whose answer did not arrive, and why. [askAgain] asks it
  /// once more.
  SupportMessage? get unanswered => _unanswered;
  SupportMessage? _unanswered;
  Object? get unansweredError => _unansweredError;
  Object? _unansweredError;

  /// What an answer the user stopped left behind, until the server's own
  /// copy comes.
  List<ChatEntry> _halted = const [];

  /// The last text the user sent, unless it was a voice note.
  String? get lastQuestion {
    final e = _thread.where((e) => e.message?.isUser ?? true).lastOrNull;
    return e == null || e.audio != null || (e.message?.hasAudio ?? false) ? null : e.text ?? e.message?.content;
  }

  final List<ChatEntry> _thread = [];
  late final List<ChatEntry> _threadView = UnmodifiableListView(_thread);

  /// The open thread, oldest first: a read-only view that follows changes.
  List<ChatEntry> get thread => _threadView;

  /// [start] or [open] is loading.
  bool get loading => _starting || _opening;
  bool _starting = false;
  bool _opening = false;

  /// The last [start] failed, on the limits or on the ticket list; starting
  /// again retries both.
  bool get startFailed => _startFailed;
  bool _startFailed = false;

  /// The last failure of [start], [open], [talkToPerson] or the live updates.
  Object? get error => _error;
  Object? _error;

  /// Live updates arrive. False before the first, and after a drop or an
  /// error.
  bool get connected => _connected;
  bool _connected = false;

  /// The open thread's live updates have reported in: a connection event or
  /// an error arrived. Until then a false [connected] means "not yet", not
  /// "dropped".
  bool get connectionKnown => _connectionKnown;
  bool _connectionKnown = false;

  /// The open thread's live updates have stopped for good: the stream
  /// ended, e.g. on 401, 403 or 404. Nothing reconnects until the thread is
  /// opened again.
  bool get streamEnded => _streamEnded;
  bool _streamEnded = false;

  /// The last walkthrough an answer in this thread carried; an answer
  /// without one keeps it. Null after the thread changes.
  SupportWalk? get walk => _walk;
  SupportWalk? _walk;

  /// A guide runs walks in this app (`SupportGuide` sets it). While it is
  /// set, [walkNotice] stays off.
  bool get guideAttached => _guideAttached;
  bool _guideAttached = false;
  set guideAttached(bool v) {
    if (v == _guideAttached) return;
    _guideAttached = v;
    _notify();
  }

  /// An answer started a walkthrough and no guide is attached to run it:
  /// the chat says it works in the web app.
  bool get walkNotice => _walk != null && !_guideAttached;

  /// The open thread is on screen, so what arrives is seen. The chat's view
  /// sets it; without a view, a person's message only counts as delivered.
  bool get viewing => _viewing;
  bool _viewing = false;
  set viewing(bool v) {
    _viewing = v;
    _acknowledge();
  }

  /// The last receipt sent, so one is not sent twice while it is on its way.
  (String, bool)? _acked;

  /// How far the user's entry [e] got; null for anyone else's message, one
  /// not stored yet, and when the server does not keep receipts. A message
  /// that was answered was read.
  SupportTick? tickOf(ChatEntry e) {
    final m = e.message;
    final r = _current?.receipts;
    if (m == null || !m.isUser || r == null || e.state != EntryState.sent) return null;
    bool reached(DateTime? at) => at != null && !at.isBefore(m.createdAt);
    final answered = _thread.any((x) {
      final a = x.message;
      return a != null && (a.isAi || a.isAgent) && a.createdAt.isAfter(m.createdAt);
    });
    if (answered || reached(r.staffReadAt)) return SupportTick.read;
    return reached(r.staffDeliveredAt) ? SupportTick.delivered : SupportTick.sent;
  }

  /// Tells the server that a person's newest message arrived or, while
  /// [viewing], was seen. A failure is tried again with the next update.
  void _acknowledge() {
    final t = _current;
    final r = t?.receipts;
    if (_disposed || t == null || r == null) return;
    final m = _thread.reversed.map((e) => e.message).where((m) => m != null && m.isAgent).firstOrNull;
    if (m == null) return;
    final at = _viewing ? r.userReadAt : r.userDeliveredAt;
    if (at != null && !at.isBefore(m.createdAt)) return;
    if (_acked == (m.id, true) || _acked == (m.id, _viewing)) return;
    final ack = _acked = (m.id, _viewing);
    unawaited(client.markReceipt(t.id, m.id, read: _viewing).then((_) {}, onError: (_) {
      if (_acked == ack) _acked = null;
    }));
  }

  StreamSubscription<TicketEvent>? _sub;

  /// Bumped when the thread changes to another ticket (or none), so late
  /// answers for the old one are dropped.
  int _gen = 0;
  int _local = 0;
  bool _disposed = false;

  /// The ticket being created by the first send, so a second send waits for
  /// it instead of creating another.
  Future<void>? _creating;

  /// Loads [config], then [tickets].
  Future<void> start() async {
    _starting = true;
    _startFailed = false;
    _error = null;
    _notify();
    try {
      _config = await client.config();
      _notify();
      _tickets = await client.tickets();
    } catch (e) {
      _error = e;
      _startFailed = true;
    }
    _starting = false;
    _notify();
  }

  /// Loads [tickets] again. A failure keeps the ones shown.
  Future<void> loadTickets() async {
    try {
      final all = await client.tickets();
      if (_disposed) return;
      _tickets = all;
      _notify();
    } catch (_) {}
  }

  /// Loads [requests] again. Does nothing while it is loading.
  Future<void> loadRequests() async {
    if (_requestsLoading) return;
    _requestsLoading = true;
    _requestsError = null;
    _notify();
    try {
      _requests = await client.requests();
    } catch (e) {
      _requestsError = e;
    }
    _requestsLoading = false;
    _notify();
  }

  /// The assistant's message whose questions wait for an answer: the last
  /// one of the thread, unless a person answers there.
  SupportMessage? get openQuestions {
    final m = _thread.isEmpty ? null : _thread.last.message;
    if (m == null || !m.isAi || m.questions.isEmpty || (_current?.isLive ?? false)) return null;
    return m;
  }

  /// Shows ticket [ticketId] and follows its live updates.
  Future<void> open(String ticketId) async {
    _reset();
    _opening = true;
    _notify();
    final gen = _gen;
    try {
      final t = await client.ticket(ticketId);
      if (gen != _gen || _disposed) return;
      _setCurrent(t);
      _replaceSent(t.messages);
      _subscribe(t.id);
      final last = t.messages.isEmpty ? null : t.messages.last;
      if (last != null && last.isUser && !t.isLive && _age(last) < _awaitAnswer) {
        final turn = _begin(question: last, ticketId: t.id)!;
        turn.waiting = true;
        _giveUpAfter(turn, _awaitAnswer - _age(last), null);
      }
    } catch (e) {
      if (gen != _gen || _disposed) return;
      _error = e;
    }
    _opening = false;
    _notify();
  }

  /// Clears the thread; the next [send] starts a ticket.
  void newConversation() {
    _reset();
    _notify();
  }

  /// Leaves the thread, e.g. back to the ticket list.
  void closeThread() {
    _reset();
    _notify();
  }

  /// What stops [text] from being sent, if anything. Length is counted in
  /// code points, as the server counts it.
  LimitProblem? checkText(String text) {
    if (text.trim().isEmpty) return LimitProblem.empty;
    final max = config?.maxMessageLen;
    if (max != null && text.runes.length > max) return LimitProblem.tooLong;
    return null;
  }

  /// What stops [a] from being sent, if anything.
  LimitProblem? checkAudio(RecordedAudio a) {
    final cfg = config;
    if (cfg == null) return null;
    if (a.bytes.length > cfg.maxRecordingBytes) return LimitProblem.recordingTooLarge;
    if (a.duration.inMilliseconds / 1000 > cfg.maxRecordingSeconds) return LimitProblem.recordingTooLong;
    return null;
  }

  /// Sends [text], starting a ticket when none is open. Does nothing before
  /// [config] is loaded or when [checkText] finds a problem.
  Future<void> send(String text) async {
    if (config == null || checkText(text) != null) return;
    await _deliver(_add(ChatEntry._(_localKey(), EntryState.sending, text: text)));
  }

  /// Sends a voice note to the open ticket. Does nothing with no open
  /// ticket, before [config] is loaded, when voice is off, or when
  /// [checkAudio] finds a problem.
  Future<void> sendVoice(RecordedAudio audio) async {
    final cfg = config;
    if (cfg == null || !cfg.voice || current == null || checkAudio(audio) != null) return;
    await _deliver(_add(ChatEntry._(_localKey(), EntryState.sending, audio: audio)));
  }

  /// Sends a failed entry again.
  Future<void> retry(ChatEntry e) async {
    if (e.state != EntryState.failed || !_thread.contains(e)) return;
    e._state = EntryState.sending;
    e._error = null;
    _notify();
    await _deliver(e);
  }

  /// Stops the answer being written; what is written of it stays.
  Future<void> stop() async {
    final t = _turn;
    if (t == null) return;
    t.shown.stopping = true;
    _notify();
    final id = t.ticketId;
    // Only a stored question has an answer to stop: _progress asks again.
    if (id == null || t.question == null) return;
    var stopped = false;
    try {
      stopped = await client.stopReply(id);
    } catch (_) {}
    if (stopped || !identical(t, _turn) || t.shown.answered) return;
    // Nothing to stop there: another process writes it, or it just ended.
    t.leave();
    _end(t);
    t.entry?._sent(null);
    _halted = [
      if (t.shown.text.isNotEmpty) ChatEntry._local(_localKey(), 'ai', t.shown.text).._work = t.shown.work,
      ChatEntry._local(_localKey(), 'system', supportText(language, 'stopped')),
    ];
    _thread.addAll(_halted);
    _notify();
    if (_current == null) await _reload(id);
  }

  /// Asks [unanswered] once more, unless its answer arrived after all.
  Future<void> askAgain() async {
    final q = _unanswered, ticket = _current;
    if (q == null) return;
    final entry = _thread.where((e) => e.key == q.id).firstOrNull;
    _unanswered = null;
    if (ticket != null) {
      final turn = _begin(question: q, ticketId: ticket.id);
      if (turn == null) return _notify();
      turn.waiting = true;
      _notify();
      try {
        await _reload(ticket.id, rethrows: true);
      } catch (err) {
        if (!_end(turn)) return;
        if (err is! GoLaravelHttpError || err.status != 404) return _fail(q, err);
        _cancel(); // the ticket is gone: start another
        _current = null;
      }
      if (_disposed || turn.shown.answered || (_turn != null && !identical(_turn, turn))) return;
      _end(turn);
    }
    _thread.removeWhere((e) => e.key == q.id);
    final audio = entry?.audio;
    await _deliver(_add(audio != null && _current != null
        ? ChatEntry._(_localKey(), EntryState.sending, audio: audio)
        : ChatEntry._(_localKey(), EntryState.sending, text: q.content)));
  }

  /// Hands the open ticket to a person.
  Future<void> talkToPerson() async {
    final t = current;
    if (t == null) return;
    final gen = _gen;
    try {
      final h = await client.requestHuman(t.id);
      if (gen != _gen || _disposed) return;
      _setCurrent(current!.copyWith(mode: h.mode, status: h.status));
      h.messages.forEach(_addMessage);
    } catch (e) {
      if (gen != _gen || _disposed) return;
      _error = e;
    }
    _notify();
  }

  @override
  void dispose() {
    _disposed = true;
    _turn?.leave();
    _cancel();
    super.dispose();
  }

  void _notify() {
    if (_disposed) return;
    _acknowledge();
    notifyListeners();
  }

  String _localKey() => 'local-${++_local}';

  static Duration _age(SupportMessage m) {
    final age = DateTime.now().difference(m.createdAt);
    return age.isNegative ? Duration.zero : age;
  }

  /// Shows that the assistant is at work; null while a person answers.
  _Turn? _begin({ChatEntry? entry, SupportMessage? question, String? ticketId}) {
    if (_current?.isLive ?? false) return null;
    _unanswered = null;
    _turn?.timer?.cancel();
    return _turn = _Turn(
      shown: SupportTurn(startedAt: DateTime.now())
        ..apply(SupportStep('thinking', supportText(language, 'thinking'))),
      entry: entry,
      question: question,
      ticketId: ticketId,
    );
  }

  /// Ends [t]; false when it is not the turn shown any more.
  bool _end(_Turn? t) {
    if (t == null) return false;
    t.timer?.cancel();
    if (!identical(t, _turn)) return false;
    _turn = null;
    return true;
  }

  void _progress(_Turn? t, ChatEntry e, int gen, SupportProgress p) {
    if (gen != _gen || _disposed) return;
    if (p is SupportStored) {
      if (e.message == null) _markStored(e, p.message);
      if (t != null) {
        t
          ..question = p.message
          ..ticketId = p.ticketId;
        if (t.shown.stopping) unawaited(stop());
      }
    } else if (t != null && !t.shown.answered) {
      t.shown.apply(p);
    }
    _notify();
  }

  /// The answer to [t] may have come with what was just added to the thread:
  /// then it takes the place of the live one.
  void _settle() {
    bool answeredAfter(String? id) {
      if (id == null) return false;
      final at = _thread.indexWhere((e) => e.key == id);
      return at >= 0 && _thread.skip(at + 1).any((e) => (e.message?.isAi ?? false) && !_halted.contains(e));
    }

    if (_halted.isNotEmpty) {
      final at = _thread.indexOf(_halted.first);
      final asked = _thread.take(at < 0 ? 0 : at).where((e) => e.message?.isUser ?? false).lastOrNull;
      if (answeredAfter(asked?.key)) {
        _thread.removeWhere(_halted.contains);
        _halted = const [];
      }
    }
    if (answeredAfter(_unanswered?.id)) _unanswered = null;
    final t = _turn;
    if (t == null || t.shown.answered || !answeredAfter(t.question?.id)) return;
    t.shown.answered = true;
    _thread.lastWhere((e) => e.message?.isAi ?? false)._work = t.shown.work;
    if (t.waiting) _end(t);
  }

  /// Reads ticket [id] again and follows it. Failures count only with
  /// [rethrows].
  Future<void> _reload(String id, {bool rethrows = false}) async {
    final gen = _gen;
    try {
      final t = await client.ticket(id);
      if (gen != _gen || _disposed) return;
      _setCurrent(t);
      _replaceSent(t.messages);
      if (_sub == null) _subscribe(id);
      _notify();
    } catch (_) {
      if (rethrows && gen == _gen && !_disposed) rethrow;
    }
  }

  /// The send of [t]'s stored question failed with [err]. The server
  /// finishes an answer whose connection broke, so that one is waited for.
  Future<void> _recover(_Turn t, Object err) async {
    final q = t.question!, id = t.ticketId;
    if (err is! GoLaravelNetworkError || id == null) {
      _end(t);
      return _fail(q, err);
    }
    t.waiting = true;
    t.shown.apply(const SupportTextCleared());
    _notify();
    _giveUpAfter(t, _awaitAnswer, err);
    await _reload(id);
  }

  void _giveUpAfter(_Turn t, Duration wait, Object? err) {
    t.timer = Timer(wait, () async {
      await _reload(t.ticketId!);
      if (!_end(t)) return;
      err == null ? _notify() : _fail(t.question!, err);
    });
  }

  void _fail(SupportMessage question, Object err) {
    _unanswered = question;
    _unansweredError = err;
    _notify();
  }

  /// Drops the thread and its live updates.
  void _reset() {
    _gen++;
    _turn?.leave();
    _turn = null;
    _unanswered = null;
    _halted = const [];
    _cancel();
    _current = null;
    _thread.clear();
    _connected = false;
    _connectionKnown = false;
    _streamEnded = false;
    _walk = null;
    _acked = null;
    // A failed start stays visible, with its Retry.
    if (!_startFailed) _error = null;
    _opening = false;
  }

  void _cancel() {
    final sub = _sub;
    _sub = null;
    if (sub != null) unawaited(sub.cancel());
  }

  ChatEntry _add(ChatEntry e) {
    _thread.add(e);
    _notify();
    return e;
  }

  /// Adds a server message unless its id is already shown. The user's own
  /// message, broadcast before its send answered (or after the send failed),
  /// joins that entry instead of showing twice.
  void _addMessage(SupportMessage m) {
    if (_thread.any((e) => e.key == m.id)) return;
    final own = _ownEntry(m, _thread);
    if (own != null) {
      own._stored(m);
    } else {
      _thread.add(ChatEntry._(m.id, EntryState.sent, message: m));
    }
    _settle();
  }

  /// The user's entry that [m] is the stored copy of, if any: one not yet
  /// stored that is sending or failed with the same text, or for a voice
  /// note the first sending voice note.
  static ChatEntry? _ownEntry(SupportMessage m, Iterable<ChatEntry> among) {
    if (!m.isUser) return null;
    return among
        .where((e) =>
            e.message == null &&
            (m.hasAudio
                ? e.audio != null && e.state == EntryState.sending
                : e.audio == null && e.state != EntryState.sent && e.text == m.content))
        .firstOrNull;
  }

  /// Replaces every sent entry with [messages], oldest first. Entries being
  /// sent, failed or waiting for an answer stay, after them, unless a message is their stored copy:
  /// then they take its place.
  void _replaceSent(List<SupportMessage> messages) {
    final asked = _turn?.question?.id;
    final pending = _thread.where((e) => e.state != EntryState.sent || e.key == asked).toList();
    final works = {for (final e in _thread) e.key: e._work};
    final sorted = [...messages]..sort((a, b) => a.createdAt.compareTo(b.createdAt));
    _thread.clear();
    for (final m in sorted) {
      if (_thread.any((e) => e.key == m.id)) continue;
      final own = pending.where((e) => e.key == m.id).firstOrNull ?? _ownEntry(m, pending);
      if (own == null) {
        _thread.add(ChatEntry._(m.id, EntryState.sent, message: m).._work = works[m.id]);
        continue;
      }
      pending.remove(own);
      own._stored(m);
      _thread.add(own);
    }
    _thread
      ..addAll(_halted)
      ..addAll(pending);
    _settle();
  }

  /// Makes [t] current, and updates it in [tickets].
  void _setCurrent(SupportTicket t) {
    final was = _current;
    if (was != null && was.id == t.id && was.receipts != null) {
      t = t.copyWith(receipts: t.receipts == null ? was.receipts : was.receipts!.merge(t.receipts!));
    }
    _current = t;
    final i = _tickets.indexWhere((x) => x.id == t.id);
    if (i < 0) {
      _tickets = [t, ..._tickets];
    } else {
      _tickets = [..._tickets]..[i] = t;
    }
  }

  /// [e] was stored as [m]: it takes [m]'s id. A server copy of [m] shown
  /// apart is dropped; another of the user's entries that took [m] for its
  /// own (the same text sent twice, stored out of order) gets [e]'s instead.
  void _markSent(ChatEntry e, SupportMessage? m) {
    _claim(e, m);
    e._sent(m);
  }

  /// [e] was stored as [m] and waits for its answer.
  void _markStored(ChatEntry e, SupportMessage m) {
    _claim(e, m);
    e._stored(m);
  }

  void _claim(ChatEntry e, SupportMessage? m) {
    if (m != null && e.key != m.id) {
      for (final x in _thread.where((x) => !identical(x, e) && x.key == m.id).toList()) {
        if (x.text == null && x.audio == null) {
          _thread.remove(x);
        } else {
          x._swapStored(e, _localKey());
        }
      }
    }
  }

  Future<void> _deliver(ChatEntry e) async {
    final gen = _gen;
    final turn = _begin(entry: e, ticketId: _current?.id);
    _notify();
    void progress(SupportProgress p) => _progress(turn, e, gen, p);
    try {
      final creating = _creating;
      if (current == null && creating != null) {
        await creating; // never fails
        if (gen != _gen || _disposed) return;
      }
      final t = current;
      if (t == null) {
        final done = Completer<void>();
        _creating = done.future;
        try {
          await _create(e, gen, progress, turn?._abort.future);
        } finally {
          _creating = null;
          done.complete();
        }
      } else {
        final r = e.audio != null
            ? await client.sendVoice(t.id, e.audio!,
                language: language, onProgress: progress, abort: turn?._abort.future)
            : await client.sendMessage(t.id, e.text!, onProgress: progress, abort: turn?._abort.future);
        if (gen != _gen || _disposed) return;
        _markSent(e, r.message);
        turn?.question ??= r.message;
        _applyAnswer(r);
      }
      _end(turn);
    } catch (err) {
      if (gen != _gen || _disposed) return;
      final stored = e.message;
      if (stored != null) {
        e._sent(null); // its copy arrived: stored, so not failed
        if (turn != null && identical(turn, _turn) && !turn.shown.answered) {
          turn.question ??= stored;
          return _recover(turn, err);
        }
        _end(turn);
      } else {
        _end(turn);
        e._state = EntryState.failed;
        e._error = err;
      }
    }
    _notify();
  }

  /// Starts a ticket with [e]'s text, then follows it.
  Future<void> _create(
      ChatEntry e, int gen, void Function(SupportProgress) progress, Future<void>? abort) async {
    final r = await client.createTicket(e.text!, language: language, onProgress: progress, abort: abort);
    final t = r.ticket;
    if (t == null) throw GoLaravelHttpError(200, 'bad_response', 'expected a ticket');
    if (gen != _gen || _disposed) {
      _tickets = [t, ...tickets.where((x) => x.id != t.id)];
      return;
    }
    _setCurrent(t);
    final mine = r.message ?? t.messages.where((m) => m.isUser).firstOrNull;
    _markSent(e, mine);
    _turn?.question ??= mine;
    t.messages.forEach(_addMessage);
    _applyAnswer(r);
    _subscribe(t.id);
  }

  /// Applies a send answer: the reply, the ticket's new state, a walk.
  void _applyAnswer(SendResult r) {
    final reply = r.reply;
    if (reply != null) _addMessage(reply);
    final notice = r.notice;
    if (notice != null) _addMessage(notice);
    final t = current;
    if (t != null && (r.mode.isNotEmpty || r.status.isNotEmpty)) {
      _setCurrent(t.copyWith(
        mode: r.mode.isEmpty ? null : r.mode,
        status: r.status.isEmpty ? null : r.status,
      ));
    }
    final w = r.walk;
    if (w != null) _walk = w;
  }

  void _subscribe(String ticketId) {
    _cancel();
    _streamEnded = false;
    final gen = _gen;
    _sub = client.events(ticketId).listen(
      (e) {
        if (gen != _gen || _disposed) return;
        _onEvent(e);
        _notify();
      },
      onError: (Object err) {
        if (gen != _gen || _disposed) return;
        _connected = false;
        _connectionKnown = true;
        _streamEnded = true;
        _error = err;
        _notify();
      },
      onDone: () {
        if (gen != _gen || _disposed) return;
        _connected = false;
        _streamEnded = true;
        _notify();
      },
    );
  }

  void _onEvent(TicketEvent e) {
    switch (e) {
      case MessageEvent(:final message):
        _addMessage(message);
      case TicketStateEvent(:final mode, :final status):
        final t = current;
        if (t != null) _setCurrent(t.copyWith(mode: mode, status: status));
      case ReceiptsEvent(:final receipts):
        final t = current;
        if (t != null) _setCurrent(t.copyWith(receipts: receipts));
      case ResyncEvent(:final ticket):
        _setCurrent(ticket);
        _replaceSent(ticket.messages);
      case ConnectionEvent(:final live):
        _connected = live;
        _connectionKnown = true;
    }
  }
}
