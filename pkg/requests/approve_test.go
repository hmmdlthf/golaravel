package requests

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/support"
)

func ownerApprover() *Approver {
	return &Approver{ID: "own", Name: "Olu", Stage: "owner", TenantID: "t1"}
}
func superApprover() *Approver { return &Approver{ID: "sup", Name: "Sam", Stage: "super_admin"} }
func devApprover() *Approver   { return &Approver{ID: "dev", Name: "Dee", Developer: true} }

func TestApproveClimbs(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	ctx := context.Background()
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	drain(t, f.store, f.now)

	if err := f.q.Approve(ctx, ownerApprover(), item.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.Item(ctx, item.ID)
	if got.State != StatePending || len(got.Ladder) != 1 || got.Ladder[0] != superAdmin {
		t.Fatalf("after owner: %+v", got)
	}
	jobs := drain(t, f.store, f.now)
	wantKinds(t, jobs, "notify:approved", "dedupe")
	var p notifyPayload
	_ = json.Unmarshal([]byte(jobs[0].Payload), &p)
	if p.Args["stage"] != "owner" || p.Source == "" || jobs[0].ItemID != item.ID {
		t.Fatalf("payload: %+v / %+v", p, jobs[0])
	}

	if err := f.q.Approve(ctx, superApprover(), item.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = f.store.Item(ctx, item.ID)
	if got.State != StateWithDeveloper || len(got.Ladder) != 0 {
		t.Fatalf("after super admin: %+v", got)
	}
	wantKinds(t, drain(t, f.store, f.now), "notify:approved", "notify:with_developer", "dedupe")

	h, _ := f.store.History(ctx, item.ID)
	if len(h) != 3 {
		t.Fatalf("history: %+v", h)
	}
	if h[1].Stage != ownerT1 || h[1].By != "own" || h[1].From != StatePending || h[1].To != StatePending {
		t.Fatalf("history[1]: %+v", h[1])
	}
	if h[2].Stage != superAdmin || h[2].By != "sup" || h[2].To != StateWithDeveloper {
		t.Fatalf("history[2]: %+v", h[2])
	}
}

func TestApproveAtLastStageWithTrackerEnqueuesIssue(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), stubTracker{})
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	drain(t, f.store, f.now)
	if err := f.q.Approve(context.Background(), ownerApprover(), item.ID); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, drain(t, f.store, f.now), "notify:approved", "notify:with_developer", "dedupe", "issue_create")
}

func TestRejectEnds(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	ctx := context.Background()
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	drain(t, f.store, f.now)
	if err := f.q.Reject(ctx, ownerApprover(), item.ID, "  not for us "); err != nil {
		t.Fatal(err)
	}
	got, _ := f.store.Item(ctx, item.ID)
	if got.State != StateRejected || got.RejectedBy != "owner" || got.RejectReason != "not for us" {
		t.Fatalf("item: %+v", got)
	}
	jobs := drain(t, f.store, f.now)
	wantKinds(t, jobs, "notify:rejected")
	var p notifyPayload
	_ = json.Unmarshal([]byte(jobs[0].Payload), &p)
	if p.Args["reason"] != "not for us" {
		t.Fatalf("payload: %+v", p)
	}
	h, _ := f.store.History(ctx, item.ID)
	last := h[len(h)-1]
	if last.To != StateRejected || last.Stage != ownerT1 || last.By != "own" || last.Reason != "not for us" {
		t.Fatalf("history: %+v", last)
	}
	// A rejected item can no longer be approved.
	if err := f.q.Approve(ctx, ownerApprover(), item.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("approve after reject: %v", err)
	}
}

func TestRejectNeedsReason(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	for _, r := range []string{"", "   \n"} {
		if err := f.q.Reject(context.Background(), ownerApprover(), item.ID, r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("reason %q: %v", r, err)
		}
	}
	got, _ := f.store.Item(context.Background(), item.ID)
	if got.State != StatePending {
		t.Fatalf("state: %s", got.State)
	}
}

func TestDoubleDecisionConflicts(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	ctx := context.Background()
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = f.q.Approve(ctx, ownerApprover(), item.ID)
		}()
	}
	close(start)
	wg.Wait()
	ok, conflict := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrConflict):
			conflict++
		default:
			t.Fatalf("unexpected: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok=%d conflict=%d", ok, conflict)
	}
	got, _ := f.store.Item(ctx, item.ID)
	if len(got.Ladder) != 1 || got.Ladder[0] != superAdmin {
		t.Fatalf("ladder: %+v", got.Ladder)
	}
}

func TestAccess(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	ctx := context.Background()
	mine := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	other := Stage{Name: "owner", TenantID: "t2"}
	f.q.cfg.Ladder = ladderOf(other, superAdmin)
	theirs := f.ingest(t, "in-2", "t2", support.IntakeFeature)
	f.q.cfg.Ladder = ladderOf()
	atDev := f.ingest(t, "in-3", "t1", support.IntakeFeature)
	f.q.cfg.Ladder = ladderOf(ownerT1)
	notYet := f.ingest(t, "in-4", "t1", support.IntakeFeature)

	owner := ownerApprover()

	// An owner of t1 sees and acts on t1 only.
	w, err := f.q.Waiting(ctx, owner)
	if err != nil || len(w) != 2 {
		t.Fatalf("waiting: %d %v", len(w), err)
	}
	if _, err := f.q.Open(ctx, owner, theirs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open t2: %v", err)
	}
	if err := f.q.Approve(ctx, owner, theirs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approve t2: %v", err)
	}
	if err := f.q.Reject(ctx, owner, theirs.ID, "no"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reject t2: %v", err)
	}
	if _, err := f.q.Open(ctx, owner, "REQ-unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	v, err := f.q.Open(ctx, owner, mine.ID)
	if err != nil || !v.CanAct || v.Count != 1 {
		t.Fatalf("open mine: %+v %v", v, err)
	}

	// A super admin with no tenant acts at super_admin, not at owner.
	sup := superApprover()
	if w, _ := f.q.Waiting(ctx, sup); len(w) != 0 {
		t.Fatalf("super admin waiting before the owners decide: %d", len(w))
	}
	if err := f.q.Approve(ctx, owner, mine.ID); err != nil {
		t.Fatal(err)
	}
	if w, _ := f.q.Waiting(ctx, sup); len(w) != 1 || w[0].ID != mine.ID {
		t.Fatalf("super admin waiting: %+v", w)
	}
	if err := f.q.Approve(ctx, sup, mine.ID); err != nil {
		t.Fatal(err)
	}

	// The owner who approved can still open it, read only.
	v, err = f.q.Open(ctx, owner, mine.ID)
	if err != nil || v.CanAct {
		t.Fatalf("open after approving: %+v %v", v, err)
	}
	if err := f.q.Approve(ctx, owner, mine.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("approve again: %v", err)
	}
	if d, _ := f.q.Decided(ctx, owner); len(d) != 1 || d[0].ID != mine.ID {
		t.Fatalf("decided: %+v", d)
	}

	// An approver with an empty stage matches nothing, even at the developer stage.
	blank := &Approver{ID: "x"}
	for _, a := range []*Approver{blank, {ID: "y", TenantID: "t1"}} {
		if w, err := f.q.Waiting(ctx, a); err != nil || len(w) != 0 {
			t.Fatalf("blank waiting: %+v %v", w, err)
		}
		if d, err := f.q.Decided(ctx, a); err != nil || len(d) != 0 {
			t.Fatalf("blank decided: %+v %v", d, err)
		}
		for _, id := range []string{atDev.ID, mine.ID, notYet.ID} {
			if _, err := f.q.Open(ctx, a, id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("blank open %s: %v", id, err)
			}
			if err := f.q.Approve(ctx, a, id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("blank approve %s: %v", id, err)
			}
			if err := f.q.Reject(ctx, a, id, "no"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("blank reject %s: %v", id, err)
			}
		}
		if _, err := f.q.DeveloperItems(ctx, a, nil); !errors.Is(err, ErrNotFound) {
			t.Fatalf("blank developer items: %v", err)
		}
	}

	// The developer sees what reached the developer, never a pending item.
	dev := devApprover()
	for _, id := range []string{atDev.ID, mine.ID} {
		if _, err := f.q.Open(ctx, dev, id); err != nil {
			t.Fatalf("developer open %s: %v", id, err)
		}
	}
	for _, id := range []string{notYet.ID, theirs.ID} {
		if _, err := f.q.Open(ctx, dev, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("developer open pending %s: %v", id, err)
		}
		if err := f.q.Approve(ctx, dev, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("developer approve pending %s: %v", id, err)
		}
	}
	items, err := f.q.DeveloperItems(ctx, dev, []State{StateWithDeveloper})
	if err != nil || len(items) != 2 {
		t.Fatalf("developer items: %d %v", len(items), err)
	}
	all, _ := f.q.DeveloperItems(ctx, dev, nil)
	if len(all) != 2 {
		t.Fatalf("developer items, all states: %d", len(all))
	}
}

func TestDeveloperOpensWhatItRejectedOrFinished(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	ctx := context.Background()
	a := f.ingest(t, "in-1", "t1", support.IntakeBug)
	b := f.ingest(t, "in-2", "t1", support.IntakeBug)
	for _, tc := range []struct {
		id    string
		state State
		by    string
	}{{a.ID, StateRejected, StageDeveloper}, {b.ID, StateDone, ""}} {
		err := f.store.Tx(ctx, func(tx Tx) error {
			i, _ := tx.Item(ctx, tc.id)
			i.State, i.RejectedBy = tc.state, tc.by
			return tx.UpdateItem(ctx, i)
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.q.Open(ctx, devApprover(), tc.id); err != nil {
			t.Fatalf("%s: %v", tc.state, err)
		}
	}
}

func TestSourceWordsAreScoped(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	ctx := context.Background()
	item := f.ingest(t, "in-1", "t1", support.IntakeFeature)
	if err := f.q.Approve(ctx, ownerApprover(), item.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Approve(ctx, superApprover(), item.ID); err != nil {
		t.Fatal(err)
	}
	check := func(a *Approver, words string, rec bool) {
		t.Helper()
		v, err := f.q.Open(ctx, a, item.ID)
		if err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
		if len(v.Sources) != 1 || v.Sources[0].Original != words || v.Sources[0].HasRecording != rec || v.Sources[0].ID == "" {
			t.Fatalf("%s sources: %+v", a.ID, v.Sources)
		}
	}
	check(ownerApprover(), "mage original words", true)
	check(superApprover(), "mage original words", true)
	check(devApprover(), "", false)
	// An owner of another tenant cannot open it at all.
	if _, err := f.q.Open(ctx, &Approver{ID: "o2", Stage: "owner", TenantID: "t2"}, item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant: %v", err)
	}
	// A developer who is also a stage approver with the wrong stage still sees blanks.
	check(&Approver{ID: "d2", Developer: true, Stage: "support"}, "", false)
}

func TestOpenAndListsCutTheItemForTheViewer(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, NewFakeTracker())
	it := f.atDeveloper(t, "a") // the worker made issue 1
	tr := f.q.cfg.Tracker.(*FakeTracker)
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	stored, _ := f.store.Item(ctx, it.ID)
	if stored.Quote == nil || stored.IssueNumber != 1 {
		t.Fatalf("stored item = %+v", stored)
	}

	// A stage: no quote, no issue, and bare rows for other stages.
	v, err := f.q.Open(ctx, ownerApprover(), it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Item.Quote != nil || v.Item.IssueNumber != 0 || v.Item.IssueURL != "" {
		t.Fatalf("owner item = %+v", v.Item)
	}
	for _, h := range v.History {
		if h.By == "sup" || h.Reason == "pass 60000" {
			t.Fatalf("owner sees the super admin's row: %+v", h)
		}
	}
	if got, _ := f.store.Item(ctx, it.ID); got.Quote == nil || got.IssueNumber != 1 {
		t.Fatalf("Open changed the stored item: %+v", got)
	}
	// The lists cut the same way.
	lists := map[string]func() ([]*Item, error){
		"decided": func() ([]*Item, error) { return f.q.Decided(ctx, ownerApprover()) },
		"price":   func() ([]*Item, error) { return f.q.AwaitingPrice(ctx, ownerApprover()) },
	}
	for name, list := range lists {
		items, err := list()
		if err != nil || len(items) != 1 {
			t.Fatalf("%s: %v %v", name, items, err)
		}
		if i := items[0]; i.Quote != nil || i.IssueNumber != 0 || i.IssueURL != "" {
			t.Fatalf("%s item = %+v", name, i)
		}
	}

	// The developer: the whole item, every row but the levels' price decisions.
	v, err = f.q.Open(ctx, devApprover(), it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Item.Quote == nil || *v.Item.Quote != 50000 || v.Item.IssueNumber != 1 {
		t.Fatalf("developer item = %+v", v.Item)
	}
	all, _ := f.store.History(ctx, it.ID)
	if len(v.History) != len(all)-1 {
		t.Fatalf("developer history: %d of %d rows", len(v.History), len(all))
	}
	for _, h := range v.History {
		if h.Reason == "pass 60000" {
			t.Fatalf("developer sees a level's price decision: %+v", h)
		}
	}
	items, err := f.q.DeveloperItems(ctx, devApprover(), nil)
	if err != nil || len(items) != 1 || items[0].Quote == nil || items[0].IssueNumber != 1 {
		t.Fatalf("developer items = %+v %v", items, err)
	}
}
