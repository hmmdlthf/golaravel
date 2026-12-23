package support

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

// GuideScreen is a page of the application a walk can lead the user through.
type GuideScreen struct{ Key, Title, About string }

// GuideWalk is a walk as the chat and the widget see it.
type GuideWalk struct {
	ID     string `json:"id"`
	Rev    int    `json:"rev"`    // grows on every start or continue
	Screen string `json:"screen"` // screen key
	Title  string `json:"title"`
	Path   string `json:"path"`
	Mode   string `json:"mode"` // "guide" or "do"
	State  string `json:"state"`
}

// Guide leads a user through a page of the application. pkg/guide implements
// it; the chat only offers its three tools when a guide is set and enabled.
type Guide interface {
	// Enabled reports whether walks are offered on this ticket.
	Enabled(ctx context.Context, t *Ticket) bool
	// FindScreens returns the screens that fit query.
	FindScreens(ctx context.Context, t *Ticket, query string) ([]GuideScreen, error)
	// StartWalk starts a walk on a screen. The returned walk carries the
	// mode actually granted, which may be "guide" when "do" was asked.
	StartWalk(ctx context.Context, t *Ticket, screen, goal, mode, values string) (*GuideWalk, error)
	// ContinueWalk adds values (and maybe a new mode) to the ticket's walk.
	ContinueWalk(ctx context.Context, t *Ticket, values, mode string) (*GuideWalk, error)
	// ActiveWalk returns the ticket's walk, or nil, nil when there is none.
	ActiveWalk(ctx context.Context, t *Ticket) (*GuideWalk, error)
	// Context returns text for the assistant's instructions, or "".
	Context(ctx context.Context, t *Ticket) string
}

// GuideCatalog is an optional extension of Guide for one that knows what is
// on its screens. With it the assistant is told every screen the user may
// open and can look up what one holds, so it does not ask the user what the
// application already has.
type GuideCatalog interface {
	// Catalog lists the screens the ticket's user may open.
	Catalog(ctx context.Context, t *Ticket) []GuideScreen
	// ScreenDetails describes what is on a screen now, or returns
	// ErrGuideUnknownScreen for one the user may not open.
	ScreenDetails(ctx context.Context, t *Ticket, screen string) (string, error)
}

var (
	// ErrGuideUnknownScreen is returned by StartWalk for a screen key the
	// guide does not know.
	ErrGuideUnknownScreen = errors.New("support: unknown screen")
	// ErrGuideNoWalk is returned by ContinueWalk when the ticket has no walk.
	ErrGuideNoWalk = errors.New("support: no walk to continue")
)

// Walk modes.
const (
	guideModeGuide = "guide"
	guideModeDo    = "do"
)

var guideModes = []string{guideModeGuide, guideModeDo}

// Walk states in which the widget shows the walk.
const (
	guideStateActive = "active"
	guideStatePaused = "paused"
)

// guideRules is added to the instructions of a turn that offers walks.
const guideRules = `
Walks:
- Offer a walk when a screen from find_screen fits the user's question.
- Never describe a screen that find_screen or the list of screens does not have.
- Use mode "do" only when the user asked you to do it for them.
`

const (
	maxCatalog      = 200  // screens listed in the instructions
	maxDetailsRunes = 4000 // of what screen_details answers
)

// writeCatalog adds the screens the user may open, and the rules that go
// with knowing them, to the instructions.
func writeCatalog(b *strings.Builder, screens []GuideScreen) {
	if len(screens) == 0 {
		return
	}
	b.WriteString(`
You know this application. The screens this user can open are listed below, and screen_details tells you what is on one right now: its widgets, columns, filters, buttons and fields.
- Never ask the user what the application already has, and never say you are not sure what it has: call screen_details first, then answer from it.
- Before you ask about a change to a screen or record it, call screen_details for that screen. Suggest options that are not there yet, tell the user when something already exists, and write in the request what the screen has now and what is missing.

Screens (key: title; "+.new" after one means there is also a screen with that at the end of its key):
`)
	// A screen below another one is named on that one's line, to keep the
	// prompt short: "products: Products +.new".
	listed := map[string]bool{}
	below := map[string]string{}
	var lines []GuideScreen
	for _, s := range screens {
		if i := strings.LastIndexByte(s.Key, '.'); i > 0 && listed[s.Key[:i]] {
			below[s.Key[:i]] += " +" + s.Key[i:]
		} else {
			listed[s.Key] = true
			lines = append(lines, s)
		}
	}
	for i, s := range lines {
		if i == maxCatalog {
			fmt.Fprintf(b, "(%d more; use find_screen)\n", len(lines)-i)
			break
		}
		fmt.Fprintf(b, "%s: %s%s\n", s.Key, s.Title, below[s.Key])
	}
}

// detailsTool is offered when the guide knows what is on its screens.
var detailsTool = ai.Tool{
	Name:        "screen_details",
	Description: "Look up what is on a screen of the application now: dashboard widgets, list columns, filters, buttons, form fields.",
	Schema:      objectSchema(map[string]any{"screen": stringProp("A screen key from the list of screens or find_screen.")}, "screen"),
}

// screenDetails runs the screen_details tool.
func (r *toolRun) screenDetails(ctx context.Context, c GuideCatalog, screen string) (string, error) {
	t, err := r.s.store.GetTicket(ctx, r.ticketID)
	if err != nil {
		return "", err
	}
	details, err := c.ScreenDetails(ctx, t, screen)
	if err != nil {
		return "", err
	}
	if rs := []rune(details); len(rs) > maxDetailsRunes {
		details = string(rs[:maxDetailsRunes]) + "…"
	}
	return details, nil
}

// SetGuide sets the guide that leads users through the application's pages.
// Without one, or when it is not enabled for a ticket, the chat is unchanged.
func (s *Service) SetGuide(g Guide) {
	s.mu.Lock()
	s.guide = g
	s.mu.Unlock()
}

// BudgetKey returns the key a ticket's token spend is charged to.
func (s *Service) BudgetKey(t *Ticket) string { return s.budgetKey(t) }

// guideFor returns the guide when it is set and enabled for the ticket.
func (s *Service) guideFor(ctx context.Context, t *Ticket) Guide {
	s.mu.RLock()
	g := s.guide
	s.mu.RUnlock()
	if g == nil || !g.Enabled(ctx, t) {
		return nil
	}
	return g
}

// guideTools are offered when a guide is enabled.
var guideTools = []ai.Tool{
	{
		Name:        "find_screen",
		Description: "Find the application screens that fit what the user wants to do. Returns one screen per line: key, title, what it is for.",
		Schema:      objectSchema(map[string]any{"query": stringProp("What the user wants to do, in English.")}, "query"),
	},
	{
		Name:        "start_walk",
		Description: "Start a walkthrough of a screen from find_screen. In mode guide the page highlights each step for the user; in mode do it fills the page for them but never saves, deletes or sends.",
		Schema: objectSchema(map[string]any{
			"screen": stringProp("A screen key returned by find_screen."),
			"goal":   stringProp("What the user wants to get done on the screen, in English."),
			"mode":   stringProp("guide or do.", guideModes...),
			"values": stringProp("What the user has told you to enter, as `label: value` lines, in English. Optional."),
		}, "screen", "goal", "mode"),
	},
	{
		Name:        "continue_walk",
		Description: "Continue the user's walk with more of what they told you, or switch its mode.",
		Schema: objectSchema(map[string]any{
			"values": stringProp("What the user has told you to enter, as `label: value` lines, in English."),
			"mode":   stringProp("guide or do. Optional; keeps the walk's mode when left out.", guideModes...),
		}, "values"),
	},
}

// findScreen runs the find_screen tool.
func (r *toolRun) findScreen(ctx context.Context, g Guide, query string) (string, error) {
	t, err := r.s.store.GetTicket(ctx, r.ticketID)
	if err != nil {
		return "", err
	}
	screens, err := g.FindScreens(ctx, t, query)
	if err != nil {
		return "", err
	}
	if len(screens) == 0 {
		return "no screen fits", nil
	}
	lines := make([]string, len(screens))
	for i, sc := range screens {
		lines[i] = fmt.Sprintf("%s | %s | %s", sc.Key, sc.Title, sc.About)
	}
	return strings.Join(lines, "\n"), nil
}

// startWalk runs the start_walk tool. A walk comes back with the mode it
// was granted, which the result reports.
func (r *toolRun) startWalk(ctx context.Context, g Guide, screen, goal, mode, values string) (string, error) {
	t, err := r.s.store.GetTicket(ctx, r.ticketID)
	if err != nil {
		return "", err
	}
	w, err := g.StartWalk(ctx, t, screen, goal, mode, values)
	if err != nil {
		return "", err
	}
	if w != nil && w.Mode != "" {
		mode = w.Mode
	}
	return "walk started (mode " + mode + ")", nil
}

// continueWalk runs the continue_walk tool.
func (r *toolRun) continueWalk(ctx context.Context, g Guide, values, mode string) (string, error) {
	t, err := r.s.store.GetTicket(ctx, r.ticketID)
	if err != nil {
		return "", err
	}
	w, err := g.ContinueWalk(ctx, t, values, mode)
	if err != nil {
		return "", err
	}
	if w != nil && w.Mode != "" {
		mode = w.Mode
	}
	return "walk continued (mode " + mode + ")", nil
}

// activeWalk returns the ticket's walk for an answer: nil when there is no
// guide, no walk, or a walk that is not active or paused. An error from the
// guide is reported as an ErrorEvent and the walk is left out.
func (s *Service) activeWalk(ctx context.Context, t *Ticket) *GuideWalk {
	s.mu.RLock()
	g := s.guide
	s.mu.RUnlock()
	if g == nil {
		return nil
	}
	w, err := g.ActiveWalk(ctx, t)
	if err != nil {
		s.reportError(t.ID, "guide", err)
		return nil
	}
	if w == nil || (w.State != guideStateActive && w.State != guideStatePaused) {
		return nil
	}
	return w
}

// guideCall runs one of the guide tools. Arguments are checked first, and a
// bad call reaches nothing. The guide's own refusals are answered to the
// model; any other error is a store failure.
func (r *toolRun) guideCall(ctx context.Context, a *args, name string) (string, error) {
	var content string
	var err error
	switch name {
	case "find_screen":
		query := a.str("query")
		if a.err() != nil {
			return "", nil
		}
		content, err = r.findScreen(ctx, r.guide, query)
	case "screen_details":
		c, ok := r.guide.(GuideCatalog)
		if !ok {
			a.problems = append(a.problems, fmt.Sprintf("unknown tool %q", name))
			return "", nil
		}
		screen := a.str("screen")
		if a.err() != nil {
			return "", nil
		}
		content, err = r.screenDetails(ctx, c, screen)
	case "start_walk":
		screen, goal, mode := a.str("screen"), a.str("goal"), a.str("mode", guideModes...)
		values := a.optStr("values")
		if a.err() != nil {
			return "", nil
		}
		content, err = r.startWalk(ctx, r.guide, screen, goal, mode, values)
	default: // continue_walk
		values := a.str("values")
		mode := a.optStr("mode", guideModes...)
		if a.err() != nil {
			return "", nil
		}
		content, err = r.continueWalk(ctx, r.guide, values, mode)
	}
	switch {
	case errors.Is(err, ErrGuideUnknownScreen):
		a.problems = append(a.problems, "unknown screen; use a key from find_screen")
		return "", nil
	case errors.Is(err, ErrGuideNoWalk):
		a.problems = append(a.problems, "no walk to continue")
		return "", nil
	}
	return content, err
}
