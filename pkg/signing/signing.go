// Package signing lets people read, print and sign a document: an agreement,
// an offer letter, a delivery note.
//
// A person signs in one of three ways: they draw their signature on the
// screen, they type their name, or they print the document, sign it on paper
// and send photos or a scan. A Rule on the document says which are allowed.
//
//	site, err := signing.NewSite(signing.SiteOptions{
//		Key: key, Path: "/sign", Dir: "contracts",
//		Load: func(ctx context.Context, r signing.Ref) (*signing.Document, error) { … },
//		Sign: func(ctx context.Context, r signing.Ref, d *signing.Document, s *signing.Signature) error { … },
//	})
//	link := site.Link("https://app.example.com", signing.Ref{ID: "agr_1", UserID: "u7"}, 12*time.Hour)
//
// The package keeps no records: the app stores the Signature with its own.
// Signature.DocHash ties it to the text that was signed.
package signing

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

var (
	// ErrInvalid is wrapped by errors whose text can be shown to the signer.
	ErrInvalid = errors.New("signing: invalid")
	// ErrNotFound is for Load: there is no such document (any more).
	ErrNotFound = errors.New("signing: document not found")
	// ErrChanged is for Sign: the document changed since it was opened.
	ErrChanged = errors.New("signing: the document changed")
)

// Problem is a refusal in words for the signer.
type Problem string

func (p Problem) Error() string { return string(p) }

// Unwrap makes a Problem an ErrInvalid.
func (p Problem) Unwrap() error { return ErrInvalid }

// StatusCode is 422.
func (p Problem) StatusCode() int { return 422 }

// Way is how somebody signed.
type Way string

const (
	// Drawn: with a finger, pen or mouse on the screen.
	Drawn Way = "drawn"
	// Typed: by typing their name.
	Typed Way = "typed"
	// Paper: on paper, and sent as photos or a scan.
	Paper Way = "paper"
	// Saved: with a signature the person keeps in the app, put there by the
	// app with their permission. No Rule lets a page take it.
	Saved Way = "saved"
)

// Label names the way.
func (w Way) Label() string {
	switch w {
	case Drawn:
		return "Drawn on the screen"
	case Typed:
		return "Typed name"
	case Paper:
		return "Signed on paper"
	case Saved:
		return "Signed electronically"
	}
	return string(w)
}

// Electronic says it was signed on the screen.
func (w Way) Electronic() bool { return w == Drawn || w == Typed }

// Rule says how a document may be signed.
type Rule string

const (
	// Choice: the signer chooses. An empty Rule is Choice too.
	Choice Rule = "choice"
	// Electronic: only on the screen.
	Electronic Rule = "electronic"
	// DrawnOnly: only on the screen, and drawn, not typed.
	DrawnOnly Rule = "drawn"
	// OnPaper: only printed, signed by hand and sent back.
	OnPaper Rule = "paper"
)

// Rules are all of them, for a form.
func Rules() []Rule { return []Rule{Choice, Electronic, DrawnOnly, OnPaper} }

// Valid says it is one of Rules, or empty.
func (r Rule) Valid() bool { return r == "" || slices.Contains(Rules(), r) }

// Label names the rule.
func (r Rule) Label() string {
	switch r {
	case "", Choice:
		return "The signer chooses"
	case Electronic:
		return "Only on the screen"
	case DrawnOnly:
		return "Only on the screen, drawn by hand"
	case OnPaper:
		return "Only on paper"
	}
	return string(r)
}

// Allows says whether a document with this rule may be signed that way.
func (r Rule) Allows(w Way) bool {
	switch r {
	case "", Choice:
		return w.Electronic() || w == Paper
	case Electronic:
		return w.Electronic()
	case DrawnOnly:
		return w == Drawn
	case OnPaper:
		return w == Paper
	}
	return false
}

// File is a stored photo or scan of a signed document.
type File struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	// SHA256 is the file's hash (hex).
	SHA256 string `json:"sha256"`
}

// Signature is one person's signature on a document, with what shows who
// signed, when, how and what.
type Signature struct {
	Way  Way    `json:"way"`
	Name string `json:"name"`
	// Role is in which capacity they signed, such as "Director". Optional.
	Role string `json:"role,omitempty"`
	// Image is a Drawn signature as a PNG, dark ink on nothing.
	Image []byte `json:"image,omitempty"`
	// Files are the photos or the scan of Paper.
	Files []File `json:"files,omitempty"`
	// Consent is the sentence they agreed to.
	Consent string `json:"consent,omitempty"`
	// DocHash is Hash of the text they signed.
	DocHash   string    `json:"doc_hash"`
	UserID    string    `json:"user_id,omitempty"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	At        time.Time `json:"at"`
}

// Stamp is a seal or a rubber stamp printed on a document.
type Stamp struct {
	// Name says what it is, such as "Company seal".
	Name string `json:"name"`
	// Image is a PNG with a clear background, and Width its size on paper in
	// millimetres.
	Image []byte  `json:"image"`
	Width float64 `json:"width,omitempty"`
}

const (
	maxName  = 120
	maxFiles = 20
)

// Check says whether the signature is complete and allowed by the rule. The
// error is a Problem.
func (s *Signature) Check(r Rule) error {
	switch {
	case s == nil:
		return Problem("Please sign the document first.")
	case !r.Allows(s.Way):
		if r == OnPaper {
			return Problem("This document has to be printed and signed on paper.")
		}
		if r == DrawnOnly && s.Way == Typed {
			return Problem("Please draw your signature. A typed name is not enough for this document.")
		}
		return Problem("This document has to be signed on the screen.")
	case strings.TrimSpace(s.Name) == "":
		return Problem("Please type your full name.")
	case utf8.RuneCountInString(s.Name) > maxName || utf8.RuneCountInString(s.Role) > maxName:
		return Problem("The name or position is too long.")
	case s.Way == Drawn && len(s.Image) == 0:
		return Problem("Please draw your signature.")
	case s.Way == Paper && len(s.Files) == 0:
		return Problem("Please add a photo or a scan of the signed pages.")
	case len(s.Files) > maxFiles:
		return Problem(fmt.Sprintf("Please send at most %d files.", maxFiles))
	}
	return nil
}

// ImageURL is the drawn signature for an <img>, or "".
func (s *Signature) ImageURL() template.URL {
	if s == nil || len(s.Image) == 0 {
		return ""
	}
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(s.Image)) //nolint:gosec // our own PNG
}

// Hash is the SHA-256 (hex) of a document's text.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Code is a short code for a text. It is printed at the bottom of the
// document, so that a signed paper can be matched to its text.
func Code(text string) string {
	h := strings.ToUpper(Hash(text))
	return h[:4] + "-" + h[4:8] + "-" + h[8:12]
}

// isPaper tells the grey of paper from a pad's white or clear ground.
func isPaper(c color.Color) bool {
	r, g, b, a := c.RGBA()
	return a > 0xF000 && min(r, g, b) < 0xFA00
}

// Ink reads a signature, a PNG (or a data: URL of one) from a signature pad or
// of a photo of one on paper, and returns it as a small PNG of only the
// ink, cut to its size. A pad nobody drew on is a Problem.
func Ink(data []byte) ([]byte, error) {
	if s, ok := bytes.CutPrefix(data, []byte("data:image/png;base64,")); ok {
		raw := make([]byte, base64.StdEncoding.DecodedLen(len(s)))
		n, err := base64.StdEncoding.Decode(raw, s)
		if err != nil {
			return nil, Problem("Your signature could not be read. Please draw it again.")
		}
		data = raw[:n]
	}
	if len(data) == 0 {
		return nil, Problem("Please draw your signature.")
	}
	img, err := imaging.DecodeBytes(data, imaging.Limits{MaxBytes: 4 << 20, MaxPixels: 8_000_000})
	if err != nil || img.Format != imaging.PNG {
		return nil, Problem("Your signature could not be read. Please draw it again.")
	}
	b := img.Bounds()
	src := image.Image(img.Image)
	if corner := (image.Point{b.Min.X + b.Dx()/50, b.Min.Y + b.Dy()/50}); isPaper(src.At(corner.X, corner.Y)) { // a photo
		src = imaging.ClearPaper(src)
		b = src.Bounds()
	}
	// ink is how dark a pixel is, on white
	ink := func(x, y int) uint8 {
		r, g, bl, a := src.At(x, y).RGBA()
		light := (299*r + 587*g + 114*bl) / 1000 // alpha-premultiplied
		return uint8((a - min(light, a)) >> 8)
	}
	box, dots := image.Rectangle{}, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if ink(x, y) > 60 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
				dots++
			}
		}
	}
	// a tap or a speck is no signature
	if dots < 60 || max(box.Dx(), box.Dy()) < 20 {
		return nil, Problem("Please draw your signature.")
	}
	box = box.Inset(-4).Intersect(b)
	out := image.NewNRGBA(image.Rect(0, 0, box.Dx(), box.Dy()))
	for y := range box.Dy() {
		for x := range box.Dx() {
			out.SetNRGBA(x, y, color.NRGBA{R: 17, G: 24, B: 60, A: ink(box.Min.X+x, box.Min.Y+y)})
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, imaging.Resize(out, 900, 400, imaging.Fit)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// raw HTML and unsafe links are left out by goldmark itself
var markdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough))

// HTML is a document's Markdown as safe HTML.
func HTML(text string) template.HTML {
	var b bytes.Buffer
	if err := markdown.Convert([]byte(text), &b); err != nil {
		return template.HTML("<p>" + template.HTMLEscapeString(text) + "</p>") //nolint:gosec // escaped
	}
	return template.HTML(b.String()) //nolint:gosec // goldmark leaves raw HTML out
}
