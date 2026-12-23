// Package requests keeps a queue of the bug reports and feature requests
// recorded by the support chat, and walks each one through an approval ladder.
package requests

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// State is where a request stands in its life.
type State string

// The states of a request.
const (
	StatePending       State = "pending"
	StateWithDeveloper State = "with_developer"
	StateAccepted      State = "accepted"
	StateQuoted        State = "quoted"
	StateAgreed        State = "agreed"
	StateInProgress    State = "in_progress"
	StateDone          State = "done"
	StateRejected      State = "rejected"
	StateMerged        State = "merged"
)

// StageDeveloper names the last stage, the developer, who is never on a ladder.
const StageDeveloper = "developer"

// Stage is one approval step, owned by a tenant (empty for the whole app).
type Stage struct{ Name, TenantID string }

// Item is one request in the queue.
type Item struct {
	ID                  string // "REQ-" + 32 hex
	Kind                string // support.IntakeBug | support.IntakeFeature
	Summary, Details    string
	Level               string
	AppName, AppVersion string
	State               State
	Ladder              []Stage // stages still to pass, current first; empty at the developer stage
	RejectedBy          string  // stage name, or StageDeveloper
	RejectReason        string
	MergedInto          string
	IssueNumber         int
	IssueURL            string
	Quote               *int64 // minor units; nil = none
	Version             int    // optimistic lock
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// Stage returns the stage the item waits at: Ladder[0], or the developer
// when the ladder is empty.
func (i *Item) Stage() Stage {
	if len(i.Ladder) == 0 {
		return Stage{Name: StageDeveloper}
	}
	return i.Ladder[0]
}

// AtDeveloper reports whether the item is in a developer-side state.
func (i *Item) AtDeveloper() bool {
	switch i.State {
	case StateWithDeveloper, StateAccepted, StateQuoted, StateAgreed, StateInProgress:
		return true
	}
	return false
}

// Source is one requester behind an item; merged duplicates add more.
type Source struct {
	ID, ItemID, IntakeID, TicketID, TenantID, UserKey string
	Language, Original, RecordingID                   string
	Ladder                                            []Stage // the requester's full ladder, lowest first
	Dropped                                           bool
	Payer                                             string // "", a stage name, or "requester"
	Offer                                             *int64 // price shown to the requester
	CreatedAt                                         time.Time
}

// History records one state change of an item.
type History struct {
	ID, ItemID string
	From, To   State
	Stage      Stage
	By, Reason string
	At         time.Time
}

// Decision is a pricing choice, one per item and stage.
type Decision struct {
	ItemID string
	Stage  Stage
	Choice string // "pass" | "pay" | "decline"
	Price  int64
	// Above is the price from above the stage was shown when it decided. A
	// requester whose price reaches the stage higher than this is not covered.
	Above int64
	By    string
	At    time.Time
}

// Refusal records an intake the boundaries turned away.
type Refusal struct {
	IntakeID, TicketID, TenantID, Summary, Reason string
	CreatedAt                                     time.Time
}

// Boundaries says what the app accepts as requests.
type Boundaries struct {
	Allowed, Refused []string
	Notes            string
}

// Job is an outbox entry run by the worker.
type Job struct {
	ID, ItemID, Kind, Payload string // Payload is JSON
	Seq                       int64
	Tries                     int
	RunAt                     time.Time
	Holder                    string
	LeaseUntil                time.Time
	Parked                    bool
	Done                      bool // finished; kept so its ID is never enqueued again
	LastError                 string
}

// Job kinds.
const (
	JobDedupe       = "dedupe"
	JobNotify       = "notify"
	JobIssueCreate  = "issue_create"
	JobIssueUpdate  = "issue_update"
	JobIssueComment = "issue_comment"
	JobIssueClose   = "issue_close"
	JobIssueLabel   = "issue_label"
)

// Errors returned by the package.
var (
	ErrNotFound       = errors.New("requests: not found")
	ErrConflict       = errors.New("requests: item changed by someone else")
	ErrInvalidMove    = errors.New("requests: move not allowed")
	ErrTrackerDecides = errors.New("requests: the tracker decides this")
	ErrPricingOff     = errors.New("requests: pricing is off")
	ErrBelowFloor     = errors.New("requests: price is below the floor")
	ErrInvalid        = errors.New("requests: invalid input")
)

// GenerateItemID returns a random item ID with 128 bits of entropy.
func GenerateItemID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "REQ-" + hex.EncodeToString(b)
}
