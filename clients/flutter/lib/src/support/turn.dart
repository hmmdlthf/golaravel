// What a send reports while the assistant answers it, and what the chat
// keeps of it.

import 'models.dart';

/// Something that happened while the server answered a send, from the
/// `onProgress` of `SupportClient.createTicket`, `sendMessage` and
/// `sendVoice`.
sealed class SupportProgress {
  const SupportProgress();
}

/// The server stored the user's message; from here on it finishes the answer
/// even when the connection breaks. A new ticket can be read only once the
/// send has answered.
class SupportStored extends SupportProgress {
  const SupportStored({required this.message, required this.ticketId, required this.mode, required this.status});

  final SupportMessage message;
  final String ticketId;
  final String mode;
  final String status;
}

/// The assistant started on something, e.g. looking in the help pages.
class SupportStep extends SupportProgress {
  const SupportStep(this.kind, this.label);

  /// `thinking`, or the name of the tool at work.
  final String kind;

  /// What to show, in the ticket's language.
  final String label;
}

/// The next piece of the answer.
class SupportText extends SupportProgress {
  const SupportText(this.text);

  final String text;
}

/// The text so far was not the answer yet: forget it.
class SupportTextCleared extends SupportProgress {
  const SupportTextCleared();
}

/// What the assistant did for an answer, and how long it took.
class SupportWork {
  const SupportWork(this.steps, this.elapsed);

  final List<SupportStep> steps;
  final Duration elapsed;
}

/// An answer on its way: what the assistant did so far and what it wrote.
/// The last of [steps] is what it is doing now, until [text] starts.
class SupportTurn {
  SupportTurn({required this.startedAt});

  final DateTime startedAt;

  List<SupportStep> get steps => List.unmodifiable(_steps);
  final _steps = <SupportStep>[];

  /// The answer as far as it is written.
  String get text => _text;
  String _text = '';

  /// How long the assistant worked before [text] started; null until then.
  Duration? get worked => _worked;
  Duration? _worked;

  /// The user asked to stop it.
  bool stopping = false;

  /// The stored answer is in the thread.
  bool answered = false;

  /// Takes in [p].
  void apply(SupportProgress p) {
    switch (p) {
      case SupportStep():
        final last = _steps.lastOrNull;
        // The chat shows "thinking" before the server says so.
        final again = last != null && last.kind == p.kind && (p.kind == 'thinking' || last.label == p.label);
        if (!again) _steps.add(p);
      case SupportText(:final text):
        _text += text;
        _worked ??= DateTime.now().difference(startedAt);
      case SupportTextCleared():
        _text = '';
        _worked = null;
      case SupportStored():
        break;
    }
  }

  /// What was done, to keep with the answer; null without a step.
  SupportWork? get work =>
      _steps.isEmpty ? null : SupportWork(steps, _worked ?? DateTime.now().difference(startedAt));
}
