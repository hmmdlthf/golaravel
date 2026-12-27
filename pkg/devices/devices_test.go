package devices

import (
	"context"
	"errors"
	"testing"
	"time"
)

func setup(t *testing.T) (*Devices, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC) // the 29th in Colombo
	d, err := New(Options{Store: &MemoryStore{}, Location: time.FixedZone("Asia/Colombo", 5*3600+1800), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return d, &now
}

func field(t *testing.T, err error, want string) {
	t.Helper()
	var f *FieldError
	if !errors.As(err, &f) || f.Field != want {
		t.Errorf("got %v, want a mistake on %q", err, want)
	}
}

func TestADevicesLife(t *testing.T) {
	ctx := context.Background()
	d, now := setup(t)
	printer := Device{Kind: "Receipt printer", Model: " Epson TM-T82 ", Supplier: "Printer House", Covered: "2028-01-01"}
	list, err := d.Add(ctx, "a", printer, []string{"X1", " ", "X2"}, 0)
	if err != nil || len(list) != 2 || list[0].Model != "Epson TM-T82" || list[1].Serial != "X2" || list[0].Status != Stock {
		t.Fatal(list, err)
	}
	_, err = d.Add(ctx, "a", printer, []string{"X3", "x2"}, 0)
	field(t, err, "serials")
	if all, _ := d.List(ctx, "a"); len(all) != 2 {
		t.Errorf("half of a wrong list was added: %d", len(all))
	}
	_, err = d.Add(ctx, "a", printer, []string{"X4"}, 3)
	field(t, err, "serials")
	_, err = d.Add(ctx, "a", Device{Kind: "Till"}, nil, 1)
	field(t, err, "model")
	if more, err := d.Add(ctx, "a", Device{Kind: "Scanner", Model: "Honeywell"}, nil, 3); err != nil || len(more) != 3 {
		t.Fatal(more, err)
	}

	id := list[0].ID
	x, err := d.Give(ctx, "a", id, Gift{To: Holder{"7", "Kade Mart"}, Months: 12, By: "Kamal", UserID: "1"})
	if err != nil || x.Status != Out || x.Since != "2026-12-29" || x.Warranty != "2027-12-28" || x.GivenBy != "1" {
		t.Fatalf("%+v %v", x, err)
	}
	_, err = d.Give(ctx, "a", id, Gift{To: Holder{Name: "Other"}})
	field(t, err, "status")
	_, err = d.Give(ctx, "a", list[1].ID, Gift{To: Holder{Name: "Other"}, Day: "2026-12-30"})
	field(t, err, "day")
	_, err = d.Give(ctx, "a", list[1].ID, Gift{})
	field(t, err, "holder")
	field(t, d.Delete(ctx, "a", id), "holder")

	// repaired for its customer, who keeps the warranty
	if x, err = d.Repair(ctx, "a", id, "Kamal", "", "Paper jams"); err != nil || x.Status != Repair || x.Holder == nil {
		t.Fatalf("%+v %v", x, err)
	}
	_, err = d.TakeBack(ctx, "a", id, "Kamal", "", "")
	field(t, err, "status")
	if x, err = d.Repaired(ctx, "a", id, "Kamal", "", ""); err != nil || x.Status != Out || x.Warranty != "2027-12-28" {
		t.Fatalf("%+v %v", x, err)
	}
	if d.Ending(x, 30) || d.WarrantyOver(x) {
		t.Error("the warranty ends too early")
	}
	*now = now.AddDate(1, 0, -10)
	if !d.Ending(x, 30) {
		t.Error("the warranty ends in 10 days and nobody says so")
	}
	*now = now.AddDate(0, 0, 11)
	if d.Ending(x, 30) || !d.WarrantyOver(x) {
		t.Error("the warranty is over")
	}

	// what it is can change, where it is can't
	x.Model, x.Status, x.Warranty = "Epson TM-T88", Stock, "2028-03-01"
	if x, err = d.Change(ctx, "a", *x); err != nil || x.Status != Out || x.Model != "Epson TM-T88" || x.Warranty != "2028-03-01" {
		t.Fatalf("%+v %v", x, err)
	}

	if x, err = d.TakeBack(ctx, "a", id, "Kamal", "", "Closed the shop"); err != nil || x.Status != Stock || x.Holder != nil || x.Warranty != "" {
		t.Fatalf("%+v %v", x, err)
	}
	if x, err = d.Give(ctx, "a", id, Gift{To: Holder{Name: "Typed Ltd"}, Lent: true, Months: 12}); err != nil || !x.Lent || x.Warranty != "" {
		t.Fatalf("%+v %v", x, err)
	}
	list, _ = d.List(ctx, "a")
	if c := Counts(list); len(c) != 3 || c[1].Model != "Epson TM-T88" || c[1].Out != 1 || c[1].Lent != 1 || c[2].Stock != 3 {
		t.Errorf("%+v", c)
	}
	_, err = d.Remove(ctx, "a", id, "Kamal", "", " ")
	field(t, err, "note")
	if x, err = d.Remove(ctx, "a", id, "Kamal", "", "Fell in water"); err != nil || x.Status != Gone {
		t.Fatalf("%+v %v", x, err)
	}
	if last := x.Log[len(x.Log)-1]; last.Text != "Gone, was at Typed Ltd: Fell in water" || last.By != "Kamal" || len(x.Log) != 6 {
		t.Errorf("%+v", x.Log)
	}
	if x, err = d.Restore(ctx, "a", id, "Kamal"); err != nil || x.Status != Stock {
		t.Fatalf("%+v %v", x, err)
	}

	// someone else's, and two at once
	if _, err := d.Device(ctx, "b", id); !errors.Is(err, ErrNotFound) {
		t.Error("another owner opens it:", err)
	}
	if _, err := d.List(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Error("nobody has devices:", err)
	}
	old := *x
	if _, err := d.Change(ctx, "a", *x); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Change(ctx, "a", old); !errors.Is(err, ErrConflict) {
		t.Error("a change was lost:", err)
	}
	if err := d.Delete(ctx, "a", id); err != nil {
		t.Error(err)
	}
}

func TestWarrantyMonths(t *testing.T) {
	for _, x := range []struct {
		day    string
		months int
		want   string
	}{{"2026-03-05", 12, "2027-03-04"}, {"2026-01-31", 1, "2026-02-28"}, {"2026-03-01", 6, "2026-08-31"}, {"2028-02-29", 12, "2029-02-28"}, {"2026-12-31", 6, "2027-06-30"}, {"2026-08-31", 1, "2026-09-30"}} {
		if got := after(x.day, x.months); got != x.want {
			t.Errorf("%s and %d months: %s, want %s", x.day, x.months, got, x.want)
		}
	}
}
