package printdesign

import "testing"

func TestPaperOptions(t *testing.T) {
	d := Document{Options: PaperOptions("auto", "", []string{"80", "a5"}, Choice{Value: "auto", Label: "The till's own"})}
	in := d.Standard()
	if _, ok := d.Paper(in); ok {
		t.Error("auto is no paper")
	}
	in.Options["paper"] = "a5"
	if p, ok := d.Paper(in); !ok || p.WidthMM != 148 {
		t.Error(p, ok)
	}
	in.Options["paper"] = "a4"
	if d.Check(in) == nil {
		t.Error("a4 was not offered")
	}
	in.Options["paper"], in.Options["paper_width"], in.Options["paper_height"] = "own", "140", "216"
	if p, ok := d.Paper(in); !ok || d.Check(in) != nil || p.WidthMM != 140 || p.HeightMM != 216 {
		t.Error(p, ok, d.Check(in))
	}
	in.Options["paper_width"] = "20"
	if d.Check(in) == nil {
		t.Error("20 mm is too small")
	}
	if n := len(PaperOptions("a4", "", nil)[0].Choices); n != 9 {
		t.Error("all the sheets and an own size:", n)
	}
}
