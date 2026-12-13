package requests

import (
	"context"
	"time"
)

// Quote is a price the developer set on an issue.
type Quote struct {
	Free      bool
	Amount    int64 // minor units
	CommentID int64
}

// Issue is the state of a tracker issue.
type Issue struct {
	Number      int
	URL         string
	Open        bool
	CloseReason string // "completed" | "not_planned" | ""
	Labels      []string
	Quote       *Quote // the latest trusted /quote, or nil
	Reason      string // text after the closer's last trusted /reason, or ""
}

// NewIssue is an issue to create.
type NewIssue struct {
	Title, Body string
	Labels      []string
}

// Tracker is the developer's issue tracker.
type Tracker interface {
	Find(ctx context.Context, marker string, since time.Time) (*Issue, error) // nil, nil when none
	Create(ctx context.Context, in NewIssue) (*Issue, error)
	Get(ctx context.Context, number int) (*Issue, error)
	Update(ctx context.Context, number int, body string) error
	AddLabel(ctx context.Context, number int, label string) error
	Comment(ctx context.Context, number int, text string) error
	Close(ctx context.Context, number int, reason string) error
}
