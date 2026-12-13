package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/support"
)

// matchReply is a provider reply that calls same_request with the given match.
func matchReply(match any) *ai.Response {
	return &ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "same_request", Args: map[string]any{"match": match}}}}
}

// withProvider turns the duplicate check on for the fixture.
func (f *fixture) withProvider(p ai.Provider, b ai.Budget) {
	f.q.cfg.Provider = p
	f.q.cfg.Budget = b
}

// ingestAt ingests a feature or bug one minute after the previous call and returns its item.
func (f *fixture) ingestAt(t *testing.T, id, tenant, kind string) *Item {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	return f.ingest(t, id, tenant, kind)
}

func (f *fixture) item(t *testing.T, id string) *Item {
	t.Helper()
	it, err := f.store.Item(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func (f *fixture) liveSources(t *testing.T, id string) int {
	t.Helper()
	src, err := f.store.Sources(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range src {
		if !s.Dropped {
			n++
		}
	}
	return n
}

func (f *fixture) history(t *testing.T, id string) []*History {
	t.Helper()
	h, err := f.store.History(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (f *fixture) setIssue(t *testing.T, id string, n int) {
	t.Helper()
	ctx := context.Background()
	err := f.store.Tx(ctx, func(tx Tx) error {
		it, err := tx.Item(ctx, id)
		if err != nil {
			return err
		}
		it.IssueNumber = n
		return tx.UpdateItem(ctx, it)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) setState(t *testing.T, id string, s State) {
	t.Helper()
	ctx := context.Background()
	err := f.store.Tx(ctx, func(tx Tx) error {
		it, err := tx.Item(ctx, id)
		if err != nil {
			return err
		}
		it.State = s
		return tx.UpdateItem(ctx, it)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type arrivals struct {
	mu  sync.Mutex
	ids []string
}

func (f *fixture) arrivals() *arrivals {
	a := &arrivals{}
	f.q.OnEvent(func(ev any) {
		if e, ok := ev.(*ItemArrivedEvent); ok {
			a.mu.Lock()
			a.ids = append(a.ids, e.Item.ID)
			a.mu.Unlock()
		}
	})
	return a
}

func (a *arrivals) count(id string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, x := range a.ids {
		if x == id {
			n++
		}
	}
	return n
}

func (a *arrivals) total() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.ids)
}

// recorded is a job seen by a capture handler.
type recorded struct{ ItemID, Kind, Payload string }

// captureTracker registers capture handlers for the four tracker job kinds.
func captureTracker(f *fixture) *[]recorded {
	var mu sync.Mutex
	var out []recorded
	for _, k := range []string{JobIssueComment, JobIssueUpdate, JobIssueClose, JobIssueCreate} {
		f.q.handlers[k] = func(_ context.Context, j *Job) error {
			mu.Lock()
			out = append(out, recorded{j.ItemID, j.Kind, j.Payload})
			mu.Unlock()
			return nil
		}
	}
	return &out
}

func forItem(rs []recorded, id string) []recorded {
	var out []recorded
	for _, r := range rs {
		if r.ItemID == id && r.Kind != JobIssueCreate {
			out = append(out, r)
		}
	}
	return out
}

func TestMergeAtTenantStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	fake.Push(matchReply(float64(1)))
	f.work(t)

	if got := f.item(t, b.ID); got.State != StateMerged || got.MergedInto != a.ID {
		t.Fatalf("newer item: %+v", got)
	}
	keep := f.item(t, a.ID)
	if keep.State != StatePending || !keep.UpdatedAt.After(a.UpdatedAt) {
		t.Fatalf("surviving item: %+v", keep)
	}
	if n := f.liveSources(t, a.ID); n != 2 {
		t.Fatalf("sources on the surviving item: %d", n)
	}
	if n := f.liveSources(t, b.ID); n != 0 {
		t.Fatalf("sources left on the merged item: %d", n)
	}
	hb := f.history(t, b.ID)
	if last := hb[len(hb)-1]; last.From != StatePending || last.To != StateMerged || last.Reason != a.ID || last.By != "ai" {
		t.Fatalf("merged history: %+v", last)
	}
	ha := f.history(t, a.ID)
	if last := ha[len(ha)-1]; last.From != StatePending || last.To != StatePending || last.Reason != "merged "+b.ID || last.By != "ai" {
		t.Fatalf("surviving history: %+v", last)
	}
	// Both stage approvers see the survivor; the merged one is gone from the waiting list.
	owner := &Approver{ID: "o", Stage: "owner", TenantID: "t1"}
	waiting, err := f.q.Waiting(context.Background(), owner)
	if err != nil || len(waiting) != 1 || waiting[0].ID != a.ID {
		t.Fatalf("waiting: %+v %v", waiting, err)
	}
	if v, err := f.q.Open(context.Background(), owner, a.ID); err != nil || v.Count != 2 {
		t.Fatalf("open: %+v %v", v, err)
	}
}

func TestMergeAtSharedStage(t *testing.T) {
	ladder := func(_ context.Context, tk *support.Ticket) []Stage {
		return []Stage{{Name: "owner", TenantID: tk.TenantID}, superAdmin}
	}
	f := newFixture(t, ladder, nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	ctx := context.Background()
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t2", support.IntakeFeature)
	f.work(t) // different ladders: nothing to compare, no provider call
	if len(fake.Requests()) != 0 {
		t.Fatal("the provider was asked about items with different ladders")
	}
	if err := f.q.Approve(ctx, &Approver{ID: "o1", Stage: "owner", TenantID: "t1"}, a.ID); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	fake.Push(matchReply(float64(1)))
	if err := f.q.Approve(ctx, &Approver{ID: "o2", Stage: "owner", TenantID: "t2"}, b.ID); err != nil {
		t.Fatal(err)
	}
	f.work(t)

	if got := f.item(t, b.ID); got.State != StateMerged || got.MergedInto != a.ID {
		t.Fatalf("second tenant's item: %+v", got)
	}
	super := &Approver{ID: "s", Stage: "super_admin"}
	v, err := f.q.Open(ctx, super, a.ID)
	if err != nil || v.Count != 2 || v.Item.State != StatePending {
		t.Fatalf("open at super_admin: %+v %v", v, err)
	}
}

func TestMergeAtDeveloper(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{})
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	jobs := captureTracker(f)
	a := f.ingestAt(t, "a", "t1", support.IntakeBug)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeBug)
	f.setIssue(t, a.ID, 7)
	f.setIssue(t, b.ID, 9)
	fake.Push(matchReply(float64(1)))
	f.work(t)

	if got := f.item(t, b.ID); got.State != StateMerged || got.MergedInto != a.ID {
		t.Fatalf("newer bug: %+v", got)
	}
	keep := forItem(*jobs, a.ID)
	if len(keep) != 2 || keep[0].Kind != JobIssueComment || keep[1].Kind != JobIssueUpdate || keep[1].Payload != "{}" {
		t.Fatalf("jobs of the surviving item: %+v", keep)
	}
	if !strings.Contains(keep[0].Payload, "+1") || !strings.Contains(keep[0].Payload, "2") {
		t.Fatalf("surviving comment: %s", keep[0].Payload)
	}
	gone := forItem(*jobs, b.ID)
	if len(gone) != 2 || gone[0].Kind != JobIssueComment || gone[1].Kind != JobIssueClose || gone[1].Payload != `{"reason":"not_planned"}` {
		t.Fatalf("jobs of the merged item: %+v", gone)
	}
	if !strings.Contains(gone[0].Payload, "#7") || strings.Contains(gone[0].Payload, "#9") {
		t.Fatalf("merged item's comment: %s", gone[0].Payload)
	}
}

func TestNoTrackerJobsWithoutATracker(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	jobs := captureTracker(f)
	a := f.ingestAt(t, "a", "t1", support.IntakeBug)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeBug)
	f.setIssue(t, a.ID, 7)
	f.setIssue(t, b.ID, 9)
	fake.Push(matchReply(float64(1)))
	f.work(t)
	if f.item(t, b.ID).State != StateMerged || len(*jobs) != 0 {
		t.Fatalf("state %s, tracker jobs %+v", f.item(t, b.ID).State, *jobs)
	}
}

func TestDifferentLaddersDoNotMerge(t *testing.T) {
	ladder := func(_ context.Context, tk *support.Ticket) []Stage {
		return []Stage{{Name: "owner", TenantID: tk.TenantID}}
	}
	f := newFixture(t, ladder, nil)
	fake := ai.NewFake(matchReply(float64(1)))
	f.withProvider(fake, nil)
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t2", support.IntakeFeature)
	f.work(t)
	if len(fake.Requests()) != 0 || f.item(t, a.ID).State != StatePending || f.item(t, b.ID).State != StatePending {
		t.Fatalf("provider calls %d, states %s %s", len(fake.Requests()), f.item(t, a.ID).State, f.item(t, b.ID).State)
	}
}

func TestOnlyTheSameKindIsCompared(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	fake := ai.NewFake(matchReply(float64(1)))
	f.withProvider(fake, nil)
	f.ingestAt(t, "a", "t1", support.IntakeBug)
	f.work(t)
	f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	if len(fake.Requests()) != 0 {
		t.Fatal("a bug was compared with a feature")
	}
}

func TestNeverMergesIntoQuotedOrAgreed(t *testing.T) {
	for _, st := range []State{StateQuoted, StateAgreed, StateDone, StateRejected, StateMerged} {
		t.Run(string(st), func(t *testing.T) {
			f := newFixture(t, ladderOf(), nil)
			fake := ai.NewFake(matchReply(float64(1)))
			f.withProvider(fake, nil)
			arr := f.arrivals()
			a := f.ingestAt(t, "a", "t1", support.IntakeBug)
			f.work(t)
			f.setState(t, a.ID, st)
			b := f.ingestAt(t, "b", "t1", support.IntakeBug)
			f.work(t)
			if len(fake.Requests()) != 0 {
				t.Fatalf("the provider was asked with a %s candidate", st)
			}
			if got := f.item(t, b.ID); got.State != StateWithDeveloper || got.MergedInto != "" || arr.count(b.ID) != 1 {
				t.Fatalf("new item: %+v arrivals %d", got, arr.count(b.ID))
			}
		})
	}
}

func TestMergesIntoAnAcceptedItem(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	a := f.ingestAt(t, "a", "t1", support.IntakeBug)
	f.work(t)
	f.setState(t, a.ID, StateAccepted)
	b := f.ingestAt(t, "b", "t1", support.IntakeBug)
	fake.Push(matchReply(float64(1)))
	f.work(t)
	if got := f.item(t, b.ID); got.State != StateMerged || got.MergedInto != a.ID {
		t.Fatalf("new bug: %+v", got)
	}
	if f.item(t, a.ID).State != StateAccepted {
		t.Fatalf("the accepted item changed state: %s", f.item(t, a.ID).State)
	}
}

func TestNoProviderNoMerge(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	arr := f.arrivals()
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	if f.item(t, a.ID).State != StatePending || f.item(t, b.ID).State != StatePending {
		t.Fatal("an item merged without a provider")
	}
	if arr.count(a.ID) != 1 || arr.count(b.ID) != 1 {
		t.Fatalf("arrivals %d %d", arr.count(a.ID), arr.count(b.ID))
	}
}

func TestProviderErrorNoMerge(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	errs := f.errors()
	arr := f.arrivals()
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	fake.FailNext(errors.New("provider down"))
	f.work(t)
	if f.item(t, b.ID).State != StatePending {
		t.Fatal("merged although the provider failed")
	}
	var provider int
	for _, e := range *errs {
		if e.Op == "provider" && e.ItemID == b.ID {
			provider++
		}
		if e.Op == "job" {
			t.Fatalf("a provider error must not fail the job: %+v", e)
		}
	}
	if provider != 1 || arr.count(b.ID) != 1 {
		t.Fatalf("provider errors %d, arrivals %d", provider, arr.count(b.ID))
	}
	if parked, _ := f.q.Parked(context.Background(), dev); len(parked) != 0 {
		t.Fatalf("parked: %+v", parked)
	}
}

func TestOverBudgetNoMerge(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake(matchReply(float64(1)))
	budget := ai.NewMemoryBudget(ai.FixedLimit(1))
	if err := budget.Spend(context.Background(), "t1", ai.Usage{InputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	f.withProvider(fake, budget)
	errs := f.errors()
	arr := f.arrivals()
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	if len(fake.Requests()) != 0 || f.item(t, b.ID).State != StatePending || arr.count(b.ID) != 1 {
		t.Fatalf("calls %d state %s arrivals %d", len(fake.Requests()), f.item(t, b.ID).State, arr.count(b.ID))
	}
	if len(*errs) != 0 {
		t.Fatalf("over budget is not an error: %+v", *errs)
	}
}

type keyBudget struct {
	mu            sync.Mutex
	allowed, used []string
}

func (b *keyBudget) Allow(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.allowed = append(b.allowed, key)
	return nil
}

func (b *keyBudget) Spend(_ context.Context, key string, _ ai.Usage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used = append(b.used, key)
	return nil
}

func TestBudgetKeyIsTheStageTenantOrApp(t *testing.T) {
	ladder := func(_ context.Context, tk *support.Ticket) []Stage {
		return []Stage{{Name: "owner", TenantID: tk.TenantID}}
	}
	f := newFixture(t, ladder, nil)
	fake := ai.NewFake(matchReply(float64(0)), matchReply(float64(0)))
	bud := &keyBudget{}
	f.withProvider(fake, bud)
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	if got := strings.Join(bud.allowed, ","); got != "t1,t1" {
		t.Fatalf("allowed keys: %s", got)
	}
	if got := strings.Join(bud.used, ","); got != "t1,t1" {
		t.Fatalf("spent keys: %s", got)
	}

	f2 := newFixture(t, ladderOf(), nil)
	fake2 := ai.NewFake(matchReply(float64(0)), matchReply(float64(0)))
	bud2 := &keyBudget{}
	f2.withProvider(fake2, bud2)
	f2.ingestAt(t, "a", "t1", support.IntakeBug)
	f2.ingestAt(t, "b", "t1", support.IntakeBug)
	f2.work(t)
	if got := strings.Join(bud2.allowed, ","); got != "app,app" {
		t.Fatalf("developer stage key: %s", got)
	}
}

func TestDuplicateCheckSendsOnlySummaries(t *testing.T) {
	f := newFixture(t, ladderOf(Stage{Name: "owner", TenantID: "acme-tenant"}), nil)
	fake := ai.NewFake(matchReply(float64(0)))
	f.withProvider(fake, nil)
	a := f.ingestAt(t, "alpha-intake", "acme-tenant", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "beta-intake", "acme-tenant", support.IntakeFeature)
	f.work(t)
	reqs := fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls: %d", len(reqs))
	}
	var sb strings.Builder
	sb.WriteString(reqs[0].System)
	for _, m := range reqs[0].Messages {
		for _, p := range m.Parts {
			sb.WriteString(p.Text)
		}
	}
	for _, tl := range reqs[0].Tools {
		sb.WriteString(fmt.Sprintf("%v", tl))
	}
	sent := sb.String()
	for _, secret := range []string{
		"acme-tenant", "user-T-", "T-alpha", "T-beta", "alpha-intake", "beta-intake", "mage original words", "rec-1",
		a.ID, b.ID, "REQ-", "SRC-", "shop", "1.2.0",
	} {
		if strings.Contains(sent, secret) {
			t.Fatalf("the request leaks %q:\n%s", secret, sent)
		}
	}
	if !strings.Contains(sent, "Dark mode") || !strings.Contains(sent, "details") {
		t.Fatalf("the request lacks the summaries:\n%s", sent)
	}
	if reqs[0].MaxTokens != 256 || len(reqs[0].Tools) != 1 || reqs[0].Tools[0].Name != "same_request" {
		t.Fatalf("request shape: %+v", reqs[0])
	}
}

func TestCandidatesAreRankedByWordsAndCapped(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake(matchReply(float64(0)))
	f.withProvider(fake, nil)
	ctx := context.Background()
	// 25 pending features; the 25th shares the most words with the new one.
	for i := range 25 {
		f.now = f.now.Add(time.Minute)
		in := intake(fmt.Sprintf("c%02d", i), fmt.Sprintf("T-c%02d", i), "t1", support.IntakeFeature)
		in.Summary, in.Details = fmt.Sprintf("Unrelated thing number%02d", i), "other"
		if i == 24 {
			in.Summary = "Export invoices to spreadsheet"
		}
		if err := f.q.Ingest(ctx, tk("T-"+in.ID, "t1"), in); err != nil {
			t.Fatal(err)
		}
	}
	f.q.cfg.Provider = nil
	f.work(t) // announce the old ones without asking
	f.q.cfg.Provider = fake
	f.now = f.now.Add(time.Minute)
	in := intake("new", "T-new", "t1", support.IntakeFeature)
	in.Summary, in.Details = "Export invoices as a spreadsheet", "please"
	if err := f.q.Ingest(ctx, tk("T-new", "t1"), in); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	reqs := fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider calls: %d", len(reqs))
	}
	text := reqs[0].Messages[0].Parts[0].Text
	if n := strings.Count(text, "Unrelated thing") + strings.Count(text, "Export invoices to spreadsheet"); n != 20 {
		t.Fatalf("candidates sent: %d\n%s", n, text)
	}
	if !strings.Contains(text, "1. Export invoices to spreadsheet") {
		t.Fatalf("the best candidate is not first:\n%s", text)
	}
}

func TestInvalidReplyMeansNoMatch(t *testing.T) {
	replies := map[string]*ai.Response{
		"text only":      {Text: "they are the same"},
		"wrong tool":     {ToolCalls: []ai.ToolCall{{Name: "other", Args: map[string]any{"match": float64(1)}}}},
		"out of range":   matchReply(float64(2)),
		"negative":       matchReply(float64(-1)),
		"fraction":       matchReply(1.5),
		"string":         matchReply("1"),
		"missing":        {ToolCalls: []ai.ToolCall{{Name: "same_request", Args: map[string]any{}}}},
		"explicit none":  matchReply(float64(0)),
		"nil args":       {ToolCalls: []ai.ToolCall{{Name: "same_request"}}},
		"nil reply":      nil,
		"bool":           matchReply(true),
		"huge":           matchReply(float64(1e30)),
		"another number": matchReply(int64(7)),
	}
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, ladderOf(ownerT1), nil)
			fake := ai.NewFake()
			f.withProvider(fake, nil)
			f.ingestAt(t, "a", "t1", support.IntakeFeature)
			f.work(t)
			b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
			fake.Push(reply)
			f.work(t)
			if f.item(t, b.ID).State != StatePending {
				t.Fatal("merged on an invalid reply")
			}
		})
	}
}

func TestIntegerTypesAreAccepted(t *testing.T) {
	for name, v := range map[string]any{"int": 1, "int64": int64(1), "float": float64(1)} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, ladderOf(ownerT1), nil)
			fake := ai.NewFake()
			f.withProvider(fake, nil)
			f.ingestAt(t, "a", "t1", support.IntakeFeature)
			f.work(t)
			b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
			fake.Push(matchReply(v))
			f.work(t)
			if f.item(t, b.ID).State != StateMerged {
				t.Fatal("not merged")
			}
		})
	}
}

func TestMovedRequestersAreTold(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	f.work(t)
	f.now = f.now.Add(time.Minute)
	f.ingestKind(t, "b", support.IntakeFeature)
	fake.Push(matchReply(float64(1)))
	f.work(t)
	joined := noticeText("joined", "en", map[string]string{"summary": "Dark mode"})
	if got := f.notices(t, "b"); len(got) != 2 || got[1] != joined {
		t.Fatalf("requester b: %q", got)
	}
	if got := f.notices(t, "a"); len(got) != 1 {
		t.Fatalf("the first requester was told: %q", got)
	}
}

func TestArrivedEventOnlyWithoutMerge(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	arr := f.arrivals()
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	fake.Push(matchReply(float64(1)))
	f.work(t)
	c := f.ingestAt(t, "c", "t1", support.IntakeFeature)
	fake.Push(matchReply(float64(0)))
	f.work(t)
	if arr.count(a.ID) != 1 || arr.count(b.ID) != 0 || arr.count(c.ID) != 1 || arr.total() != 2 {
		t.Fatalf("arrivals a=%d b=%d c=%d total=%d", arr.count(a.ID), arr.count(b.ID), arr.count(c.ID), arr.total())
	}
}

func TestArrivedEventNamesTheStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	var got []*ItemArrivedEvent
	f.q.OnEvent(func(ev any) {
		if e, ok := ev.(*ItemArrivedEvent); ok {
			got = append(got, e)
		}
	})
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	if len(got) != 1 || got[0].Item.ID != a.ID || got[0].Stage != ownerT1 {
		t.Fatalf("events: %+v", got)
	}
}

func TestDedupeSkipsMergedAndMovedItems(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake(matchReply(float64(1)))
	f.withProvider(fake, nil)
	arr := f.arrivals()
	ctx := context.Background()
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	run := func(item *Item, stage string) {
		t.Helper()
		j := &Job{ID: newID("JOB-"), ItemID: item.ID, Kind: JobDedupe, Payload: fmt.Sprintf(`{"stage":%q}`, stage)}
		if err := f.q.handlers[JobDedupe](ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	run(b, "super_admin") // the item is not at that stage
	f.setState(t, b.ID, StateMerged)
	run(b, "owner") // already merged
	f.setState(t, b.ID, StateRejected)
	run(b, "owner") // finished
	if len(fake.Requests()) != 0 || arr.total() != 0 {
		t.Fatalf("calls %d arrivals %d", len(fake.Requests()), arr.total())
	}
	if err := f.q.handlers[JobDedupe](ctx, &Job{ID: "J", ItemID: "REQ-gone", Kind: JobDedupe, Payload: `{"stage":"owner"}`}); err != nil {
		t.Fatalf("unknown item: %v", err)
	}
}

func TestRerunOfAMergeChangesNothing(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake()
	f.withProvider(fake, nil)
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	fake.Push(matchReply(float64(1)))
	f.work(t)
	before := len(f.history(t, a.ID))
	j := &Job{ID: "JOB-again", ItemID: b.ID, Kind: JobDedupe, Payload: `{"stage":"owner"}`}
	if err := f.q.handlers[JobDedupe](context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if len(fake.Requests()) != 1 || len(f.history(t, a.ID)) != before || f.liveSources(t, a.ID) != 2 {
		t.Fatalf("a second run changed things: calls %d", len(fake.Requests()))
	}
}

func TestCancelledProviderCallLeavesTheJob(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	ctx, cancel := context.WithCancel(context.Background())
	f.withProvider(cancelProvider{cancel}, nil)
	arr := f.arrivals()
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	errs := f.errors()
	if _, err := f.q.Work(ctx); err != nil {
		t.Fatal(err)
	}
	if arr.count(b.ID) != 0 || len(*errs) != 0 {
		t.Fatalf("arrivals %d errors %+v", arr.count(b.ID), *errs)
	}
}

type cancelProvider struct{ cancel func() }

func (p cancelProvider) Complete(ctx context.Context, _ ai.Request) (*ai.Response, error) {
	p.cancel()
	return nil, ctx.Err()
}

func TestManualMergeRules(t *testing.T) {
	ladder := func(_ context.Context, tk *support.Ticket) []Stage {
		return []Stage{{Name: "owner", TenantID: tk.TenantID}, superAdmin}
	}
	f := newFixture(t, ladder, nil)
	ctx := context.Background()
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	c := f.ingestAt(t, "c", "t2", support.IntakeFeature)
	bug := f.ingestAt(t, "bug", "t1", support.IntakeBug)
	f.work(t)
	owner1 := &Approver{ID: "o1", Stage: "owner", TenantID: "t1"}

	bad := func(name string, a *Approver, id, into string, want error) {
		t.Helper()
		if err := f.q.Merge(ctx, a, id, into); !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", name, err, want)
		}
	}
	bad("same item", owner1, a.ID, a.ID, ErrInvalid)
	bad("nil approver", nil, a.ID, b.ID, ErrNotFound)
	bad("unknown item", owner1, "REQ-nope", b.ID, ErrNotFound)
	bad("other tenant's item", owner1, a.ID, c.ID, ErrNotFound)
	bad("approver without a stage", &Approver{ID: "x"}, a.ID, b.ID, ErrNotFound)
	bad("another stage", &Approver{ID: "s", Stage: "super_admin"}, a.ID, b.ID, ErrNotFound)
	bad("developer cannot open pending items", dev, a.ID, b.ID, ErrNotFound)
	bad("item already with the developer", owner1, a.ID, bug.ID, ErrNotFound)

	// An older item can be merged into a newer one.
	if err := f.q.Merge(ctx, owner1, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.item(t, a.ID); got.State != StateMerged || got.MergedInto != b.ID {
		t.Fatalf("merged: %+v", got)
	}
	if n := f.liveSources(t, b.ID); n != 2 {
		t.Fatalf("sources: %d", n)
	}
	ha := f.history(t, a.ID)
	if last := ha[len(ha)-1]; last.To != StateMerged || last.By != "o1" || last.Reason != b.ID {
		t.Fatalf("history: %+v", last)
	}
	hb := f.history(t, b.ID)
	if last := hb[len(hb)-1]; last.From != StatePending || last.To != StatePending || last.Reason != "merged "+a.ID || last.By != "o1" {
		t.Fatalf("history: %+v", last)
	}
	// A merged item is not a legal target any more, and not mergeable again.
	bad("merged item", owner1, a.ID, b.ID, ErrInvalid)
	bad("into a merged item", owner1, b.ID, a.ID, ErrInvalid)
}

func TestManualMergeNeedsIdenticalLaddersAndKind(t *testing.T) {
	ladder := func(_ context.Context, tk *support.Ticket) []Stage {
		if tk.UserKey == "user-T-x" {
			return []Stage{ownerT1, superAdmin}
		}
		return []Stage{ownerT1}
	}
	f := newFixture(t, ladder, nil)
	ctx := context.Background()
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	x := f.ingestAt(t, "x", "t1", support.IntakeFeature)
	f.work(t)
	owner1 := &Approver{ID: "o1", Stage: "owner", TenantID: "t1"}
	if err := f.q.Merge(ctx, owner1, a.ID, x.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("different ladders: %v", err)
	}
	if f.item(t, a.ID).State != StatePending || f.item(t, x.ID).State != StatePending {
		t.Fatal("a refused merge changed an item")
	}
}

func TestManualMergeAtDeveloper(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	ctx := context.Background()
	a := f.ingestAt(t, "a", "t1", support.IntakeBug)
	b := f.ingestAt(t, "b", "t1", support.IntakeBug)
	c := f.ingestAt(t, "c", "t1", support.IntakeBug)
	feat := f.ingestAt(t, "f", "t1", support.IntakeFeature) // no ladder: with the developer too
	f.setState(t, c.ID, StateQuoted)
	f.work(t)
	if err := f.q.Merge(ctx, dev, a.ID, c.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("into a quoted item: %v", err)
	}
	if err := f.q.Merge(ctx, dev, a.ID, feat.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a bug into a feature: %v", err)
	}
	if err := f.q.Merge(ctx, &Approver{ID: "o", Stage: "owner", TenantID: "t1"}, a.ID, b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stage approver at the developer stage: %v", err)
	}
	f.setState(t, b.ID, StateAccepted)
	if err := f.q.Merge(ctx, dev, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.item(t, a.ID); got.State != StateMerged || got.MergedInto != b.ID {
		t.Fatalf("merged: %+v", got)
	}
	if f.item(t, b.ID).State != StateAccepted {
		t.Fatalf("the survivor's state changed: %s", f.item(t, b.ID).State)
	}
}

func TestManualMergeEmitsAChangeEventAndNoArrival(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	var changed []*ItemChangedEvent
	arr := f.arrivals()
	f.q.OnEvent(func(ev any) {
		if e, ok := ev.(*ItemChangedEvent); ok {
			changed = append(changed, e)
		}
	})
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	base := arr.total()
	changed = nil
	if err := f.q.Merge(context.Background(), &Approver{ID: "o", Stage: "owner", TenantID: "t1"}, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0].Item.ID != b.ID || changed[0].From != StatePending || changed[0].To != StateMerged {
		t.Fatalf("change events: %+v", changed)
	}
	if arr.total() != base {
		t.Fatal("a manual merge announced an arrival")
	}
}

func TestSurvivorThatAbsorbsANewerItemStillArrives(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	fake := ai.NewFake(matchReply(float64(1)))
	f.withProvider(fake, nil)
	arr := f.arrivals()
	// Both are ingested before any job runs: the older item's check runs first
	// and finds the newer, unchecked one.
	a := f.ingestAt(t, "a", "t1", support.IntakeFeature)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	f.work(t)
	if got := f.item(t, b.ID); got.State != StateMerged || got.MergedInto != a.ID {
		t.Fatalf("newer item: %+v", got)
	}
	if arr.count(a.ID) != 1 || arr.count(b.ID) != 0 {
		t.Fatalf("arrivals a=%d b=%d", arr.count(a.ID), arr.count(b.ID))
	}
}

type failAllow struct{ cancel func() }

func (b failAllow) Allow(ctx context.Context, _ string) error {
	b.cancel()
	return errors.New("budget store down")
}
func (failAllow) Spend(context.Context, string, ai.Usage) error { return nil }

func TestCancelledBudgetCheckLeavesTheJob(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	ctx, cancel := context.WithCancel(context.Background())
	f.withProvider(ai.NewFake(), failAllow{cancel})
	f.ingestAt(t, "a", "t1", support.IntakeFeature)
	f.work(t)
	b := f.ingestAt(t, "b", "t1", support.IntakeFeature)
	arr := f.arrivals()
	errs := f.errors()
	if _, err := f.q.Work(ctx); err != nil {
		t.Fatal(err)
	}
	if arr.count(b.ID) != 0 || len(*errs) != 0 {
		t.Fatalf("arrivals %d errors %+v", arr.count(b.ID), *errs)
	}
}
