// Package guide lets the support chat walk a user through the page they are
// on. This file holds the types, the exact strings and the errors; check.go
// holds the checks on what a browser reports and what a plan may contain.
package guide

import (
	"errors"

	"github.com/golaravel/golaravel/pkg/support"
)

// Walk modes.
const (
	ModeGuide = "guide"
	ModeDo    = "do"
)

// Plan results.
const (
	ResultSteps = "steps"
	ResultNeed  = "need"
	ResultDone  = "done"
	ResultStuck = "stuck"
)

// Step verbs.
const (
	DoFill    = "fill"
	DoChoose  = "choose"
	DoCheck   = "check"
	DoUncheck = "uncheck"
	DoPress   = "press"
)

// Control kinds.
const (
	KindText     = "text"
	KindNumber   = "number"
	KindDate     = "date"
	KindTextarea = "textarea"
	KindSelect   = "select"
	KindRadio    = "radio"
	KindCheckbox = "checkbox"
	KindButton   = "button"
	KindLink     = "link"
	KindCustom   = "custom"
)

// Walk states.
const (
	StateActive   = "active"
	StatePaused   = "paused"
	StateDone     = "done"
	StateStuck    = "stuck"
	StateStopped  = "stopped"
	StateLeft     = "left"
	StateMismatch = "mismatch"
	StateExpired  = "expired"
	StateReplaced = "replaced"
	StateFailed   = "failed"
)

// Actors.
const (
	ActorAI   = "ai"
	ActorUser = "user"
)

// Limits.
const (
	MaxControls     = 150
	MaxKeyRunes     = 64
	MaxDone         = 300
	MaxLabelRunes   = 80
	MaxChoices      = 50
	MaxChoiceRunes  = 80
	MaxStatusRunes  = 300
	MaxSteps        = 20
	MaxSayRunes     = 200
	MaxValueRunes   = 500
	MaxPlansPerWalk = 8
	IdleMinutes     = 30
)

// Screen is a page the guide knows about.
type Screen struct{ Key, Title, Path, About, Panel string }

// Viewer says who is asking: a ticket inside a chat turn, or an identity.
type Viewer struct {
	Ticket   *support.Ticket
	Identity *support.Identity // nil inside a chat turn
}

// Switch says what the guide may do. The zero value is guide and do-it.
type Switch int

const (
	All Switch = iota
	GuideOnly
	Off
)

// Control is one marked control as the page reports it.
type Control struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"`
	Choices []string `json:"choices,omitempty"`
	Commit  bool     `json:"commit,omitempty"`
	Private bool     `json:"private,omitempty"`
}

// Page is what the overlay reports about the page it is on.
type Page struct {
	Path     string    `json:"path"`
	Controls []Control `json:"controls"`
	Done     []string  `json:"done,omitempty"` // control keys already handled in this walk
	Status   string    `json:"status,omitempty"`
}

// Step is one thing the overlay does or shows.
type Step struct {
	Control string `json:"control"`
	Do      string `json:"do"`
	Value   string `json:"value,omitempty"`
	Say     string `json:"say"`
}

// Plan is the planner's answer for one page.
type Plan struct {
	Result string   `json:"result"`
	Steps  []Step   `json:"steps,omitempty"`
	Need   []string `json:"need,omitempty"` // control keys
	Say    string   `json:"say,omitempty"`  // the stuck line, for the user
}

// ErrBadPage is wrapped by CheckPage for a page report that is refused.
var ErrBadPage = errors.New("guide: bad page")
