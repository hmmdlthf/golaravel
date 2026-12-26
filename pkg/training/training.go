// Package training teaches people an app in short lessons: a few minutes of
// reading, then questions that are asked until they are answered right. The
// app writes the lessons; the package keeps who finished which.
//
//	t := training.New(store)
//	if wrong := lesson.Check(answers); len(wrong) == 0 {
//		p, err := t.Finish(ctx, owner, learner, lesson.ID)
//		_, done := p.All(lessons)
//	}
//
// gofilament's pkg/training has a ready-made screen for it.
package training

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Lesson is something to learn in one sitting.
type Lesson struct {
	// ID never changes: what people finished is kept by it. Letters, digits
	// and dashes.
	ID, Title string
	// About says in a sentence what one can do afterwards.
	About   string
	Minutes int
	Parts   []Part
	// Questions must all be answered right to finish. None: reading is enough.
	Questions []Question
	// Optional lessons don't count for having finished the training.
	Optional bool
}

// Part is a piece of a lesson: a heading and a few sentences.
type Part struct{ Title, Text string }

// Question is asked at the end of a lesson.
type Question struct {
	// ID is unique in the lesson. Letters, digits and dashes.
	ID, Ask string
	Options []string
	// Right is the index of the right option.
	Right int
	// Why is shown to who answers wrong. It helps without giving the answer.
	Why string
}

// Check returns the questions that are not answered right, by ID, with what
// to tell the person. answers are option indexes by question ID.
func (l Lesson) Check(answers map[string]int) map[string]string {
	wrong := map[string]string{}
	for _, q := range l.Questions {
		a, ok := answers[q.ID]
		switch {
		case !ok:
			wrong[q.ID] = "Choose an answer."
		case a != q.Right:
			wrong[q.ID] = strings.TrimSpace("Not quite. " + q.Why)
		}
	}
	return wrong
}

// Validate finds mistakes in lessons, for a test or the start of the app.
func Validate(lessons []Lesson) error {
	var errs []error
	bad := func(id, format string, a ...any) {
		errs = append(errs, fmt.Errorf("training: lesson %q: "+format, append([]any{id}, a...)...))
	}
	seen := map[string]bool{}
	for _, l := range lessons {
		if !validID(l.ID) || seen[l.ID] {
			bad(l.ID, "the ID is missing, used twice or has other characters than letters, digits and dashes")
		}
		seen[l.ID] = true
		if l.Title == "" || len(l.Parts) == 0 {
			bad(l.ID, "a title and parts are required")
		}
		asked := map[string]bool{}
		for _, q := range l.Questions {
			if !validID(q.ID) || asked[q.ID] {
				bad(l.ID, "question %q: the ID is missing, used twice or has other characters than letters, digits and dashes", q.ID)
			}
			asked[q.ID] = true
			if q.Ask == "" || len(q.Options) < 2 || q.Right < 0 || q.Right >= len(q.Options) {
				bad(l.ID, "question %q: needs a text, two options or more, and Right among them", q.ID)
			}
		}
	}
	return errors.Join(errs...)
}

func validID(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0
}

// Progress is what one person finished, and when, by lesson ID.
type Progress struct {
	Done map[string]time.Time `json:"done"`
}

// Has reports whether a lesson is finished.
func (p Progress) Has(lessonID string) bool { return !p.Done[lessonID].IsZero() }

// Count is how many of the lessons that count are finished, and how many
// there are.
func (p Progress) Count(lessons []Lesson) (done, of int) {
	for _, l := range lessons {
		if l.Optional {
			continue
		}
		of++
		if p.Has(l.ID) {
			done++
		}
	}
	return done, of
}

// All reports whether every lesson that counts is finished, and since when.
// A lesson added later opens the training again.
func (p Progress) All(lessons []Lesson) (time.Time, bool) {
	var last time.Time
	for _, l := range lessons {
		if l.Optional {
			continue
		}
		at := p.Done[l.ID]
		if at.IsZero() {
			return time.Time{}, false
		}
		if at.After(last) {
			last = at
		}
	}
	return last, !last.IsZero()
}

const kind = "progress"

// Training keeps the progress of the people of all owners.
type Training struct {
	store records.Store
	now   func() time.Time
}

// New keeps the progress in store (records.MemoryStore in tests).
func New(store records.Store) *Training { return &Training{store: store, now: time.Now} }

// NewSQLStore keeps the progress in one table, <prefix>training.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"training")
}

// Progress is what a learner of an owner (a company, a shop) finished.
func (t *Training) Progress(ctx context.Context, owner, learner string) (Progress, error) {
	p, _, err := t.get(ctx, owner, learner)
	return p, err
}

func (t *Training) get(ctx context.Context, owner, learner string) (Progress, records.Record, error) {
	r, err := t.store.Get(ctx, owner, kind, learner)
	if errors.Is(err, records.ErrNotFound) {
		return Progress{}, records.Record{Owner: owner, Kind: kind, ID: learner}, nil
	}
	if err != nil {
		return Progress{}, r, err
	}
	var p Progress
	return p, r, json.Unmarshal(r.Body, &p)
}

// Everyone is the progress of all learners of an owner who finished
// something, by learner.
func (t *Training) Everyone(ctx context.Context, owner string) (map[string]Progress, error) {
	list, err := t.store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Progress, len(list))
	for _, r := range list {
		var p Progress
		if err := json.Unmarshal(r.Body, &p); err != nil {
			return nil, err
		}
		out[r.ID] = p
	}
	return out, nil
}

// Finish writes down that a learner finished a lesson. The first time counts.
func (t *Training) Finish(ctx context.Context, owner, learner, lessonID string) (Progress, error) {
	if owner == "" || learner == "" || lessonID == "" {
		return Progress{}, errors.New("training: owner, learner and lesson are required")
	}
	for try := 0; ; try++ {
		p, r, err := t.get(ctx, owner, learner)
		if err != nil || p.Has(lessonID) {
			return p, err
		}
		if p.Done == nil {
			p.Done = map[string]time.Time{}
		}
		p.Done[lessonID] = t.now().UTC()
		if r.Body, err = json.Marshal(p); err != nil {
			return p, err
		}
		// two lessons finished at the same time: write on top of the other
		if err = t.store.Put(ctx, r); !errors.Is(err, records.ErrConflict) || try == 4 {
			return p, err
		}
	}
}
