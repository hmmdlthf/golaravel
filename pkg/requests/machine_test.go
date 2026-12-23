package requests

import (
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

var allStates = []State{StatePending, StateWithDeveloper, StateAccepted, StateQuoted,
	StateAgreed, StateInProgress, StateDone, StateRejected, StateMerged}

func moves(pairs ...move) map[move]bool {
	m := map[move]bool{}
	for _, p := range pairs {
		m[p] = true
	}
	return m
}

func TestCanMove(t *testing.T) {
	base := []move{
		{StatePending, StatePending}, {StatePending, StateWithDeveloper}, {StatePending, StateRejected},
		{StateWithDeveloper, StateAccepted}, {StateWithDeveloper, StateRejected}, {StateWithDeveloper, StateDone},
		{StateAccepted, StateDone}, {StateAccepted, StateRejected}, {StateAccepted, StateWithDeveloper},
		{StateDone, StateWithDeveloper},
		{StateRejected, StateWithDeveloper},
		{StatePending, StateMerged}, {StateWithDeveloper, StateMerged}, {StateAccepted, StateMerged},
		{StateWithDeveloper, StateInProgress}, {StateAccepted, StateInProgress},
		{StateInProgress, StateWithDeveloper}, {StateInProgress, StateAccepted},
		{StateInProgress, StateDone}, {StateInProgress, StateRejected}, {StateInProgress, StateMerged},
	}
	priced := []move{
		{StateWithDeveloper, StateQuoted}, {StateAccepted, StateQuoted},
		{StateQuoted, StateAgreed}, {StateQuoted, StateRejected}, {StateQuoted, StateDone},
		{StateQuoted, StateQuoted}, {StateQuoted, StateWithDeveloper}, {StateQuoted, StateAccepted},
		{StateAgreed, StateDone}, {StateAgreed, StateRejected}, {StateAgreed, StateWithDeveloper},
		{StateInProgress, StateQuoted}, {StateAgreed, StateInProgress},
	}
	cases := []struct {
		kind    string
		pricing bool
		want    map[move]bool
	}{
		{support.IntakeFeature, true, moves(append(append([]move{}, base...), priced...)...)},
		{support.IntakeFeature, false, moves(base...)},
		{support.IntakeBug, true, moves(base...)},
		{support.IntakeBug, false, moves(base...)},
	}
	for _, c := range cases {
		for _, from := range allStates {
			for _, to := range allStates {
				got := CanMove(c.kind, from, to, c.pricing)
				if want := c.want[move{from, to}]; got != want {
					t.Errorf("CanMove(%s, %s, %s, pricing=%v) = %v, want %v", c.kind, from, to, c.pricing, got, want)
				}
			}
		}
	}
	if CanMove(support.IntakeFeature, State("bogus"), StateDone, true) {
		t.Error("unknown state must not move")
	}
}

func TestStateStrings(t *testing.T) {
	want := map[State]string{
		StatePending: "pending", StateWithDeveloper: "with_developer", StateAccepted: "accepted",
		StateQuoted: "quoted", StateAgreed: "agreed", StateInProgress: "in_progress", StateDone: "done",
		StateRejected: "rejected", StateMerged: "merged",
	}
	for s, str := range want {
		if string(s) != str {
			t.Errorf("state %q, want %q", s, str)
		}
	}
	if StageDeveloper != "developer" {
		t.Errorf("StageDeveloper = %q", StageDeveloper)
	}
}

func TestStageOfItem(t *testing.T) {
	it := &Item{State: StatePending, Ladder: []Stage{{Name: "ops", TenantID: "t1"}, {Name: "boss"}}}
	if got := it.Stage(); got != (Stage{Name: "ops", TenantID: "t1"}) {
		t.Errorf("Stage() = %+v", got)
	}
	it.Ladder = nil
	if got := it.Stage(); got != (Stage{Name: StageDeveloper}) {
		t.Errorf("empty ladder Stage() = %+v", got)
	}
	for _, s := range allStates {
		it.State = s
		want := s == StateWithDeveloper || s == StateAccepted || s == StateQuoted || s == StateAgreed || s == StateInProgress
		if it.AtDeveloper() != want {
			t.Errorf("AtDeveloper() in %s = %v, want %v", s, it.AtDeveloper(), want)
		}
	}
}

func TestGenerateItemID(t *testing.T) {
	a, b := GenerateItemID(), GenerateItemID()
	if a == b {
		t.Fatal("IDs repeat")
	}
	if !strings.HasPrefix(a, "REQ-") || len(a) != len("REQ-")+32 {
		t.Errorf("bad ID %q", a)
	}
}

func TestErrorsDistinct(t *testing.T) {
	errs := []error{ErrNotFound, ErrConflict, ErrInvalidMove, ErrTrackerDecides, ErrPricingOff, ErrBelowFloor, ErrInvalid}
	for i, e := range errs {
		if e == nil || !strings.HasPrefix(e.Error(), "requests: ") {
			t.Errorf("error %d: %v", i, e)
		}
		for j := i + 1; j < len(errs); j++ {
			if e == errs[j] {
				t.Errorf("errors %d and %d are the same", i, j)
			}
		}
	}
}
