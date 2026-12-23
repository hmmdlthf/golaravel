// Package guide lets the support chat walk a user through the page they are
// on. This file holds the types, the exact strings and the errors; check.go
// holds the checks on what a browser reports and what a plan may contain.
package guide

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/support"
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
	Key     string   `json:"key"` // 1 to 64 characters of A-Z a-z 0-9 _ . : - (see ValidKey)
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

var (
	// ErrBadMode is returned for a mode that is unknown, or "do" where the
	// switch allows guiding only.
	ErrBadMode = errors.New("guide: bad mode")
	// ErrBadState is returned by End for a state a caller may not end a walk
	// with.
	ErrBadState = errors.New("guide: bad end state")
	// ErrDisabled is returned by StartWalk where the switch is Off.
	ErrDisabled = errors.New("guide: disabled")
)

// Config configures a Guide.
type Config struct {
	Store   Store                                              // default NewMemoryStore()
	Support *support.Service                                   // required
	Screens []Screen                                           // the pages a walk may lead through
	CanOpen func(ctx context.Context, v Viewer, s Screen) bool // nil = panel rule
	// Details describes what is on a screen now (widgets, columns, fields) for
	// the assistant. It must hold no user data. nil = only Screen.About.
	Details  func(ctx context.Context, v Viewer, s Screen) string
	Switch   func(ctx context.Context, v Viewer) Switch // nil = All
	Provider func() ai.Provider                         // required for planning
	Budget   ai.Budget                                  // nil = no limit
	Now      func() time.Time                           // default time.Now
	OnEvent  func(event any)
}

// Guide leads users through the pages of the application. It implements
// support.Guide.
type Guide struct {
	cfg Config
}

var (
	_ support.Guide        = (*Guide)(nil)
	_ support.GuideCatalog = (*Guide)(nil)
)

// New checks cfg and returns a Guide. It fails without a Support service,
// and for a screen with an empty or repeated key, or a path that does not
// start with "/" or holds "?" or "#".
func New(cfg Config) (*Guide, error) {
	if cfg.Support == nil {
		return nil, errors.New("guide: Config.Support is required")
	}
	seen := map[string]bool{}
	for _, s := range cfg.Screens {
		switch {
		case s.Key == "":
			return nil, errors.New("guide: screen with an empty key")
		case seen[s.Key]:
			return nil, fmt.Errorf("guide: duplicate screen key %q", s.Key)
		case !strings.HasPrefix(s.Path, "/") || strings.ContainsAny(s.Path, "?#"):
			return nil, fmt.Errorf("guide: screen %q: path %q must start with / and hold no ? or #", s.Key, s.Path)
		}
		seen[s.Key] = true
	}
	if cfg.Store == nil {
		cfg.Store = NewMemoryStore()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.Screens = append([]Screen(nil), cfg.Screens...)
	return &Guide{cfg: cfg}, nil
}

// Action kinds.
const (
	ActionStep     = "step"
	ActionPress    = "press"
	ActionMode     = "mode"
	ActionMismatch = "mismatch"
	ActionEnd      = "end"
)

// ActionReasons are the only Detail strings a step, press or mismatch action
// may carry. A mode action carries a mode, an end action an end state.
var ActionReasons = []string{"", "done", "skipped", "missing", "changed", "refused"}
