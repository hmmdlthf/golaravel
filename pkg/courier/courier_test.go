package courier_test

import (
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/courier"
	"github.com/hmmdlthf/golaravel/pkg/courier/koombiyo"
)

func TestGuess(t *testing.T) {
	places := koombiyo.New(koombiyo.Options{}).Places()
	for address, want := range map[string]string{
		"45, Temple Road, Kohuwala, Nugegoda": "Nugegoda",
		"12 Kandy Road, Kegalle":              "Kegalle",
		"No 3, Dehiwala, Galle Road":          "Dehiwala",
		"7 Main St":                           "",
		"":                                    "",
	} {
		got, ok := courier.Guess(places, address)
		if ok != (want != "") || got.Name != want {
			t.Errorf("%q: %+v %v, want %q", address, got, ok, want)
		}
	}
	two := []courier.Place{{ID: "1", Name: "Pallewela", District: "Gampaha"}, {ID: "2", Name: "Pallewela", District: "Kandy"}}
	if _, ok := courier.Guess(two, "1 Lake Rd, Pallewela"); ok {
		t.Error("guessed between two districts")
	}
	if got, ok := courier.Guess(two, "1 Lake Rd, Pallewela, Kandy"); !ok || got.ID != "2" {
		t.Errorf("the district should decide: %+v", got)
	}
}

func TestFind(t *testing.T) {
	places := koombiyo.New(koombiyo.Options{}).Places()
	if got := courier.Find(places, "nugeg", 5); len(got) == 0 || got[0].Name != "Nugegoda" {
		t.Errorf("%+v", got)
	}
	if got := courier.Find(places, "", 5); len(got) != 5 {
		t.Errorf("no query: %d", len(got))
	}
}
