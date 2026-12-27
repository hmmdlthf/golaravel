package leads

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newLeads(t *testing.T) (*Leads, *clock) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	st, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	// already the 27th in Colombo
	c := &clock{time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)}
	l, err := New(Options{Store: st, Now: c.now, Location: time.FixedZone("", 5*3600+1800)})
	if err != nil {
		t.Fatal(err)
	}
	return l, c
}

func field(err error) string {
	var f *FieldError
	if errors.As(err, &f) {
		return f.Field
	}
	return ""
}

func TestLead(t *testing.T) {
	s, c := newLeads(t)
	ctx := context.Background()
	for f, l := range map[string]Lead{
		"name": {}, "email": {Name: "A", Email: "Nimal <a@b.lk>"}, "phone": {Name: "A", Phone: "12"}, "next_at": {Name: "A", NextAt: "soon"},
		"stage": {Name: "A", Stage: "x"}, "value": {Name: "A", Value: -1},
	} {
		if _, err := s.Add(ctx, "a", l, ""); field(err) != f {
			t.Errorf("%s: %v", f, err)
		}
	}
	quiet, err := s.Add(ctx, "a", Lead{Name: " Green Pharmacy "}, "Nimal")
	if err != nil || quiet.Name != "Green Pharmacy" || quiet.Stage != StageNew || len(quiet.Log) != 1 || s.Due(quiet) != "" {
		t.Fatal(quiet, err)
	}
	today, err := s.Add(ctx, "a", Lead{Name: "Lanka Hardware", Phone: "077 123 4567", NextAt: "2026-12-27", Next: "Call"}, "Nimal")
	if err != nil || s.Due(today) != "Follow up today" {
		t.Fatal(today, err)
	}
	if list, _ := s.List(ctx, "a"); len(list) != 2 || list[0].ID != today.ID {
		t.Error("the follow-up comes first", list)
	}
	if _, err := s.Lead(ctx, "b", today.ID); !errors.Is(err, ErrNotFound) {
		t.Error("someone else's lead", err)
	}
	if same, _ := s.Same(ctx, "a", "+94 77 123 4567", ""); same == nil || same.ID != today.ID {
		t.Error("the same phone", same)
	}
	if same, _ := s.Same(ctx, "a", "", ""); same != nil {
		t.Error("nothing to compare", same)
	}

	if _, err := s.Note(ctx, "a", today.ID, "", " ", "", ""); field(err) != "text" {
		t.Error(err)
	}
	l, err := s.Note(ctx, "a", today.ID, "Rizna", "Call", "Wants a printer", "")
	if err != nil || l.NextAt != "" || l.Next != "" || l.Log[0].Text != "Wants a printer" || l.Log[0].By != "Rizna" {
		t.Fatal("the follow-up is done", l, err)
	}
	if l, _ = s.Note(ctx, "a", today.ID, "Rizna", "", "Busy", "2026-12-30"); l.NextAt != "2026-12-30" || s.Due(l) != "" {
		t.Error(l)
	}
	c.t = c.t.AddDate(0, 0, 8)
	if s.Due(l) == "" || s.Due(quiet) == "" {
		t.Error("late and forgotten", s.Due(l), s.Due(quiet))
	}

	l, err = s.Update(ctx, "a", today.ID, "Nimal", func(l *Lead) error { l.Stage, l.Reason, l.From = StageLost, "Too dear", "b"; return nil })
	if err != nil || l.Open() || l.ClosedAt.IsZero() || l.NextAt != "" || l.From != "" || l.Log[0].Text != "Lost: Too dear" || s.Due(l) != "" {
		t.Fatal(l, err)
	}
	if list, _ := s.List(ctx, "a"); list[1].ID != today.ID {
		t.Error("closed ones come last")
	}
	if won, _ := s.Won(ctx, "a", "t1", "0771234567", ""); won != nil {
		t.Error("a closed lead can't be won by itself")
	}
	if l, _ = s.Update(ctx, "a", today.ID, "", func(l *Lead) error { l.Stage = "demo"; return nil }); !l.Open() || !l.ClosedAt.IsZero() || l.Reason != "" {
		t.Error("open again", l)
	}
	if won, err := s.Won(ctx, "a", "t1", "0771234567", ""); err != nil || won.Stage != StageWon || won.CustomerID != "t1" {
		t.Error(won, err)
	}
	if err := s.Delete(ctx, "a", quiet.ID); err != nil {
		t.Error(err)
	}
	if list, _ := s.List(ctx, "a"); len(list) != 1 {
		t.Error(list)
	}
}

func TestPass(t *testing.T) {
	s, _ := newLeads(t)
	ctx := context.Background()
	l, err := s.Add(ctx, "dist", Lead{Name: "Lanka Hardware", Phone: "0771234567", UserID: "u1"}, "Nimal")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Note(ctx, "dist", l.ID, "Nimal", "Call", "private", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pass(ctx, "dist", l.ID, "dist", ""); field(err) != "to" {
		t.Error(err)
	}
	if l, err = s.Pass(ctx, "dist", l.ID, "res", "Nimal"); err != nil || l.PassedTo != "res" || s.Due(l) != "" {
		t.Fatal(l, err)
	}
	if _, err := s.Pass(ctx, "dist", l.ID, "res2", ""); field(err) != "to" {
		t.Error("twice", err)
	}
	there, err := s.Lead(ctx, "res", l.PassedID)
	if err != nil || there.From != "dist" || there.UserID != "" || len(there.Log) != 1 || s.Due(there) == "" {
		t.Fatal("the notes stay behind", there, err)
	}
	if _, err := s.Update(ctx, "res", there.ID, "", func(l *Lead) error { l.Stage = "demo"; return nil }); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Passed(ctx, l); st != "demo" || err != nil {
		t.Error(st, err)
	}
	if err := s.Delete(ctx, "res", there.ID); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Passed(ctx, l); st != "" || err != nil {
		t.Error(st, err)
	}
}

func TestRemind(t *testing.T) {
	s, c := newLeads(t)
	ctx := context.Background()
	for name, at := range map[string]string{"today": "2026-12-27", "old": "2026-12-20", "later": "2026-12-28", "never": ""} {
		if _, err := s.Add(ctx, "a", Lead{Name: name, NextAt: at}, ""); err != nil {
			t.Fatal(err)
		}
	}
	want := func(names ...string) {
		t.Helper()
		list, err := s.Remind(ctx, "a")
		if err != nil || len(list) != len(names) {
			t.Fatal(list, err)
		}
		for i, l := range list {
			if l.Name != names[i] {
				t.Error(l.Name, names[i])
			}
		}
	}
	want("today")
	want()
	c.t = c.t.AddDate(0, 0, 1)
	want("later")
	list, _ := s.List(ctx, "a")
	if _, err := s.Note(ctx, "a", list[1].ID, "", "Call", "Later", "2026-12-28"); err != nil || list[1].Name != "today" {
		t.Fatal(list[1], err)
	}
	want("today") // a new day was chosen
}

func TestStages(t *testing.T) {
	for _, st := range [][]Stage{{{"a", "A"}}, {{StageNew, "New"}, {StageWon, "Won"}}, {{StageNew, "New"}, {StageNew, "New"}, {StageWon, "W"}, {StageLost, "L"}}} {
		if _, err := New(Options{Store: &MemoryStore{}, Stages: st}); err == nil {
			t.Error(st)
		}
	}
}

func TestOffer(t *testing.T) {
	s, _ := newLeads(t)
	ctx := context.Background()
	l, err := s.Add(ctx, "a", Lead{Name: "Shop"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if l, err = s.Offer(ctx, "a", l.ID, "Nimal", "Pro, Rs 4,900 a month", 490000, "LKR"); err != nil ||
		l.Stage != StageOffer || l.Value != 490000 || l.Currency != "LKR" || l.Offer == "" || len(l.Log) != 3 || l.Log[1].What != "Offer" {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err = s.Won(ctx, "a", "c", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Update(ctx, "a", l.ID, "", func(l *Lead) error { l.Stage = StageLost; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Offer(ctx, "a", l.ID, "", "Again", 0, ""); err == nil {
		t.Error("offered to a closed lead")
	}
}

func TestAddKeepsWhatIsKnown(t *testing.T) {
	l, err := New(Options{Store: &MemoryStore{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	x, err := l.Add(ctx, "o", Lead{Name: "Lanka Hardware", Phone: "+94 77 123 4567", Log: []Entry{{Text: " Closed on Mondays "}, {Text: " "}}}, "Nimal")
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Log) != 2 || x.Log[0].What != "Note" || x.Log[0].Text != "Closed on Mondays" || x.Log[0].By != "Nimal" || x.Log[1].What != "Added" {
		t.Fatalf("log: %+v", x.Log)
	}
	if _, err := l.Add(ctx, "o", Lead{Name: "A", Log: []Entry{{Text: strings.Repeat("x", 5001)}}}, ""); err == nil {
		t.Fatal("a note of 5001 letters")
	}
	if Match([]*Lead{x}, "771234567", "") != x || Match([]*Lead{x}, "", "a@b.c") != nil {
		t.Fatal("Match")
	}
}
