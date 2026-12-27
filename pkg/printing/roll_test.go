package printing

import (
	"encoding/json"
	"strings"
	"testing"
)

func documents(t *testing.T, page string) []map[string]any {
	t.Helper()
	_, rest, ok := strings.Cut(page, `<script type="application/json" id="`+DocumentsID+`">`)
	if !ok {
		t.Fatalf("no documents in %s", page)
	}
	raw, _, _ := strings.Cut(rest, "</script>")
	var docs []map[string]any
	if err := json.Unmarshal([]byte(raw), &docs); err != nil {
		t.Fatal(err)
	}
	return docs
}

func TestRollIsAPageAndDocuments(t *testing.T) {
	r := NewRoll(58).Title("INV <1>").
		Image("/logo.png").Text("Shop & Co", Center, Bold, Large).Divider().
		Pair("Total LKR", "10.00", Bold).Indent("no sugar").Text("").Text("</script><b>", Strike).
		Next().Next().Text("VOID", Invert, Huge).Space(2).QR("https://shop.example/r/7")
	page := r.HTML()
	for _, want := range []string{"<title>INV &lt;1&gt;</title>", "size: 58mm 297mm", "width: 48mm", "Shop &amp; Co", `<td class="right">10.00</td>`,
		`<table class="bold">`, `<img src="/logo.png"`, `class="text strike"`, `<div class="qr"><svg`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if n := strings.Count(page, `class="sheet" data-roll`); n != 2 {
		t.Errorf("%d sheets, want 2: an empty one is left out", n)
	}
	docs := documents(t, page)
	if len(docs) != 2 || docs[0]["version"] != "1" || docs[0]["rollMM"] != 58.0 {
		t.Fatalf("documents %v", docs)
	}
	blocks := docs[0]["blocks"].([]any)
	if got := blocks[5].(map[string]any); got["text"] != "</script><b>" || got["strike"] != true {
		t.Errorf("text came back as %v", got)
	}
	if logo := blocks[0].(map[string]any); logo["src"] != "/logo.png" || logo["maxWidthMM"] != 30.0 || logo["maxHeightMM"] != 22.0 {
		t.Errorf("logo %v", logo)
	}
	for _, d := range docs {
		b := d["blocks"].([]any)
		if b[len(b)-1].(map[string]any)["type"] != "cut" {
			t.Error("a receipt does not end with a cut")
		}
	}
	// asking twice gives the same documents
	if len(r.Documents()) != 2 || r.HTML() != page {
		t.Error("the page changes when it is made again")
	}
}

func TestRollPageHasARealLength(t *testing.T) {
	for mm, want := range map[int]string{58: "size: 58mm 297mm", 80: "size: 80mm 297mm"} {
		if css := RollCSS(mm); !strings.Contains(css, want) || strings.Contains(css, "auto") {
			t.Errorf("RollCSS(%d) = %q", mm, css)
		}
	}
	js := RollScript(58)
	// longer than wide, so the page is never turned sideways
	if !strings.Contains(js, "Math.max(59,") || !strings.Contains(js, "size: 58mm '") {
		t.Errorf("RollScript(58) = %s", js)
	}
	if NewRoll(0).WidthMM() != 80 {
		t.Error("an unknown width is not 80 mm")
	}
}

func TestRollIn(t *testing.T) {
	words := map[string]string{"Total": "الإجمالي", "Discount": "خصم", "Receipt": "إيصال"}
	say := func(s string) string {
		if to, ok := words[s]; ok {
			return to
		}
		return s
	}
	r := NewRoll(80).Title("Receipt").Text("Total", AsIs).Text("Discount\nx").Pair("\u00a0\u00a0Discount", "-5.00").Text("Total", Center)
	r.In("ar", true, say)
	page := r.HTML()
	for _, want := range []string{`<html lang="ar" dir="rtl">`, "<title>إيصال</title>", ">Total</div>", ">خصم\nx</div>", "\u00a0\u00a0خصم</td>", "-5.00", `text center">الإجمالي<`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	docs, _ := json.Marshal(r.Documents())
	// the amount is the left column, the label the right one
	if want := `"columns":[{"text":"-5.00","width":2,"align":"left"},{"text":"` + "\u00a0\u00a0" + `خصم","width":3,"align":"right"}]`; !strings.Contains(string(docs), want) {
		t.Errorf("no %s in %s", want, docs)
	}
}
