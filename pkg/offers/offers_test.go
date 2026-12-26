package offers

import (
	"testing"
	"time"
)

var riyadh = time.FixedZone("Riyadh", 3*3600)

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, riyadh)
}

func TestDiscount(t *testing.T) {
	for _, c := range []struct {
		name string
		o    Offer
		l    Line
		want float64
	}{
		{"percent", Offer{Kind: Percent, Value: 10}, Line{UnitPrice: 23.95, Qty: 2}, 4.79},
		{"amount", Offer{Kind: Amount, Value: 1.5}, Line{UnitPrice: 10, Qty: 3}, 4.5},
		{"special price", Offer{Kind: Price, Value: 14.99}, Line{UnitPrice: 23.95, Qty: 1}, 8.96},
		{"special price by weight", Offer{Kind: Price, Value: 8}, Line{UnitPrice: 10, Qty: 0.255}, 0.51},
		{"special price above the price", Offer{Kind: Price, Value: 30}, Line{UnitPrice: 23.95, Qty: 1}, 0},
		{"3 for 10, bought 2", Offer{Kind: Bundle, Buy: 3, Value: 10}, Line{UnitPrice: 4, Qty: 2}, 0},
		{"3 for 10, bought 7", Offer{Kind: Bundle, Buy: 3, Value: 10}, Line{UnitPrice: 4, Qty: 7}, 4},
		{"buy 2 get 1, bought 2", Offer{Kind: BuyGet, Buy: 2, Free: 1}, Line{UnitPrice: 5, Qty: 2}, 0},
		{"buy 2 get 1, bought 6", Offer{Kind: BuyGet, Buy: 2, Free: 1}, Line{UnitPrice: 5, Qty: 6}, 10},
		{"stops at the floor", Offer{Kind: Percent, Value: 50}, Line{UnitPrice: 10, Qty: 2, Floor: 8}, 4},
		{"floor above the price", Offer{Kind: Percent, Value: 50}, Line{UnitPrice: 10, Qty: 1, Floor: 12}, 0},
		{"amount above the price", Offer{Kind: Amount, Value: 50}, Line{UnitPrice: 10, Qty: 1}, 10},
		{"half a cent rounds up", Offer{Kind: Percent, Value: 50}, Line{UnitPrice: 2.01, Qty: 1}, 1.01},
	} {
		if got := c.o.Discount(c.l); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if each, ok := (Offer{Kind: Price, Value: 14.99}).Each(23.95, 0); !ok || each != 14.99 {
		t.Errorf("each: %v %v", each, ok)
	}
	if each, ok := (Offer{Kind: Bundle, Buy: 3, Value: 10}).Each(4, 0); ok || each != 4 {
		t.Errorf("a bundle changed the price of one: %v %v", each, ok)
	}
}

func TestBest(t *testing.T) {
	list := []Offer{
		{ID: 1, Kind: Percent, Value: 10},
		{ID: 2, Kind: Percent, Value: 20, Audience: Audience{Members: true}},
		{ID: 3, Kind: Percent, Value: 30, Audience: Audience{Levels: []int64{7}}},
		{ID: 4, Kind: Percent, Value: 40, Schedule: Schedule{Ends: at(25, 0, 0)}},
	}
	for _, c := range []struct {
		buyer Buyer
		at    time.Time
		want  int64
	}{
		{Buyer{}, at(25, 10, 0), 1},
		{Buyer{Level: 7}, at(25, 10, 0), 1}, // a level without a valid membership
		{Buyer{Member: true}, at(25, 10, 0), 2},
		{Buyer{Member: true, Level: 7}, at(25, 10, 0), 3},
		{Buyer{}, at(24, 23, 59), 4},
	} {
		got, ok := Best(list, c.buyer, Line{UnitPrice: 10, Qty: 1}, c.at)
		if !ok || got.Offer.ID != c.want {
			t.Errorf("%+v at %v: got offer %d, want %d", c.buyer, c.at, got.Offer.ID, c.want)
		}
	}
	if _, ok := Best(nil, Buyer{}, Line{UnitPrice: 10, Qty: 1}, at(1, 0, 0)); ok {
		t.Error("found an offer in an empty list")
	}
}

func TestWindow(t *testing.T) {
	weekend := []time.Weekday{time.Friday, time.Saturday}
	for _, c := range []struct {
		name       string
		s          Schedule
		at         time.Time
		start, end time.Time
		on, over   bool
	}{
		{"always", Schedule{}, at(25, 10, 0), time.Time{}, time.Time{}, true, false},
		{"every day named is always", Schedule{Days: []time.Weekday{0, 1, 2, 3, 4, 5, 6}}, at(25, 10, 0), time.Time{}, time.Time{}, true, false},
		{"not yet", Schedule{Starts: at(26, 0, 0)}, at(25, 10, 0), at(26, 0, 0), time.Time{}, false, false},
		{"last minute", Schedule{Ends: at(26, 0, 0)}, at(25, 23, 59), time.Time{}, at(26, 0, 0), true, false},
		{"over", Schedule{Ends: at(26, 0, 0)}, at(26, 0, 0), time.Time{}, time.Time{}, false, true},
		// 25 December 2026 is a Friday
		{"two days in a row are one window", Schedule{Days: weekend}, at(25, 10, 0), at(25, 0, 0), at(27, 0, 0), true, false},
		{"next weekend", Schedule{Days: weekend}, at(21, 10, 0), at(25, 0, 0), at(27, 0, 0), false, false},
		{"no weekend left", Schedule{Days: weekend, Ends: at(24, 0, 0)}, at(21, 10, 0), time.Time{}, time.Time{}, false, true},
		{"happy hour", Schedule{From: 16 * 60, Until: 18 * 60}, at(25, 17, 0), at(25, 16, 0), at(25, 18, 0), true, false},
		{"tomorrow's happy hour", Schedule{From: 16 * 60, Until: 18 * 60}, at(25, 18, 0), at(26, 16, 0), at(26, 18, 0), false, false},
		{"past midnight", Schedule{From: 22 * 60, Until: 2 * 60, Days: []time.Weekday{time.Friday}}, at(26, 1, 0), at(25, 22, 0), at(26, 2, 0), true, false},
		{"cut by the end", Schedule{From: 16 * 60, Until: 18 * 60, Ends: at(25, 17, 0)}, at(25, 16, 30), at(25, 16, 0), at(25, 17, 0), true, false},
		{"cut by the start", Schedule{Days: weekend, Starts: at(26, 9, 0)}, at(20, 0, 0), at(26, 9, 0), at(27, 0, 0), false, false},
	} {
		w, ok := c.s.Window(c.at)
		if !w.Start.Equal(c.start) || !w.End.Equal(c.end) || ok == c.over {
			t.Errorf("%s: got %v to %v (%v)", c.name, w.Start, w.End, ok)
		}
		if c.s.On(c.at) != c.on || c.s.Over(c.at) != c.over {
			t.Errorf("%s: on %v, over %v", c.name, c.s.On(c.at), c.s.Over(c.at))
		}
	}
}

func TestCheck(t *testing.T) {
	for _, o := range []Offer{
		{Kind: Percent, Value: 10}, {Kind: Price, Value: 14.99}, {Kind: Bundle, Buy: 3, Value: 10}, {Kind: BuyGet, Buy: 1, Free: 1},
	} {
		if err := o.Check(); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	for _, o := range []Offer{
		{}, {Kind: Percent}, {Kind: Percent, Value: 101}, {Kind: Amount, Value: -1}, {Kind: Price}, {Kind: Bundle, Buy: 1, Value: 5},
		{Kind: BuyGet, Buy: 1}, {Kind: Percent, Value: 5, Schedule: Schedule{Starts: at(2, 0, 0), Ends: at(1, 0, 0)}},
		{Kind: Percent, Value: 5, Schedule: Schedule{From: -1}},
	} {
		if o.Check() == nil {
			t.Errorf("%+v passed", o)
		}
	}
}
