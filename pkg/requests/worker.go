package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/support"
)

// jobLease is how long a claimed job is reserved for one worker.
const jobLease = 2 * time.Minute

// defaultRetryDelays are the waits after the 1st to 5th failed try. A job is
// parked after the 6th.
var defaultRetryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour}

// maxErrorText caps the error text kept on a job.
const maxErrorText = 500

// Work runs CatchUp, then claims and runs jobs until none is due. It returns
// how many jobs finished successfully. A CatchUp error is reported as an
// ErrorEvent and does not stop the pass. Jobs may run twice in a rare race, so
// every handler must be safe to run again.
func (q *Queue) Work(ctx context.Context) (done int, err error) {
	if _, cerr := q.CatchUp(ctx); cerr != nil && ctx.Err() == nil {
		q.emit(&ErrorEvent{Op: "ingest", Err: cerr})
	}
	for ctx.Err() == nil {
		job, err := q.cfg.Store.ClaimJob(ctx, q.holder, q.lease, q.cfg.Now())
		if err != nil {
			return done, err
		}
		if job == nil {
			return done, nil
		}
		if q.runJob(ctx, job) {
			done++
		}
	}
	return done, nil
}

// runJob runs one claimed job and records the outcome. It reports whether the
// job finished.
func (q *Queue) runJob(ctx context.Context, j *Job) bool {
	herr := q.callHandler(ctx, j)
	if herr != nil && ctx.Err() != nil && (errors.Is(herr, context.Canceled) || errors.Is(herr, context.DeadlineExceeded)) {
		// The worker is stopping, not the job failing: no try is counted and
		// the job is left to its lease.
		return false
	}
	// The outcome is recorded even when ctx ended while the handler ran.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if herr == nil {
		if err := q.cfg.Store.FinishJob(rctx, j.ID, q.holder); err != nil {
			q.emit(&ErrorEvent{ItemID: j.ItemID, Op: "store", Err: err})
			return false
		}
		return true
	}
	q.emit(&ErrorEvent{ItemID: j.ItemID, Op: "job", Err: herr})
	text := herr.Error()
	if len(text) > maxErrorText {
		text = strings.ToValidUTF8(text[:maxErrorText], "")
	}
	// FailJob counts the try itself.
	park := j.Tries+1 >= q.maxTries
	if err := q.cfg.Store.FailJob(rctx, j.ID, q.holder, text, q.cfg.Now().Add(q.retryDelay(j.Tries)), park); err != nil {
		q.emit(&ErrorEvent{ItemID: j.ItemID, Op: "store", Err: err})
	}
	return false
}

// callHandler runs the handler of the job's kind; a panic becomes an error. A
// kind without a handler finishes as a no-op.
func (q *Queue) callHandler(ctx context.Context, j *Job) (err error) {
	h := q.handlers[j.Kind]
	if h == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, j)
}

// retryDelay is the wait after a job that had `tries` failed tries before this one.
func (q *Queue) retryDelay(tries int) time.Duration {
	if len(q.retryDelays) == 0 {
		return 0
	}
	if tries >= len(q.retryDelays) {
		tries = len(q.retryDelays) - 1
	}
	return q.retryDelays[tries]
}

// Run calls Work, then waits every, until ctx ends. It never panics out.
func (q *Queue) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Second
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		q.safeWork(ctx)
		timer.Reset(every)
	}
}

func (q *Queue) safeWork(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			q.emit(&ErrorEvent{Op: "job", Err: fmt.Errorf("worker panic: %v", r)})
		}
	}()
	if _, err := q.Work(ctx); err != nil && ctx.Err() == nil {
		q.emit(&ErrorEvent{Op: "store", Err: err})
	}
}

// Parked lists the jobs that kept failing and wait for the developer. Only the
// developer may.
func (q *Queue) Parked(ctx context.Context, a *Approver) ([]*Job, error) {
	if a == nil || !a.Developer {
		return nil, ErrNotFound
	}
	return q.cfg.Store.ParkedJobs(ctx)
}

// RetryParked puts a parked job back in the queue with a fresh count of
// tries. Only the developer may; a job that is not parked is not found.
func (q *Queue) RetryParked(ctx context.Context, a *Approver, jobID string) error {
	if a == nil || !a.Developer {
		return ErrNotFound
	}
	parked, err := q.cfg.Store.ParkedJobs(ctx)
	if err != nil {
		return err
	}
	for _, j := range parked {
		if j.ID == jobID {
			return q.cfg.Store.RetryJob(ctx, jobID, q.cfg.Now())
		}
	}
	return ErrNotFound
}

// handleNotify posts one requester notice to the ticket of the job's source.
// The notice key is the job ID, so a second run posts nothing new. A source,
// item or ticket that is gone finishes the job.
func (q *Queue) handleNotify(ctx context.Context, j *Job) error {
	var p struct {
		Source string            `json:"source"`
		Notice string            `json:"notice"`
		Args   map[string]string `json:"args"`
	}
	if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
		return fmt.Errorf("notify payload: %w", err)
	}
	item, err := q.cfg.Store.Item(ctx, j.ItemID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	sources, err := q.cfg.Store.Sources(ctx, item.ID)
	if err != nil {
		return err
	}
	var src *Source
	for _, s := range sources {
		if s.ID == p.Source {
			src = s
		}
	}
	if src == nil || src.Dropped && p.Notice != "dropped" {
		return nil
	}
	args := map[string]string{}
	for k, v := range p.Args {
		args[k] = v
	}
	args["summary"] = item.Summary
	text := noticeText(p.Notice, src.Language, args)
	if text == "" {
		return fmt.Errorf("notify: unknown notice %q", p.Notice)
	}
	_, err = q.cfg.Support.PostNotice(ctx, src.TicketID, text, j.ID)
	if errors.Is(err, support.ErrTicketNotFound) {
		return nil
	}
	return err
}
