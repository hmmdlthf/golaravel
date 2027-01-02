package contracts

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// app is an app with a clock, invoices and time sheets.
type app struct {
	*Contracts
	now   time.Time
	bills []Bill
	work  map[string]int // day → minutes, not invoiced
	fail  error
}

func (a *app) take(b Bill) {
	for day := range a.work {
		if b.Upto != "" && day <= b.Upto {
			delete(a.work, day)
		}
	}
}

// biller is the app's side of invoices.
type biller struct{ *app }

func (a biller) Bill(_ context.Context, _ string, b Bill) (Paper, error) {
	if a.fail != nil {
		return Paper{}, a.fail
	}
	a.take(b)
	a.bills = append(a.bills, b)
	var n int64
	for _, l := range b.Lines {
		n += l.Quantity * l.Price
	}
	id := strconv.Itoa(len(a.bills))
	return Paper{ID: id, Number: "INV-" + id, Total: n}, nil
}

func (a biller) Covered(_ context.Context, _ string, b Bill) error { a.take(b); return nil }

func start(t *testing.T, day string) *app {
	t.Helper()
	a := &app{work: map[string]int{}}
	a.on(day)
	var err error
	a.Contracts, err = New(Options{Store: &MemoryStore{}, Biller: biller{a}, Now: func() time.Time { return a.now },
		Time: func(_ context.Context, _, _, upto string) (int, error) {
			n := 0
			for day, m := range a.work {
				if day <= upto {
					n += m
				}
			}
			return n, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *app) on(day string) { a.now, _ = time.Parse(dayLayout, day) }

var (
	ctx  = context.Background()
	kade = Customer{ID: "42", Name: "Kade Mart"}
)

func support() Contract {
	return Contract{Name: "Support", Customer: kade, Kind: Repeats, Months: 1, Lines: []Line{{Item: "7", Name: "Support", Quantity: 1, Price: 15_000_00}}}
}

func ok[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func field(t *testing.T, err error, want string) {
	t.Helper()
	var f *FieldError
	if !errors.As(err, &f) || f.Field != want {
		t.Fatalf("got %v, want a mistake in %s", err, want)
	}
}

func TestRepeats(t *testing.T) {
	a := start(t, "2027-01-31")
	x := ok[*Contract](t)(a.Save(ctx, "o", support(), "Kamal"))
	if x.Number != "C-0001" || x.Start != "2027-01-31" || x.Next != "2027-01-31" || x.Monthly() != 15_000_00 {
		t.Fatalf("%+v", x)
	}
	x = ok[*Contract](t)(a.Bill(ctx, "o", x.ID, "Kamal"))
	if x.Next != "2027-02-28" || x.Papers[0].For != "2027-01-31 to 2027-02-27" || x.Papers[0].Number != "INV-1" {
		t.Fatalf("%+v", x)
	}
	if _, err := a.Bill(ctx, "o", x.ID, "Kamal"); !errors.Is(err, ErrNothing) {
		t.Fatal("billed twice:", err)
	}
	// off for two months: one invoice each, and the 31st comes back
	a.on("2027-03-31")
	for range 2 {
		x = ok[*Contract](t)(a.Bill(ctx, "o", x.ID, "Kamal"))
	}
	if x.Next != "2027-04-30" || len(a.bills) != 3 {
		t.Fatalf("%+v", x)
	}
	// an invoice that can't be made changes nothing
	a.on("2027-04-30")
	a.fail = errors.New("over the credit limit")
	if _, err := a.Bill(ctx, "o", x.ID, "Kamal"); !errors.Is(err, a.fail) {
		t.Fatal(err)
	}
	if again := ok[*Contract](t)(a.Contract(ctx, "o", x.ID)); again.Next != "2027-04-30" || len(again.Papers) != 3 {
		t.Fatalf("%+v", again)
	}
	if _, err := a.Contract(ctx, "someone else", x.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("another owner reads it:", err)
	}
}

func TestIncludedHours(t *testing.T) {
	a := start(t, "2027-01-01")
	c := support()
	c.Minutes, c.Rate, c.Keep = 10*60, 4_000_00, true
	x := ok[*Contract](t)(a.Save(ctx, "o", c, ""))
	bill := func(day string) Bill {
		t.Helper()
		a.on(day)
		x = ok[*Contract](t)(a.Bill(ctx, "o", x.ID, ""))
		return a.bills[len(a.bills)-1]
	}
	a.work["2026-12-30"] = 60
	if b := bill("2027-01-01"); b.Upto != "" || len(b.Lines) != 1 {
		t.Fatalf("work before the contract is on the first invoice: %+v", b)
	}
	delete(a.work, "2026-12-30")
	a.work["2027-01-10"] = 4 * 60 // 6 h left
	a.work["2027-02-01"] = 60     // the next month's
	if b := bill("2027-02-01"); b.Worked != 4*60 || b.Extra != 0 || x.Kept != 6*60 {
		t.Fatalf("%+v kept %d", b, x.Kept)
	}
	if h := ok[Hours](t)(a.Hours(ctx, "o", x)); h != (Hours{16 * 60, 60}) {
		t.Fatalf("%+v", h)
	}
	a.work["2027-02-10"] = 17*60 + 30 // 18:30 worked, 16 included
	if b := bill("2027-03-01"); b.Extra != 150 || b.Lines[1].Price != 10_000_00 || b.Lines[1].Item != "7" || x.Kept != 0 {
		t.Fatalf("%+v kept %d", b, x.Kept)
	}
	// kept hours are used first, and what is kept is never more than a month's
	bill("2027-04-01")
	bill("2027-05-01")
	if x.Kept != 10*60 {
		t.Fatal(x.Kept)
	}
	// after the end only the hours are left
	a.on("2027-05-20")
	x = ok[*Contract](t)(a.Stop(ctx, "o", x.ID, "", "", "Closed the shop"))
	a.work["2027-05-19"] = 21 * 60
	if !x.HoursLeftOver("2027-05-20") {
		t.Fatal("the last hours are forgotten")
	}
	x = ok[*Contract](t)(a.Settle(ctx, "o", x.ID, ""))
	if b := a.bills[len(a.bills)-1]; b.Extra != 60 || len(b.Lines) != 1 || !x.Settled {
		t.Fatalf("%+v", b)
	}
	if _, err := a.Settle(ctx, "o", x.ID, ""); !errors.Is(err, ErrNothing) {
		t.Fatal(err)
	}
}

func TestStages(t *testing.T) {
	a := start(t, "2027-01-01")
	x := ok[*Contract](t)(a.Save(ctx, "o", Contract{Name: "Website", Customer: kade, Kind: Staged, Item: "9",
		Stages: []Stage{{Name: "On signing", Amount: 50_000_00}, {Name: "Design", Amount: 30_000_00}, {Name: "Live", Amount: 20_000_00, Day: "2027-03-01"}}}, ""))
	if _, err := a.Bill(ctx, "o", x.ID, ""); !errors.Is(err, ErrNothing) {
		t.Fatal("a stage that isn't done is invoiced:", err)
	}
	x = ok[*Contract](t)(a.StageDone(ctx, "o", x.ID, x.Stages[0].ID, "", true))
	x = ok[*Contract](t)(a.Bill(ctx, "o", x.ID, ""))
	if x.Stages[0].Paper != "INV-1" || a.bills[0].Lines[0] != (Line{"9", "On signing", 1, 50_000_00}) {
		t.Fatalf("%+v %+v", x.Stages, a.bills)
	}
	if s := Sum([]*Contract{x}, "2027-01-01"); s.Open != 50_000_00 || s.Active != 1 {
		t.Fatalf("%+v", s)
	}
	_, err := a.StageDone(ctx, "o", x.ID, x.Stages[0].ID, "", false)
	field(t, err, "stage")
	n := *x
	n.Stages = slices.Clone(x.Stages[1:])
	_, err = a.Save(ctx, "o", n, "")
	field(t, err, "stages")
	n.Stages = slices.Clone(x.Stages)
	n.Stages[0].Amount++
	_, err = a.Save(ctx, "o", n, "")
	field(t, err, "stages")
	// what the form sends can't mark a stage as done or invoiced
	n.Stages = slices.Clone(x.Stages)
	n.Stages[1].Done, n.Stages[1].Paper = "2027-01-01", "INV-9"
	if n := ok[*Contract](t)(a.Save(ctx, "o", n, "")); n.Stages[1].Done != "" || n.Stages[1].Paper != "" {
		t.Fatalf("%+v", n.Stages)
	}
	for _, s := range x.Stages[1:] {
		ok[*Contract](t)(a.StageDone(ctx, "o", x.ID, s.ID, "", true))
		x = ok[*Contract](t)(a.Bill(ctx, "o", x.ID, ""))
	}
	if x.State("2027-01-01") != Ended {
		t.Fatal("still open with every stage invoiced")
	}
}

func TestPauseStopRenew(t *testing.T) {
	a := start(t, "2027-01-01")
	c := support()
	c.End, c.Term, c.Auto = "2027-12-31", 12, true
	x := ok[*Contract](t)(a.Save(ctx, "o", c, ""))
	if w := ok[[]*Contract](t)(a.Waiting(ctx, "o")); len(w) != 1 {
		t.Fatal(len(w))
	}
	ok[*Contract](t)(a.Bill(ctx, "o", x.ID, ""))
	ok[*Contract](t)(a.Pause(ctx, "o", x.ID, "", "Didn't pay"))
	a.on("2027-04-10")
	if w := ok[[]*Contract](t)(a.Waiting(ctx, "o")); len(w) != 0 {
		t.Fatal("a paused contract is invoiced")
	}
	if x = ok[*Contract](t)(a.Resume(ctx, "o", x.ID, "")); x.Next != "2027-04-10" {
		t.Fatal("months of the pause are invoiced:", x.Next)
	}
	// it tells once that it renews, and goes on
	a.on("2027-12-10")
	if r := ok[[]Reminder](t)(a.Remind(ctx, "o")); len(r) != 1 || !r[0].Renews || r[0].Day != "2027-12-31" {
		t.Fatalf("%+v", r)
	}
	if r := ok[[]Reminder](t)(a.Remind(ctx, "o")); len(r) != 0 {
		t.Fatal("told twice")
	}
	a.on("2028-01-05")
	if x = ok[*Contract](t)(a.Contract(ctx, "o", x.ID)); x.End != "2028-12-31" || x.State("2028-01-05") != Active {
		t.Fatalf("%s %s", x.End, x.State("2028-01-05"))
	}
	// ended on a later day: until then it runs
	x = ok[*Contract](t)(a.Stop(ctx, "o", x.ID, "", "2028-02-15", ""))
	if x.State("2028-02-14") != Active || x.State("2028-02-15") != Ended {
		t.Fatal("ends on the wrong day")
	}
	x.Next = "2028-02-10"
	if x.First = x.Next; !strings.HasSuffix(x.Due("2028-02-10"), "to 2028-02-15") {
		t.Fatal(x.Due("2028-02-10"))
	}
	if x.Next = "2028-03-10"; x.Due("2028-03-10") != "" {
		t.Fatal("invoiced after its end")
	}
}

func TestMistakes(t *testing.T) {
	a := start(t, "2027-01-10")
	for want, change := range map[string]func(*Contract){
		"name":     func(c *Contract) { c.Name = " " },
		"customer": func(c *Contract) { c.Customer = Customer{} },
		"lines":    func(c *Contract) { c.Lines[0].Price = 0 },
		"months":   func(c *Contract) { c.Months = 5 },
		"next":     func(c *Contract) { c.Next = "2027-01-09" },
		"end":      func(c *Contract) { c.Term = 12 },
		"kind":     func(c *Contract) { c.Kind = "" },
	} {
		c := support()
		change(&c)
		_, err := a.Save(ctx, "o", c, "")
		field(t, err, want)
	}
	x := ok[*Contract](t)(a.Save(ctx, "o", support(), ""))
	stale := *x
	ok[*Contract](t)(a.Raise(ctx, "o", x.ID, "", 10))
	if _, err := a.Save(ctx, "o", stale, ""); !errors.Is(err, ErrConflict) {
		t.Fatal("a change is lost:", err)
	}
	if x = ok[*Contract](t)(a.Contract(ctx, "o", x.ID)); x.Total() != 16_500_00 {
		t.Fatal(x.Total())
	}
	ok[*Contract](t)(a.Bill(ctx, "o", x.ID, ""))
	field(t, a.Delete(ctx, "o", x.ID), "name")
}

func TestLicences(t *testing.T) {
	a := start(t, "2027-01-01")
	x := ok[*Contract](t)(a.Save(ctx, "o", support(), ""))
	key := NewKey()
	if len(key) != 29 || key == NewKey() {
		t.Fatal(key)
	}
	l := ok[*Licence](t)(a.SaveLicence(ctx, "o", Licence{Kind: "Software licence", Name: "Till", Customer: kade, Key: key, Seats: 3, End: "2027-01-31", ContractID: x.ID}, ""))
	if l.State("2027-01-31", x) != Valid || l.State("2027-02-01", x) != Expired {
		t.Fatal("ends on the wrong day")
	}
	_, err := a.SaveLicence(ctx, "o", Licence{Kind: "Software licence", Name: "Till", Customer: Customer{Name: "Other"}, Key: strings.ToLower(key)}, "")
	field(t, err, "key")
	_, err = a.SaveLicence(ctx, "o", Licence{Kind: "Hosting", Name: "x.lk", Customer: Customer{ID: "1", Name: "Other"}, ContractID: x.ID}, "")
	field(t, err, "contract")
	field(t, a.Delete(ctx, "o", x.ID), "name")
	x = ok[*Contract](t)(a.Pause(ctx, "o", x.ID, "", ""))
	if l.State("2027-01-05", x) != Held {
		t.Fatal("counts while its contract is paused")
	}
	if r := ok[[]Reminder](t)(a.Remind(ctx, "o")); len(r) != 1 || r[0].What != "Software licence Till" {
		t.Fatalf("%+v", r)
	}
	if l = ok[*Licence](t)(a.Renew(ctx, "o", l.ID, "", 12)); l.End != "2028-01-31" {
		t.Fatal(l.End)
	}
	if l = ok[*Licence](t)(a.Block(ctx, "o", l.ID, "", true, "Shared the key")); l.State("2027-01-05", nil) != Blocked {
		t.Fatal(l.State("2027-01-05", nil))
	}
}

func TestSum(t *testing.T) {
	yearly := support()
	yearly.Months, yearly.Start, yearly.Next = 12, "2026-05-01", "2027-05-01"
	lost := support()
	lost.Start, lost.Stopped = "2026-01-01", "2027-01-09"
	fresh := support()
	fresh.Start, fresh.Next, fresh.First = "2027-01-02", "2027-02-02", "2027-01-02"
	s := Sum([]*Contract{&yearly, &lost, &fresh}, "2027-01-10")
	if s != (Summary{Active: 2, Monthly: 16_250_00, New: 15_000_00, Lost: 15_000_00}) {
		t.Fatalf("%+v", s)
	}
}
