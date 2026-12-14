// Do-it mode of GuideWalkRunner: the port of guide.js's doStep, userOnly,
// recheck, handOver, act, write, confirmPress, filledPairs, postMode,
// takeOver/onTouch, reusable and doItForMe.
//
// Safety, decided from the mark at the moment of acting, never from the
// plan:
// - a commit is pressed only from the user's tap on "Press it", after the
//   control is read again; no timer presses one;
// - private and custom controls are never written, and never listed in
//   "About to press"; a value the plan gave for a step handed to the user
//   is dropped;
// - nothing is written or pressed while the app is in the background, a
//   popup without marks is over the screen, or the chat is open.

part of 'runner.dart';

/// A do-it step the runner is about to do: its beat is running, or it
/// waits on "Press it" ([confirm]). [steps] and [index] say which step of
/// which plan it is.
class _Doing {
  _Doing(this.step, this.mark, this.finish, this.steps, this.index, {this.confirm = false});

  final GuideStep step;
  final GuideMark mark;
  final _Finish finish;
  final List<GuideStep> steps;
  final int index;
  final bool confirm;
}

const _pressed = _Outcome('done', keep: true, kind: 'press');

extension _DoIt on GuideWalkRunner {
  String _stepCount() => _text('step', {'n': _w!.index + 1, 'm': _w!.steps.length});

  /// The runner may write or press now: in the foreground, with nothing
  /// over the screen.
  bool get _mayAct => _foreground && !_held && !_bare;

  _Doing _doingOf(GuideStep st, GuideMark m, _Finish finish, {bool confirm = false}) =>
      _Doing(st, m, finish, _w!.steps, _w!.index, confirm: confirm);

  /// The step is left to the user, whatever the plan says: a private or
  /// custom control; a fill or choose with no value (the runner never
  /// invents one); a press on anything but a button or a link it can open.
  bool _userOnly(GuideStep st, GuideMark m) {
    if (m.private || m.custom) return true;
    if (st.verb == 'fill' || st.verb == 'choose') return st.value.isEmpty;
    if (st.verb == 'press') {
      return !(m.kind == 'button' || (m.kind == 'link' && m.path.isNotEmpty && marks.navigator != null));
    }
    return false;
  }

  /// Reads the screen again just before acting: `''` when the step's
  /// control is still the mark planned, usable and of the kind planned.
  String _recheck(GuideStep st, GuideMark m) {
    final now = marks.find(st.control);
    if (now == null) return 'missing';
    return identical(now.identity, m.identity) && _sameControl(st, now) ? '' : 'changed';
  }

  /// The do-mode performer. It never presses a commit itself.
  void _doStep(GuideStep st, GuideMark m, _Finish finish) {
    if (_userOnly(st, m)) return _handOver(st, m, finish);
    if (st.verb == 'press' && m.commit) return _confirmPress(st, m, finish);
    _act(st, m, finish);
  }

  /// Turns the step into a guiding step; do-it goes on after the user has
  /// done it. A value the plan gave is dropped, never shown.
  void _handOver(GuideStep st, GuideMark m, _Finish finish) {
    final s = _w!;
    var step = st;
    if (st.value.isNotEmpty) {
      step = GuideStep(control: st.control, verb: st.verb, say: st.say);
      final i = s.steps.indexOf(st);
      if (i >= 0) s.steps[i] = step;
    }
    _guideStep(step, m, finish);
    _userTurn = true;
  }

  /// Highlights the control, waits [GuideWalkRunner.doBeat], reads the
  /// screen again and does the step. A take-over meanwhile, or the walk
  /// moving on, cancels it. In the background the beat waits; coming back
  /// starts the step again.
  void _act(GuideStep st, GuideMark m, _Finish finish) {
    final s = _w!;
    _show(GuideView(target: m, count: _stepCount(), text: st.say));
    final d = _doing = _doingOf(st, m, finish);
    _later(doBeat, () {
      if (_doing != d || _w != s || s.mode != 'do' || !_mayAct) return;
      _doing = null;
      if (_recheck(st, m).isNotEmpty) return _runNext(); // waits for the control; a mismatch otherwise
      if (_userOnly(st, m)) return _handOver(st, m, finish);
      if (st.verb == 'press') {
        if (m.commit) return _confirmPress(st, m, finish);
        if (!m.press()) return _runNext();
        if (_w == s) finish('ai', _complete); // a press may change the screen: _stepDone expects it
        return;
      }
      _write(d);
    });
  }

  /// Writes the plan's value through the mark. Until its answer comes the
  /// step is [_acting]: it is never started again meanwhile.
  void _write(_Doing d) {
    _acting = d;
    unawaited(d.mark.write(d.step).then(
          (why) => _guard(() => _written(d, why)),
          onError: (Object e, StackTrace t) => _guard(() {
            if (_acting == d) _acting = null;
            Error.throwWithStackTrace(e, t);
          }),
        ));
  }

  /// The write's answer: `''` done, `'refused'` (the app said no) and
  /// `'user'` (the control cannot take it) hand the step to the user.
  void _written(_Doing d, String why) {
    if (_acting != d) return; // the walk ended meanwhile
    _acting = null;
    final s = _w;
    if (s == null || !identical(s.steps, d.steps) || s.index != d.index) return; // planned again meanwhile
    final st = d.step;
    if (why == 'refused') _report('step', st.control, st.verb, 'ai', 'refused');
    if (why.isNotEmpty) return _handOver(st, d.mark, d.finish);
    if (!s.filled.contains(st.control)) s.filled.add(st.control);
    d.finish('ai', _complete);
  }

  /// What do-it filled on this screen, as `label: value` read from the
  /// marks now. Shown in the bubble only; never sent or stored. Private
  /// and custom controls are left out entirely.
  List<String> _filledPairs() {
    final out = <String>[];
    for (final key in _w!.filled) {
      final m = marks.find(key);
      if (m == null || m.private || m.custom) continue;
      out.add('${m.label.isNotEmpty ? m.label : key}: ${cleanText(m.shownValue(), maxLabel)}');
    }
    return out;
  }

  /// Stops before a commit: the bubble names the control and lists what
  /// was filled. Only the user's tap on "Press it" presses it.
  void _confirmPress(GuideStep st, GuideMark m, _Finish finish) {
    final d = _doingOf(st, m, finish, confirm: true);
    _show(_confirmView(d));
    _doing = d;
    // A value written just now shows once the control has rebuilt: the
    // list is read again after the frame.
    SchedulerBinding.instance.addPostFrameCallback((_) {
      if (_disposed || _doing != d || _recheck(st, m).isNotEmpty) return; // changed: "Press it" re-checks
      _guard(() {
        _view = _confirmView(d);
        _notify();
      });
    });
    SchedulerBinding.instance.ensureVisualUpdate();
  }

  GuideView _confirmView(_Doing d) {
    final st = d.step;
    final m = d.mark;
    return GuideView(
      target: m,
      count: _text('about_to_press', {'label': m.label.isNotEmpty ? m.label : st.control}),
      list: _filledPairs(),
      buttons: [
        GuideButton(text: _text('press_it'), role: 'press_it', run: () => _guard(() => _pressIt(d))),
        GuideButton(
          text: _text('myself'),
          role: 'myself',
          run: () => _guard(() {
            if (_doing == d) _takeOver();
          }),
        ),
      ],
    );
  }

  /// The user tapped "Press it": the screen is read again, and the control
  /// is pressed only if it is still the one shown and still a commit.
  void _pressIt(_Doing d) {
    final s = _w;
    if (_doing != d || s == null || s.mode != 'do' || !_mayAct) return;
    _doing = null;
    final st = d.step;
    final m = d.mark;
    if (_recheck(st, m).isNotEmpty || !m.commit || _userOnly(st, m)) return _runNext();
    if (!m.press()) return _runNext();
    if (_w == s) d.finish('ai', _pressed);
  }

  /// Tells the server the walk's mode (it records the change as the
  /// user's); the mode it answers is the server mode seen here. A 404
  /// means the walk ended elsewhere.
  Future<void> _postMode(String mode) {
    final s = _w!;
    final id = s.id;
    return client.mode(id, mode).then((w) {
      if (!_disposed && _w == s && (w.mode == 'guide' || w.mode == 'do')) s.server = w.mode;
    }, onError: (Object e) {
      if (!_disposed && e is GoLaravelHttpError && e.status == 404) _guard(() => _gone(id));
      throw e;
    });
  }

  /// Gives the walk back to the user at once: guide mode from the current
  /// step on. A pending beat finds itself cancelled; the step it was about
  /// to do becomes a guiding step.
  void _takeOver() {
    final s = _w;
    if (s == null || s.mode != 'do') return;
    s.mode = 'guide';
    s.local = 'guide'; // set before the request: a lost request cannot bring do-it back
    unawaited(_postMode('guide').catchError((Object _) {}));
    final d = _doing;
    if (d == null) return; // planning, between steps or a write on its way: what comes next guides
    _clearStep();
    _guideStep(d.step, d.mark, d.finish);
  }

  /// A key press, or a touch not on the bubble. During do-it it takes the
  /// walk back (not while a step is the user's own, nor while the walk
  /// waits on the chat). While "Do it for me" is on its way it is noted,
  /// and do-it is not started.
  void _onTouch() {
    final s = _w;
    if (s == null || _held) return;
    if (_switching) {
      _touched = true;
      return;
    }
    if (s.mode != 'do' || _userTurn || _phase == _Phase.need) return;
    _takeOver();
  }

  /// Every remaining fill and choose step has a value, or is one the user
  /// does anyway.
  bool _reusable() {
    final s = _w!;
    for (final st in s.steps.skip(s.index)) {
      if ((st.verb == 'fill' || st.verb == 'choose') && st.value.isEmpty && !s.userOnly.contains(st.control)) {
        return false;
      }
    }
    return true;
  }

  /// "Do it for me": switches the walk to do mode. The current plan goes
  /// on when it has every value, else a fresh plan is asked for (it may
  /// answer need). A 422 means this app allows guiding only.
  void _doItForMe() {
    final s = _w;
    if (_switching || s == null || s.mode != 'guide' || _switch != GuideSwitch.all) return;
    _switching = true;
    _touched = false;
    unawaited(_postMode('do').then(
      (_) => _guard(() => _switched(s, null)),
      onError: (Object e) => _guard(() => _switched(s, e)),
    ));
  }

  void _switched(_Walk s, Object? error) {
    if (_disposed || _w != s) return; // ended meanwhile (the reset cleared _switching)
    _switching = false;
    if (_touched) {
      // The user went on by hand meanwhile: the walk stays theirs.
      _touched = false;
      s.local = 'guide';
      if (error == null) unawaited(_postMode('guide').catchError((Object _) {}));
      return;
    }
    if (error != null) {
      if (error is GoLaravelHttpError && error.status == 422) {
        _switch = GuideSwitch.guide;
        _goOn(_runNext); // the step again, without "Do it for me"
      }
      return;
    }
    if (s.mode != 'guide') return;
    s.mode = 'do';
    s.local = '';
    _goOn(_reusable() ? _runNext : _plan);
  }

  /// Runs [next] when the walk still shows a step; otherwise what comes
  /// next (a plan's answer, the next step) runs in the new mode anyway.
  void _goOn(void Function() next) {
    if (_phase != _Phase.step || _planning) return;
    next();
  }
}
