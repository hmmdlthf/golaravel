package offers_test

import (
	"fmt"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/offers"
)

func ExampleBest() {
	list := []offers.Offer{
		{Name: "Winter savers", Kind: offers.Price, Value: 14.99,
			Schedule: offers.Schedule{Ends: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}},
		{Name: "Members", Kind: offers.Percent, Value: 50, Audience: offers.Audience{Members: true}},
	}
	line := offers.Line{UnitPrice: 23.95, Qty: 1}
	day := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	for _, buyer := range []offers.Buyer{{}, {Member: true}} {
		best, _ := offers.Best(list, buyer, line, day)
		fmt.Printf("%s: %.2f off\n", best.Offer.Name, best.Discount)
	}
	// Output:
	// Winter savers: 8.96 off
	// Members: 11.98 off
}
