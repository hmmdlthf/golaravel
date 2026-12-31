package printing

import (
	"math"
	"strconv"
)

// Paper is what a page prints on: a sheet, as inkjet and laser printers take, or the roll of a
// receipt printer.
type Paper struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	WidthMM  float64 `json:"width_mm"`
	HeightMM float64 `json:"height_mm"` // 0: a roll, as long as what it prints
}

// OwnPaper is the Key of a sheet of a size of its own.
const OwnPaper = "own"

// The sides an own sheet can have, in millimetres.
const (
	MinSheetMM = 70
	MaxSheetMM = 450
)

// Papers are the ready sizes: the sheets, then the rolls.
var Papers = []Paper{
	{"a4", "A4", 210, 297},
	{"a5", "A5", 148, 210},
	{"a5-landscape", "A5, sideways", 210, 148},
	{"a6", "A6", 105, 148},
	{"b5", "B5", 176, 250},
	{"letter", "Letter", 215.9, 279.4},
	{"half-letter", "Half letter", 139.7, 215.9},
	{"legal", "Legal", 215.9, 355.6},
	{"80", "80 mm roll", 80, 0},
	{"58", "58 mm roll", 58, 0},
}

// PaperOf finds a ready size by its key.
func PaperOf(key string) (Paper, bool) {
	for _, p := range Papers {
		if p.Key == key {
			return p, true
		}
	}
	return Paper{}, false
}

// Sheet is a sheet of a size of its own. A side outside MinSheetMM to MaxSheetMM gets the nearest
// one that isn't.
func Sheet(widthMM, heightMM float64) Paper {
	side := func(v float64) float64 { return min(max(v, MinSheetMM), MaxSheetMM) }
	w, h := side(widthMM), side(heightMM)
	return Paper{OwnPaper, millimetres(w) + " × " + millimetres(h) + " mm", w, h}
}

func millimetres(v float64) string {
	return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
}

// IsRoll says whether it is a roll.
func (p Paper) IsRoll() bool { return p.HeightMM == 0 }

func (p Paper) short() float64 { return min(p.WidthMM, p.HeightMM) }

// MarginMM is the white edge of a sheet: 16 mm on A4, less on smaller sheets, and never less than
// the 6 mm most office printers can't print on.
func (p Paper) MarginMM() float64 {
	if p.IsRoll() {
		return 0
	}
	return min(max(math.Round(p.short()*16/210), 6), 16)
}

// Scale is how large a layout made for A4 prints on it: 1 on A4 and larger, about 0.84 on A5 and
// 0.71 on A6. The text shrinks less than the paper does, so it can still be read.
func (p Paper) Scale() float64 {
	if p.IsRoll() {
		return 1
	}
	return math.Round(min(math.Sqrt(p.short()/210), 1)*100) / 100
}

// CSS is the page rule of the paper. See RollCSS for rolls.
func (p Paper) CSS() string {
	if p.IsRoll() {
		return RollCSS(int(p.WidthMM))
	}
	return "@page { size: " + millimetres(p.WidthMM) + "mm " + millimetres(p.HeightMM) + "mm; margin: " + millimetres(p.MarginMM()) + "mm }"
}

// PX is the paper's width in CSS pixels, for a preview on a screen.
func (p Paper) PX() int { return int(math.Round(p.WidthMM * 96 / 25.4)) }
