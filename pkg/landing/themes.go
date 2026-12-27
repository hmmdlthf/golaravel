package landing

import (
	"embed"
	"slices"
)

// Theme is a ready-made look.
type Theme struct {
	// ID is kept with pages, so it never changes.
	ID, Name string
	// About says who it suits.
	About string
	// Parts is the order it shows the parts in, unless a page has its own.
	Parts []string

	css string
}

// The parts of a page under its top (Page.Parts).
const (
	PartPoints    = "points"
	PartAbout     = "about"
	PartPhotos    = "photos"
	PartForm      = "form"
	PartPrices    = "prices"
	PartQuestions = "questions"
)

// Parts are all of them, in the usual order.
func Parts() []string {
	return []string{PartPoints, PartAbout, PartPhotos, PartForm, PartPrices, PartQuestions}
}

//go:embed themes/*.css
var styles embed.FS

func style(name string) string {
	b, err := styles.ReadFile("themes/" + name + ".css")
	if err != nil {
		panic(err) // embedded
	}
	return string(b)
}

var themes = func() []Theme {
	list := []Theme{
		{ID: "clean", Name: "Clean", About: "Light and simple. Suits everyone."},
		{ID: "counter", Name: "Counter", About: "One big picture next to one strong colour."},
		{ID: "night", Name: "Night", About: "Dark, with the picture in the middle."},
		{ID: "letter", Name: "Letter", About: "Calm and personal, like a letter from you."},
		{ID: "poster", Name: "Poster", About: "Very large words, for ads and social media.", Parts: []string{PartForm, PartPoints, PartAbout, PartPhotos, PartPrices, PartQuestions}},
		{ID: "prices", Name: "Price list", About: "The prices at the top, for people who compare.", Parts: []string{PartPrices, PartForm, PartPoints, PartAbout, PartPhotos, PartQuestions}},
	}
	base := style("base")
	for i := range list {
		if list[i].css = base; list[i].ID != "clean" {
			list[i].css += style(list[i].ID)
		}
		if list[i].Parts == nil {
			list[i].Parts = Parts()
		}
	}
	return list
}()

// Themes are the looks to choose from. The first is the usual one.
func Themes() []Theme { return slices.Clone(themes) }

func themeOf(id string) Theme {
	if i := slices.IndexFunc(themes, func(t Theme) bool { return t.ID == id }); i >= 0 {
		return themes[i]
	}
	return themes[0]
}

// ThemeID is the theme the page is shown in.
func (v view) ThemeID() string { return themeOf(v.Theme).ID }

// Order are the parts to show. The form is always one of them.
func (v view) Order() []string {
	list := v.Parts
	if len(list) == 0 {
		return themeOf(v.Theme).Parts
	}
	var out []string
	for _, p := range append(slices.Clone(list), PartForm) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
