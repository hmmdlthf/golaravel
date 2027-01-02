package quotes

import (
	"context"
	"slices"
	"testing"
)

func TestReadyAndCopy(t *testing.T) {
	a := start(t)
	a.o.Prices = func(_ context.Context, _ string, lines []Line) ([]Line, error) {
		for i := range lines {
			lines[i].Price += 1
		}
		return lines, nil
	}
	signed := 0
	a.o.Sign = func(_ context.Context, _ string, _ *Quote) (string, error) { signed++; return "p1", nil }
	r := ok[*Ready](t)(a.SaveReady(ctx, "t1", Ready{Name: "Website", Title: "Your website", Sections: []Section{{Title: "Included", Body: "- Design"}, {}},
		Lines: []Line{{Name: "Website", Quantity: 1, Price: 1000}, {Name: "Support", Quantity: 1, Price: 100, Every: 1}, {Name: "Logo", Quantity: 1, Price: 50, Optional: true}}}))
	if len(r.Sections) != 1 {
		t.Errorf("empty texts are left out: %v", r.Sections)
	}
	q := ok[*Quote](t)(a.Start(ctx, "t1", From{Ready: r.ID, Customer: kade}, kamal))
	if q.Number != "Q-0001" || q.Title != "Your website" || q.Total() != 1100 || q.TotalEvery(1) != 100 || !slices.Equal(q.Periods(), []int{0, 1}) {
		t.Fatalf("%+v: once %d, monthly %d", q, q.Total(), q.TotalEvery(1))
	}
	if q.Worth() != 1000+100+12*100+50 {
		t.Errorf("worth %d", q.Worth())
	}
	q = ok[*Quote](t)(a.Send(ctx, "t1", q.ID, kamal))
	if q.Placed != "p1" || signed != 1 {
		t.Errorf("not signed: %q", q.Placed)
	}
	_, err := a.AcceptAs(ctx, "t1", q.ID, Yes{Name: "K", Extras: []int{0}})
	field(t, err, "extras")
	yes := ok[*Quote](t)(a.AcceptAs(ctx, "t1", q.ID, Yes{Name: "K", Extras: []int{2}, Ink: []byte("png")}))
	if yes.Total() != 1155 || yes.Step != Accepted || string(yes.Ink) != "png" {
		t.Errorf("total %d, %+v", yes.Total(), yes)
	}
	c := ok[*Quote](t)(a.Start(ctx, "t1", From{Quote: q.ID, Customer: Customer{Name: "Other", Phone: "1"}, Today: true}, kamal))
	if c.Number != "Q-0002" || c.Step != Writing || c.Placed != "" || c.Lines[2].Picked || c.Lines[0].Price != 1001 || c.Customer.Name != "Other" || c.Ink != nil {
		t.Errorf("%+v", c)
	}
	// a change takes the signature off
	c = ok[*Quote](t)(a.Send(ctx, "t1", c.ID, kamal))
	if c = ok[*Quote](t)(a.Save(ctx, "t1", *c, kamal)); c.Placed != "" {
		t.Error("changed, and still signed")
	}
	k := ok[*Ready](t)(a.Keep(ctx, "t1", c.ID, "Website 2"))
	if all := ok[[]*Ready](t)(a.Readies(ctx, "t1")); len(all) != 2 || all[1].ID != k.ID {
		t.Errorf("%v", all)
	}
	if err := a.DeleteReady(ctx, "t2", k.ID); err == nil {
		t.Error("another owner deleted it")
	}
	if err := a.DeleteReady(ctx, "t1", k.ID); err != nil {
		t.Error(err)
	}
}
