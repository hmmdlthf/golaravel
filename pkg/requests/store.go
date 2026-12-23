package requests

import (
	"context"
	"time"
)

// ItemFilter selects items. Zero fields match everything.
type ItemFilter struct {
	States    []State // any of these states
	Kind      string
	Stage     *Stage // pending items whose Stage() equals it
	DecidedBy *Stage // items with a history row made at this stage
	Limit     int    // 0 returns everything
	Offset    int
}

// Reader is the read side of a store, shared by Store and Tx. Values it
// returns are copies: changing one never changes the store.
type Reader interface {
	Item(ctx context.Context, id string) (*Item, error)            // ErrNotFound
	ItemByIssue(ctx context.Context, number int) (*Item, error)    // ErrNotFound
	Items(ctx context.Context, f ItemFilter) ([]*Item, error)      // bugs: urgent, high, normal, low; then oldest first
	Sources(ctx context.Context, itemID string) ([]*Source, error) // oldest first
	// UserSources returns the sources of one chat user, newest first; limit 0
	// returns everything. An empty tenant is a tenant of its own.
	UserSources(ctx context.Context, tenantID, userKey string, limit int) ([]*Source, error)
	SourceByIntake(ctx context.Context, intakeID string) (*Source, error) // ErrNotFound
	History(ctx context.Context, itemID string) ([]*History, error)       // oldest first
	Decisions(ctx context.Context, itemID string) ([]*Decision, error)
	Refusals(ctx context.Context, limit, offset int) ([]*Refusal, error) // newest first; limit 0 returns everything
	Boundaries(ctx context.Context) (*Boundaries, error)                 // empty value when unset
	Mark(ctx context.Context) (time.Time, error)                         // intake catch-up high-water mark; zero when unset
}

// Tx is a unit of work. Everything written through it happens or none of it.
type Tx interface {
	Reader
	InsertItem(ctx context.Context, i *Item) error
	// UpdateItem returns ErrConflict unless the stored Version equals
	// i.Version; it then increments the stored Version and i.Version.
	UpdateItem(ctx context.Context, i *Item) error
	InsertSource(ctx context.Context, s *Source) error // ErrConflict when IntakeID is already known
	UpdateSource(ctx context.Context, s *Source) error
	AddHistory(ctx context.Context, h *History) error
	PutDecision(ctx context.Context, d *Decision) error // one per (ItemID, Stage); replaces
	ClearDecisions(ctx context.Context, itemID string) error
	InsertRefusal(ctx context.Context, r *Refusal) error // silently ignores a known IntakeID
	PutBoundaries(ctx context.Context, b *Boundaries) error
	SetMark(ctx context.Context, t time.Time) error
	// Enqueue adds a job to the outbox, silently ignoring a known Job.ID.
	// Jobs enqueued later get a higher Seq, also within one transaction.
	Enqueue(ctx context.Context, j *Job) error
}

// Store keeps the queue. Memory and SQL implement it; both pass
// requeststest.RunStoreContract.
type Store interface {
	Reader
	// Tx runs fn and commits when it returns nil; any error rolls back
	// everything fn wrote and is returned unchanged. The SQL store locks one
	// counter row first in every Tx, so transactions never deadlock on lock
	// order, and they run one after another. After a Tx that returned an
	// error, re-read any item before retrying: UpdateItem bumps the caller's
	// Version in memory, and the rollback does not undo that.
	Tx(ctx context.Context, fn func(tx Tx) error) error

	// ClaimJob returns the lowest-Seq job that is not parked, has RunAt <=
	// now, has no live lease, and has no earlier unfinished, unparked job
	// (done jobs do not count) for the same ItemID (jobs without an ItemID are not ordered). It sets
	// Holder and LeaseUntil = now + lease. It returns nil, nil when none.
	ClaimJob(ctx context.Context, holder string, lease time.Duration, now time.Time) (*Job, error)
	// FinishJob marks the job done; it is kept, so Enqueue of the same ID is
	// ignored from then on. A done job is never claimed, never blocks later
	// jobs and is not parked. It does nothing when holder no longer holds it.
	FinishJob(ctx context.Context, id, holder string) error
	// FailJob releases the claim, counts a try, stores errText and sets RunAt
	// to runAt; park also takes the job out of the queue until RetryJob.
	// It does nothing when holder no longer holds the job.
	FailJob(ctx context.Context, id, holder, errText string, runAt time.Time, park bool) error
	// ParkedJobs lists parked jobs, lowest Seq first.
	ParkedJobs(ctx context.Context) ([]*Job, error)
	// RetryJob un-parks a job, sets Tries = 0 and RunAt = now. ErrNotFound
	// when there is no such job.
	RetryJob(ctx context.Context, id string, now time.Time) error
}
