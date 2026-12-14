// The JSON shapes of pkg/guide's routes (guide.go: Control, Page, Step,
// Plan; http.go: showWalk, actionJSON).

import '../support/models.dart';

/// Which walks the server offers this user: both modes, guide only, or none.
enum GuideSwitch { all, guide, off }

/// The answer of `GET {prefix}/walk`.
class GuideState {
  const GuideState({required this.sw, required this.labels, required this.lang, this.walk});

  factory GuideState.fromJson(Map<String, dynamic> json) {
    final w = json['walk'];
    return GuideState(
      sw: switch (json['switch']) { 'all' => GuideSwitch.all, 'off' => GuideSwitch.off, _ => GuideSwitch.guide },
      walk: w is Map ? SupportWalk.fromJson(w.cast<String, dynamic>()) : null,
      labels: Map.unmodifiable({
        for (final e in ((json['labels'] as Map?) ?? const {}).entries) e.key as String: e.value as String,
      }),
      lang: json['lang'] as String? ?? '',
    );
  }

  /// The switch for this user.
  final GuideSwitch sw;

  /// The user's walk on their open ticket, if any.
  final SupportWalk? walk;

  /// The overlay's texts in [lang], by name.
  final Map<String, String> labels;
  final String lang;
}

/// One control of the screen, as the plan request reports it.
class GuideControl {
  const GuideControl({
    required this.key,
    required this.label,
    required this.kind,
    this.choices = const [],
    this.commit = false,
    this.private = false,
  });

  /// 1 to 64 of `A-Z a-z 0-9 _ . : -`, unique on the screen.
  final String key;
  final String label;

  /// e.g. `text`, `number`, `select`, `checkbox`, `button`, `link`, `custom`.
  final String kind;

  /// A select's options; empty for other kinds.
  final List<String> choices;

  /// Pressing it saves, sends or deletes.
  final bool commit;

  /// Its value is never read, written or sent.
  final bool private;

  /// The server's form: empty [choices] and false flags are left out.
  Map<String, Object?> toJson() => {
        'key': key,
        'label': label,
        'kind': kind,
        if (choices.isNotEmpty) 'choices': choices,
        if (commit) 'commit': true,
        if (private) 'private': true,
      };
}

/// The screen as the plan request reports it.
class GuidePage {
  GuidePage({required this.path, required List<GuideControl> controls, List<String> done = const [], this.status = ''})
      : controls = List.unmodifiable(controls),
        done = List.unmodifiable(done);

  /// The current route path, without query or fragment.
  final String path;
  final List<GuideControl> controls;

  /// Keys of the controls already handled in this walk.
  final List<String> done;

  /// The screen's status line, e.g. a message after saving; empty for none.
  final String status;

  /// The server's form; an empty [status] is left out.
  Map<String, Object?> toJson() => {
        'path': path,
        'controls': [for (final c in controls) c.toJson()],
        'done': done,
        if (status.isNotEmpty) 'status': status,
      };
}

/// One step of a plan.
class GuideStep {
  const GuideStep({required this.control, required this.verb, this.value = '', this.say = ''});

  factory GuideStep.fromJson(Map<String, dynamic> json) => GuideStep(
        control: json['control'] as String? ?? '',
        verb: json['do'] as String? ?? '',
        value: json['value'] as String? ?? '',
        say: json['say'] as String? ?? '',
      );

  /// The control's key.
  final String control;

  /// What to do (JSON `do`): `fill`, `choose`, `check`, `uncheck`, `press`.
  final String verb;

  /// The value to fill or choose.
  final String value;

  /// The line shown to the user.
  final String say;
}

/// The answer of `POST {prefix}/walks/{id}/plan`.
class GuidePlan {
  GuidePlan({required this.result, List<GuideStep> steps = const [], List<String> need = const [], this.say = ''})
      : steps = List.unmodifiable(steps),
        need = List.unmodifiable(need);

  factory GuidePlan.fromJson(Map<String, dynamic> json) => GuidePlan(
        result: json['result'] as String? ?? '',
        steps: [for (final s in (json['steps'] as List?) ?? const []) GuideStep.fromJson((s as Map).cast<String, dynamic>())],
        need: [for (final k in (json['need'] as List?) ?? const []) k as String],
        say: json['say'] as String? ?? '',
      );

  final String result;
  final List<GuideStep> steps;

  /// Keys of the controls the user must fill first.
  final List<String> need;

  /// The stuck line, for the user.
  final String say;
}

/// One thing that happened in a walk, reported to `/actions`. Only fixed
/// words and a control key: never a label, a value or page text. The
/// server drops, without an error, an action whose words it does not allow.
class GuideAction {
  const GuideAction({required this.kind, required this.by, this.control = '', this.verb = '', this.detail = ''});

  /// `step`, `press`, `mode`, `mismatch` or `end`.
  final String kind;

  /// The control's key, or empty.
  final String control;

  /// JSON `do`: empty, `fill`, `choose`, `check`, `uncheck` or `press`.
  final String verb;

  /// Who acted: `ai` or `user`.
  final String by;

  /// For `step`, `press` and `mismatch`: empty, `done`, `skipped`, `missing`,
  /// `changed` or `refused`. For `mode`: the new mode (`guide` or `do`). For
  /// `end`: the end state (`done`, `stuck`, `stopped`, `left`, `mismatch` or
  /// `failed`), never empty.
  final String detail;

  Map<String, Object?> toJson() => {'kind': kind, 'control': control, 'do': verb, 'by': by, 'detail': detail};
}
