// Package printdesign lets the users of an app choose what a printed document shows: which details,
// where, in what order, in which words and how big.
//
// The app describes a Document: its areas, the fields that can go in them, and the options. A user's
// choice is a Design, saved as JSON. The app then walks the design and prints each block:
//
//	d := receipt.Complete(saved)         // or receipt.Standard()
//	for _, b := range receipt.Show(d, "top") {
//		switch b.ID {
//		case "shop_name":
//			roll.Text(shop.Name, b.Roll()...)
//		case "tax_number":
//			roll.Text(b.With(shop.TaxNumber), b.Roll()...)
//		default:
//			b.Own(roll) // the user's own text, line, space or QR code
//		}
//	}
//
// GoFilament's pkg/printstudio is the screen where users do it.
package printdesign

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/printing"
)

// Kind is what a block of a design is.
type Kind string

const (
	Info    Kind = ""        // a field of the document
	Text    Kind = "text"    // the user's own words
	Divider Kind = "divider" // a line across
	Space   Kind = "space"   // an empty line
	QR      Kind = "qr"      // a QR code of the user's own text or link
)

// Limits of a design.
const (
	MaxOwn     = 30  // blocks the user adds to one document
	MaxText    = 500 // characters of the user's own text
	MaxCaption = 80
)

// Style is how a block looks. Zero values are the field's own.
type Style struct {
	Align string `json:"align,omitempty"` // left, center or right
	Size  int    `json:"size,omitempty"`  // from 1, see Document.Sizes
	Bold  *bool  `json:"bold,omitempty"`
}

// Area is a part of a document that holds blocks, such as the top of a receipt.
type Area struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	About string `json:"about,omitempty"`
	Own   bool   `json:"own,omitempty"`   // users can add their own blocks
	Plain bool   `json:"plain,omitempty"` // blocks have words but no style, such as a table's columns
	Rows  bool   `json:"rows,omitempty"`  // blocks are lines with an amount at the end, so they can't be aligned
}

// Field is a detail the document can show.
type Field struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	About   string   `json:"about,omitempty"`
	Area    string   `json:"area"`              // where it starts
	Areas   []string `json:"areas,omitempty"`   // where else it can go
	Caption string   `json:"caption,omitempty"` // the words printed with it, which users can change
	Off     bool     `json:"off,omitempty"`     // not shown until a user turns it on
	Locked  bool     `json:"locked,omitempty"`  // always shown
	Plain   bool     `json:"plain,omitempty"`   // no style, such as a picture
	Style   Style    `json:"style,omitzero"`
}

// Choice is a value of an option.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Types of option.
const (
	Switch = "switch" // "true" or "false"
	Pick   = "pick"   // one of the Choices
	Number = "number"
	Colour = "colour" // #rrggbb, or empty
)

// Option is a choice about the whole document.
type Option struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	About   string   `json:"about,omitempty"`
	Type    string   `json:"type"`
	Choices []Choice `json:"choices,omitempty"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
	Default string   `json:"default"`
	When    *When    `json:"when,omitempty"` // only asked then; nil: always
}

// When is the value another option must have.
type When struct {
	Option string `json:"option"`
	Value  string `json:"value"`
}

// Preset is a ready-made design to start from.
type Preset struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	About  string `json:"about,omitempty"`
	Design Design `json:"design"`
}

// Document is something that prints, and all that can be chosen about it.
type Document struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	About   string   `json:"about,omitempty"`
	Sizes   []string `json:"sizes"` // names of the text sizes, smallest first
	Areas   []Area   `json:"areas"`
	Fields  []Field  `json:"fields"`
	Options []Option `json:"options"`
	Presets []Preset `json:"presets,omitempty"`
}

// Block is a place in a design: a field, or something the user added.
type Block struct {
	ID      string  `json:"id"` // the field's key; the user's own blocks have any other
	Kind    Kind    `json:"kind,omitempty"`
	Hidden  bool    `json:"hidden,omitempty"`
	Caption *string `json:"caption,omitempty"` // nil: the field's own words; "": none
	Text    string  `json:"text,omitempty"`    // of a Text or QR block
	Style
}

// Design is a user's choice for one document.
type Design struct {
	Areas   map[string][]Block `json:"areas"`
	Options map[string]string  `json:"options"`
}

// Field finds a field by its key.
func (d Document) Field(key string) (Field, bool) {
	i := slices.IndexFunc(d.Fields, func(f Field) bool { return f.Key == key })
	if i < 0 {
		return Field{}, false
	}
	return d.Fields[i], true
}

func (d Document) area(key string) (Area, bool) {
	i := slices.IndexFunc(d.Areas, func(a Area) bool { return a.Key == key })
	if i < 0 {
		return Area{}, false
	}
	return d.Areas[i], true
}

// Standard is the design of a document nobody changed.
func (d Document) Standard() Design {
	out := Design{Areas: map[string][]Block{}, Options: map[string]string{}}
	for _, a := range d.Areas {
		out.Areas[a.Key] = []Block{}
	}
	for _, f := range d.Fields {
		out.Areas[f.Area] = append(out.Areas[f.Area], Block{ID: f.Key, Hidden: f.Off && !f.Locked})
	}
	for _, o := range d.Options {
		out.Options[o.Key] = o.Default
	}
	return out
}

// Complete makes a saved design fit the document as it is now. What the document no longer has is
// dropped. Fields it has got since are added switched off, so a design never changes by itself.
func (d Document) Complete(in Design) Design {
	out := Design{Areas: map[string][]Block{}, Options: map[string]string{}}
	seen := map[string]bool{}
	for _, a := range d.Areas {
		out.Areas[a.Key] = []Block{}
		for _, b := range in.Areas[a.Key] {
			if b.ID == "" || seen[b.ID] {
				continue
			}
			f, known := d.Field(b.ID)
			switch {
			case known:
				if b.Kind != Info || !f.fits(a.Key) {
					continue
				}
				b.Hidden = b.Hidden && !f.Locked
				b.Text = ""
			case b.Kind == Info || !a.Own:
				continue
			}
			if a.Plain || f.Plain {
				b.Style = Style{}
			}
			seen[b.ID] = true
			out.Areas[a.Key] = append(out.Areas[a.Key], b)
		}
	}
	for i, f := range d.Fields {
		if seen[f.Key] {
			continue
		}
		b := Block{ID: f.Key, Hidden: !f.Locked}
		// after the field it follows in the document, when that is in the same area
		list, at := out.Areas[f.Area], len(out.Areas[f.Area])
		for j := i - 1; j >= 0; j-- {
			if k := slices.IndexFunc(list, func(b Block) bool { return b.ID == d.Fields[j].Key }); k >= 0 {
				at = k + 1
				break
			}
		}
		out.Areas[f.Area] = slices.Insert(list, at, b)
	}
	for _, o := range d.Options {
		v, ok := in.Options[o.Key]
		if !ok || o.check(v) != nil {
			v = o.Default
		}
		out.Options[o.Key] = v
	}
	return out
}

func (f Field) fits(area string) bool { return area == f.Area || slices.Contains(f.Areas, area) }

var colour = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func (o Option) check(v string) error {
	switch o.Type {
	case Switch:
		if v != "true" && v != "false" {
			return fmt.Errorf("%s must be on or off", o.Label)
		}
	case Pick:
		if !slices.ContainsFunc(o.Choices, func(c Choice) bool { return c.Value == v }) {
			return fmt.Errorf("choose one of the values of %s", o.Label)
		}
	case Number:
		n, err := strconv.Atoi(v)
		if err != nil || n < o.Min || n > o.Max {
			return fmt.Errorf("%s must be %d to %d", o.Label, o.Min, o.Max)
		}
	case Colour:
		if v != "" && !colour.MatchString(v) {
			return fmt.Errorf("%s must be a colour like #1F2937", o.Label)
		}
	}
	return nil
}

// Check says what is wrong with a design a user wants to save, in words for them.
func (d Document) Check(in Design) error {
	own := 0
	for key, blocks := range in.Areas {
		a, ok := d.area(key)
		if !ok {
			return fmt.Errorf("there is no part %q on this document", key)
		}
		for _, b := range blocks {
			f, known := d.Field(b.ID)
			name := cmp.Or(f.Label, "your own block")
			switch {
			case known && !f.fits(key):
				return fmt.Errorf("%s can't go in %s", f.Label, a.Label)
			case !known && b.Kind == Info:
				return fmt.Errorf("there is no detail %q on this document", b.ID)
			case !known:
				if own++; own > MaxOwn {
					return fmt.Errorf("add at most %d blocks of your own", MaxOwn)
				}
				if !slices.Contains([]Kind{Text, Divider, Space, QR}, b.Kind) {
					return fmt.Errorf("there is no block of kind %q", b.Kind)
				}
				if !a.Own {
					return fmt.Errorf("your own blocks can't go in %s", a.Label)
				}
			}
			if utf8.RuneCountInString(b.Text) > MaxText {
				return fmt.Errorf("your own text can be up to %d characters", MaxText)
			}
			if b.Caption != nil && utf8.RuneCountInString(*b.Caption) > MaxCaption {
				return fmt.Errorf("the words of %s can be up to %d characters", name, MaxCaption)
			}
			if !slices.Contains([]string{"", "left", "center", "right"}, b.Align) {
				return fmt.Errorf("%s can be left, center or right", name)
			}
			if b.Size < 0 || b.Size > len(d.Sizes) {
				return fmt.Errorf("choose a text size for %s", name)
			}
		}
	}
	for _, o := range d.Options {
		if v, ok := in.Options[o.Key]; ok {
			if err := o.check(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Option reads an option: its value, or the default.
func (d Document) Option(in Design, key string) string {
	for _, o := range d.Options {
		if o.Key == key {
			if v, ok := in.Options[key]; ok && o.check(v) == nil {
				return v
			}
			return o.Default
		}
	}
	return ""
}

// On reads a Switch option.
func (d Document) On(in Design, key string) bool { return d.Option(in, key) == "true" }

// Int reads a Number option.
func (d Document) Int(in Design, key string) int { n, _ := strconv.Atoi(d.Option(in, key)); return n }

// Shown is a block to print, with its field's words and style filled in.
type Shown struct {
	ID      string
	Kind    Kind
	Caption string
	Text    string
	Align   string // left, center or right
	Size    int    // 0 when the field leaves it to the document
	Bold    bool
}

// Show is the visible blocks of an area, in order.
func (d Document) Show(in Design, area string) []Shown {
	var out []Shown
	for _, b := range in.Areas[area] {
		if b.Hidden {
			continue
		}
		f, _ := d.Field(b.ID)
		s := Shown{ID: b.ID, Kind: b.Kind, Text: b.Text, Caption: f.Caption,
			Align: cmp.Or(b.Align, f.Style.Align, "left"), Size: cmp.Or(b.Size, f.Style.Size)}
		if b.Caption != nil {
			s.Caption = strings.TrimSpace(*b.Caption)
		}
		if on := cmp.Or(b.Bold, f.Style.Bold); on != nil {
			s.Bold = *on
		}
		out = append(out, s)
	}
	return out
}

// Shows says whether a field is printed anywhere.
func (d Document) Shows(in Design, key string) bool {
	for _, blocks := range in.Areas {
		if slices.ContainsFunc(blocks, func(b Block) bool { return b.ID == key && !b.Hidden }) {
			return true
		}
	}
	return false
}

// With puts the caption before a value: "Cashier: Nimal". An empty value gives "".
func (s Shown) With(value string) string {
	if value == "" || s.Caption == "" {
		return value
	}
	if strings.HasSuffix(s.Caption, ":") {
		return s.Caption + " " + value
	}
	return s.Caption + ": " + value
}

// Roll is the block's style for a receipt, where the sizes are normal, 2× and 3×.
func (s Shown) Roll() []printing.Style {
	var out []printing.Style
	switch s.Align {
	case "center":
		out = append(out, printing.Center)
	case "right":
		out = append(out, printing.Right)
	}
	if s.Bold {
		out = append(out, printing.Bold)
	}
	switch {
	case s.Size == 2:
		out = append(out, printing.Large)
	case s.Size > 2:
		out = append(out, printing.Huge)
	}
	return out
}

// Own prints a block the user added on a receipt. Fields of the document print nothing.
func (s Shown) Own(r *printing.Roll) {
	switch s.Kind {
	case Text:
		r.Text(s.Text, s.Roll()...)
	case Divider:
		r.Divider()
	case Space:
		r.Space(1)
	case QR:
		r.QR(s.Text)
	}
}

// True is for Style.Bold.
func True() *bool { t := true; return &t }

// Words is for Block.Caption.
func Words(s string) *string { return &s }
