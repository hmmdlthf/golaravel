package printdesign

import (
	"slices"
	"strconv"

	"github.com/hmmdlthf/golaravel/pkg/printing"
)

// The options PaperOptions makes.
const (
	PaperKey       = "paper"
	paperWidthKey  = "paper_width"
	paperHeightKey = "paper_height"
)

// PaperOptions ask what a document prints on: one of the papers (keys of printing.Papers; none: all
// the sheets), or a size of the user's own. def is the paper it starts with. first are choices of
// the app above them, such as "the printer's own paper"; Paper answers false for those.
func PaperOptions(def, about string, papers []string, first ...Choice) []Option {
	choices := slices.Clone(first)
	for _, p := range printing.Papers {
		if slices.Contains(papers, p.Key) || (len(papers) == 0 && !p.IsRoll()) {
			choices = append(choices, Choice{Value: p.Key, Label: p.Label})
		}
	}
	choices = append(choices, Choice{Value: printing.OwnPaper, Label: "Another size"})
	own := &When{Option: PaperKey, Value: printing.OwnPaper}
	side := func(key, label, def string) Option {
		return Option{Key: key, Label: label, Type: Number, Min: printing.MinSheetMM, Max: printing.MaxSheetMM, Default: def, When: own}
	}
	return []Option{
		{Key: PaperKey, Label: "Paper", About: about, Type: Pick, Choices: choices, Default: def},
		side(paperWidthKey, "Paper width in mm", "148"),
		side(paperHeightKey, "Paper height in mm", "210"),
	}
}

// Paper is the paper a design prints on, of a document with PaperOptions. False: a choice of the
// app's own, or a document without them.
func (d Document) Paper(in Design) (printing.Paper, bool) {
	key := d.Option(in, PaperKey)
	if key == printing.OwnPaper {
		return d.OwnPaper(in), true
	}
	return printing.PaperOf(key)
}

// OwnPaper is the size of the user's own, whether or not the design prints on it.
func (d Document) OwnPaper(in Design) printing.Paper {
	mm := func(key string) float64 { v, _ := strconv.ParseFloat(d.Option(in, key), 64); return v }
	return printing.Sheet(mm(paperWidthKey), mm(paperHeightKey))
}
