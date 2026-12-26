package paneltheme

import (
	"slices"
	"time"
)

// Season is a decoration worn on top of a panel's theme for some days, such
// as snow and lights at Christmas. It changes no colour, font or shape of
// the theme: clients draw it behind the page and around its edges.
type Season struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Effect is what drifts behind the page, one of Effects.
	Effect string `json:"effect"`
	// Trim is what hangs below the top bar, one of Trims.
	Trim string `json:"trim"`
	// Colors are the decoration's colours, "#RRGGBB".
	Colors []string `json:"colors"`

	from, until day
}

// day is a day of every year; zero for a season on another date each year.
type day struct {
	month time.Month
	day   int
}

// What a client has to be able to draw. A client that doesn't know one
// draws nothing for it.
var (
	Effects = []string{"snow", "confetti", "lanterns", "stars", "sparks", "hearts"}
	Trims   = []string{"lights", "bunting", "lanterns", "stars", "lamps", "hearts"}
)

// Seasons are the seasonal looks, in the order of the year. A key never
// changes: apps store it.
func Seasons() []Season {
	out := slices.Clone(seasons)
	for i := range out {
		out[i].Colors = slices.Clone(out[i].Colors)
	}
	return out
}

// FindSeason returns the season with a key.
func FindSeason(key string) (Season, bool) {
	for _, s := range Seasons() {
		if s.Key == key {
			return s, true
		}
	}
	return Season{}, false
}

// Usual returns the first and last day of the season that is on, or comes
// next, on a day. ok is false for one that follows the moon: its days have
// to be asked for.
func (s Season) Usual(on time.Time) (from, until time.Time, ok bool) {
	if s.from.month == 0 {
		return from, until, false
	}
	y, m, d := on.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, on.Location())
	// one that runs over New Year may have started last year
	for year := y - 1; ; year++ {
		from = time.Date(year, s.from.month, s.from.day, 0, 0, 0, 0, on.Location())
		until = time.Date(year, s.until.month, s.until.day, 0, 0, 0, 0, on.Location())
		if until.Before(from) {
			until = until.AddDate(1, 0, 0)
		}
		if !until.Before(today) {
			return from, until, true
		}
	}
}

var seasons = []Season{
	{"new_year", "New Year", "Confetti and golden lights", "confetti", "lights",
		[]string{"#F5B301", "#E11D48", "#2563EB", "#10B981", "#A855F7"}, day{12, 29}, day{1, 5}},
	{"valentines", "Valentine's Day", "Hearts in pink and red", "hearts", "hearts",
		[]string{"#E11D48", "#F472B6", "#FB7185"}, day{2, 8}, day{2, 14}},
	{"ramadan_eid", "Ramadan and Eid", "Twinkling stars with a crescent moon", "stars", "stars",
		[]string{"#D4A017", "#0F766E", "#F2D27A"}, day{}, day{}},
	{"sinhala_tamil_new_year", "Sinhala and Tamil New Year", "Flags and petals in sun colours", "confetti", "bunting",
		[]string{"#DC2626", "#F59E0B", "#FACC15", "#16A34A"}, day{4, 8}, day{4, 16}},
	{"vesak", "Vesak", "Glowing paper lanterns", "lanterns", "lanterns",
		[]string{"#F59E0B", "#EF4444", "#3B82F6", "#FDE68A", "#F97316"}, day{}, day{}},
	{"deepavali", "Deepavali", "Oil lamps and warm sparks", "sparks", "lamps",
		[]string{"#F59E0B", "#F97316", "#DB2777", "#FCD34D"}, day{}, day{}},
	{"christmas", "Christmas", "Falling snow and a string of lights", "snow", "lights",
		[]string{"#DC2626", "#16A34A", "#F5B301", "#2563EB"}, day{12, 1}, day{12, 28}},
}
