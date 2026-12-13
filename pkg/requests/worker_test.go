package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/golaravel/golaravel/pkg/support"
)

var dev = &Approver{ID: "dev", Developer: true}

// addTicket stores a chat ticket for the intake ingested with ingest("id", ...).
func (f *fixture) addTicket(t *testing.T, id, lang string) {
	t.Helper()
	err := f.svc.Store().CreateTicket(context.Background(), &support.Ticket{
		ID: "T-" + id, TenantID: "t1", UserKey: "user-" + id, Language: lang, CreatedAt: f.now, UpdatedAt: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// ingestIn ingests a feature from a ticket in the given language.
func (f *fixture) ingestIn(t *testing.T, id, lang string) {
	t.Helper()
	tkt := tk("T-"+id, "t1")
	tkt.Language = lang
	if err := f.q.Ingest(context.Background(), tkt, intake(id, "T-"+id, "t1", support.IntakeFeature)); err != nil {
		t.Fatal(err)
	}
	f.addTicket(t, id, lang)
}

// ingestKind ingests an English intake of the given kind and stores its chat ticket.
func (f *fixture) ingestKind(t *testing.T, id, kind string) {
	t.Helper()
	tkt := tk("T-"+id, "t1")
	tkt.Language = "en"
	if err := f.q.Ingest(context.Background(), tkt, intake(id, "T-"+id, "t1", kind)); err != nil {
		t.Fatal(err)
	}
	f.addTicket(t, id, "en")
}

func (f *fixture) notices(t *testing.T, id string) []string {
	t.Helper()
	tk, err := f.svc.Store().GetTicket(context.Background(), "T-"+id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range tk.Messages {
		if m.SenderType == "system" {
			out = append(out, m.Content)
		}
	}
	return out
}

func (f *fixture) work(t *testing.T) int {
	t.Helper()
	n, err := f.q.Work(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) errors() *[]*ErrorEvent {
	var mu sync.Mutex
	var out []*ErrorEvent
	f.q.OnEvent(func(ev any) {
		if e, ok := ev.(*ErrorEvent); ok {
			mu.Lock()
			out = append(out, e)
			mu.Unlock()
		}
	})
	return &out
}

func TestNotifyPostsInTheTicketLanguage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestIn(t, "si", "si")
	f.ingestIn(t, "xx", "xx")
	f.work(t)
	want := noticeText("received", "si", map[string]string{"summary": "Dark mode"})
	if got := f.notices(t, "si"); len(got) != 1 || got[0] != want || got[0] == noticeText("received", "en", map[string]string{"summary": "Dark mode"}) {
		t.Fatalf("si notices: %q", got)
	}
	en := noticeText("received", "en", map[string]string{"summary": "Dark mode"})
	if got := f.notices(t, "xx"); len(got) != 1 || got[0] != en {
		t.Fatalf("unknown language notices: %q", got)
	}
}

func TestNotifyKeepsTheRejectionReasonAndNoOtherNames(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestIn(t, "a", "en")
	src0, _ := f.store.SourceByIntake(context.Background(), "a")
	item, _ := f.store.Item(context.Background(), src0.ItemID)
	src, _ := f.store.Sources(context.Background(), item.ID)
	payload := fmt.Sprintf(`{"source":%q,"notice":"rejected","args":{"reason":"Too big for now"}}`, src[0].ID)
	err := f.store.Tx(context.Background(), func(tx Tx) error {
		return tx.Enqueue(context.Background(), &Job{ID: "J-rej", ItemID: item.ID, Kind: JobNotify, Payload: payload, RunAt: f.now})
	})
	if err != nil {
		t.Fatal(err)
	}
	f.work(t)
	got := f.notices(t, "a")
	if len(got) != 2 || got[1] != `Your request "Dark mode" was declined. Reason: Too big for now` {
		t.Fatalf("notices: %q", got)
	}
	for _, n := range got {
		if strings.Contains(n, "t1") || strings.Contains(n, "mage original words") {
			t.Fatalf("notice leaks: %q", n)
		}
	}
}

func TestNotifyIsNotRepeated(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	ctx := context.Background()
	// A worker runs the job but never finishes it.
	j, err := f.store.ClaimJob(ctx, "crashed", time.Minute, f.now)
	if err != nil || j == nil || j.Kind != JobNotify {
		t.Fatalf("claim: %+v %v", j, err)
	}
	if err := f.q.handlers[JobNotify](ctx, j); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(2 * time.Minute) // the lease ran out
	f.work(t)
	if got := f.notices(t, "a"); len(got) != 1 {
		t.Fatalf("notices: %q", got)
	}
}

func TestNotifyForMissingTicketFinishes(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingest(t, "a", "t1", support.IntakeFeature) // no chat ticket exists
	errs := f.errors()
	f.work(t)
	parked, _ := f.store.ParkedJobs(context.Background())
	if len(parked) != 0 || len(*errs) != 0 {
		t.Fatalf("parked %d, errors %d", len(parked), len(*errs))
	}
	if j, _ := f.store.ClaimJob(context.Background(), "x", time.Minute, f.now.Add(24*time.Hour)); j != nil {
		t.Fatalf("job still queued: %+v", j)
	}
}

func TestNotifyForMissingSourceOrItemFinishes(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	item := f.ingest(t, "a", "t1", support.IntakeFeature)
	ctx := context.Background()
	for _, j := range []*Job{
		{ID: "J-1", ItemID: item.ID, Kind: JobNotify, Payload: `{"source":"SRC-gone","notice":"done","args":{}}`},
		{ID: "J-2", ItemID: "REQ-gone", Kind: JobNotify, Payload: `{"source":"SRC-gone","notice":"done","args":{}}`},
	} {
		j.RunAt = f.now
		if err := f.store.Tx(ctx, func(tx Tx) error { return tx.Enqueue(ctx, j) }); err != nil {
			t.Fatal(err)
		}
	}
	f.work(t)
	if parked, _ := f.store.ParkedJobs(ctx); len(parked) != 0 {
		t.Fatalf("parked: %+v", parked)
	}
}

func TestDroppedSourceGetsNoNotice(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	item := f.ingest(t, "a", "t1", support.IntakeFeature)
	f.addTicket(t, "a", "en")
	ctx := context.Background()
	err := f.store.Tx(ctx, func(tx Tx) error {
		src, _ := tx.Sources(ctx, item.ID)
		src[0].Dropped = true
		return tx.UpdateSource(ctx, src[0])
	})
	if err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if got := f.notices(t, "a"); len(got) != 0 {
		t.Fatalf("notices: %q", got)
	}
}

func TestUnregisteredKindFinishesAsNoOp(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{}) // enqueues dedupe and issue_create
	f.ingestKind(t, "a", support.IntakeBug)
	delete(f.q.handlers, JobDedupe)
	delete(f.q.handlers, JobIssueCreate)
	if n := f.work(t); n != 4 {
		t.Fatalf("done: %d", n)
	}
	if parked, _ := f.store.ParkedJobs(context.Background()); len(parked) != 0 {
		t.Fatalf("parked: %+v", parked)
	}
}

func TestFailingJobRetriesThenParks(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.retryDelays = []time.Duration{time.Minute, 2 * time.Minute}
	f.q.maxTries = 3
	var calls int
	var failing atomic.Bool
	failing.Store(true)
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error {
		calls++
		if failing.Load() {
			return errors.New("boom")
		}
		return nil
	}
	errs := f.errors()
	f.ingestKind(t, "a", support.IntakeBug)

	f.work(t)
	if calls != 1 {
		t.Fatalf("calls: %d", calls)
	}
	f.work(t) // still inside the first delay
	if calls != 1 {
		t.Fatalf("calls before the delay passed: %d", calls)
	}
	f.now = f.now.Add(time.Minute)
	f.work(t)
	if calls != 2 {
		t.Fatalf("calls after 1m: %d", calls)
	}
	f.now = f.now.Add(time.Minute) // the second delay is 2m, so not yet
	f.work(t)
	if calls != 2 {
		t.Fatalf("calls before the longer delay: %d", calls)
	}
	f.now = f.now.Add(time.Minute)
	f.work(t)
	if calls != 3 {
		t.Fatalf("calls: %d", calls)
	}
	if len(*errs) != 3 || (*errs)[0].Op != "job" || (*errs)[0].ItemID == "" {
		t.Fatalf("errors: %+v", *errs)
	}
	ctx := context.Background()
	parked, err := f.q.Parked(ctx, dev)
	if err != nil || len(parked) != 1 || parked[0].Kind != JobDedupe || parked[0].Tries != 3 || parked[0].LastError != "boom" {
		t.Fatalf("parked: %+v %v", parked, err)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.work(t)
	if calls != 3 {
		t.Fatalf("a parked job ran: %d", calls)
	}

	for _, a := range []*Approver{nil, {ID: "x", Stage: "owner"}} {
		if _, err := f.q.Parked(ctx, a); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Parked for %+v: %v", a, err)
		}
		if err := f.q.RetryParked(ctx, a, parked[0].ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("RetryParked for %+v: %v", a, err)
		}
	}
	if err := f.q.RetryParked(ctx, dev, "JOB-unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown job: %v", err)
	}
	failing.Store(false)
	if err := f.q.RetryParked(ctx, dev, parked[0].ID); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if calls != 4 {
		t.Fatalf("calls after retry: %d", calls)
	}
	if parked, _ := f.q.Parked(ctx, dev); len(parked) != 0 {
		t.Fatalf("still parked: %+v", parked)
	}
	// Only a parked job can be retried.
	if err := f.q.RetryParked(ctx, dev, parkedID(t, f)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finished job: %v", err)
	}
}

// parkedID returns the ID of any job that exists but is not parked.
func parkedID(t *testing.T, f *fixture) string {
	t.Helper()
	j, err := f.store.ClaimJob(context.Background(), "peek", time.Minute, f.now.Add(1000*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		return j.ID
	}
	return "JOB-none"
}

func TestHandlerPanicIsAFailure(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.retryDelays = []time.Duration{0}
	f.q.maxTries = 2
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error { panic("kaboom") }
	errs := f.errors()
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	parked, _ := f.q.Parked(context.Background(), dev)
	if len(parked) != 1 || !strings.Contains(parked[0].LastError, "kaboom") || len(*errs) != 2 {
		t.Fatalf("parked %+v errors %d", parked, len(*errs))
	}
}

func TestParkedJobDoesNotBlockTheItem(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{})
	f.q.retryDelays = []time.Duration{0}
	f.q.maxTries = 2
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error { return errors.New("down") }
	var created int
	f.q.handlers[JobIssueCreate] = func(context.Context, *Job) error { created++; return nil }
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	if parked, _ := f.q.Parked(context.Background(), dev); len(parked) != 1 {
		t.Fatalf("parked: %+v", parked)
	}
	if created != 1 {
		t.Fatalf("the later job of the item did not run: %d", created)
	}
}

func TestFailedJobBlocksTheItemUntilItRunsAgain(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{})
	f.q.retryDelays = []time.Duration{time.Minute}
	f.q.maxTries = 5
	fail := true
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error {
		if fail {
			return errors.New("down")
		}
		return nil
	}
	var created int
	f.q.handlers[JobIssueCreate] = func(context.Context, *Job) error { created++; return nil }
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	if created != 0 {
		t.Fatalf("ran past a failed job: %d", created)
	}
	fail = false
	f.now = f.now.Add(time.Minute)
	f.work(t)
	if created != 1 {
		t.Fatalf("created: %d", created)
	}
}

func TestCatchUpErrorIsReportedAndWorkContinues(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	errs := f.errors()
	f.q.cfg.Store = failingMark{f.store}
	n, err := f.q.Work(context.Background())
	if err != nil || n == 0 {
		t.Fatalf("work: %d %v", n, err)
	}
	if len(*errs) != 1 || (*errs)[0].Op != "ingest" {
		t.Fatalf("errors: %+v", *errs)
	}
}

// failingMark makes CatchUp fail while the rest of the store works.
type failingMark struct{ *MemoryStore }

func (failingMark) Mark(context.Context) (time.Time, error) {
	return time.Time{}, errors.New("mark failed")
}

func TestWorkReturnsTheFinishedCount(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	if n := f.work(t); n != 2 { // notify + dedupe
		t.Fatalf("done: %d", n)
	}
	if n := f.work(t); n != 0 {
		t.Fatalf("second pass: %d", n)
	}
}

func TestTwoWorkersRunEachJobOnce(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	for i := range 40 {
		id := fmt.Sprintf("n%02d", i)
		f.ingestKind(t, id, support.IntakeFeature)
	}
	q2, err := New(f.q.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if q2.holder == f.q.holder {
		t.Fatal("holder IDs must differ")
	}
	var runs atomic.Int64
	for _, q := range []*Queue{f.q, q2} {
		inner := q.handlers[JobNotify]
		q.handlers[JobNotify] = func(ctx context.Context, j *Job) error { runs.Add(1); return inner(ctx, j) }
	}
	var wg sync.WaitGroup
	var total atomic.Int64
	for _, q := range []*Queue{f.q, q2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := q.Work(context.Background())
			if err != nil {
				t.Error(err)
			}
			total.Add(int64(n))
		}()
	}
	wg.Wait()
	if total.Load() != 80 || runs.Load() != 40 {
		t.Fatalf("finished %d, notify runs %d", total.Load(), runs.Load())
	}
	for i := range 40 {
		if got := f.notices(t, fmt.Sprintf("n%02d", i)); len(got) != 1 {
			t.Fatalf("ticket %d notices: %q", i, got)
		}
	}
}

func TestRunStopsWithContext(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	reached := make(chan struct{})
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error { close(reached); return nil } // runs after the notify job
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.q.Run(ctx, 5*time.Millisecond)
		close(done)
	}()
	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not process the jobs")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if len(f.notices(t, "a")) != 1 {
		t.Fatal("the notice was not posted")
	}
}

func TestRunSurvivesAPanic(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.cfg.Store = panicMark{f.store}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.q.Run(ctx, 5*time.Millisecond)
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

type panicMark struct{ *MemoryStore }

func (panicMark) Mark(context.Context) (time.Time, error) { panic("store exploded") }

func TestStoredErrorTextIsCutOnARuneBoundary(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.retryDelays = []time.Duration{0}
	f.q.maxTries = 1
	long := strings.Repeat("අයිතමය", 200) // three-byte letters; 500 is not a multiple of 3
	f.q.handlers[JobDedupe] = func(context.Context, *Job) error { return errors.New(long) }
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	parked, _ := f.q.Parked(context.Background(), dev)
	if len(parked) != 1 {
		t.Fatalf("parked: %+v", parked)
	}
	got := parked[0].LastError
	if !utf8.ValidString(got) || len(got) > maxErrorText || len(got) < maxErrorText-3 || !strings.HasPrefix(long, got) {
		t.Fatalf("stored error: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
}

func TestCancelledHandlerIsNotAFailedTry(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.retryDelays = []time.Duration{0}
	f.q.maxTries = 1
	errs := f.errors()
	ctx, cancel := context.WithCancel(context.Background())
	f.q.handlers[JobDedupe] = func(ctx context.Context, _ *Job) error { cancel(); return ctx.Err() }
	f.ingestKind(t, "a", support.IntakeBug)
	if _, err := f.q.Work(ctx); err != nil {
		t.Fatal(err)
	}
	if parked, _ := f.q.Parked(context.Background(), dev); len(parked) != 0 {
		t.Fatalf("a cancelled job was parked: %+v", parked)
	}
	for _, e := range *errs {
		if e.Op == "job" || e.Op == "ingest" {
			t.Fatalf("error event after cancel: %+v", e)
		}
	}
	// The job is left to its lease with no try counted.
	j, err := f.store.ClaimJob(context.Background(), "other", time.Minute, f.now.Add(jobLease+time.Second))
	if err != nil || j == nil || j.Kind != JobDedupe || j.Tries != 0 {
		t.Fatalf("job after cancel: %+v %v", j, err)
	}
}
