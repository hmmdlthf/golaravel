package printing

import (
	"strings"
	"testing"
)

func TestPaper(t *testing.T) {
	for key, want := range map[string]string{
		"a4":           "@page { size: 210mm 297mm; margin: 16mm }",
		"a5":           "@page { size: 148mm 210mm; margin: 11mm }",
		"a5-landscape": "@page { size: 210mm 148mm; margin: 11mm }",
		"letter":       "@page { size: 215.9mm 279.4mm; margin: 16mm }",
		"58":           "@page { size: 58mm 297mm; margin: 0 }",
	} {
		p, ok := PaperOf(key)
		if !ok || p.CSS() != want {
			t.Errorf("%s: %v %q", key, ok, p.CSS())
		}
	}
	if _, ok := PaperOf("own"); ok {
		t.Error("own is not a ready size")
	}
	p := Sheet(100, 9000)
	if p.WidthMM != 100 || p.HeightMM != MaxSheetMM || p.Label != "100 × 450 mm" || p.IsRoll() {
		t.Errorf("own: %+v", p)
	}
	a4, _ := PaperOf("a4")
	a5, _ := PaperOf("a5")
	if a4.Scale() != 1 || a5.Scale() != .84 || a4.PX() != 794 {
		t.Error(a4.Scale(), a5.Scale(), a4.PX())
	}
}

func TestRollOnSheet(t *testing.T) {
	a5, _ := PaperOf("a5")
	r := NewRoll(80).On(a5).Title("INV-1").Text("Shop").Next().Text("Copy")
	page := r.HTML()
	for _, want := range []string{a5.CSS(), "max-width: 120mm", "Shop"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q", want)
		}
	}
	// nothing for a receipt printer, and no script that measures a roll
	if strings.Contains(page, DocumentsID) || strings.Contains(page, "<script") || len(r.Documents()) != 0 {
		t.Error("a sheet has documents")
	}
	roll, _ := PaperOf("58")
	if r.On(roll); r.WidthMM() != 58 || len(r.Documents()) != 2 {
		t.Error("back on a roll", r.WidthMM(), len(r.Documents()))
	}
}
