package paneltheme

import (
	"slices"
	"testing"
	"time"
)

func TestSeasons(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Seasons() {
		if s.Name == "" || s.Description == "" || seen[s.Key] || len(s.Colors) == 0 {
			t.Errorf("%+v", s)
		}
		seen[s.Key] = true
		if !slices.Contains(Effects, s.Effect) || !slices.Contains(Trims, s.Trim) {
			t.Errorf("%s: no client draws %q with %q", s.Key, s.Effect, s.Trim)
		}
		for _, c := range s.Colors {
			if rgb, ok := parse(c); !ok || rgb.String() != c {
				t.Errorf("%s: colour %q", s.Key, c)
			}
		}
	}
	Seasons()[0].Colors[0] = "changed"
	if Seasons()[0].Colors[0] == "changed" {
		t.Error("a caller can change the seasons")
	}
	if _, ok := FindSeason("monsoon"); ok {
		t.Error("found a season that is none")
	}
}

func TestSeasonUsual(t *testing.T) {
	colombo := time.FixedZone("Colombo", 5*3600+1800)
	for _, c := range []struct{ key, on, from, until string }{
		{"christmas", "2026-07-01", "2026-12-01", "2026-12-28"},
		{"christmas", "2026-12-28", "2026-12-01", "2026-12-28"},
		{"christmas", "2026-12-29", "2027-12-01", "2027-12-28"},
		{"new_year", "2027-01-05", "2026-12-29", "2027-01-05"}, // over the turn of the year
		{"new_year", "2027-01-06", "2027-12-29", "2028-01-05"},
		{"new_year", "2026-12-30", "2026-12-29", "2027-01-05"},
		{"vesak", "2026-05-01", "", ""},
	} {
		s, ok := FindSeason(c.key)
		if !ok {
			t.Fatal(c.key)
		}
		on, _ := time.ParseInLocation(time.DateOnly, c.on, colombo)
		from, until, ok := s.Usual(on.Add(23 * time.Hour))
		if !ok {
			if c.from != "" {
				t.Errorf("%s has no usual days", c.key)
			}
			continue
		}
		if from.Format(time.DateOnly) != c.from || until.Format(time.DateOnly) != c.until {
			t.Errorf("%s on %s: %s to %s", c.key, c.on, from, until)
		}
	}
}
