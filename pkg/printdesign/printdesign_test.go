package printdesign

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/printing"
)

func receipt() Document {
	return Document{Key: "receipt", Label: "Receipt", Sizes: []string{"Normal", "Large", "Huge"},
		Areas: []Area{{Key: "top", Label: "Top", Own: true}, {Key: "totals", Label: "Totals", Plain: true}, {Key: "bottom", Label: "Bottom", Own: true}},
		Fields: []Field{
			{Key: "logo", Label: "Logo", Area: "top", Areas: []string{"bottom"}, Plain: true},
			{Key: "name", Label: "Shop name", Area: "top", Style: Style{Align: "center", Size: 2, Bold: True()}},
			{Key: "tax", Label: "Tax number", Area: "top", Caption: "Tax No.", Off: true},
			{Key: "total", Label: "Total", Area: "totals", Caption: "Total", Locked: true},
		},
		Options: []Option{{Key: "copies", Label: "Copies", Type: Number, Min: 1, Max: 3, Default: "1"},
			{Key: "logo", Label: "Logo", Type: Switch, Default: "true"},
			{Key: "accent", Label: "Colour", Type: Colour}},
	}
}

func ids(s []Shown) string {
	var out []string
	for _, b := range s {
		out = append(out, b.ID)
	}
	return strings.Join(out, " ")
}

func TestStandard(t *testing.T) {
	doc := receipt()
	d := doc.Standard()
	if got := ids(doc.Show(d, "top")); got != "logo name" {
		t.Fatalf("top shows %q", got)
	}
	if err := doc.Check(d); err != nil {
		t.Fatal(err)
	}
	n := doc.Show(d, "top")[1]
	if n.Align != "center" || n.Size != 2 || !n.Bold {
		t.Fatalf("the field's style is lost: %+v", n)
	}
}

func TestCompleteKeepsTheChoiceAndFits(t *testing.T) {
	doc := receipt()
	var saved Design
	if err := json.Unmarshal([]byte(`{"areas":{
		"top":[{"id":"tax","caption":"VAT"},{"id":"gone"},{"id":"mine","kind":"text","text":"Hello","align":"right"},{"id":"tax"},{"id":"total"}],
		"totals":[{"id":"x","kind":"text","text":"no"},{"id":"total","hidden":true,"size":3}],
		"bottom":[{"id":"logo","align":"left"}]},
		"options":{"copies":"9","old":"1"}}`), &saved); err != nil {
		t.Fatal(err)
	}
	d := doc.Complete(saved)
	if got := ids(doc.Show(d, "top")); got != "tax mine" {
		t.Errorf("top shows %q", got)
	}
	if doc.Shows(d, "name") {
		t.Error("a field the design doesn't know must start switched off")
	}
	if len(d.Areas["top"]) != 3 {
		t.Errorf("the missing field should be listed, to switch on: %+v", d.Areas["top"])
	}
	if got := ids(doc.Show(d, "totals")); got != "total" {
		t.Errorf("a locked field must show: %q", got)
	}
	if s := doc.Show(d, "totals")[0]; s.Size != 0 {
		t.Errorf("a plain area has no style: %+v", s)
	}
	if doc.Int(d, "copies") != 1 || len(d.Options) != 3 {
		t.Errorf("options: %v", d.Options)
	}
	if got := doc.Show(d, "top")[0].With("123"); got != "VAT: 123" {
		t.Errorf("caption: %q", got)
	}
}

func TestCheck(t *testing.T) {
	doc := receipt()
	for want, change := range map[string]func(*Design){
		"can't go in":        func(d *Design) { d.Areas["bottom"] = []Block{{ID: "total"}} },
		"no part":            func(d *Design) { d.Areas["side"] = nil },
		"no detail":          func(d *Design) { d.Areas["bottom"] = []Block{{ID: "nope"}} },
		"no block of kind":   func(d *Design) { d.Areas["bottom"] = []Block{{ID: "a", Kind: "script"}} },
		"can't go in Totals": func(d *Design) { d.Areas["totals"] = append(d.Areas["totals"], Block{ID: "a", Kind: Text}) },
		"up to 500":          func(d *Design) { d.Areas["bottom"] = []Block{{ID: "a", Kind: Text, Text: strings.Repeat("අ", 501)}} },
		"up to 80":           func(d *Design) { d.Areas["top"][0].Caption = Words(strings.Repeat("x", 81)) },
		"left, center":       func(d *Design) { d.Areas["top"][0].Align = "middle" },
		"text size":          func(d *Design) { d.Areas["top"][0].Size = 4 },
		"must be 1 to 3":     func(d *Design) { d.Options["copies"] = "4" },
		"on or off":          func(d *Design) { d.Options["logo"] = "yes" },
		"colour like":        func(d *Design) { d.Options["accent"] = "red;}" },
		"at most 30 blocks of": func(d *Design) {
			for range 31 {
				d.Areas["bottom"] = append(d.Areas["bottom"], Block{ID: "a", Kind: Space})
			}
		},
	} {
		d := doc.Standard()
		change(&d)
		if err := doc.Check(d); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestCaptions(t *testing.T) {
	for _, c := range [][3]string{{"Cashier", "Nimal", "Cashier: Nimal"}, {"TIN :", "1", "TIN : 1"}, {"", "Nimal", "Nimal"}, {"Cashier", "", ""}} {
		if got := (Shown{Caption: c[0]}).With(c[1]); got != c[2] {
			t.Errorf("%q with %q: %q", c[0], c[1], got)
		}
	}
}

func TestOwnBlocksOnARoll(t *testing.T) {
	r := printing.NewRoll(80)
	for _, s := range []Shown{{Kind: Text, Text: "Follow us", Align: "center", Size: 2, Bold: true}, {Kind: Divider}, {Kind: Space}, {Kind: QR, Text: "https://shop.test"}, {ID: "logo"}} {
		s.Own(r)
	}
	h := r.HTML()
	if !strings.Contains(h, `<div class="text center bold s2">Follow us</div><hr><div style="height`) || !strings.Contains(h, `class="qr"`) {
		t.Fatal(h)
	}
}
