package planner

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/leads"
	"github.com/hmmdlthf/golaravel/pkg/payroll"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

var ctx = context.Background()

func field(err error) string {
	var f *FieldError
	if errors.As(err, &f) {
		return f.Field
	}
	return ""
}

func planner(t *testing.T, now *time.Time, also ...Source) *Planner {
	t.Helper()
	p, err := New(Options{Store: &records.MemoryStore{}, Also: also, Now: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Monday
func monday() *time.Time {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	return &now
}

func TestPlan(t *testing.T) {
	now := monday()
	l, err := leads.New(leads.Options{Store: &records.MemoryStore{}, Now: func() time.Time { return *now }})
	ok(t, err)
	p := planner(t, now, LeadFollowUps(l))
	_, err = l.Add(ctx, "a", leads.Lead{Name: "Bakery", UserID: "7", Next: "Show the demo", NextAt: "2026-12-29", Phone: "0771234567"}, "Kamal")
	ok(t, err)
	lost, err := l.Add(ctx, "a", leads.Lead{Name: "Closed", NextAt: "2026-12-29"}, "Kamal")
	ok(t, err)
	_, err = l.Update(ctx, "a", lost.ID, "Kamal", func(x *leads.Lead) error { x.Stage = leads.StageLost; return nil })
	ok(t, err)

	for f, bad := range map[string]Task{"title": {Day: "2026-12-28"}, "day": {Title: "x", Day: "soon"}, "time": {Title: "x", Day: "2026-12-28", Time: "noon"},
		"kind": {Title: "x", Day: "2026-12-28", Kind: FollowUp}, "repeat": {Title: "x", Day: "2026-12-28", Repeat: "year"}} {
		if _, err := p.Add(ctx, "a", bad); field(err) != f {
			t.Errorf("%s: %v", f, err)
		}
	}
	add := func(owner string, x Task) *Task {
		t.Helper()
		out, err := p.Add(ctx, owner, x)
		ok(t, err)
		return out
	}
	late := add("a", Task{Title: "Late", Day: "2026-12-27", UserID: "7"})
	add("a", Task{Title: "Install", Kind: Visit, Day: "2026-12-29", Time: "9:30", UserID: "7", Place: "Galle"})
	add("a", Task{Title: "Afternoon", Day: "2026-12-29", Time: "14:00:00", UserID: "8"})
	add("b", Task{Title: "Another team's", Day: "2026-12-28"})
	titles := func() (out []string) {
		t.Helper()
		plan, err := p.Plan(ctx, "a")
		ok(t, err)
		for _, x := range plan {
			s := x.Title
			if x.Late {
				s += " late"
			}
			if x.Away {
				s += " away"
			}
			if x.Done {
				s += " done"
			}
			out = append(out, x.Day[8:]+" "+s)
		}
		return out
	}
	want := func(list ...string) {
		t.Helper()
		if got := titles(); !slices.Equal(got, list) {
			t.Errorf("got %q\nwant %q", got, list)
		}
	}
	want("27 Late late", "29 Show the demo", "29 Install", "29 Afternoon")
	_, err = p.Give(ctx, "a", "Kamal", Leave{UserID: "7", Type: "sick", From: "2026-12-29"})
	ok(t, err)
	_, err = p.Done(ctx, "a", late.ID, "Nimal", "Went well")
	ok(t, err)
	want("29 On leave", "29 Show the demo away", "29 Install away", "29 Afternoon", "27 Late done")

	n, err := p.GiveAll(ctx, "a", "7", "8")
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	x, err := p.Reopen(ctx, "a", late.ID)
	if err != nil || x.IsDone() || x.Result != "" || x.UserID != "7" {
		t.Fatal(x, err)
	}
	if _, err := p.Task(ctx, "b", late.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	ok(t, p.Delete(ctx, "a", late.ID))
	if _, err := p.Task(ctx, "a", late.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRepeat(t *testing.T) {
	now := monday()
	p := planner(t, now)
	next := func(day, repeat string) string {
		t.Helper()
		x, err := p.Add(ctx, repeat+day, Task{Title: "Rent", Day: day, Repeat: repeat})
		ok(t, err)
		for range 2 { // done twice, one next one
			_, err = p.Done(ctx, repeat+day, x.ID, "Kamal", "")
			ok(t, err)
		}
		all, err := p.Tasks(ctx, repeat+day)
		ok(t, err)
		if len(all) != 2 {
			t.Fatalf("%d tasks", len(all))
		}
		for _, y := range all {
			if !y.IsDone() {
				return y.Day
			}
		}
		return ""
	}
	for _, c := range [][3]string{{"2026-12-28", Daily, "2026-12-29"}, {"2026-12-20", Daily, "2026-12-29"}, {"2026-12-30", Daily, "2026-12-31"},
		{"2026-12-21", Weekly, "2027-01-04"}, {"2026-12-31", Monthly, "2027-01-31"}, {"2026-10-31", Monthly, "2026-12-31"}} {
		if got := next(c[0], c[1]); got != c[2] {
			t.Errorf("%s every %s: %s, want %s", c[0], c[1], got, c[2])
		}
	}
	// a short month doesn't move the day for good
	x, err := p.Add(ctx, "m", Task{Title: "Rent", Day: "2027-01-31", Repeat: Monthly})
	ok(t, err)
	for _, want := range []string{"2027-02-28", "2027-03-31"} {
		_, err := p.Done(ctx, "m", x.ID, "Kamal", "")
		ok(t, err)
		all, err := p.Tasks(ctx, "m")
		ok(t, err)
		x = all[slices.IndexFunc(all, func(y *Task) bool { return !y.IsDone() })]
		if x.Day != want {
			t.Fatalf("%s, want %s", x.Day, want)
		}
	}
}

func TestLeave(t *testing.T) {
	now := monday()
	p := planner(t, now)
	ask := func(l Leave) (*Leave, error) { l.UserID = "7"; return p.Ask(ctx, "a", l) }
	for f, bad := range map[string]Leave{"type": {From: "2026-12-30"}, "to": {Type: "annual", From: "2026-12-30", To: "2026-12-29"},
		"half": {Type: "annual", From: "2026-12-30", To: "2026-12-31", Half: true}, "from": {Type: "annual", From: "2027-01-03"}} { // a Sunday
		if _, err := ask(bad); field(err) != f {
			t.Errorf("%s: %v", f, err)
		}
	}
	ok(t, p.SaveRules(ctx, "a", Rules{Days: map[string]float64{"annual": 14}, Rest: []time.Weekday{time.Sunday, time.Sunday, time.Saturday}}))
	if err := p.SaveRules(ctx, "a", Rules{Days: map[string]float64{"annual": 400}}); field(err) != "annual" {
		t.Error(err)
	}
	// Thursday to Monday, over a weekend and the new year
	l, err := ask(Leave{Type: "annual", From: "2026-12-31", To: "2027-01-04"})
	ok(t, err)
	if _, err := ask(Leave{Type: "sick", From: "2027-01-04"}); field(err) != "from" {
		t.Error("two leaves on a day:", err)
	}
	balance := func(year int) Balance {
		t.Helper()
		b, err := p.Balances(ctx, "a", "7", year)
		ok(t, err)
		return b[0]
	}
	if b := balance(2027); b.Asked != 2 || b.Taken != 0 || b.Left() != 14 {
		t.Errorf("%+v", b)
	}
	_, err = p.Decide(ctx, "a", l.ID, true, "Kamal", "Enjoy")
	ok(t, err)
	if b := balance(2027); b.Asked != 0 || b.Taken != 2 || b.Left() != 12 {
		t.Errorf("%+v", b)
	}
	if b := balance(2026); b.Taken != 1 {
		t.Errorf("%+v", b)
	}
	if err := p.TakeBack(ctx, "a", l.ID, "8"); !errors.Is(err, ErrNotFound) {
		t.Error("somebody else's:", err)
	}
	*now = now.AddDate(0, 0, 3)
	if err := p.TakeBack(ctx, "a", l.ID, "7"); field(err) != "id" {
		t.Error("it has started:", err)
	}
	ok(t, p.TakeBack(ctx, "a", l.ID, ""))
}

func TestUnpaidLeaveOnPayslips(t *testing.T) {
	now := monday()
	p := planner(t, now)
	pr, err := payroll.New(payroll.Options{Store: &payroll.MemoryStore{}, Unpaid: p.UnpaidDays, Now: func() time.Time { return *now }})
	ok(t, err)
	x, err := pr.SavePerson(ctx, "a", payroll.Person{Name: "Nimal", UserID: "7", Currency: "LKR", Pay: 31_000_00})
	ok(t, err)
	_, err = pr.MakePayslips(ctx, "a", "2026-12")
	ok(t, err)
	net := func() int64 {
		t.Helper()
		s, err := pr.Payslip(ctx, "a", "2026-12-"+x.ID)
		ok(t, err)
		return s.Sheet.Net
	}
	if net() != 31_000_00 {
		t.Fatal(net())
	}
	l, err := p.Ask(ctx, "a", Leave{UserID: "7", Type: "unpaid", From: "2026-12-30", To: "2027-01-02"})
	ok(t, err)
	if net() != 31_000_00 {
		t.Fatal("asked is not approved")
	}
	_, err = p.Decide(ctx, "a", l.ID, true, "Kamal", "")
	ok(t, err)
	if net() != 29_000_00 { // two of its days are in December
		t.Fatal(net())
	}
	// what is filled in by hand comes on top
	s, err := pr.FillPayslip(ctx, "a", "2026-12-"+x.ID, payroll.Input{UnpaidDays: 1})
	ok(t, err)
	if s.Sheet.Net != 28_000_00 {
		t.Fatal(s.Sheet.Net)
	}
	_, err = pr.FillPayslip(ctx, "a", "2026-12-"+x.ID, payroll.Input{UnpaidDays: 30}) // never below nothing
	ok(t, err)
	if net() != 0 {
		t.Fatal(net())
	}
}

func TestMorning(t *testing.T) {
	now := monday()
	p := planner(t, now)
	var got map[string][]Item
	run := func() {
		t.Helper()
		got = nil
		ok(t, p.Morning(ctx, "a", func(by map[string][]Item) { got = by }))
	}
	run()
	if got != nil {
		t.Fatal("nothing to do")
	}
	for _, x := range []Task{{Title: "Today", Day: "2026-12-28", UserID: "7"}, {Title: "Late", Day: "2026-12-26", UserID: "7"}, {Title: "Tomorrow", Day: "2026-12-29", UserID: "7"}, {Title: "Nobody's", Day: "2026-12-28"}} {
		_, err := p.Add(ctx, "a", x)
		ok(t, err)
	}
	run()
	if len(got["7"]) != 2 || len(got[""]) != 1 {
		t.Fatal(got)
	}
	run()
	if got != nil {
		t.Fatal("twice a day")
	}
	*now = now.AddDate(0, 0, 1)
	run()
	if len(got["7"]) != 3 {
		t.Fatal(got)
	}
}
