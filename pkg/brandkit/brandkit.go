// Package brandkit draws what a business puts its name on: seals and
// stamps, business cards, letterheads, envelopes and email signatures.
//
// Designs are plain data: keep them as JSON, let people edit them in a
// form, and draw them whenever they are needed. What a design leaves out
// comes from the Business, so a new phone number reaches every paper.
//
//	shop := brandkit.Business{Name: "Clay & Co", LegalName: "Clay & Co (Pvt) Ltd", CompanyNo: "PV 00123456"}
//	seal := brandkit.NewSeal(brandkit.CompanySeal, shop)
//	page, err := seal.Draw(shop)
//	svg, err := page.SVG() // for the stamp maker
//
// The drawings are golaravel/pkg/artwork pages, which save as SVG, PNG and
// PDF. A seal drawn here proves nothing by itself: whether a document needs
// one, and who may use it, is up to the law and the company's own rules.
package brandkit

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
)

// Business is who the designs are for.
type Business struct {
	Name string `json:"name"`
	// LegalName is the registered name, such as "Clay & Co (Pvt) Ltd".
	// Empty means Name.
	LegalName string `json:"legal_name,omitempty"`
	// CompanyNo is the registration number of the company or business name.
	CompanyNo string `json:"company_no,omitempty"`
	TaxNo     string `json:"tax_no,omitempty"`
	Address   string `json:"address,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Email     string `json:"email,omitempty"`
	Website   string `json:"website,omitempty"`
	// Color is the main colour, "#RRGGBB". Empty is a dark blue.
	Color string `json:"color,omitempty"`
	// Logo is a JPEG, PNG or WebP picture.
	Logo []byte `json:"-"`
	// LogoURL is where an email signature shows the logo from.
	LogoURL string `json:"logo_url,omitempty"`
}

// Legal is the registered name, or the name when none was given.
func (b Business) Legal() string {
	if s := strings.TrimSpace(b.LegalName); s != "" {
		return s
	}
	return strings.TrimSpace(b.Name)
}

// Ink is the default colour of seals and papers.
const Ink = "#1F3A8A"

// ErrInvalid is behind every FieldError.
var ErrInvalid = errors.New("brandkit: invalid design")

// FieldError is a value a design can't have. Problem can be shown to the
// person who gave it.
type FieldError struct {
	Field   string // the JSON name
	Problem string
}

func (e *FieldError) Error() string { return "brandkit: " + e.Field + ": " + e.Problem }

// Is makes every FieldError an ErrInvalid.
func (e *FieldError) Is(target error) bool { return target == ErrInvalid }

// Choice is an option for a form.
type Choice struct{ Value, Label string }

func has(list []Choice, v string) bool {
	for _, c := range list {
		if c.Value == v {
			return true
		}
	}
	return false
}

type field struct {
	name  string
	value *string
	max   int
}

// cleanText trims fields and checks that they are short enough and that
// every letter can be drawn.
func cleanText(fields []field) error {
	for _, f := range fields {
		*f.value = strings.TrimSpace(strings.ReplaceAll(*f.value, "\r\n", "\n"))
		if utf8.RuneCountInString(*f.value) > f.max {
			return &FieldError{f.name, fmt.Sprintf("Keep this under %d letters", f.max)}
		}
		if !artwork.Drawable(*f.value) {
			return &FieldError{f.name, "This has a letter or sign that can't be printed, such as an emoji"}
		}
	}
	return nil
}

func cleanColor(name string, v *string, fallback string) error {
	if *v = strings.ToUpper(strings.TrimSpace(*v)); *v == "" {
		*v = fallback
	}
	if !artwork.ValidColor(*v) {
		return &FieldError{name, "Give a colour like " + Ink}
	}
	return nil
}

func brandColor(b Business) string {
	if artwork.ValidColor(b.Color) {
		return strings.ToUpper(strings.TrimSpace(b.Color))
	}
	return Ink
}

func or(v ...string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}
