package requests

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/support"
)

// Pricing switches the quote walk on. It is off by default.
type Pricing struct {
	Enabled  bool
	Currency string // default "USD"
}

// Config wires a Queue.
type Config struct {
	Store    Store            // required
	Support  *support.Service // required
	Ladder   func(ctx context.Context, t *support.Ticket) []Stage
	Provider ai.Provider // nil = no duplicate check
	Budget   ai.Budget
	Tracker  Tracker // nil = the developer decides in the app
	Pricing  Pricing
	// AcceptedLabel is the tracker label that means "accepted"; default "accepted".
	AcceptedLabel string
	// InProgressLabel is the tracker label that means "being worked on",
	// besides an assignee on the issue; default "in progress".
	InProgressLabel string
	// StartFrom is where the first catch-up starts when no mark is stored
	// yet. Zero means "from now": the first pass ingests nothing recorded
	// before it, so an app that already has intakes does not get every old
	// one queued. Set it to pick up older intakes on purpose.
	StartFrom time.Time
	Now       func() time.Time // default time.Now
}

// Queue turns recorded chat intakes into items and walks them up the ladder.
type Queue struct {
	cfg       Config
	mu        sync.Mutex
	listeners []func(event any)

	// Worker settings; see worker.go. Tests shorten the delays.
	holder      string
	lease       time.Duration
	retryDelays []time.Duration // wait after the 1st, 2nd, ... failed try; the last repeats
	maxTries    int             // a job is parked after this many failed tries
	handlers    map[string]func(ctx context.Context, j *Job) error
}

// New returns a Queue. Store and Support are required.
func New(cfg Config) (*Queue, error) {
	if cfg.Store == nil {
		return nil, errors.New("requests: Config.Store is required")
	}
	if cfg.Support == nil {
		return nil, errors.New("requests: Config.Support is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.AcceptedLabel == "" {
		cfg.AcceptedLabel = "accepted"
	}
	if cfg.InProgressLabel == "" {
		cfg.InProgressLabel = "in progress"
	}
	if cfg.Pricing.Currency == "" {
		cfg.Pricing.Currency = "USD"
	}
	q := &Queue{
		cfg:         cfg,
		holder:      newID("WRK-"),
		lease:       jobLease,
		retryDelays: append([]time.Duration{}, defaultRetryDelays...),
		maxTries:    len(defaultRetryDelays) + 1,
	}
	q.handlers = map[string]func(context.Context, *Job) error{JobNotify: q.handleNotify, JobDedupe: q.handleDedupe}
	q.registerIssueHandlers()
	return q, nil
}

// OnEvent adds a listener for the queue's events. Listeners run after the
// transaction that caused the event has committed.
func (q *Queue) OnEvent(fn func(event any)) {
	if fn == nil {
		return
	}
	q.mu.Lock()
	q.listeners = append(q.listeners, fn)
	q.mu.Unlock()
}

func (q *Queue) emit(event any) {
	q.mu.Lock()
	ls := append([]func(any){}, q.listeners...)
	q.mu.Unlock()
	for _, fn := range ls {
		fn(event)
	}
}

// Attach connects the queue to the support chat: it sets the boundaries hook,
// lists each user's requests and ingests every recorded or refused intake. The listener runs inside a
// chat turn that holds the ticket lock, so it only writes to the queue's
// store and never calls the support service.
func (q *Queue) Attach() {
	q.cfg.Support.SetBoundaries(q.boundariesText)
	q.cfg.Support.SetUserRequests(q.UserRequests)
	q.cfg.Support.OnEvent(func(event any) {
		switch ev := event.(type) {
		case *support.IntakeRecordedEvent:
			q.ingestFromEvent(ev.Ticket, ev.Intake)
		case *support.IntakeRefusedEvent:
			q.ingestFromEvent(ev.Ticket, ev.Intake)
		}
	})
}

func (q *Queue) ingestFromEvent(t *support.Ticket, in *support.Intake) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := q.ingest(ctx, t, in); err != nil {
		id := ""
		if in != nil {
			id = in.ID
		}
		q.emit(&ErrorEvent{ItemID: id, Op: "ingest", Err: err})
	}
}

// boundariesText is the chat's boundaries hook: "" when nothing is saved.
func (q *Queue) boundariesText(ctx context.Context, _ *support.Ticket) string {
	b, err := q.cfg.Store.Boundaries(ctx)
	if err != nil {
		q.emit(&ErrorEvent{Op: "store", Err: err})
		return ""
	}
	return formatBoundaries(b)
}

func formatBoundaries(b *Boundaries) string {
	if b == nil {
		return ""
	}
	var sb strings.Builder
	section := func(title string, rules []string) {
		if len(rules) == 0 {
			return
		}
		sb.WriteString(title + "\n")
		for _, r := range rules {
			sb.WriteString("- " + r + "\n")
		}
	}
	section("Allowed:", b.Allowed)
	section("Refused:", b.Refused)
	if n := strings.TrimSpace(b.Notes); n != "" {
		sb.WriteString(n + "\n")
	}
	return strings.TrimSpace(sb.String())
}

// Ingest turns a recorded intake into a queue item, or a refused one into a
// refusal. Calling it again with the same intake changes nothing.
func (q *Queue) Ingest(ctx context.Context, t *support.Ticket, in *support.Intake) error {
	_, err := q.ingest(ctx, t, in)
	return err
}

// ingest reports whether it stored something new.
func (q *Queue) ingest(ctx context.Context, t *support.Ticket, in *support.Intake) (bool, error) {
	if t == nil || in == nil || in.ID == "" {
		return false, fmt.Errorf("%w: ticket and intake are required", ErrInvalid)
	}
	now := q.cfg.Now()
	if in.Status == support.IntakeStatusRefused {
		return q.ingestRefusal(ctx, t, in, now)
	}
	ladder := cleanLadder(nil)
	if q.cfg.Ladder != nil {
		ladder = cleanLadder(q.cfg.Ladder(ctx, t))
	}
	var item *Item
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		item = nil
		if _, err := tx.SourceByIntake(ctx, in.ID); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		it := &Item{
			ID: GenerateItemID(), Kind: in.Kind, Summary: in.Summary, Details: in.Details, Level: in.Level,
			AppName: in.AppName, AppVersion: in.AppVersion, State: StateWithDeveloper,
			CreatedAt: now, UpdatedAt: now,
		}
		if in.Kind == support.IntakeFeature && len(ladder) > 0 {
			it.State = StatePending
			it.Ladder = append([]Stage{}, ladder...)
		}
		src := &Source{
			ID: newID("SRC-"), ItemID: it.ID, IntakeID: in.ID, TicketID: t.ID, TenantID: t.TenantID,
			UserKey: t.UserKey, Language: t.Language, Original: in.Original, RecordingID: in.RecordingID,
			Ladder: append([]Stage{}, ladder...), CreatedAt: now,
		}
		if err := tx.InsertItem(ctx, it); err != nil {
			return err
		}
		if err := tx.InsertSource(ctx, src); err != nil {
			return err
		}
		if err := tx.AddHistory(ctx, &History{ID: newID("HIS-"), ItemID: it.ID, To: it.State, By: "chat", At: now}); err != nil {
			return err
		}
		if err := q.enqueueNotices(ctx, tx, it, now, notice{key: "received"}); err != nil {
			return err
		}
		if it.State == StateWithDeveloper {
			if err := q.enqueueNotices(ctx, tx, it, now, notice{key: "with_developer"}); err != nil {
				return err
			}
		}
		if err := q.enterStage(ctx, tx, it, now); err != nil {
			return err
		}
		item = it
		return nil
	})
	if err != nil {
		return false, err
	}
	if item == nil {
		return false, nil
	}
	q.emit(&ItemChangedEvent{Item: item, From: "", To: item.State})
	return true, nil
}

func (q *Queue) ingestRefusal(ctx context.Context, t *support.Ticket, in *support.Intake, now time.Time) (bool, error) {
	created := false
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		created = false
		known, err := tx.Refusals(ctx, 0, 0)
		if err != nil {
			return err
		}
		for _, r := range known {
			if r.IntakeID == in.ID {
				return nil
			}
		}
		created = true
		return tx.InsertRefusal(ctx, &Refusal{
			IntakeID: in.ID, TicketID: t.ID, TenantID: t.TenantID, Summary: in.Summary, Reason: in.Reason, CreatedAt: now,
		})
	})
	return created && err == nil, err
}

// cleanLadder drops stages with an empty name, the developer stage and
// repeats, so a careless hook cannot break the ladder.
func cleanLadder(in []Stage) []Stage {
	out := []Stage{}
	seen := map[Stage]bool{}
	for _, s := range in {
		s = Stage{Name: strings.TrimSpace(s.Name), TenantID: strings.TrimSpace(s.TenantID)}
		if s.Name == "" || s.Name == StageDeveloper || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// notice is one chat notice to queue for every live source of an item.
type notice struct {
	key  string
	args map[string]string
}

// enqueueNotices adds one notify job per source that was not dropped.
func (q *Queue) enqueueNotices(ctx context.Context, tx Tx, it *Item, now time.Time, n notice) error {
	sources, err := tx.Sources(ctx, it.ID)
	if err != nil {
		return err
	}
	args := n.args
	if args == nil {
		args = map[string]string{}
	}
	for _, s := range sources {
		if s.Dropped {
			continue
		}
		payload, err := json.Marshal(map[string]any{"source": s.ID, "notice": n.key, "args": args})
		if err != nil {
			return err
		}
		if err := tx.Enqueue(ctx, &Job{ID: newID("JOB-"), ItemID: it.ID, Kind: JobNotify, Payload: string(payload), RunAt: now}); err != nil {
			return err
		}
	}
	return nil
}

// enterStage enqueues the jobs that follow an item arriving at a stage.
func (q *Queue) enterStage(ctx context.Context, tx Tx, it *Item, now time.Time) error {
	payload, err := json.Marshal(map[string]string{"stage": it.Stage().Name})
	if err != nil {
		return err
	}
	if err := tx.Enqueue(ctx, &Job{ID: newID("JOB-"), ItemID: it.ID, Kind: JobDedupe, Payload: string(payload), RunAt: now}); err != nil {
		return err
	}
	if it.State == StateWithDeveloper && q.cfg.Tracker != nil {
		return tx.Enqueue(ctx, &Job{ID: newID("JOB-"), ItemID: it.ID, Kind: JobIssueCreate, Payload: "{}", RunAt: now})
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// catchUpOverlap is how far before the mark CatchUp looks again.
const catchUpOverlap = 10 * time.Minute

// CatchUp ingests intakes the live listener missed, for instance while the
// app was down. It returns how many new items or refusals it stored. It does
// nothing when the chat store keeps no intakes.
//
// With no mark stored yet it starts at Config.StartFrom; when that is zero,
// the first pass only records "now" as the starting point and ingests nothing.
// Intakes already ingested are skipped before their ticket is loaded.
func (q *Queue) CatchUp(ctx context.Context) (int, error) {
	is, ok := q.cfg.Support.Store().(support.IntakeStore)
	if !ok {
		return 0, nil
	}
	mark, err := q.cfg.Store.Mark(ctx)
	if err != nil {
		return 0, err
	}
	var since time.Time
	switch {
	case !mark.IsZero():
		since = mark.Add(-catchUpOverlap)
	case !q.cfg.StartFrom.IsZero():
		since = q.cfg.StartFrom
	default:
		// The mark is stored one overlap ahead, so the next pass looks back
		// exactly to now and never reaches an intake recorded before it.
		start := q.cfg.Now().Add(catchUpOverlap)
		return 0, q.cfg.Store.Tx(ctx, func(tx Tx) error { return tx.SetMark(ctx, start) })
	}
	list, err := is.ListIntakes(ctx, support.IntakeFilter{Since: since})
	if err != nil {
		return 0, err
	}
	created := 0
	newest := mark
	var firstErr error
	var refused map[string]bool // loaded on the first refused intake
	for _, in := range list {
		known, err := q.alreadyIngested(ctx, in, &refused)
		if err == nil && !known {
			var t *support.Ticket
			t, err = q.cfg.Support.Store().GetTicket(ctx, in.TicketID)
			if err == nil {
				var made bool
				made, err = q.ingest(ctx, t, in)
				if made {
					created++
				}
			}
		}
		if err != nil {
			q.emit(&ErrorEvent{ItemID: in.ID, Op: "ingest", Err: err})
			// A ticket that is gone can never be ingested; skip it. Any other
			// failure stops the walk so the mark stays before the intake.
			if !errors.Is(err, support.ErrTicketNotFound) {
				firstErr = err
				break
			}
		}
		if in.CreatedAt.After(newest) {
			newest = in.CreatedAt
		}
	}
	if newest.After(mark) {
		if err := q.cfg.Store.Tx(ctx, func(tx Tx) error { return tx.SetMark(ctx, newest) }); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return created, firstErr
}

// alreadyIngested reports whether the intake is already a source or a
// refusal. refused caches the refusal IDs for one pass.
func (q *Queue) alreadyIngested(ctx context.Context, in *support.Intake, refused *map[string]bool) (bool, error) {
	if in.Status == support.IntakeStatusRefused {
		if *refused == nil {
			list, err := q.cfg.Store.Refusals(ctx, 0, 0)
			if err != nil {
				return false, err
			}
			*refused = make(map[string]bool, len(list))
			for _, r := range list {
				(*refused)[r.IntakeID] = true
			}
		}
		return (*refused)[in.ID], nil
	}
	_, err := q.cfg.Store.SourceByIntake(ctx, in.ID)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return false, err
}

// GetBoundaries returns the saved boundaries. Only the developer may.
func (q *Queue) GetBoundaries(ctx context.Context, a *Approver) (*Boundaries, error) {
	if a == nil || !a.Developer {
		return nil, ErrNotFound
	}
	return q.cfg.Store.Boundaries(ctx)
}

// SetBoundaries saves the boundaries. Only the developer may. Blank rules are dropped.
func (q *Queue) SetBoundaries(ctx context.Context, a *Approver, b *Boundaries) error {
	if a == nil || !a.Developer {
		return ErrNotFound
	}
	if b == nil {
		return fmt.Errorf("%w: boundaries are required", ErrInvalid)
	}
	clean := &Boundaries{Allowed: trimRules(b.Allowed), Refused: trimRules(b.Refused), Notes: strings.TrimSpace(b.Notes)}
	return q.cfg.Store.Tx(ctx, func(tx Tx) error { return tx.PutBoundaries(ctx, clean) })
}

func trimRules(in []string) []string {
	var out []string
	for _, r := range in {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return out
}

// Refusals lists what the boundaries turned away, newest first. Only the developer may.
func (q *Queue) Refusals(ctx context.Context, a *Approver, limit, offset int) ([]*Refusal, error) {
	if a == nil || !a.Developer {
		return nil, ErrNotFound
	}
	return q.cfg.Store.Refusals(ctx, limit, offset)
}
