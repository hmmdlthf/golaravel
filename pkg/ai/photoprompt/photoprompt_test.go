package photoprompt

import (
	"strings"
	"testing"
)

var table = Style{Key: "table", Name: "Family table", Summary: "for the owner only", Image: "/table.webp",
	Scene: "The product on a wooden table.", Background: "A plain wall in {background}, with a touch of {accent}."}

func TestBuild(t *testing.T) {
	got := Build(table, Subject{Name: "Clay  pot", Description: "Holds two\n\nlitres.", Details: []string{"Colour: red", " "}},
		Look{Colors: map[string]string{"background": "#fffaf2", "accent": "#a8570f"}})
	for _, want := range []string{"Name: Clay pot\n", "Colour: red\nDescription: Holds two litres.\n", "a plain wall in #fffaf2, with a touch of #a8570f",
		"Props: none", "Square (1:1), 1600 × 1600 pixels", "Do not add ingredients"} {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			t.Errorf("misses %q:\n%s", want, got)
		}
	}
	for _, no := range []string{"Category:", "Light:", "for the owner only", "table.webp", "{"} {
		if strings.Contains(got, no) {
			t.Errorf("has %q:\n%s", no, got)
		}
	}
}

// Braces typed by the owner are not colours.
func TestBuildKeepsBracesOfTheProduct(t *testing.T) {
	got := Build(table, Subject{Name: "Mug {accent}"}, Look{Colors: map[string]string{"accent": "#fff"}})
	if !strings.Contains(got, "Name: Mug {accent}") || !strings.Contains(got, "a plain wall in a neutral colour") &&
		!strings.Contains(got, "A plain wall in a neutral colour") {
		t.Error(got)
	}
}

func TestShape(t *testing.T) {
	for want, s := range map[string][2]int{"Landscape (4:3)": {1600, 1200}, "Portrait (3:4)": {1200, 1600}, "Square (1:1)": {900, 900}} {
		if got := shape(s[0], s[1]); got != want {
			t.Errorf("%v = %s", s, got)
		}
	}
}

func TestLongDescriptionIsCutAtAWord(t *testing.T) {
	got := clip(strings.Repeat("අලුත් ", 500), 100)
	if len([]rune(got)) > 101 || !strings.HasSuffix(got, "අලුත්…") {
		t.Errorf("%q", got)
	}
}

func TestCheck(t *testing.T) {
	if err := table.Check("background", "accent"); err != nil {
		t.Error(err)
	}
	if table.Check("background") == nil {
		t.Error("an unknown colour passed")
	}
	if (Style{Key: "x", Name: "X"}).Check() == nil {
		t.Error("a style without a scene passed")
	}
}
