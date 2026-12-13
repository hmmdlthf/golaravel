package guide

import (
	"context"
	"errors"
	"time"
)

// Walk is one walkthrough of a page for one ticket.
type Walk struct {
	ID, TicketID, TenantID, UserKey string
	Screen, Goal, Mode, Values      string
	State                           string
	Need                            []string
	Plans, Rev                      int
	// Turn counts the chat's starts and continues of this walk: 1 at start,
	// +1 on each ContinueWalk, changed by nothing else. The overlay re-plans
	// when it grows. Rev is only the store's optimistic-lock counter.
	Turn                 int
	CreatedAt, UpdatedAt time.Time
}

// Action is one entry in a walk's log. It holds no free text: Kind, Do and
// By come from fixed lists, Control is a control key (guide.ValidKey), and
// Detail is a mode (kind "mode"), an end state (kind "end") or one of
// ActionReasons (the other kinds). Guide.Report drops anything else. The one
// gap: a browser may report a short key token that its page never had; the
// log is a browser-reported record.
type Action struct {
	ID, WalkID string
	Kind       string // "step", "press", "mode", "mismatch", "end"
	Control    string
	Do         string
	By         string // ActorAI or ActorUser
	Detail     string // see above; never a value
	At         time.Time
}

var (
	// ErrNotFound means no such walk.
	ErrNotFound = errors.New("guide: not found")
	// ErrStale means the walk changed since it was read.
	ErrStale = errors.New("guide: walk changed")
)

// Store keeps walks and their action logs. "Active" means state active or
// paused.
type Store interface {
	// Start stores w as the ticket's active walk and sets every other
	// active or paused walk of that ticket to "replaced", atomically. It
	// needs a non-empty ID and TicketID and fails on a duplicate ID; a
	// failed Start changes nothing. Every walk it replaces gets Rev + 1, so
	// an Update made from an earlier read is stale.
	Start(ctx context.Context, w *Walk) error
	// Walk returns the walk, or ErrNotFound.
	Walk(ctx context.Context, id string) (*Walk, error)
	// Active returns the ticket's active or paused walk; nil, nil when none.
	// Ties on CreatedAt go to the larger ID.
	Active(ctx context.Context, ticketID string) (*Walk, error)
	// Latest returns the ticket's newest walk by CreatedAt in any state;
	// nil, nil when it has none. Ties on CreatedAt go to the larger ID.
	Latest(ctx context.Context, ticketID string) (*Walk, error)
	// Update writes all of w's fields when the stored Rev equals rev,
	// otherwise ErrStale; an unknown ID is ErrNotFound. The caller sets
	// w.Rev to the new value; the store does not bump it.
	Update(ctx context.Context, w *Walk, rev int) error
	// AddActions stores the actions. An empty action ID, a duplicate action
	// ID, or a WalkID that names no stored walk (ErrNotFound) is an error,
	// and then nothing from the call is written.
	AddActions(ctx context.Context, a ...*Action) error
	// Actions returns the walk's actions ordered by At, then ID ascending.
	Actions(ctx context.Context, walkID string) ([]*Action, error)
}
