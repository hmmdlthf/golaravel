package quotes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/approval"
)

type app struct {
	*Quotes
	now  time.Time
	told []What
	made int
	fail error
}

var (
	ctx   = context.Background()
	kade  = Customer{Name: "Kade Mart", Email: "kade@example.com"}
	kamal = approval.Person{ID: "1", Name: "Kamal", Roles: []string{"SALES"}}
	nimal = approval.Person{ID: "2", Name: "Nimal", Roles: []string{"MANAGER"}}
	mala  = approval.Person{ID: "3", Name: "Mala", Roles: []string{"FINANCE"}}
)

func start(t *testing.T) *app {
	t.Helper()
	a := &app{}
	a.on("2027-01-01")
	var err error
	a.Quotes, err = New(Options{Store: &MemoryStore{}, Now: func() time.Time { return a.now },
		Tell: func(_ context.Context, _ string, w What, _ *Quote) { a.told = append(a.told, w) },
		Extras: func(_ context.Context, _ string, q *Quote) ([]Extra, error) {
			return []Extra{{Name: "VAT", Amount: q.Net() / 10}, {Name: "Levy", Amount: 5, Included: true}}, nil
		},
		Maker: func(_ context.Context, _ string, q *Quote) (*Made, error) {
			if a.fail != nil {
				return nil, a.fail
			}
			a.made++
			return &Made{Kind: "order", ID: "9", Number: "SO-9"}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (a *app) on(day string) { a.now, _ = time.Parse(dayLayout, day) }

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
	var e *FieldError
	if !errors.As(err, &e) || e.Field != want {
		t.Fatalf("got %v, want a mistake in %s", err, want)
	}
}

func (a *app) ask(t *testing.T) *Quote {
	t.Helper()
	return ok[*Quote](t)(a.Ask(ctx, "t1", Request{Customer: kade, Message: "By March?",
		Lines: []Line{{Item: "7", Name: "Website", Quantity: 1, List: 1000_00, Price: 1}, {Item: "8", Name: "Hosting", Quantity: 2.5, List: 100_00}}}))
}

func (a *app) stages(t *testing.T) {
	t.Helper()
	ok[Settings](t)(a.SaveSettings(ctx, "t1", Settings{Days: 14, Approval: approval.Flow{Stages: []approval.Stage{
		{Name: "Manager", Roles: []string{"MANAGER"}},
		{Name: "Finance", Roles: []string{"FINANCE"}, Discount: 10},
	}}}))
}

func TestWithoutStages(t *testing.T) {
	a := start(t)
	q := a.ask(t)
	if q.Number != "Q-0001" || q.Step != Asked || q.Request.Lines[0].Price != 0 || q.Lines[0].Price != 1000_00 || q.Net() != 1250_00 {
		t.Fatalf("asked: %+v", q)
	}
	q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	if q.Step != Sent || q.Until != "2027-01-31" || q.Total() != 1375_00 || q.Offers != 1 {
		t.Fatalf("sent: %+v", q)
	}
	if _, err := a.Send(ctx, "t1", q.ID, kamal); err == nil {
		t.Fatal("sent twice")
	}
	a.on("2027-01-05")
	if q = ok[*Quote](t)(a.Seen(ctx, "t1", q.ID)); q.SeenAt == nil {
		t.Fatal("not seen")
	}
	_, err := a.Accept(ctx, "t1", q.ID, " ")
	field(t, err, "name")
	q = ok[*Quote](t)(a.Accept(ctx, "t1", q.ID, "K. Perera"))
	if q.Step != Accepted || q.Made.Number != "SO-9" || q.AnsweredBy != "K. Perera" {
		t.Fatalf("accepted: %+v", q)
	}
	_, err = a.Accept(ctx, "t1", q.ID, "K. Perera")
	field(t, err, "state")
	_, err = a.Save(ctx, "t1", *q, kamal)
	field(t, err, "state")
	if a.made != 1 || !slices.Equal(a.told, []What{ToldAsked, ToldSent, ToldAccepted}) {
		t.Fatalf("made %d, told %v", a.made, a.told)
	}
	if _, err := a.Quote(ctx, "t2", q.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's: %v", err)
	}
}

func TestApproval(t *testing.T) {
	a := start(t)
	a.stages(t)
	q := a.ask(t)
	q.Lines[0].Price = 800_00 // 16 percent off all
	q = ok[*Quote](t)(a.Save(ctx, "t1", *q, kamal))
	if q.Discount() != 16 {
		t.Fatalf("discount %v", q.Discount())
	}
	q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	if q.Step != Approval || len(q.Approval.Steps) != 2 {
		t.Fatalf("%+v", q)
	}
	_, err := a.Accept(ctx, "t1", q.ID, "K") // the customer can't have it yet
	field(t, err, "state")
	if _, err := a.Approve(ctx, "t1", q.ID, mala, ""); !errors.Is(err, approval.ErrNotAllowed) {
		t.Fatalf("finance first: %v", err)
	}
	q = ok[*Quote](t)(a.Approve(ctx, "t1", q.ID, nimal, ""))
	if q.Step != Approval {
		t.Fatal("sent after the first of two")
	}
	_, err = a.Return(ctx, "t1", q.ID, mala, "")
	field(t, err, "why")
	q = ok[*Quote](t)(a.Return(ctx, "t1", q.ID, mala, "Too cheap"))
	if q.Step != Returned || q.Approval.Returned != "Too cheap" {
		t.Fatalf("%+v", q)
	}
	// less off needs only the manager
	q.Lines[0].Price = 950_00
	ok[*Quote](t)(a.Save(ctx, "t1", *q, kamal))
	q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	if len(q.Approval.Steps) != 1 {
		t.Fatalf("%+v", q.Approval)
	}
	q = ok[*Quote](t)(a.Approve(ctx, "t1", q.ID, nimal, "fine"))
	if q.Step != Sent || q.Until != "2027-01-15" || q.SentBy != "Kamal" {
		t.Fatalf("%+v", q)
	}
	if want := []What{ToldAsked, ToldApprove, ToldApprove, ToldReturned, ToldApprove, ToldSent}; !slices.Equal(a.told, want) {
		t.Fatalf("told %v", a.told)
	}
	// a change afterwards takes it back and needs the approval again
	q = ok[*Quote](t)(a.Save(ctx, "t1", *q, kamal))
	if q.Step != Writing || len(q.Approval.Steps) != 0 {
		t.Fatalf("%+v", q)
	}
	_, err = a.Accept(ctx, "t1", q.ID, "K")
	field(t, err, "state")
	if q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal)); q.Step != Approval {
		t.Fatal("sent without the approval")
	}
}

func TestAnswers(t *testing.T) {
	a := start(t)
	q := a.ask(t)
	ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	_, err := a.AskChange(ctx, "t1", q.ID, " ")
	field(t, err, "message")
	q = ok[*Quote](t)(a.AskChange(ctx, "t1", q.ID, "Without hosting"))
	if q.Step != Change || q.Answer != "Without hosting" {
		t.Fatalf("%+v", q)
	}
	q.Lines = q.Lines[:1]
	ok[*Quote](t)(a.Save(ctx, "t1", *q, kamal))
	a.on("2027-02-20") // the first last day is over: the new one gets its own
	q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	if q.Until != "2027-03-22" || q.Offers != 2 || q.Answer != "" {
		t.Fatalf("%+v", q)
	}
	a.on("2027-03-23")
	if q.State(a.Today(ctx, "t1")) != Expired {
		t.Fatal("not expired")
	}
	_, err = a.Accept(ctx, "t1", q.ID, "K")
	field(t, err, "state")
	ok[*Quote](t)(a.Extend(ctx, "t1", q.ID, "Kamal", "2027-03-30"))
	q = ok[*Quote](t)(a.Decline(ctx, "t1", q.ID, "Too late"))
	if q.Step != Declined || q.Open("2027-03-23") {
		t.Fatalf("%+v", q)
	}
	q = ok[*Quote](t)(a.Close(ctx, "t1", q.ID, "Kamal", ""))
	if list := ok[[]*Quote](t)(a.List(ctx, "t1")); len(list) != 1 || list[0].Step != Closed {
		t.Fatalf("%+v", list)
	}
}

func TestOrderThatFails(t *testing.T) {
	a := start(t)
	q := a.ask(t)
	ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	a.fail = errors.New("no stock")
	if _, err := a.Accept(ctx, "t1", q.ID, "K"); err == nil {
		t.Fatal("accepted")
	}
	if q = ok[*Quote](t)(a.Quote(ctx, "t1", q.ID)); q.Step != Sent {
		t.Fatalf("changed: %+v", q)
	}
	q = ok[*Quote](t)(a.AcceptWith(ctx, "t1", q.ID, "K", "no stock"))
	if q.Step != Accepted || q.Problem == "" || q.Made != nil {
		t.Fatalf("%+v", q)
	}
	a.fail = nil
	if q = ok[*Quote](t)(a.Make(ctx, "t1", q.ID)); q.Made == nil || q.Problem != "" {
		t.Fatalf("%+v", q)
	}
	_, err := a.Make(ctx, "t1", q.ID)
	field(t, err, "state")
}

func TestMistakes(t *testing.T) {
	a := start(t)
	line := []Line{{Name: "A", Quantity: 1}}
	for want, r := range map[string]Request{
		"name":    {Customer: Customer{Email: "a@b.lk"}, Lines: line},
		"email":   {Customer: Customer{Name: "A"}, Lines: line},
		"lines":   {Customer: kade},
		"message": {Customer: kade, Lines: line, Message: strings.Repeat("a", 5001)},
	} {
		_, err := a.Ask(ctx, "t1", r)
		field(t, err, want)
	}
	for _, l := range []Line{{Quantity: 1}, {Name: "A"}, {Name: "A", Quantity: -1}, {Name: "A", Quantity: 1, Price: -1}, {Name: "A", Quantity: 1_000_000, Price: maxAmount}} {
		_, err := a.Save(ctx, "t1", Quote{Customer: kade, Lines: []Line{l}}, kamal)
		field(t, err, "lines")
	}
	// something without a price can't be sent
	q := ok[*Quote](t)(a.Ask(ctx, "t1", Request{Customer: kade, Lines: line}))
	_, err := a.Send(ctx, "t1", q.ID, kamal)
	field(t, err, "lines")
	_, err = a.SaveSettings(ctx, "t1", Settings{Days: 400})
	field(t, err, "days")
	_, err = a.SaveSettings(ctx, "t1", Settings{Approval: approval.Flow{Stages: []approval.Stage{{Name: "A"}}}})
	field(t, err, "stages")
	// two people at once
	one, two := ok[*Quote](t)(a.Quote(ctx, "t1", q.ID)), ok[*Quote](t)(a.Quote(ctx, "t1", q.ID))
	ok[*Quote](t)(a.Save(ctx, "t1", *one, kamal))
	if _, err := a.Save(ctx, "t1", *two, nimal); !errors.Is(err, ErrConflict) {
		t.Fatalf("both saved: %v", err)
	}
}
