package requests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/support"
)

func TestDeveloperActionsWithoutTracker(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.ingestKind(t, "a", support.IntakeBug)
	f.ingestIn(t, "f", "en") // a feature that waits at the owner
	it := f.itemOf(t, "a")
	other := &Approver{ID: "someone", Stage: "owner", TenantID: "t1"}

	state := func() State { return f.itemOf(t, "a").State }
	must := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for name, fn := range map[string]func() error{
		"Accept":          func() error { return f.q.Accept(ctx, other, it.ID) },
		"Done":            func() error { return f.q.Done(ctx, other, it.ID) },
		"DeveloperReject": func() error { return f.q.DeveloperReject(ctx, other, it.ID, "no") },
		"Reopen":          func() error { return f.q.Reopen(ctx, nil, it.ID) },
	} {
		if err := fn(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s by a non-developer: %v", name, err)
		}
	}
	if state() != StateWithDeveloper {
		t.Fatalf("a non-developer moved the item to %s", state())
	}

	must("Accept", f.q.Accept(ctx, dev, it.ID))
	if state() != StateAccepted {
		t.Fatalf("state = %s", state())
	}
	if err := f.q.Accept(ctx, dev, it.ID); !errors.Is(err, ErrInvalidMove) {
		t.Errorf("Accept twice: %v", err)
	}
	if err := f.q.Reopen(ctx, dev, it.ID); !errors.Is(err, ErrInvalidMove) {
		t.Errorf("Reopen of an accepted item: %v", err)
	}
	must("Done", f.q.Done(ctx, dev, it.ID))
	if err := f.q.Accept(ctx, dev, it.ID); !errors.Is(err, ErrInvalidMove) {
		t.Errorf("Accept of a done item: %v", err)
	}
	must("Reopen from done", f.q.Reopen(ctx, dev, it.ID))
	if err := f.q.DeveloperReject(ctx, dev, it.ID, "  "); !errors.Is(err, ErrInvalid) {
		t.Errorf("reject without a reason: %v", err)
	}
	must("DeveloperReject", f.q.DeveloperReject(ctx, dev, it.ID, " not now "))
	got := f.itemOf(t, "a")
	if got.State != StateRejected || got.RejectedBy != StageDeveloper || got.RejectReason != "not now" {
		t.Fatalf("item = %+v", got)
	}
	must("Reopen from rejected", f.q.Reopen(ctx, dev, it.ID))
	got = f.itemOf(t, "a")
	if got.State != StateWithDeveloper || got.RejectedBy != "" || got.RejectReason != "" {
		t.Fatalf("item = %+v", got)
	}

	h := f.history(t, it.ID)
	last := h[len(h)-1]
	if last.By != "dev" || last.To != StateWithDeveloper || last.From != StateRejected {
		t.Errorf("last history = %+v", last)
	}

	f.work(t)
	notices := strings.Join(f.notices(t, "a"), "\n")
	for _, want := range []string{"was accepted and is planned", "is done", "Reason: not now"} {
		if !strings.Contains(notices, want) {
			t.Errorf("no notice %q in\n%s", want, notices)
		}
	}

	// An item still on the ladder is not the developer's: not found.
	fit := f.itemOf(t, "f")
	if err := f.q.Accept(ctx, dev, fit.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Accept of a pending item: %v", err)
	}
	// An item rejected at a stage is not reopened by the developer either.
	if err := f.q.Reject(ctx, &Approver{ID: "o", Stage: "owner", TenantID: "t1"}, fit.ID, "no"); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Reopen(ctx, dev, fit.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Reopen of a stage-rejected item: %v", err)
	}
	if err := f.q.Accept(ctx, dev, "REQ-nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

func TestDeveloperActionsRefusedWithTracker(t *testing.T) {
	ctx := context.Background()
	f, _ := trackerFixture(t)
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	it := f.itemOf(t, "a")
	for name, fn := range map[string]func(*Approver) error{
		"Accept":          func(a *Approver) error { return f.q.Accept(ctx, a, it.ID) },
		"Done":            func(a *Approver) error { return f.q.Done(ctx, a, it.ID) },
		"DeveloperReject": func(a *Approver) error { return f.q.DeveloperReject(ctx, a, it.ID, "no") },
		"Reopen":          func(a *Approver) error { return f.q.Reopen(ctx, a, it.ID) },
	} {
		if err := fn(dev); !errors.Is(err, ErrTrackerDecides) {
			t.Errorf("%s: %v", name, err)
		}
		if err := fn(&Approver{ID: "x"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s by a non-developer: %v", name, err)
		}
	}
	if got := f.itemOf(t, "a").State; got != StateWithDeveloper {
		t.Errorf("state = %s", got)
	}
}

func TestAcceptOnAQuotedItemClearsTheWalk(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	if s := f.source(t, it.ID, ""); !s.Dropped {
		t.Fatalf("source not dropped: %+v", s)
	}
	if err := f.q.Accept(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateAccepted || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	for _, id := range []string{"", "SRC-b"} {
		if s := f.source(t, it.ID, id); s.Dropped || s.Payer != "" || s.Offer != nil {
			t.Fatalf("source %q = %+v", id, s)
		}
	}
	if decs, _ := f.store.Decisions(ctx, it.ID); len(decs) != 0 {
		t.Fatalf("decisions = %+v", decs)
	}
	f.work(t)
	for _, id := range []string{"a", "b"} {
		if noticeCount(f, t, id, "was accepted and is planned") != 1 {
			t.Errorf("requester %s was not told: %q", id, f.notices(t, id))
		}
	}
}

func TestReopenAfterAgreedAndDoneClearsTheWalk(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pay", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Done(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateDone || got.Quote == nil {
		t.Fatalf("done item lost its price: %+v", got)
	}
	if err := f.q.Reopen(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateWithDeveloper || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	if s := f.source(t, it.ID, ""); s.Payer != "" || s.Offer != nil {
		t.Fatalf("source = %+v", s)
	}
	if decs, _ := f.store.Decisions(ctx, it.ID); len(decs) != 0 {
		t.Fatalf("decisions = %+v", decs)
	}
}
