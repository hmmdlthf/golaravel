// Package guidetest holds the contract every guide.Store must meet. The
// memory store and the SQL store both run it.
package guidetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/guide"
)

// t0 has microsecond precision, the finest a SQL store is expected to keep.
var t0 = time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC)

// RunStoreContract runs the contract against stores made by open. Each
// subtest gets a fresh, empty store.
func RunStoreContract(t *testing.T, open func(t *testing.T) guide.Store) {
	t.Helper()
	cases := []struct {
		name string
		run  func(t *testing.T, s guide.Store)
	}{
		{"RoundTrip", roundTrip},
		{"StartReplaces", startReplaces},
		{"StartRefusals", startRefusals},
		{"ActiveNone", activeNone},
		{"ActiveIgnoresEnded", activeIgnoresEnded},
		{"Latest", latest},
		{"UpdateStale", updateStale},
		{"UpdateNotFound", updateNotFound},
		{"ActionsOrder", actionsOrder},
		{"ConcurrentStart", concurrentStart},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.run(t, open(t)) })
	}
}

func walk(id, ticket string, at time.Time) *guide.Walk {
	return &guide.Walk{
		ID: id, TicketID: ticket, TenantID: "ten", UserKey: "u1",
		Screen: "invoice", Goal: "add an invoice", Mode: guide.ModeGuide,
		Values: `{"price":"5"}`, State: guide.StateActive,
		Need: []string{"price", "name", "date"}, Plans: 2, Turn: 4, Rev: 1,
		CreatedAt: at, UpdatedAt: at.Add(time.Second),
	}
}

func start(t *testing.T, s guide.Store, w *guide.Walk) {
	t.Helper()
	if err := s.Start(context.Background(), w); err != nil {
		t.Fatalf("Start %s: %v", w.ID, err)
	}
}

func get(t *testing.T, s guide.Store, id string) *guide.Walk {
	t.Helper()
	w, err := s.Walk(context.Background(), id)
	if err != nil {
		t.Fatalf("Walk %s: %v", id, err)
	}
	return w
}

func sameTime(t *testing.T, name string, got, want time.Time) {
	t.Helper()
	if !got.UTC().Equal(want.UTC()) {
		t.Errorf("%s = %v, want %v", name, got.UTC(), want.UTC())
	}
}

func sameWalk(t *testing.T, got, want *guide.Walk) {
	t.Helper()
	if got.ID != want.ID || got.TicketID != want.TicketID || got.TenantID != want.TenantID ||
		got.UserKey != want.UserKey || got.Screen != want.Screen || got.Goal != want.Goal ||
		got.Mode != want.Mode || got.Values != want.Values || got.State != want.State ||
		got.Plans != want.Plans || got.Turn != want.Turn || got.Rev != want.Rev {
		t.Errorf("walk = %+v, want %+v", got, want)
	}
	if len(got.Need) != len(want.Need) {
		t.Fatalf("Need = %v, want %v", got.Need, want.Need)
	}
	for i := range want.Need {
		if got.Need[i] != want.Need[i] {
			t.Errorf("Need = %v, want %v (order kept)", got.Need, want.Need)
			break
		}
	}
	sameTime(t, "CreatedAt", got.CreatedAt, want.CreatedAt)
	sameTime(t, "UpdatedAt", got.UpdatedAt, want.UpdatedAt)
}

func roundTrip(t *testing.T, s guide.Store) {
	w := walk("w1", "t1", t0)
	start(t, s, w)
	sameWalk(t, get(t, s, "w1"), w)

	// The store keeps its own copy: changing the caller's walk or the
	// returned one changes nothing stored.
	w.Need[0] = "changed"
	w.Goal = "changed"
	got := get(t, s, "w1")
	got.Need[1] = "changed"
	got.State = guide.StateDone
	sameWalk(t, get(t, s, "w1"), walk("w1", "t1", t0))

	if _, err := s.Walk(context.Background(), "nope"); !errors.Is(err, guide.ErrNotFound) {
		t.Errorf("unknown walk err = %v, want ErrNotFound", err)
	}

	// A walk with no Need comes back with no Need.
	w2 := walk("w2", "t2", t0)
	w2.Need = nil
	start(t, s, w2)
	if got := get(t, s, "w2"); len(got.Need) != 0 {
		t.Errorf("Need = %v, want none", got.Need)
	}
}

func startReplaces(t *testing.T, s guide.Store) {
	ctx := context.Background()
	start(t, s, walk("w1", "t1", t0))
	other := walk("o1", "t2", t0)
	start(t, s, other)
	p := walk("w2", "t1", t0.Add(time.Minute))
	start(t, s, p)
	// Pause the second one, then start a third: the active w1 was replaced
	// by w2 already; the paused w2 is replaced by w3.
	p.State, p.Rev = guide.StatePaused, 2
	if err := s.Update(ctx, p, 1); err != nil {
		t.Fatalf("Update: %v", err)
	}
	start(t, s, walk("w3", "t1", t0.Add(2*time.Minute)))

	if st := get(t, s, "w1").State; st != guide.StateReplaced {
		t.Errorf("w1 state = %q, want replaced", st)
	}
	// Replacing bumps Rev, so an Update from an earlier read is stale.
	if r := get(t, s, "w1").Rev; r != 2 {
		t.Errorf("w1 Rev = %d, want 2 (bumped by Start)", r)
	}
	old := walk("w1", "t1", t0)
	old.Goal = "late write"
	if err := s.Update(ctx, old, 1); !errors.Is(err, guide.ErrStale) {
		t.Errorf("Update of a replaced walk at its old Rev err = %v, want ErrStale", err)
	}
	if g := get(t, s, "w1"); g.Goal == "late write" || g.State != guide.StateReplaced {
		t.Errorf("stale Update changed the walk: %+v", g)
	}
	if st := get(t, s, "w2").State; st != guide.StateReplaced {
		t.Errorf("w2 (paused) state = %q, want replaced", st)
	}
	a, err := s.Active(ctx, "t1")
	if err != nil || a == nil || a.ID != "w3" {
		t.Fatalf("Active t1 = %+v, %v; want w3", a, err)
	}
	if st := get(t, s, "o1").State; st != guide.StateActive {
		t.Errorf("another ticket's walk state = %q, want active", st)
	}
}

func startRefusals(t *testing.T, s guide.Store) {
	ctx := context.Background()
	if err := s.Start(ctx, walk("", "t1", t0)); err == nil {
		t.Error("Start with empty ID: want error")
	}
	if err := s.Start(ctx, walk("w1", "", t0)); err == nil {
		t.Error("Start with empty TicketID: want error")
	}
	start(t, s, walk("w1", "t1", t0))
	if err := s.Start(ctx, walk("w1", "t2", t0)); err == nil {
		t.Error("Start with a duplicate ID: want error")
	}
	// Failed starts on the same ticket leave its walk alone.
	if err := s.Start(ctx, walk("w1", "t1", t0.Add(time.Minute))); err == nil {
		t.Error("Start with a duplicate ID on the same ticket: want error")
	}
	if err := s.Start(ctx, walk("", "t1", t0.Add(time.Minute))); err == nil {
		t.Error("Start with empty ID on the same ticket: want error")
	}
	if g := get(t, s, "w1"); g.State != guide.StateActive || g.Rev != 1 {
		t.Errorf("w1 = state %q rev %d after failed starts, want active, 1", g.State, g.Rev)
	}
	if a, err := s.Active(ctx, "t1"); err != nil || a == nil || a.ID != "w1" {
		t.Errorf("Active t1 = %+v, %v; want w1", a, err)
	}
	if a, _ := s.Active(ctx, "t2"); a != nil {
		t.Errorf("failed Start left an active walk: %+v", a)
	}
}

func activeNone(t *testing.T, s guide.Store) {
	a, err := s.Active(context.Background(), "t1")
	if err != nil || a != nil {
		t.Errorf("Active = %+v, %v; want nil, nil", a, err)
	}
}

func activeIgnoresEnded(t *testing.T, s guide.Store) {
	ctx := context.Background()
	w := walk("w1", "t1", t0)
	start(t, s, w)
	for _, st := range []string{guide.StateDone, guide.StateStuck, guide.StateStopped, guide.StateLeft,
		guide.StateMismatch, guide.StateExpired, guide.StateFailed} {
		w.State = st
		w.Rev++
		if err := s.Update(ctx, w, w.Rev-1); err != nil {
			t.Fatalf("Update %s: %v", st, err)
		}
		if a, err := s.Active(ctx, "t1"); err != nil || a != nil {
			t.Errorf("state %s: Active = %+v, %v; want nil, nil", st, a, err)
		}
	}
	w.State = guide.StatePaused
	w.Rev++
	if err := s.Update(ctx, w, w.Rev-1); err != nil {
		t.Fatalf("Update paused: %v", err)
	}
	if a, err := s.Active(ctx, "t1"); err != nil || a == nil || a.ID != "w1" {
		t.Errorf("paused: Active = %+v, %v; want w1", a, err)
	}
}

func latest(t *testing.T, s guide.Store) {
	ctx := context.Background()
	if w, err := s.Latest(ctx, "t1"); err != nil || w != nil {
		t.Fatalf("none: Latest = %+v, %v; want nil, nil", w, err)
	}
	a := walk("a", "t1", t0)
	start(t, s, a)
	if w, _ := s.Latest(ctx, "t1"); w == nil || w.ID != "a" {
		t.Errorf("Latest = %+v, want a", w)
	}
	// An ended walk is still the latest.
	a.State, a.Rev = guide.StateDone, 2
	if err := s.Update(ctx, a, 1); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if w, _ := s.Latest(ctx, "t1"); w == nil || w.ID != "a" || w.State != guide.StateDone {
		t.Errorf("Latest = %+v, want a (done)", w)
	}
	// The newest wins; the replaced older walk is not returned.
	start(t, s, walk("b", "t1", t0.Add(time.Minute)))
	start(t, s, walk("c", "t1", t0.Add(2*time.Minute)))
	if w, _ := s.Latest(ctx, "t1"); w == nil || w.ID != "c" {
		t.Errorf("Latest = %+v, want c", w)
	}
	if st := get(t, s, "b").State; st != guide.StateReplaced {
		t.Errorf("b state = %q, want replaced", st)
	}
	// Newest by CreatedAt, not by start order.
	start(t, s, walk("d", "t1", t0.Add(-time.Hour)))
	if w, _ := s.Latest(ctx, "t1"); w == nil || w.ID != "c" {
		t.Errorf("Latest = %+v, want c (newest CreatedAt)", w)
	}
	// A tie on CreatedAt goes to the larger ID, for Latest (Active has at most one walk).
	start(t, s, walk("e1", "t3", t0))
	if err := s.Update(ctx, func() *guide.Walk { w := get(t, s, "e1"); w.State, w.Rev = guide.StateDone, 2; return w }(), 1); err != nil {
		t.Fatalf("Update: %v", err)
	}
	start(t, s, walk("e2", "t3", t0))
	if w, _ := s.Latest(ctx, "t3"); w == nil || w.ID != "e2" {
		t.Errorf("tie: Latest = %+v, want e2", w)
	}
	// Other tickets are not mixed in.
	if w, _ := s.Latest(ctx, "t2"); w != nil {
		t.Errorf("Latest t2 = %+v, want nil", w)
	}
}

func updateStale(t *testing.T, s guide.Store) {
	ctx := context.Background()
	w := walk("w1", "t1", t0)
	start(t, s, w)

	next := get(t, s, "w1")
	next.Goal, next.Mode, next.State = "new goal", guide.ModeDo, guide.StatePaused
	next.Values, next.Need, next.Plans, next.Turn, next.Rev = `{"a":"b"}`, []string{"x"}, 3, 5, 2
	next.UpdatedAt = t0.Add(time.Hour)
	if err := s.Update(ctx, next, 1); err != nil {
		t.Fatalf("Update: %v", err)
	}
	sameWalk(t, get(t, s, "w1"), next)

	// The old revision is stale and writes nothing.
	stale := get(t, s, "w1")
	stale.Goal, stale.Rev = "stale", 2
	if err := s.Update(ctx, stale, 1); !errors.Is(err, guide.ErrStale) {
		t.Errorf("stale Update err = %v, want ErrStale", err)
	}
	if g := get(t, s, "w1").Goal; g != "new goal" {
		t.Errorf("Goal = %q after a stale Update, want new goal", g)
	}
	// The store does not bump Rev itself.
	stale.Rev = 7
	if err := s.Update(ctx, stale, 2); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if r := get(t, s, "w1").Rev; r != 7 {
		t.Errorf("Rev = %d, want 7 as set by the caller", r)
	}
}

func updateNotFound(t *testing.T, s guide.Store) {
	err := s.Update(context.Background(), walk("nope", "t1", t0), 1)
	if !errors.Is(err, guide.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func actionsOrder(t *testing.T, s guide.Store) {
	ctx := context.Background()
	start(t, s, walk("w1", "t1", t0))
	start(t, s, walk("w2", "t2", t0))
	if got, err := s.Actions(ctx, "w1"); err != nil || len(got) != 0 {
		t.Fatalf("empty: Actions = %v, %v", got, err)
	}
	act := func(id, walkID string, at time.Time) *guide.Action {
		return &guide.Action{ID: id, WalkID: walkID, Kind: "step", Control: "price",
			Do: guide.DoFill, By: guide.ActorAI, Detail: "d-" + id, At: at}
	}
	// Added out of time order, in two calls: oldest At comes first.
	if err := s.AddActions(ctx, act("a3", "w1", t0.Add(3*time.Second)), act("a1", "w1", t0.Add(time.Second))); err != nil {
		t.Fatalf("AddActions: %v", err)
	}
	if err := s.AddActions(ctx, act("a2", "w1", t0.Add(2*time.Second)), act("x1", "w2", t0)); err != nil {
		t.Fatalf("AddActions: %v", err)
	}
	if err := s.AddActions(ctx); err != nil {
		t.Errorf("AddActions with none: %v", err)
	}
	got, err := s.Actions(ctx, "w1")
	if err != nil {
		t.Fatalf("Actions: %v", err)
	}
	if len(got) != 3 || got[0].ID != "a1" || got[1].ID != "a2" || got[2].ID != "a3" {
		t.Fatalf("Actions = %v, want a1 a2 a3", ids(got))
	}
	a := got[0]
	if a.WalkID != "w1" || a.Kind != "step" || a.Control != "price" || a.Do != guide.DoFill ||
		a.By != guide.ActorAI || a.Detail != "d-a1" {
		t.Errorf("action = %+v", a)
	}
	sameTime(t, "At", a.At, t0.Add(time.Second))
	// Ties on At go by ID ascending.
	if err := s.AddActions(ctx, act("b2", "w2", t0.Add(time.Hour)), act("b1", "w2", t0.Add(time.Hour))); err != nil {
		t.Fatalf("AddActions: %v", err)
	}
	if tie, _ := s.Actions(ctx, "w2"); len(tie) != 3 || tie[1].ID != "b1" || tie[2].ID != "b2" {
		t.Errorf("tie order = %v, want x1 b1 b2", ids(tie))
	}
	// Refusals write nothing from the call.
	if err := s.AddActions(ctx, act("n1", "w1", t0), act("n2", "nope", t0)); !errors.Is(err, guide.ErrNotFound) {
		t.Errorf("unknown walk err = %v, want ErrNotFound", err)
	}
	if err := s.AddActions(ctx, act("n3", "w1", t0), act("a1", "w1", t0)); err == nil {
		t.Error("duplicate of a stored action ID: want error")
	}
	if err := s.AddActions(ctx, act("n4", "w1", t0), act("n4", "w1", t0)); err == nil {
		t.Error("duplicate action ID within one call: want error")
	}
	if err := s.AddActions(ctx, act("n5", "w1", t0), act("", "w1", t0)); err == nil {
		t.Error("empty action ID: want error")
	}
	if got, _ := s.Actions(ctx, "w1"); len(got) != 3 {
		t.Errorf("w1 actions = %v after refused calls, want a1 a2 a3", ids(got))
	}
	if other, _ := s.Actions(ctx, "w2"); len(other) != 3 || other[0].ID != "x1" {
		t.Errorf("w2 actions = %v, want x1 b1 b2", ids(other))
	}
}

func ids(as []*guide.Action) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

func concurrentStart(t *testing.T, s guide.Store) {
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := walk(fmt.Sprintf("w%d", i), "t1", t0.Add(time.Duration(i)*time.Second))
			if err := s.Start(ctx, w); err != nil {
				t.Errorf("Start %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	active, replaced := 0, 0
	for i := 0; i < 10; i++ {
		switch get(t, s, fmt.Sprintf("w%d", i)).State {
		case guide.StateActive:
			active++
		case guide.StateReplaced:
			replaced++
		}
	}
	if active != 1 || replaced != 9 {
		t.Errorf("active = %d, replaced = %d; want 1 and 9", active, replaced)
	}
	if a, err := s.Active(ctx, "t1"); err != nil || a == nil {
		t.Errorf("Active = %+v, %v; want one", a, err)
	}
}
