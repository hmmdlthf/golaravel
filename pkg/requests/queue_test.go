package requests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/support"
)

type fixture struct {
	q     *Queue
	store *MemoryStore
	svc   *support.Service
	now   time.Time
}

var ownerT1 = Stage{Name: "owner", TenantID: "t1"}
var superAdmin = Stage{Name: "super_admin"}

func ladderOf(stages ...Stage) func(context.Context, *support.Ticket) []Stage {
	return func(context.Context, *support.Ticket) []Stage { return stages }
}

type stubTracker struct{ Tracker }

func newFixture(t *testing.T, ladder func(context.Context, *support.Ticket) []Stage, tr Tracker) *fixture {
	t.Helper()
	f := &fixture{
		store: NewMemoryStore(),
		svc:   support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase()),
		now:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	}
	q, err := New(Config{Store: f.store, Support: f.svc, Ladder: ladder, Tracker: tr, Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	f.q = q
	return f
}

func tk(id, tenant string) *support.Ticket {
	return &support.Ticket{ID: id, TenantID: tenant, UserKey: "user-" + id, Language: "si"}
}

func intake(id, ticket, tenant, kind string) *support.Intake {
	return &support.Intake{
		ID: id, TicketID: ticket, TenantID: tenant, Kind: kind, Summary: "Dark mode", Details: "details",
		Level: "medium", Original: "mage original words", RecordingID: "rec-1", AppName: "shop", AppVersion: "1.2.0",
		Status: support.IntakeStatusNew, CreatedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	}
}

// ingestFeature ingests a feature intake from ticket tenant t1 and returns the item.
func (f *fixture) ingest(t *testing.T, id, tenant, kind string) *Item {
	t.Helper()
	in := intake(id, "T-"+id, tenant, kind)
	if err := f.q.Ingest(context.Background(), tk("T-"+id, tenant), in); err != nil {
		t.Fatal(err)
	}
	src, err := f.store.SourceByIntake(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.store.Item(context.Background(), src.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

type notifyPayload struct {
	Source, Notice string
	Args           map[string]string
}

// drain claims and finishes every job in order and returns them.
func drain(t *testing.T, s *MemoryStore, now time.Time) []*Job {
	t.Helper()
	var out []*Job
	for range 100 {
		j, err := s.ClaimJob(context.Background(), "test", time.Minute, now)
		if err != nil {
			t.Fatal(err)
		}
		if j == nil {
			return out
		}
		out = append(out, j)
		if err := s.FinishJob(context.Background(), j.ID, "test"); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("too many jobs")
	return nil
}

func jobKinds(jobs []*Job) []string {
	var out []string
	for _, j := range jobs {
		k := j.Kind
		if j.Kind == JobNotify {
			var p notifyPayload
			_ = json.Unmarshal([]byte(j.Payload), &p)
			k += ":" + p.Notice
		}
		out = append(out, k)
	}
	return out
}

func wantKinds(t *testing.T, jobs []*Job, want ...string) {
	t.Helper()
	got := strings.Join(jobKinds(jobs), ",")
	if got != strings.Join(want, ",") {
		t.Fatalf("jobs = %s, want %s", got, strings.Join(want, ","))
	}
}

func TestFeatureStartsAtFirstStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	if item.State != StatePending || len(item.Ladder) != 2 || item.Ladder[0] != ownerT1 || item.Ladder[1] != superAdmin {
		t.Fatalf("item: %+v", item)
	}
	if item.Summary != "Dark mode" || item.AppName != "shop" || item.Kind != support.IntakeFeature || !strings.HasPrefix(item.ID, "REQ-") {
		t.Fatalf("item: %+v", item)
	}
	h, _ := f.store.History(context.Background(), item.ID)
	if len(h) != 1 || h[0].From != "" || h[0].To != StatePending || h[0].By != "chat" {
		t.Fatalf("history: %+v", h)
	}
	src, _ := f.store.Sources(context.Background(), item.ID)
	if len(src) != 1 || src[0].UserKey != "user-T-in-1" || src[0].Language != "si" || src[0].TenantID != "t1" ||
		src[0].Original != "mage original words" || src[0].RecordingID != "rec-1" || src[0].IntakeID != "in-1" || len(src[0].Ladder) != 2 {
		t.Fatalf("source: %+v", src)
	}
	wantKinds(t, drain(t, f.store, f.now), "notify:received", "dedupe")
}

func TestFeatureWithEmptyLadderGoesToDeveloper(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	if item.State != StateWithDeveloper || len(item.Ladder) != 0 {
		t.Fatalf("item: %+v", item)
	}
	h, _ := f.store.History(context.Background(), item.ID)
	if len(h) != 1 || h[0].To != StateWithDeveloper || h[0].From != "" {
		t.Fatalf("history: %+v", h)
	}
	wantKinds(t, drain(t, f.store, f.now), "notify:received", "notify:with_developer", "dedupe")
}

func TestBugGoesToDeveloper(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	item := f.ingest(t, "in-1", "t1", support.IntakeBug)
	if item.State != StateWithDeveloper || len(item.Ladder) != 0 {
		t.Fatalf("item: %+v", item)
	}
	src, _ := f.store.Sources(context.Background(), item.ID)
	if len(src) != 1 || len(src[0].Ladder) != 1 || src[0].Ladder[0] != ownerT1 {
		t.Fatalf("a bug source keeps the cleaned ladder: %+v", src)
	}
	wantKinds(t, drain(t, f.store, f.now), "notify:received", "notify:with_developer", "dedupe")
}

func TestDeveloperStageEnqueuesIssueCreateWithTracker(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{})
	f.ingest(t, "in-1", "t1", support.IntakeBug)
	wantKinds(t, drain(t, f.store, f.now), "notify:received", "notify:with_developer", "dedupe", "issue_create")
}

func TestIngestTwiceMakesOneItem(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingest(t, "in-1", "t1", support.IntakeFeature)
	f.ingest(t, "in-1", "t1", support.IntakeFeature)
	items, _ := f.store.Items(context.Background(), ItemFilter{})
	if len(items) != 1 {
		t.Fatalf("items: %d", len(items))
	}
	if n := len(drain(t, f.store, f.now)); n != 2 {
		t.Fatalf("jobs: %d", n)
	}
}

func TestLadderIsCleaned(t *testing.T) {
	f := newFixture(t, ladderOf(
		Stage{Name: "", TenantID: "t1"}, ownerT1, Stage{Name: StageDeveloper}, ownerT1, superAdmin), nil)
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	if len(item.Ladder) != 2 || item.Ladder[0] != ownerT1 || item.Ladder[1] != superAdmin {
		t.Fatalf("ladder: %+v", item.Ladder)
	}
}

func TestRefusedIntakeBecomesRefusal(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	in := intake("in-1", "T1", "t1", support.IntakeFeature)
	in.Status = support.IntakeStatusRefused
	in.Reason = "billing is off limits"
	if err := f.q.Ingest(context.Background(), tk("T1", "t1"), in); err != nil {
		t.Fatal(err)
	}
	items, _ := f.store.Items(context.Background(), ItemFilter{})
	if len(items) != 0 {
		t.Fatalf("items: %d", len(items))
	}
	rs, _ := f.store.Refusals(context.Background(), 0, 0)
	if len(rs) != 1 || rs[0].Summary != "Dark mode" || rs[0].Reason != "billing is off limits" || rs[0].IntakeID != "in-1" || rs[0].TenantID != "t1" {
		t.Fatalf("refusals: %+v", rs)
	}
	if n := len(drain(t, f.store, f.now)); n != 0 {
		t.Fatalf("jobs: %d", n)
	}
}

func TestListenerIngestsFromARealTurn(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.svc.SetProvider(ai.NewFake(
		&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "request_feature", Args: map[string]any{
			"summary": "Dark mode", "details": "please", "size": "small"}}}},
		&ai.Response{Text: "noted"}))
	f.q.Attach()
	done := make(chan error, 1)
	go func() {
		_, _, err := f.svc.SendUserMessage(context.Background(), "T9", "u1", "Ann", "I want dark mode")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the turn deadlocked")
	}
	got, err := f.q.Waiting(context.Background(), &Approver{ID: "a", Stage: "owner", TenantID: "t1"})
	if err != nil || len(got) != 1 {
		t.Fatalf("waiting: %v %v", got, err)
	}
	items, _ := f.store.Items(context.Background(), ItemFilter{})
	if len(items) != 1 || items[0].Summary != "Dark mode" || items[0].State != StatePending {
		t.Fatalf("items: %+v", items)
	}
}

func TestCatchUpFindsMissedIntakes(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.q.cfg.StartFrom = f.now.Add(-time.Hour)
	ctx := context.Background()
	if err := f.svc.Store().CreateTicket(ctx, tk("T1", "t1")); err != nil {
		t.Fatal(err)
	}
	in := intake("in-1", "T1", "t1", support.IntakeFeature)
	if err := f.svc.Store().(support.IntakeStore).AddIntake(ctx, in); err != nil {
		t.Fatal(err)
	}
	n, err := f.q.CatchUp(ctx)
	if err != nil || n != 1 {
		t.Fatalf("first: %d %v", n, err)
	}
	n, err = f.q.CatchUp(ctx)
	if err != nil || n != 0 {
		t.Fatalf("second: %d %v", n, err)
	}
	mark, _ := f.store.Mark(ctx)
	if !mark.Equal(in.CreatedAt) {
		t.Fatalf("mark %v, want %v", mark, in.CreatedAt)
	}
	items, _ := f.store.Items(ctx, ItemFilter{})
	if len(items) != 1 {
		t.Fatalf("items: %d", len(items))
	}
}

func TestFirstCatchUpStartsNowWithoutStartFrom(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	ctx := context.Background()
	is := f.svc.Store().(support.IntakeStore)
	if err := f.svc.Store().CreateTicket(ctx, tk("T1", "t1")); err != nil {
		t.Fatal(err)
	}
	old := intake("in-old", "T1", "t1", support.IntakeFeature)
	old.CreatedAt = f.now.Add(-time.Minute) // within the look-back, still before the start
	if err := is.AddIntake(ctx, old); err != nil {
		t.Fatal(err)
	}
	for pass := range 2 {
		if n, err := f.q.CatchUp(ctx); err != nil || n != 0 {
			t.Fatalf("pass %d: %d %v", pass+1, n, err)
		}
	}
	fresh := intake("in-new", "T1", "t1", support.IntakeFeature)
	fresh.CreatedAt = f.now.Add(time.Second)
	if err := is.AddIntake(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	if n, err := f.q.CatchUp(ctx); err != nil || n != 1 {
		t.Fatalf("after start: %d %v", n, err)
	}
	if _, err := f.store.SourceByIntake(ctx, "in-old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old intake was ingested: %v", err)
	}
}

func TestCatchUpSkipsKnownIntakesBeforeTheLadderHook(t *testing.T) {
	calls := 0
	f := newFixture(t, func(context.Context, *support.Ticket) []Stage { calls++; return []Stage{ownerT1} }, nil)
	f.q.cfg.StartFrom = f.now.Add(-time.Hour)
	ctx := context.Background()
	is := f.svc.Store().(support.IntakeStore)
	if err := f.svc.Store().CreateTicket(ctx, tk("T1", "t1")); err != nil {
		t.Fatal(err)
	}
	if err := is.AddIntake(ctx, intake("in-1", "T1", "t1", support.IntakeFeature)); err != nil {
		t.Fatal(err)
	}
	refused := intake("in-2", "T1", "t1", support.IntakeFeature)
	refused.Status = support.IntakeStatusRefused
	if err := is.AddIntake(ctx, refused); err != nil {
		t.Fatal(err)
	}
	if n, err := f.q.CatchUp(ctx); err != nil || n != 2 {
		t.Fatalf("first: %d %v", n, err)
	}
	// The ticket is gone: a known intake must not even look it up.
	f.q.cfg.Support = support.NewService(&noTicketStore{f.svc.Store().(*support.MemorySupportStore)}, support.NewKnowledgeBase())
	var errs []*ErrorEvent
	f.q.OnEvent(func(e any) {
		if ev, ok := e.(*ErrorEvent); ok {
			errs = append(errs, ev)
		}
	})
	if n, err := f.q.CatchUp(ctx); err != nil || n != 0 {
		t.Fatalf("second: %d %v", n, err)
	}
	if calls != 1 || len(errs) != 0 {
		t.Fatalf("ladder hook calls %d, errors %+v", calls, errs)
	}
}

// noTicketStore loses every ticket but keeps the intakes.
type noTicketStore struct{ *support.MemorySupportStore }

func (noTicketStore) GetTicket(context.Context, string) (*support.Ticket, error) {
	return nil, support.ErrTicketNotFound
}

func TestNewNeedsStoreAndSupport(t *testing.T) {
	svc := support.NewService(support.NewMemorySupportStore(), support.NewKnowledgeBase())
	if _, err := New(Config{Support: svc}); err == nil {
		t.Fatal("no store")
	}
	if _, err := New(Config{Store: NewMemoryStore()}); err == nil {
		t.Fatal("no support")
	}
}

func TestEventsFireAfterCommit(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	var mu sync.Mutex
	var got []any
	f.q.OnEvent(func(e any) { mu.Lock(); got = append(got, e); mu.Unlock() })
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	if err := f.q.Approve(context.Background(), &Approver{ID: "a", Stage: "owner", TenantID: "t1"}, item.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("events: %+v", got)
	}
	ev, ok := got[1].(*ItemChangedEvent)
	if !ok || ev.From != StatePending || ev.To != StateWithDeveloper || ev.Item.ID != item.ID {
		t.Fatalf("event: %#v", got[1])
	}
}

func TestBoundariesOnlyForDeveloper(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	ctx := context.Background()
	b := &Boundaries{Allowed: []string{"UI tweaks"}, Refused: []string{"changes to billing"}, Notes: "be kind"}
	for _, a := range []*Approver{{ID: "o", Stage: "owner", TenantID: "t1"}, {ID: "s", Stage: "super_admin"}, {ID: "n"}} {
		if err := f.q.SetBoundaries(ctx, a, b); !errors.Is(err, ErrNotFound) {
			t.Fatalf("set by %s: %v", a.ID, err)
		}
		if _, err := f.q.GetBoundaries(ctx, a); !errors.Is(err, ErrNotFound) {
			t.Fatalf("get by %s: %v", a.ID, err)
		}
		if _, err := f.q.Refusals(ctx, a, 10, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("refusals by %s: %v", a.ID, err)
		}
	}
	dev := &Approver{ID: "d", Developer: true}
	if err := f.q.SetBoundaries(ctx, dev, b); err != nil {
		t.Fatal(err)
	}
	got, err := f.q.GetBoundaries(ctx, dev)
	if err != nil || len(got.Refused) != 1 || got.Refused[0] != "changes to billing" || got.Notes != "be kind" {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := f.q.Refusals(ctx, dev, 10, 0); err != nil {
		t.Fatal(err)
	}
}

func TestBoundariesReachTheAssistant(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	ctx := context.Background()
	fake := ai.NewFake(&ai.Response{Text: "ok"}, &ai.Response{Text: "ok"})
	f.svc.SetProvider(fake)
	f.q.Attach()
	if _, _, err := f.svc.SendUserMessage(ctx, "T1", "u1", "Ann", "hello"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fake.Requests()[0].System, "Request rules:") {
		t.Fatal("rules present before any are saved")
	}
	err := f.q.SetBoundaries(ctx, &Approver{ID: "d", Developer: true},
		&Boundaries{Allowed: []string{"UI tweaks"}, Refused: []string{"changes to billing"}, Notes: "be kind"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.SendUserMessage(ctx, "T1", "u1", "Ann", "again"); err != nil {
		t.Fatal(err)
	}
	sys := fake.Requests()[1].System
	for _, want := range []string{"Allowed:", "UI tweaks", "Refused:", "changes to billing", "be kind"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("system prompt lacks %q: %q", want, sys)
		}
	}
}
