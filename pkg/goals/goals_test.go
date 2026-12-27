package goals

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/leads"
	"github.com/hmmdlthf/golaravel/pkg/payroll"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

func field(err error) string {
	var f *FieldError
	if errors.As(err, &f) {
		return f.Field
	}
	return ""
}

func TestGoals(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	l, err := leads.New(leads.Options{Store: &records.MemoryStore{}, Now: clock})
	ok(err)
	g, err := New(Options{Store: &records.MemoryStore{}, Sales: WonLeads(l, nil), Now: clock})
	ok(err)
	pr, err := payroll.New(payroll.Options{Store: &payroll.MemoryStore{}, Earned: g.Earned, Now: clock})
	ok(err)
	nimal, err := pr.SavePerson(ctx, "a", payroll.Person{Name: "Nimal", UserID: "7", Currency: "LKR", Pay: 80_000_00})
	ok(err)
	sell := func(owner, user, name string, worth int64) *leads.Lead {
		t.Helper()
		x, err := l.Add(ctx, owner, leads.Lead{Name: name, UserID: user, Value: worth, Currency: "LKR"}, "Nimal")
		ok(err)
		x, err = l.Update(ctx, owner, x.ID, "Nimal", func(x *leads.Lead) error { x.Stage = leads.StageWon; return nil })
		ok(err)
		return x
	}

	terms := Terms{From: "2026-11", Goal: 2, Each: 1_000_00, Rate: 1000, Bonus: 5_000_00, Currency: "lkr", By: "Olive"}
	for f, bad := range map[string]Terms{"from": {From: "x"}, "rate": {From: "2026-11", Rate: 10001}, "goal": {From: "2026-11", Bonus: 1, Currency: "LKR"}, "currency": {From: "2026-11"}} {
		if err := g.Save(ctx, "a", "7", bad); field(err) != f {
			t.Errorf("%s: %v", f, err)
		}
	}
	ok(g.Save(ctx, "a", "7", terms))
	first := sell("a", "7", "Bakery", 50_000_00)
	sell("a", "8", "Somebody else's", 50_000_00)
	sell("b", "7", "Another company's", 50_000_00)

	list, err := g.Month(ctx, "a", "2026-11")
	ok(err)
	if len(list) != 1 || len(list[0].Sales) != 1 || list[0].Commission != 6_000_00 || list[0].Bonus != 0 || list[0].Sales[0].Proof != ProofHand {
		t.Fatalf("%+v", list[0])
	}
	_, err = pr.MakePayslips(ctx, "a", "2026-11")
	ok(err)
	slip := func(month string) *payroll.Payslip {
		t.Helper()
		s, err := pr.Payslip(ctx, "a", month+"-"+nimal.ID)
		ok(err)
		return s
	}
	if s := slip("2026-11"); s.Sheet.Gross != 86_000_00 || s.Sheet.Lines[1].Name != "Commission for November 2026" {
		t.Fatalf("%+v", s.Sheet)
	}
	_, err = pr.Pay(ctx, "a", "2026-11-"+nimal.ID, payroll.Payment{})
	ok(err)

	// a sale after November was paid, which reaches the goal, is on the next
	// payslip; the first one isn't paid again, even when it is won again
	sell("a", "7", "Salon", 0)
	now = now.AddDate(0, 1, 0)
	_, err = l.Update(ctx, "a", first.ID, "Nimal", func(x *leads.Lead) error { x.Stage = leads.StageNew; return nil })
	ok(err)
	_, err = l.Update(ctx, "a", first.ID, "Nimal", func(x *leads.Lead) error { x.Stage = leads.StageWon; return nil })
	ok(err)
	_, err = pr.MakePayslips(ctx, "a", "2026-12")
	ok(err)
	if s := slip("2026-12"); s.Sheet.Gross != 81_000_00 {
		t.Fatalf("%+v", s.Sheet)
	}
	sell("a", "7", "Garage", 0)
	if s := slip("2026-12"); s.Sheet.Gross != 87_000_00 || s.Sheet.Counted != 82_000_00 || s.Sheet.Taxable != 87_000_00 {
		t.Fatalf("%+v", s.Sheet)
	}
	// filling in the draft keeps it, and what is kept doesn't hold it twice
	_, err = pr.FillPayslip(ctx, "a", "2026-12-"+nimal.ID, payroll.Input{Items: []payroll.Item{{Name: "Loan", Kind: payroll.Deduction, Amount: 85_000_00}}})
	ok(err)
	if s := slip("2026-12"); s.Sheet.Gross != 87_000_00 || s.Sheet.Net != 2_000_00 {
		t.Fatalf("%+v", s.Sheet)
	}

	// new terms from the next month on; what is over stays
	if err := g.Save(ctx, "a", "7", Terms{From: "2026-11", Currency: "LKR"}); field(err) != "from" {
		t.Errorf("changed a month that is over: %v", err)
	}
	ok(g.Save(ctx, "a", "7", Terms{From: "2027-01", Each: 1, Currency: "LKR"}))
	ok(g.Save(ctx, "a", "7", Terms{From: "2027-01", Currency: "LKR"}))
	if x, err := g.Terms(ctx, "a", "2026-12"); err != nil || x["7"].Goal != 2 {
		t.Errorf("%v %v", x, err)
	}
	if x, err := g.Terms(ctx, "a", "2027-01"); err != nil || len(x) != 0 {
		t.Errorf("%v %v", x, err)
	}
	mine, err := g.Of(ctx, "a", "7", "")
	ok(err)
	if len(mine) != 2 || mine[0].Month != "2026-12" || !mine[0].Reached() || mine[0].Total() != 12_000_00 || len(mine[1].Sales) != 1 {
		t.Errorf("%+v", mine)
	}
	if x, err := g.Of(ctx, "b", "7", ""); err != nil || len(x) != 0 {
		t.Errorf("another owner: %v %v", x, err)
	}
}

// Someone paid by the day isn't paid their commission while their days are
// missing.
func TestCommissionNeedsDays(t *testing.T) {
	ctx := context.Background()
	pr, err := payroll.New(payroll.Options{Store: &payroll.MemoryStore{}, Earned: func(context.Context, string) ([]payroll.Earning, error) {
		return []payroll.Earning{{Key: "x", UserID: "7", Month: "2026-11", Name: "Commission", Kind: payroll.Allowance, Amount: 100, Currency: "LKR"}}, nil
	}, Now: func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	x, err := pr.SavePerson(ctx, "a", payroll.Person{Name: "Kamal", UserID: "7", Currency: "LKR", Pay: 3000, Per: payroll.PerDay})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pr.MakePayslips(ctx, "a", "2026-11"); err != nil {
		t.Fatal(err)
	}
	if _, err := pr.Pay(ctx, "a", "2026-11-"+x.ID, payroll.Payment{}); err == nil {
		t.Error("paid without days")
	}
}
