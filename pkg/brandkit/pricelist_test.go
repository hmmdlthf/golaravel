package brandkit

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
)

func priceList(plans, features int) PriceList {
	l := PriceList{Title: "Prices", Intro: "Everything your shop needs, in one place.", Terms: "Tax is added.\nPrices of 26 December 2026.",
		QR: "https://example.com/?ref=NIMAL", QRText: "Scan to start"}
	for i := range plans {
		p := PricePlan{Name: fmt.Sprintf("Plan %d", i+1), Price: "Rs. 4,900", Period: "a month", Text: "For a shop with one till.", Featured: i == 1}
		for j := range features {
			p.Features = append(p.Features, fmt.Sprintf("Something useful for the shop, number %d", j+1))
		}
		l.Plans = append(l.Plans, p)
	}
	return l
}

func TestPriceList(t *testing.T) {
	b := Business{Name: "Clay & Co", Phone: "077 123 4567", Email: "hello@clay.example", Website: "clay.example", Address: "12 Galle Road, Colombo", Color: "#B45309"}
	for _, plans := range []int{1, 3, 4, MaxPlans} {
		for _, features := range []int{0, 6, 25} {
			page, err := priceList(plans, features).Draw(b)
			if err != nil {
				t.Fatalf("%d plans, %d features: %v", plans, features, err)
			}
			pdf, err := page.PDF(artwork.PDFOptions{})
			if err != nil || len(pdf) < 1000 {
				t.Fatalf("%d plans, %d features: pdf of %d bytes, %v", plans, features, len(pdf), err)
			}
			if dir := os.Getenv("PRICELIST_OUT"); dir != "" {
				if err := os.WriteFile(fmt.Sprintf("%s/prices-%d-%d.pdf", dir, plans, features), pdf, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if got := PriceListName(b); got != "clay-co-prices.pdf" {
		t.Errorf("file name %q", got)
	}
}

func TestPriceListRefuses(t *testing.T) {
	for name, change := range map[string]func(l *PriceList){
		"plans": func(l *PriceList) { l.Plans = nil },
		"title": func(l *PriceList) { l.Title = strings.Repeat("a", 61) },
		"color": func(l *PriceList) { l.Color = "red" },
	} {
		l := priceList(2, 2)
		change(&l)
		_, err := l.Draw(Business{Name: "Clay"})
		var f *FieldError
		if !errors.As(err, &f) || f.Field != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	l := priceList(1, 1)
	l.Plans[0].Price = ""
	if _, err := l.Draw(Business{Name: "Clay"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a plan without a price: %v", err)
	}
	if _, err := priceList(MaxPlans+1, 1).Draw(Business{Name: "Clay"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("too many plans: %v", err)
	}
}
