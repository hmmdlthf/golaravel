// Package paneltheme is the look of an admin panel or app as plain data:
// colours, fonts, corners, button shape and spacing, for light and dark
// mode. It holds ready-made themes, keeps any theme readable, draws a small
// picture of one, and has an AI make one from a description.
//
//	t, _ := paneltheme.Find("forest")
//	t.Theme.Radius = paneltheme.Int(4)
//	t.Theme = t.Theme.Readable()
//
// It knows nothing about who chose a theme or how it is drawn: gofilament's
// pkg/panelthemes stores the choices and its admin draws them.
package paneltheme

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalid is what every problem Clean finds is (errors.Is). As a
// *FieldError it also says which field, for a form.
var ErrInvalid = errors.New("the theme is not valid")

// FieldError is a value a theme can't have. Problem can be shown to the
// person who typed it.
type FieldError struct {
	Field   string // the field's JSON name, such as "sidebar_text"
	Problem string
}

func (e *FieldError) Error() string {
	return ErrInvalid.Error() + ": " + strings.ReplaceAll(e.Field, "_", " ") + ": " + e.Problem
}

// Is makes every FieldError an ErrInvalid.
func (e *FieldError) Is(target error) bool { return target == ErrInvalid }

const (
	// MaxRadius is the largest corner radius, in pixels.
	MaxRadius = 24

	readableText = 4.5 // WCAG AA for body text
	readableLine = 3.0 // WCAG AA for large text and icons
)

// Theme is a panel's look. Every field is optional; an empty one keeps the
// panel's own look. Colours are "#RRGGBB".
type Theme struct {
	// Primary colours buttons, links and the selected entry; Accent is used
	// for highlights.
	Primary string `json:"primary,omitempty"`
	Accent  string `json:"accent,omitempty"`
	// Neutral tints the greys: borders, muted text and hovers.
	Neutral string `json:"neutral,omitempty"`

	// The page, the cards on it, and the text, in light mode.
	Background string `json:"background,omitempty"`
	Surface    string `json:"surface,omitempty"`
	Text       string `json:"text,omitempty"`
	// The side menu and the top bar, in light mode. Empty: the surface.
	Sidebar     string `json:"sidebar,omitempty"`
	SidebarText string `json:"sidebar_text,omitempty"`
	Topbar      string `json:"topbar,omitempty"`
	TopbarText  string `json:"topbar_text,omitempty"`

	// The same in dark mode. The top bar has the surface's colour there.
	DarkBackground  string `json:"dark_background,omitempty"`
	DarkSurface     string `json:"dark_surface,omitempty"`
	DarkText        string `json:"dark_text,omitempty"`
	DarkSidebar     string `json:"dark_sidebar,omitempty"`
	DarkSidebarText string `json:"dark_sidebar_text,omitempty"`

	// Font and HeadingFont are names of Fonts.
	Font        string `json:"font,omitempty"`
	HeadingFont string `json:"heading_font,omitempty"`

	// Radius is the corner radius of cards and controls, in pixels.
	Radius *int `json:"radius,omitempty"`
	// ButtonShape is "rounded", "pill" or "square".
	ButtonShape string `json:"button_shape,omitempty"`
	// Density is "comfortable" or "compact".
	Density string `json:"density,omitempty"`
	// Mode fixes "light" or "dark"; empty lets each person choose.
	Mode string `json:"mode,omitempty"`
}

// The values of ButtonShape, Density and Mode.
var (
	ButtonShapes = []string{"rounded", "pill", "square"}
	Densities    = []string{"comfortable", "compact"}
	Modes        = []string{"light", "dark"}
)

// Int is a pointer to n, for Theme.Radius.
func Int(n int) *int { return &n }

// colours are the theme's colour fields, by their JSON name.
func (t *Theme) colours() []struct {
	name string
	v    *string
} {
	type c = struct {
		name string
		v    *string
	}
	return []c{
		{"primary", &t.Primary}, {"accent", &t.Accent}, {"neutral", &t.Neutral},
		{"background", &t.Background}, {"surface", &t.Surface}, {"text", &t.Text},
		{"sidebar", &t.Sidebar}, {"sidebar_text", &t.SidebarText},
		{"topbar", &t.Topbar}, {"topbar_text", &t.TopbarText},
		{"dark_background", &t.DarkBackground}, {"dark_surface", &t.DarkSurface}, {"dark_text", &t.DarkText},
		{"dark_sidebar", &t.DarkSidebar}, {"dark_sidebar_text", &t.DarkSidebarText},
	}
}

// Clean checks a theme somebody typed and returns it with its colours
// written as "#RRGGBB". A problem is a *FieldError. It changes nothing else;
// see Readable.
func (t Theme) Clean() (Theme, error) {
	for _, c := range t.colours() {
		if strings.TrimSpace(*c.v) == "" {
			*c.v = ""
			continue
		}
		rgb, ok := parse(*c.v)
		if !ok {
			return t, &FieldError{c.name, "Give a colour like #4F46E5"}
		}
		*c.v = rgb.String()
	}
	for _, f := range []struct {
		name string
		v    *string
	}{{"font", &t.Font}, {"heading_font", &t.HeadingFont}} {
		if *f.v == "" {
			continue
		}
		font, ok := FindFont(*f.v)
		if !ok {
			return t, &FieldError{f.name, fmt.Sprintf("There is no font %q", *f.v)}
		}
		*f.v = font.Name
	}
	if t.Radius != nil && (*t.Radius < 0 || *t.Radius > MaxRadius) {
		return t, &FieldError{"radius", fmt.Sprintf("Corners go from 0 to %d pixels", MaxRadius)}
	}
	for _, e := range []struct {
		name string
		v    *string
		of   []string
	}{{"button_shape", &t.ButtonShape, ButtonShapes}, {"density", &t.Density, Densities}, {"mode", &t.Mode, Modes}} {
		*e.v = strings.ToLower(strings.TrimSpace(*e.v))
		if *e.v != "" && !slices.Contains(e.of, *e.v) {
			return t, &FieldError{e.name, "Use one of " + strings.Join(e.of, ", ")}
		}
	}
	return t, nil
}

// Readable returns the theme with colours that would be hard to read moved
// just far enough: text on its background, the side menu's and top bar's
// text (filled in when missing), and a primary too pale for white buttons
// and links. A readable theme comes back unchanged. t must be clean.
func (t Theme) Readable() Theme {
	if t.Primary != "" {
		t.Primary = darkenFor(t.Primary, "#FFFFFF", readableText)
	}
	t.Text = inkFor(t.Text, t.Surface, t.Background)
	t.DarkText = inkFor(t.DarkText, t.DarkSurface, t.DarkBackground)
	t.SidebarText = inkFor(t.SidebarText, t.Sidebar)
	t.TopbarText = inkFor(t.TopbarText, t.Topbar)
	t.DarkSidebarText = inkFor(t.DarkSidebarText, t.DarkSidebar)
	return t
}

// IsZero reports whether the theme changes nothing.
func (t Theme) IsZero() bool { return t == Theme{} }

// Preset is a ready-made theme.
type Preset struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Theme       Theme  `json:"theme"`
}

// Presets are the ready-made themes, in the order to show them. A key never
// changes: apps store it.
func Presets() []Preset {
	out := make([]Preset, len(presets))
	for i, p := range presets {
		if p.Theme.Radius != nil {
			p.Theme.Radius = Int(*p.Theme.Radius)
		}
		out[i] = p
	}
	return out
}

// Find returns the ready-made theme with a key.
func Find(key string) (Preset, bool) {
	for _, p := range Presets() {
		if p.Key == key {
			return p, true
		}
	}
	return Preset{}, false
}

var presets = []Preset{
	{"ocean", "Ocean", "Calm blue with a deep navy side menu", Theme{
		Primary: "#0369A1", Accent: "#0D9488", Neutral: "#64748B",
		Background: "#F3F8FB", Surface: "#FFFFFF", Text: "#0F2A3D", Sidebar: "#0B3550", SidebarText: "#E6F2F9",
		DarkBackground: "#071A28", DarkSurface: "#0D2638", DarkText: "#E6F2F9", DarkSidebar: "#05131E", DarkSidebarText: "#D5E7F2",
		Font: "Inter", Radius: Int(10), ButtonShape: "rounded"}},
	{"forest", "Forest", "Deep green on warm white", Theme{
		Primary: "#166534", Accent: "#A16207", Neutral: "#6B7265",
		Background: "#F6F7F2", Surface: "#FFFFFF", Text: "#1C2A20", Sidebar: "#173A27", SidebarText: "#EAF3EC",
		DarkBackground: "#0E1711", DarkSurface: "#16231A", DarkText: "#E8F0EA", DarkSidebar: "#0A110C", DarkSidebarText: "#DCE8DF",
		Font: "Source Sans 3", Radius: Int(8), ButtonShape: "rounded"}},
	{"sunset", "Sunset", "Friendly orange with round buttons", Theme{
		Primary: "#C2410C", Accent: "#DB2777", Neutral: "#78716C",
		Background: "#FFF8F3", Surface: "#FFFFFF", Text: "#2F1F17", Sidebar: "#FFEDE0", SidebarText: "#5A2A12",
		DarkBackground: "#1B120D", DarkSurface: "#291B14", DarkText: "#FBEDE4", DarkSidebar: "#140D09", DarkSidebarText: "#F3DDCF",
		Font: "Nunito", Radius: Int(16), ButtonShape: "pill"}},
	{"rose", "Rose", "Soft pink, for beauty and gifts", Theme{
		Primary: "#BE185D", Accent: "#9333EA", Neutral: "#7A6B73",
		Background: "#FDF6F9", Surface: "#FFFFFF", Text: "#33202A", Sidebar: "#FBE7F0", SidebarText: "#6B1F42",
		DarkBackground: "#1C1016", DarkSurface: "#2A1921", DarkText: "#F9E8F0", DarkSidebar: "#150B10", DarkSidebarText: "#F0D3E0",
		Font: "DM Sans", HeadingFont: "Playfair Display", Radius: Int(14), ButtonShape: "pill"}},
	{"plum", "Plum", "Rich purple with a dark side menu", Theme{
		Primary: "#7E22CE", Accent: "#DB2777", Neutral: "#71697F",
		Background: "#F9F7FC", Surface: "#FFFFFF", Text: "#251A33", Sidebar: "#32174D", SidebarText: "#F1E8FA",
		DarkBackground: "#150E1E", DarkSurface: "#20162D", DarkText: "#F0E9F8", DarkSidebar: "#0F0916", DarkSidebarText: "#E4D8F0",
		Font: "Plus Jakarta Sans", Radius: Int(12), ButtonShape: "rounded"}},
	{"teal", "Teal", "Fresh and clinical, for pharmacies and services", Theme{
		Primary: "#0F766E", Accent: "#0284C7", Neutral: "#667573",
		Background: "#F4FAF9", Surface: "#FFFFFF", Text: "#14302D", Topbar: "#0F5F59", TopbarText: "#FFFFFF",
		DarkBackground: "#0A1817", DarkSurface: "#112523", DarkText: "#E3F1EF", DarkSidebar: "#07110F", DarkSidebarText: "#D3E6E3",
		Font: "Manrope", Radius: Int(8), ButtonShape: "rounded"}},
	{"crimson", "Crimson", "Bold red with a black side menu", Theme{
		Primary: "#B91C1C", Accent: "#B45309", Neutral: "#737373",
		Background: "#F7F7F7", Surface: "#FFFFFF", Text: "#1F1717", Sidebar: "#1C1917", SidebarText: "#F5F1EF",
		DarkBackground: "#121010", DarkSurface: "#1E1A1A", DarkText: "#F4EEEE", DarkSidebar: "#0B0909", DarkSidebarText: "#EDE4E4",
		Font: "Poppins", Radius: Int(6), ButtonShape: "rounded"}},
	{"sand", "Sand", "Warm beige with serif titles, for cafés and boutiques", Theme{
		Primary: "#854D0E", Accent: "#4D7C0F", Neutral: "#7C7263",
		Background: "#FAF6EE", Surface: "#FFFDF8", Text: "#2E261A", Sidebar: "#F0E7D6", SidebarText: "#4A3B22",
		DarkBackground: "#1A160F", DarkSurface: "#262017", DarkText: "#F5EDDF", DarkSidebar: "#130F0A", DarkSidebarText: "#E9DDC8",
		Font: "Source Sans 3", HeadingFont: "Lora", Radius: Int(8), ButtonShape: "rounded"}},
	{"graphite", "Graphite", "Black and white, square and compact", Theme{
		Primary: "#27272A", Accent: "#52525B", Neutral: "#71717A",
		Background: "#F4F4F5", Surface: "#FFFFFF", Text: "#18181B", Sidebar: "#18181B", SidebarText: "#FAFAFA",
		DarkBackground: "#09090B", DarkSurface: "#18181B", DarkText: "#FAFAFA", DarkSidebar: "#000000", DarkSidebarText: "#F4F4F5",
		Font: "IBM Plex Sans", Radius: Int(2), ButtonShape: "square", Density: "compact"}},
	{"midnight", "Midnight", "Always dark, with bright blue", Theme{
		Primary: "#2563EB", Accent: "#0891B2", Neutral: "#64748B",
		Background: "#F5F7FB", Surface: "#FFFFFF", Text: "#111827",
		DarkBackground: "#0A0F1C", DarkSurface: "#121A2B", DarkText: "#E7ECF5", DarkSidebar: "#070B14", DarkSidebarText: "#D6DEEC",
		Font: "Inter", Radius: Int(12), ButtonShape: "rounded", Mode: "dark"}},
}
