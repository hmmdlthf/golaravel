package approval

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

var (
	kamal = Person{ID: "1", Name: "Kamal", Roles: []string{"SALES", "MANAGER"}}
	nimal = Person{ID: "2", Name: "Nimal", Roles: []string{"manager"}}
	mala  = Person{ID: "3", Name: "Mala", Roles: []string{"FINANCE"}}
	boss  = Person{ID: "4", Name: "Boss", Owner: true}
	now   = time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC)
)

func flow(t *testing.T) Flow {
	t.Helper()
	f := Flow{Stages: []Stage{
		{Name: " Manager ", Roles: []string{"MANAGER", "manager", ""}},
		{Name: "Finance", Roles: []string{"FINANCE"}, Amount: 100_00, Discount: 20},
	}}
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCheck(t *testing.T) {
	f := flow(t)
	if s := f.Stages[0]; s.Name != "Manager" || len(s.Roles) != 1 || s.ID == "" || s.ID == f.Stages[1].ID {
		t.Fatalf("stages %+v", f.Stages)
	}
	for _, s := range []Stage{{Roles: []string{"A"}}, {Name: "A"}, {Name: "A", Roles: []string{"A"}, Amount: -1}, {Name: "A", Roles: []string{"A"}, Discount: 101}} {
		var e *FieldError
		if err := (&Flow{Stages: []Stage{s}}).Check(); !errors.As(err, &e) || e.Field != "stages" {
			t.Errorf("%+v: %v", s, err)
		}
	}
	if (&Flow{Stages: make([]Stage, MaxStages+1)}).Check() == nil {
		t.Error("too many stages")
	}
}

func TestStagesThatAreNeeded(t *testing.T) {
	f := flow(t)
	for _, c := range []struct {
		x    Subject
		want int
	}{{Subject{}, 1}, {Subject{Amount: 100_00}, 2}, {Subject{Amount: 99_99, Discount: 19.9}, 1}, {Subject{Discount: 20}, 2}} {
		if r := f.Start(kamal, c.x); len(r.Steps) != c.want {
			t.Errorf("%+v: %d steps", c.x, len(r.Steps))
		}
	}
	if r := (Flow{}).Start(kamal, Subject{Amount: 1}); r.State() != Approved || !errors.Is(r.May(boss), ErrNotWaiting) {
		t.Error("without stages nothing waits")
	}
}

func TestApproveInOrder(t *testing.T) {
	r := flow(t).Start(kamal, Subject{Amount: 100_00})
	if err := r.Approve(mala, "", now); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("finance before the manager: %v", err)
	}
	if err := r.Approve(kamal, "", now); !errors.Is(err, ErrOwn) {
		t.Fatalf("one's own: %v", err)
	}
	if err := r.Approve(nimal, " fine ", now); err != nil {
		t.Fatal(err)
	}
	if r.State() != Waiting || r.Next().Stage.Name != "Finance" {
		t.Fatalf("after stage 1: %s", r.State())
	}
	// as it comes back from where it is kept
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	r = Run{}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Approve(mala, "", now); err != nil {
		t.Fatal(err)
	}
	if r.State() != Approved || r.Steps[0].Note != "fine" || r.Steps[1].By != "Mala" {
		t.Fatalf("%+v", r)
	}
}

func TestReturn(t *testing.T) {
	r := flow(t).Start(boss, Subject{})
	var e *FieldError
	if err := r.Return(nimal, " "); !errors.As(err, &e) {
		t.Fatalf("without a reason: %v", err)
	}
	if err := r.Return(nimal, "Too cheap"); err != nil {
		t.Fatal(err)
	}
	if r.State() != Returned || r.Next() != nil || !errors.Is(r.Approve(nimal, "", now), ErrNotWaiting) {
		t.Fatalf("%+v", r)
	}
	// the owner may approve their own
	if r = flow(t).Start(boss, Subject{}); r.Approve(boss, "", now) != nil || r.State() != Approved {
		t.Fatal("the owner can't")
	}
}
