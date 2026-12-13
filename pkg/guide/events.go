package guide

// WalkStartedEvent is fired after a walk was stored.
type WalkStartedEvent struct{ Walk *Walk }

// WalkEndedEvent is fired after a walk reached a state other than active or
// paused: through End, expiry, or Plan (done, stuck, a failed or refused
// plan, the plan limit, a screen the viewer may not open, or planning that
// cannot run). A walk replaced by a new start fires none.
type WalkEndedEvent struct{ Walk *Walk }

// ActionEvent is fired for each action Report stored.
type ActionEvent struct {
	Walk   *Walk
	Action Action
}

// emit hands an event to the configured listener.
func (g *Guide) emit(event any) {
	if g.cfg.OnEvent != nil {
		g.cfg.OnEvent(event)
	}
}
