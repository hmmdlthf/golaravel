// The JSON shapes of pkg/support's user routes (http.go: messageJSON,
// ticketJSON, sent, config).

import 'dart:typed_data';

/// The limits the server checks, from `GET {prefix}/config`.
class SupportConfig {
  const SupportConfig({
    required this.maxMessageLen,
    required this.maxRecordingBytes,
    required this.maxRecordingSeconds,
    required this.voice,
    this.requests = false,
  });

  factory SupportConfig.fromJson(Map<String, dynamic> json) => SupportConfig(
        maxMessageLen: (json['max_message_len'] as num).toInt(),
        maxRecordingBytes: (json['max_recording_bytes'] as num).toInt(),
        maxRecordingSeconds: (json['max_recording_seconds'] as num).toDouble(),
        voice: json['voice'] == true,
        requests: json['requests'] == true,
      );

  /// Longest message, in Unicode code points (`text.runes.length`).
  final int maxMessageLen;

  /// Largest voice note, in bytes.
  final int maxRecordingBytes;

  /// Longest voice note, in seconds.
  final double maxRecordingSeconds;

  /// Whether the server accepts voice notes.
  final bool voice;

  /// Whether the server lists what the user asked for (`GET /requests`).
  final bool requests;
}

/// One question the assistant asks, with the answers it suggests.
class SupportQuestion {
  const SupportQuestion({required this.text, this.options = const [], this.multiple = false});

  factory SupportQuestion.fromJson(Map<String, dynamic> json) => SupportQuestion(
        text: json['text'] as String? ?? '',
        options: List.unmodifiable([for (final o in (json['options'] as List?) ?? const []) o as String]),
        multiple: json['multiple'] == true,
      );

  final String text;

  /// The suggested answers; empty when the user can only type one.
  final List<String> options;

  /// Several options may be chosen.
  final bool multiple;
}

/// A bug report or feature request the user made, and how far it is.
class SupportRequest {
  const SupportRequest({
    required this.id,
    required this.ticketId,
    required this.kind,
    required this.summary,
    required this.state,
    required this.step,
    required this.steps,
    required this.createdAt,
    required this.updatedAt,
    this.reason,
  });

  factory SupportRequest.fromJson(Map<String, dynamic> json) => SupportRequest(
        id: json['id'] as String,
        ticketId: json['ticket_id'] as String? ?? '',
        kind: json['kind'] as String? ?? '',
        summary: json['summary'] as String? ?? '',
        state: json['state'] as String? ?? '',
        step: (json['step'] as num?)?.toInt() ?? 0,
        steps: (json['steps'] as num?)?.toInt() ?? 0,
        createdAt: DateTime.parse(json['created_at'] as String),
        updatedAt: DateTime.parse(json['updated_at'] as String),
        reason: _nonEmpty(json['reason']),
      );

  final String id;

  /// The conversation the request was made in.
  final String ticketId;

  /// `bug` or `feature`.
  final String kind;
  final String summary;

  /// `pending`, `with_developer`, `accepted`, `quoted`, `agreed`,
  /// `in_progress`, `done` or `rejected`.
  final String state;

  /// The last step reached, 1 to [steps]: sent, with the developers,
  /// planned, in progress, done.
  final int step;
  final int steps;

  /// Why it was declined.
  final String? reason;
  final DateTime createdAt;
  final DateTime updatedAt;

  bool get isBug => kind == 'bug';
  bool get isDone => state == 'done';
  bool get isRejected => state == 'rejected';
}

/// One message of a ticket.
class SupportMessage {
  const SupportMessage({
    required this.id,
    required this.ticketId,
    required this.senderType,
    required this.senderName,
    required this.content,
    required this.createdAt,
    this.senderRole,
    this.recordingId,
    this.intro = '',
    this.questions = const [],
  });

  /// Reads the server's form. Its `audio_url` is ignored: it carries the
  /// prefix of whichever mount broadcast it; use
  /// `SupportClient.recording` with [recordingId] instead.
  factory SupportMessage.fromJson(Map<String, dynamic> json) => SupportMessage(
        id: json['id'] as String,
        ticketId: json['ticket_id'] as String? ?? '',
        senderType: json['sender_type'] as String? ?? '',
        senderName: json['sender_name'] as String? ?? '',
        content: json['content'] as String? ?? '',
        createdAt: DateTime.parse(json['created_at'] as String),
        senderRole: _nonEmpty(json['sender_role']),
        recordingId: _nonEmpty(json['recording_id']),
        intro: json['intro'] as String? ?? '',
        questions: List.unmodifiable([
          for (final q in (json['questions'] as List?) ?? const [])
            SupportQuestion.fromJson((q as Map).cast<String, dynamic>()),
        ]),
      );

  final String id;
  final String ticketId;

  /// `user`, `ai`, `agent` or `system`.
  final String senderType;
  final String senderName;
  final String? senderRole;
  final String content;

  /// The questions the assistant's message asks; [content] holds them as
  /// text too. Empty for any other message.
  final List<SupportQuestion> questions;

  /// What [content] says before [questions].
  final String intro;

  /// Set when the message is a voice note.
  final String? recordingId;
  final DateTime createdAt;

  bool get isUser => senderType == 'user';
  bool get isAi => senderType == 'ai';
  bool get isAgent => senderType == 'agent';
  bool get isSystem => senderType == 'system';
  bool get hasAudio => recordingId != null;
}

/// How far a message of the user got: stored (one tick), on the support
/// team's screen (two ticks) or seen (two blue ticks).
enum SupportTick { sent, delivered, read }

/// How far each side of a conversation got: when the newest message that
/// reached it, and the newest it saw, were written. Null means none yet.
class SupportReceipts {
  const SupportReceipts({this.userDeliveredAt, this.userReadAt, this.staffDeliveredAt, this.staffReadAt});

  factory SupportReceipts.fromJson(Map<String, dynamic> json) {
    DateTime? at(String key) => DateTime.tryParse(json[key] as String? ?? '');
    return SupportReceipts(
      userDeliveredAt: at('user_delivered_at'),
      userReadAt: at('user_read_at'),
      staffDeliveredAt: at('staff_delivered_at'),
      staffReadAt: at('staff_read_at'),
    );
  }

  final DateTime? userDeliveredAt;
  final DateTime? userReadAt;
  final DateTime? staffDeliveredAt;
  final DateTime? staffReadAt;

  /// The later of each time: receipts never move back, in whatever order
  /// they arrive.
  SupportReceipts merge(SupportReceipts o) => SupportReceipts(
        userDeliveredAt: _later(userDeliveredAt, o.userDeliveredAt),
        userReadAt: _later(userReadAt, o.userReadAt),
        staffDeliveredAt: _later(staffDeliveredAt, o.staffDeliveredAt),
        staffReadAt: _later(staffReadAt, o.staffReadAt),
      );

  static DateTime? _later(DateTime? a, DateTime? b) => a == null || (b != null && b.isAfter(a)) ? b : a;
}

/// A support conversation.
class SupportTicket {
  SupportTicket({
    required this.id,
    required this.subject,
    required this.mode,
    required this.status,
    required this.createdAt,
    required this.updatedAt,
    this.receipts,
    List<SupportMessage> messages = const [],
  }) : messages = List.unmodifiable(messages);

  /// Reads the server's form. The ticket list carries no messages.
  factory SupportTicket.fromJson(Map<String, dynamic> json) => SupportTicket(
        id: json['id'] as String,
        subject: json['subject'] as String? ?? '',
        mode: json['mode'] as String? ?? '',
        status: json['status'] as String? ?? '',
        createdAt: DateTime.parse(json['created_at'] as String),
        updatedAt: DateTime.parse(json['updated_at'] as String),
        receipts: json['receipts'] is Map
            ? SupportReceipts.fromJson((json['receipts'] as Map).cast<String, dynamic>())
            : null,
        messages: [
          for (final m in (json['messages'] as List?) ?? const [])
            SupportMessage.fromJson((m as Map).cast<String, dynamic>()),
        ],
      );

  final String id;
  final String subject;

  /// `ai` or `live` (a person answers).
  final String mode;

  /// `open`, `pending`, `escalated`, `resolved` or `closed`.
  final String status;
  final DateTime createdAt;
  final DateTime updatedAt;

  /// How far each side got; null when the server does not keep it.
  final SupportReceipts? receipts;

  /// Oldest first; empty in the ticket list.
  final List<SupportMessage> messages;

  bool get isLive => mode == 'live';
  bool get isClosed => status == 'resolved' || status == 'closed';

  /// A copy with a new mode or status, e.g. after a send answer, or with new
  /// receipts.
  SupportTicket copyWith({String? mode, String? status, SupportReceipts? receipts}) => SupportTicket(
        id: id,
        subject: subject,
        mode: mode ?? this.mode,
        status: status ?? this.status,
        createdAt: createdAt,
        updatedAt: updatedAt,
        receipts: receipts ?? this.receipts,
        messages: messages,
      );
}

/// The answer to a message or voice note sent, or a ticket created.
class SendResult {
  const SendResult({
    required this.mode,
    required this.status,
    this.message,
    this.reply,
    this.notice,
    this.ticket,
    this.walk,
  });

  factory SendResult.fromJson(Map<String, dynamic> json) {
    final t = json['ticket'];
    final state = t is Map ? t : const {};
    return SendResult(
      message: _message(json['message']),
      reply: _message(json['reply']),
      notice: _message(json['notice']),
      mode: state['mode'] as String? ?? '',
      status: state['status'] as String? ?? '',
      // A created ticket comes whole; a send answer carries only its state.
      ticket: t is Map && t['id'] != null ? SupportTicket.fromJson(t.cast<String, dynamic>()) : null,
      walk: _walk(json['walk']),
    );
  }

  /// The message stored for the user; null when a ticket was created (it is
  /// in [ticket]'s messages).
  final SupportMessage? message;

  /// The AI's answer, if it answered.
  final SupportMessage? reply;

  /// The system's line after [reply], when the AI handed over to a person.
  final SupportMessage? notice;

  /// The ticket's mode and status after the turn.
  final String mode;
  final String status;

  /// The whole ticket, when one was created.
  final SupportTicket? ticket;

  /// The walkthrough the answer started or continued, if any.
  final SupportWalk? walk;
}

/// A walkthrough of one screen, as a chat answer or the guide's routes
/// carry it (pkg/support GuideWalk, plus `need` from pkg/guide).
class SupportWalk {
  const SupportWalk({
    required this.id,
    required this.rev,
    required this.screen,
    required this.title,
    required this.path,
    required this.mode,
    required this.state,
    this.need = const [],
  });

  factory SupportWalk.fromJson(Map<String, dynamic> json) => SupportWalk(
        id: json['id'] as String,
        rev: (json['rev'] as num?)?.toInt() ?? 0,
        screen: json['screen'] as String? ?? '',
        title: json['title'] as String? ?? '',
        path: json['path'] as String? ?? '',
        mode: json['mode'] as String? ?? '',
        state: json['state'] as String? ?? '',
        need: List.unmodifiable([for (final k in (json['need'] as List?) ?? const []) k as String]),
      );

  final String id;

  /// Grows on every start or continue: a new rev plans again.
  final int rev;

  /// The screen's key.
  final String screen;
  final String title;

  /// The screen's route path, e.g. `/invoices/new`.
  final String path;

  /// `guide` (the user acts) or `do` (the guide acts).
  final String mode;

  /// `active`, `paused`, or how it ended.
  final String state;

  /// The control keys a paused walk waits for. Only `GET /walk` and the mode
  /// route carry it; empty in a chat answer.
  final List<String> need;

  /// The walk still runs: active or paused.
  bool get isOpen => state == 'active' || state == 'paused';
}

/// A voice note to send.
class RecordedAudio {
  const RecordedAudio({required this.bytes, required this.mimeType, required this.duration});

  final Uint8List bytes;

  /// An `audio/*` type, e.g. `audio/mp4` or `audio/webm;codecs=opus`.
  final String mimeType;
  final Duration duration;
}

SupportWalk? _walk(Object? v) => v is Map ? SupportWalk.fromJson(v.cast<String, dynamic>()) : null;

SupportMessage? _message(Object? v) => v is Map ? SupportMessage.fromJson(v.cast<String, dynamic>()) : null;

String? _nonEmpty(Object? v) => v is String && v.isNotEmpty ? v : null;
