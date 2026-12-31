// Package approval lets people say yes before something happens: a quotation
// goes to a customer, a bill is paid, a discount is given. The owner chooses
// the stages, who may approve each one (by role) and from which amount or
// discount it is needed. The last stage has the final say.
//
//	flow := approval.Flow{Stages: []approval.Stage{
//		{Name: "Sales manager", Roles: []string{"MANAGER"}},
//		{Name: "Finance", Roles: []string{"ACCOUNTANT"}, Amount: 100_000_00, Discount: 20},
//	}}
//	run := flow.Start(kamal, approval.Subject{Amount: 250_000_00})
//	err := run.Approve(nimal, "", time.Now()) // stage 1; Finance is next
//
// Nothing is stored here. A Flow and a Run are plain values that turn into
// JSON: keep the Flow with the owner's settings, and the Run on the thing that
// is approved.
package approval

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	// ErrNotWaiting is returned when no stage waits for an approval.
	ErrNotWaiting = errors.New("approval: nothing is waiting for an approval")
	// ErrNotAllowed is returned to a person without a role of the stage.
	ErrNotAllowed = errors.New("approval: this stage is for someone else")
	// ErrOwn is returned to the person who asked for the approval.
	ErrOwn = errors.New("approval: someone else must approve what you asked for")
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "approval: " + e.Field + ": " + e.Message }

// MaxStages is how many stages a Flow may have.
const MaxStages = 10

// Stage is one approval. Any one person with one of its roles can give it.
type Stage struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
	// Amount and Discount limit the stage to what comes to at least so much, in
	// the minor unit, or has at least so many percent off. With both, one of
	// them is enough. With neither, the stage is always needed.
	Amount   int64   `json:"amount,omitempty"`
	Discount float64 `json:"discount,omitempty"`
}

// Subject is what is to be approved, for the limits of the stages.
type Subject struct {
	Amount   int64
	Discount float64 // percent
}

func (s Stage) needed(x Subject) bool {
	return s.Amount == 0 && s.Discount == 0 ||
		s.Amount > 0 && x.Amount >= s.Amount ||
		s.Discount > 0 && x.Discount >= s.Discount
}

// Flow is the stages of an owner, in order. Without any, nothing needs an
// approval.
type Flow struct {
	Stages []Stage `json:"stages,omitempty"`
}

// Check tidies the stages up and says what is wrong with them.
func (f *Flow) Check() error {
	if len(f.Stages) > MaxStages {
		return &FieldError{"stages", fmt.Sprintf("use no more than %d stages", MaxStages)}
	}
	f.Stages = slices.Clone(f.Stages)
	ids := map[string]bool{}
	for i := range f.Stages {
		s := &f.Stages[i]
		s.Name = strings.TrimSpace(s.Name)
		var roles []string
		for _, r := range s.Roles {
			if r = strings.TrimSpace(r); r != "" && !has(roles, r) {
				roles = append(roles, r)
			}
		}
		s.Roles = roles
		switch {
		case s.Name == "" || len([]rune(s.Name)) > 100:
			return &FieldError{"stages", fmt.Sprintf("give stage %d a name", i+1)}
		case len(roles) == 0:
			return &FieldError{"stages", "choose who approves " + s.Name}
		case s.Amount < 0:
			return &FieldError{"stages", "check the amount of " + s.Name}
		case !(s.Discount >= 0 && s.Discount <= 100):
			return &FieldError{"stages", "use a discount from 0 to 100 percent for " + s.Name}
		}
		if s.ID == "" || ids[s.ID] {
			s.ID = strings.ToLower(rand.Text())
		}
		ids[s.ID] = true
	}
	return nil
}

// Person is somebody who asks for an approval or gives one.
type Person struct {
	ID, Name string
	Roles    []string
	// Owner may approve every stage, and what they asked for themselves: in a
	// business of one person nobody else could.
	Owner bool
}

func has(roles []string, role string) bool {
	return slices.ContainsFunc(roles, func(r string) bool { return strings.EqualFold(r, role) })
}

// Step is a stage of a Run, as it was when the Run began.
type Step struct {
	Stage Stage `json:"stage"`
	// Who approved it, and when.
	By   string     `json:"by,omitempty"`
	ByID string     `json:"by_id,omitempty"`
	At   *time.Time `json:"at,omitempty"`
	Note string     `json:"note,omitempty"`
}

// State is where a Run stands.
type State string

const (
	Approved State = "approved" // by everyone, or nobody had to
	Waiting  State = "waiting"
	Returned State = "returned" // sent back to who asked
)

// Run is one thing on its way through the stages.
type Run struct {
	Steps     []Step `json:"steps,omitempty"`
	AskedBy   string `json:"asked_by,omitempty"`
	AskedByID string `json:"asked_by_id,omitempty"`
	// Returned says why it was sent back, and by whom.
	Returned   string `json:"returned,omitempty"`
	ReturnedBy string `json:"returned_by,omitempty"`
}

// Start begins a Run with the stages x needs. When it needs none, the Run is
// approved at once.
func (f Flow) Start(by Person, x Subject) Run {
	r := Run{AskedBy: by.Name, AskedByID: by.ID}
	for _, s := range f.Stages {
		if s.needed(x) {
			s.Roles = slices.Clone(s.Roles)
			r.Steps = append(r.Steps, Step{Stage: s})
		}
	}
	return r
}

// State is where the Run stands.
func (r *Run) State() State {
	switch {
	case r.ReturnedBy != "":
		return Returned
	case r.Next() != nil:
		return Waiting
	}
	return Approved
}

// Next is the step that waits for an approval, or nil.
func (r *Run) Next() *Step {
	if r.ReturnedBy != "" {
		return nil
	}
	for i := range r.Steps {
		if r.Steps[i].At == nil {
			return &r.Steps[i]
		}
	}
	return nil
}

// May says whether p can approve or send back the step that waits: nil,
// ErrNotWaiting, ErrNotAllowed or ErrOwn.
func (r *Run) May(p Person) error {
	s := r.Next()
	switch {
	case s == nil:
		return ErrNotWaiting
	case p.Owner:
		return nil
	case !slices.ContainsFunc(p.Roles, func(role string) bool { return has(s.Stage.Roles, role) }):
		return ErrNotAllowed
	case p.ID != "" && p.ID == r.AskedByID:
		return ErrOwn
	}
	return nil
}

// Approve gives the approval of the step that waits. See State for whether
// that was the last one.
func (r *Run) Approve(p Person, note string, at time.Time) error {
	if err := r.May(p); err != nil {
		return err
	}
	r.Steps = slices.Clone(r.Steps)
	s := r.Next()
	s.By, s.ByID, s.At, s.Note = p.Name, p.ID, &at, strings.TrimSpace(note)
	return nil
}

// Return sends it back to who asked, who changes it and starts again.
func (r *Run) Return(p Person, why string) error {
	if err := r.May(p); err != nil {
		return err
	}
	if why = strings.TrimSpace(why); why == "" {
		return &FieldError{"why", "say what should change"}
	}
	r.Returned, r.ReturnedBy = why, p.Name
	if r.ReturnedBy == "" {
		r.ReturnedBy = "?"
	}
	return nil
}
