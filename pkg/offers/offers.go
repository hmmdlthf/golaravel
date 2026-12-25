// Package offers works out shop offers: a percentage or an amount off, a
// special price, "3 for 10.00" and "buy 2, get 1 free", for everyone or for
// members only, always on or on a schedule.
//
// It is only the rules. Offers are plain values an app loads from wherever
// it keeps them; the package says which are on, when they start and end, who
// may have them, and what a line of a bill costs with the best one:
//
//	best, ok := offers.Best(list, offers.Buyer{Member: true}, line, now)
//	// best.Offer.Name, best.Discount
//
// Offers never add up: a line gets the one that saves the buyer the most.
// No offer takes a line below its floor, the lowest price the shop allows.
package offers

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Kind is how an offer lowers the price.
type Kind string

const (
	Percent Kind = "percent" // Value percent off each
	Amount  Kind = "amount"  // Value off each
	Price   Kind = "price"   // each costs Value
	Bundle  Kind = "bundle"  // every Buy of them together cost Value
	BuyGet  Kind = "buy_get" // for every Buy paid, Free more cost nothing
)

// Kinds are all kinds, in the order to list them.
var Kinds = []Kind{Percent, Amount, Price, Bundle, BuyGet}

// PerItem reports whether the offer gives a single item a lower price.
// Bundle and BuyGet only help a buyer who takes enough of them.
func (k Kind) PerItem() bool { return k == Percent || k == Amount || k == Price }

// Offer is one offer on one product.
type Offer struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Kind     Kind     `json:"kind"`
	Value    float64  `json:"value,omitempty"`
	Buy      int      `json:"buy,omitempty"`  // Bundle and BuyGet
	Free     int      `json:"free,omitempty"` // BuyGet
	Audience Audience `json:"audience"`
	Schedule Schedule `json:"-"`
}

// Audience is who may have an offer. The zero value is everyone.
type Audience struct {
	Members bool    `json:"members,omitempty"` // members only
	Levels  []int64 `json:"levels,omitempty"`  // only members of these levels
}

// Buyer is who is buying. The zero value is someone without a membership.
type Buyer struct {
	Member bool
	Level  int64
}

// Allows reports whether the buyer may have the offer.
func (a Audience) Allows(b Buyer) bool {
	if len(a.Levels) > 0 {
		return b.Member && slices.Contains(a.Levels, b.Level)
	}
	return b.Member || !a.Members
}

// Everyone reports whether the offer needs no membership.
func (a Audience) Everyone() bool { return !a.Members && len(a.Levels) == 0 }

// Line is what is being bought: Qty of one product at UnitPrice each.
type Line struct {
	UnitPrice float64
	Qty       float64
	Floor     float64 // the lowest price for one; 0: none
}

// Discount is what the offer takes off the line, in two decimals. It does
// not look at the schedule or the audience; Best does.
func (o Offer) Discount(l Line) float64 {
	if l.Qty <= 0 || l.UnitPrice <= 0 {
		return 0
	}
	var off float64
	switch o.Kind {
	case Percent:
		off = l.Qty * l.UnitPrice * o.Value / 100
	case Amount:
		off = l.Qty * o.Value
	case Price:
		off = l.Qty * (l.UnitPrice - o.Value)
	case Bundle:
		if o.Buy > 0 {
			sets := math.Floor(l.Qty/float64(o.Buy) + 1e-9)
			off = sets * (float64(o.Buy)*l.UnitPrice - o.Value)
		}
	case BuyGet:
		if o.Buy > 0 && o.Free > 0 {
			sets := math.Floor(l.Qty/float64(o.Buy+o.Free) + 1e-9)
			off = sets * float64(o.Free) * l.UnitPrice
		}
	}
	room := round(l.Qty*l.UnitPrice) - round(l.Qty*max(l.Floor, 0))
	return max(round(min(round(off), room)), 0)
}

// Each is what one item costs with the offer, and whether that is less than
// its price. Bundle and BuyGet leave the price of one item as it is.
func (o Offer) Each(unitPrice, floor float64) (float64, bool) {
	if !o.Kind.PerItem() {
		return unitPrice, false
	}
	off := o.Discount(Line{UnitPrice: unitPrice, Qty: 1, Floor: floor})
	return round(unitPrice - off), off > 0
}

// Applied is an offer with what it takes off a line.
type Applied struct {
	Offer    Offer
	Discount float64
}

// Best is the offer that saves the buyer the most on the line at that time,
// and false when none saves anything. Of equal offers the first wins. at
// must be in the shop's own time zone.
func Best(list []Offer, b Buyer, l Line, at time.Time) (Applied, bool) {
	var best Applied
	for _, o := range list {
		if !o.Audience.Allows(b) || !o.Schedule.On(at) {
			continue
		}
		if d := o.Discount(l); d > best.Discount {
			best = Applied{Offer: o, Discount: d}
		}
	}
	return best, best.Discount > 0
}

// Check returns what is wrong with the offer as one sentence, or nil.
func (o Offer) Check() error {
	bad := func(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }
	switch {
	case !slices.Contains(Kinds, o.Kind):
		return fmt.Errorf("choose what kind of offer it is")
	case bad(o.Value) || o.Value < 0:
		return fmt.Errorf("the amount can't be below zero")
	case o.Kind == Percent && (o.Value == 0 || o.Value > 100):
		return fmt.Errorf("enter a percentage from 1 to 100")
	case (o.Kind == Amount || o.Kind == Price || o.Kind == Bundle) && o.Value == 0:
		return fmt.Errorf("enter an amount above zero")
	case o.Kind == Bundle && o.Buy < 2:
		return fmt.Errorf("enter how many items the price is for, 2 or more")
	case o.Kind == BuyGet && (o.Buy < 1 || o.Free < 1):
		return fmt.Errorf("enter how many to buy and how many are free")
	}
	return o.Schedule.Check()
}

func round(v float64) float64 {
	if v < 0 {
		return -round(-v)
	}
	return math.Floor(v*100+0.5+1e-7) / 100
}
