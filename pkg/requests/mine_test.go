package requests

import (
	"context"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

// ingestFor ingests an intake of one user and returns its item.
func (f *fixture) ingestFor(t *testing.T, id, tenant, user, kind, summary string) *Item {
	t.Helper()
	in := intake(id, "T-"+id, tenant, kind)
	in.Summary = summary
	ticket := tk("T-"+id, tenant)
	ticket.UserKey = user
	if err := f.q.Ingest(context.Background(), ticket, in); err != nil {
		t.Fatal(err)
	}
	return f.itemOf(t, id)
}

func (f *fixture) mine(t *testing.T, tenant, user string) []support.UserRequest {
	t.Helper()
	out, err := f.q.UserRequests(context.Background(), support.Identity{TenantID: tenant, UserKey: user})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUserRequestsFollowTheIssue(t *testing.T) {
	f, tr := trackerFixture(t)
	first := f.now
	f.ingestFor(t, "a", "t1", "ann", support.IntakeBug, "Cart is empty")
	f.ingestFor(t, "x", "t2", "ann", support.IntakeBug, "Another tenant")
	f.ingestFor(t, "y", "t1", "bob", support.IntakeBug, "Another user")
	f.work(t)
	issue := f.itemOf(t, "a").IssueNumber

	step := func(name string, mod func(*Issue), state State, want int) support.UserRequest {
		t.Helper()
		if mod != nil {
			tr.Set(issue, mod)
			if err := f.q.SyncIssue(context.Background(), issue); err != nil {
				t.Fatal(err)
			}
		}
		got := f.mine(t, "t1", "ann")
		if len(got) != 1 {
			t.Fatalf("%s: %d requests, want only the user's own: %+v", name, len(got), got)
		}
		if got[0].State != string(state) || got[0].Step != want || got[0].Steps != support.RequestSteps {
			t.Fatalf("%s: %+v, want %s at step %d", name, got[0], state, want)
		}
		return got[0]
	}
	r := step("sent", nil, StateWithDeveloper, 2)
	if r.Summary != "Cart is empty" || r.Kind != "bug" || r.TicketID != "T-a" || !r.CreatedAt.Equal(first) {
		t.Errorf("request = %+v", r)
	}
	step("planned", func(is *Issue) { is.Labels = append(is.Labels, "accepted") }, StateAccepted, 3)
	step("assigned", func(is *Issue) { is.InProgress = true }, StateInProgress, 4)
	r = step("closed", func(is *Issue) { is.Open, is.CloseReason, is.Reason = false, "not_planned", "too niche" }, StateRejected, 4)
	if r.Reason != "The developer closed this request. too niche" {
		t.Errorf("reason = %q", r.Reason)
	}
	step("done", func(is *Issue) { is.CloseReason = "completed" }, StateDone, 5)
}

func TestUserRequestsPendingAndMerged(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := f.ingestFor(t, "a", "t1", "ann", support.IntakeFeature, "Dark mode")
	f.now = f.now.Add(time.Hour)
	b := f.ingestFor(t, "b", "t1", "ann", support.IntakeFeature, "A dark theme")
	got := f.mine(t, "t1", "ann")
	if len(got) != 2 || got[0].ID != b.ID || got[1].ID != a.ID || got[0].Step != 1 || got[0].State != "pending" {
		t.Fatalf("newest first: %+v", got)
	}
	// Two of the user's own that were merged are one request.
	owner := &Approver{ID: "o", Stage: "owner", TenantID: "t1"}
	if err := f.q.Merge(context.Background(), owner, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	got = f.mine(t, "t1", "ann")
	if len(got) != 1 || got[0].ID != a.ID || got[0].TicketID != "T-a" || !got[0].CreatedAt.Equal(a.CreatedAt) {
		t.Fatalf("merged: %+v", got)
	}
	if out := f.mine(t, "t1", ""); len(out) != 0 {
		t.Errorf("no user: %+v", out)
	}
}

func TestStartWithoutTracker(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, ladderOf(), nil)
	it := f.ingest(t, "a", "t1", support.IntakeBug)
	dev := &Approver{ID: "dev", Developer: true}
	if err := f.q.Start(ctx, &Approver{ID: "x"}, it.ID); err != ErrNotFound {
		t.Fatalf("not the developer: %v", err)
	}
	if err := f.q.Start(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a").State; got != StateInProgress {
		t.Fatalf("state = %s", got)
	}
	if err := f.q.Done(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Start(ctx, dev, it.ID); err != ErrInvalidMove {
		t.Fatalf("start a finished item: %v", err)
	}
}
