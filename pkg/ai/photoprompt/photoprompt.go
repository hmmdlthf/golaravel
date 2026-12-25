// Package photoprompt fills in a ready-made prompt for a picture of a
// product, to paste into an image AI such as Gemini or ChatGPT. Nothing is
// sent anywhere and no AI is used: the same input gives the same prompt.
//
// A Style is how the pictures of a shop look, written once by a designer,
// for example as part of a storefront theme. Its texts may hold colours of
// the shop in braces ("a wall in {background}"), so the pictures match the
// page they are shown on.
//
//	prompt := photoprompt.Build(style, photoprompt.Subject{Name: "Clay pot", Description: "..."},
//		photoprompt.Look{Colors: map[string]string{"background": "#fffaf2"}, Width: 1600, Height: 1600})
package photoprompt

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Style describes one look of product pictures. Key and Scene are required.
type Style struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Summary tells the shop owner what the pictures look like. It is not
	// part of the prompt.
	Summary string `json:"summary,omitempty"`
	// Image is the address of an example picture in this style, to choose by.
	// It is not part of the prompt.
	Image string `json:"image,omitempty"`

	Scene      string `json:"scene"`
	Background string `json:"background,omitempty"`
	Light      string `json:"light,omitempty"`
	Camera     string `json:"camera,omitempty"`
	Props      string `json:"props,omitempty"` // empty: none
	Mood       string `json:"mood,omitempty"`
}

// Subject is what the picture shows.
type Subject struct {
	Name        string
	Category    string
	Description string
	// Details are further facts, such as "Colour: red". Empty ones are left
	// out.
	Details []string
}

// Look is what the pictures of one shop have in common.
type Look struct {
	// Colors replace {name} in the style's texts.
	Colors map[string]string
	// Width and Height are the picture's size in pixels (0: 1600 × 1600).
	Width, Height int
}

const (
	defaultSide    = 1600
	maxDescription = 1500
	maxLine        = 200
)

var placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// Check reports what is wrong with a style: a missing key or scene, or a
// colour that is not one of colors.
func (s Style) Check(colors ...string) error {
	if s.Key == "" || s.Name == "" || strings.TrimSpace(s.Scene) == "" {
		return errors.New("photoprompt: a style needs a key, a name and a scene")
	}
	known := map[string]bool{}
	for _, c := range colors {
		known[c] = true
	}
	for _, text := range []string{s.Scene, s.Background, s.Light, s.Camera, s.Props, s.Mood} {
		for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
			if !known[m[1]] {
				return fmt.Errorf("photoprompt: style %s uses the unknown colour {%s}", s.Key, m[1])
			}
		}
	}
	return nil
}

// Build returns the prompt for a picture of sub in style.
func Build(style Style, sub Subject, look Look) string {
	w, h := look.Width, look.Height
	if w <= 0 || h <= 0 {
		w, h = defaultSide, defaultSide
	}
	fill := func(s string) string {
		return strings.TrimSpace(placeholder.ReplaceAllStringFunc(s, func(m string) string {
			if c := look.Colors[m[1:len(m)-1]]; c != "" {
				return c
			}
			return "a neutral colour"
		}))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Create one realistic product photo for an online shop.\n\nPRODUCT\nName: %s\n", clip(sub.Name, maxLine))
	put := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, value)
		}
	}
	put("Category", clip(sub.Category, maxLine))
	for _, d := range sub.Details {
		if d = clip(d, maxLine); d != "" {
			b.WriteString(d + "\n")
		}
	}
	put("Description", clip(sub.Description, maxDescription))

	b.WriteString("\nLOOK\n")
	put("Scene", fill(style.Scene))
	put("Background", fill(style.Background))
	put("Light", fill(style.Light))
	put("Camera", fill(style.Camera))
	props := fill(style.Props)
	if props == "" {
		props = "none"
	}
	put("Props", props)
	put("Mood", fill(style.Mood))

	fmt.Fprintf(&b, "\nSIZE\n%s, %d × %d pixels. Show the whole product in the middle, with free space on every side, so nothing is lost when the edges are cropped or rounded.\n", shape(w, h), w, h)

	b.WriteString(`
RULES
- If I attached a photo of the real product, keep its shape, colours, label and packaging exactly as they are and change only the surroundings.
- Show only what the description says. Do not add ingredients, toppings, parts, accessories or packaging it does not mention, and nothing that suggests them.
- Props stay in the background and must not look like part of the product.
- No added text, logo, price, watermark, border or collage.
- Natural proportions, true colours and sharp focus on the product.`)
	return b.String()
}

func shape(w, h int) string {
	a, b := w, h
	for b != 0 {
		a, b = b, a%b
	}
	ratio := fmt.Sprintf("%d:%d", w/a, h/a)
	switch {
	case w == h:
		return "Square (1:1)"
	case w > h:
		return "Landscape (" + ratio + ")"
	}
	return "Portrait (" + ratio + ")"
}

// clip puts s on one line of at most n characters, cut at a word.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	s = string(r[:n])
	if i := strings.LastIndex(s, " "); i > len(s)/2 {
		s = s[:i]
	}
	return s + "…"
}
