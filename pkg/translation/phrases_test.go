package translation

import (
	"encoding/json"
	"testing"
	"testing/fstest"
)

func book(t *testing.T) *Phrases {
	t.Helper()
	return NewPhrases().Add("ar", map[string]string{
		"Save":                   "حفظ",
		"Customers":              "العملاء",
		"customers":              "العملاء",
		"Search {what}":          "ابحث في {what}",
		"Only {n} left":          "بقي {n} فقط",
		"{a} of {b}":             "{a} من {b}",
		"{raw} is not on sale":   "{raw} غير معروض للبيع",
		"Only {n} left in stock": "بقي {n} فقط في المخزون",
		"{all}":                  "لا",
	})
}

func TestPhrases(t *testing.T) {
	p := book(t)
	for _, c := range []struct{ in, want string }{
		{"Save", "حفظ"},
		{" Save\n", " حفظ\n"},
		{"Search customers", "ابحث في العملاء"},
		{"Search Acme", "ابحث في Acme"},
		{"Only 3 left", "بقي 3 فقط"},
		{"Only 3 left in stock", "بقي 3 فقط في المخزون"},
		{"Customers is not on sale", "Customers غير معروض للبيع"},
		{"2 of 5", "2 من 5"},
		{"Never seen", "Never seen"},
		{"", ""},
		{"  ", "  "},
	} {
		if got := p.Translate("ar", c.in); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	if got := p.Translate("ar-SA", "Save"); got != "حفظ" {
		t.Errorf("region: %q", got)
	}
	if got := p.Translate("en", "Save"); got != "Save" {
		t.Errorf("en: %q", got)
	}
	// added later: patterns are built again
	p.Add("ar", map[string]string{"Hello {name}": "مرحبًا {name}"})
	if got := p.Translate("ar", "Hello Sara"); got != "مرحبًا Sara" {
		t.Errorf("later: %q", got)
	}
}

func TestPhrasesFS(t *testing.T) {
	p := NewPhrases()
	if err := p.AddFS(fstest.MapFS{
		"lang/ar.json":      {Data: []byte(`{"A":"أ"}`)},
		"lang/ar/more.json": {Data: []byte(`{"B":"ب"}`)},
	}, "lang"); err != nil {
		t.Fatal(err)
	}
	if p.Translate("ar", "A") != "أ" || p.Translate("ar", "B") != "ب" {
		t.Error("not loaded")
	}
	if err := p.AddJSON("ar", []byte(`{"{n} left":"بقي"}`)); err == nil {
		t.Error("a lost placeholder was accepted")
	}
}

func TestTranslateJSON(t *testing.T) {
	p := book(t)
	what := JSONText{
		Keys: map[string]bool{"label": true, "steps": true, "message": true, "menu.name": true, "records.state": true},
		Maps: map[string]bool{"errors": true},
		Skip: map[string]bool{"records": true},
		Only: map[string]bool{"meta": true},
	}
	in := `{"name":"Save","label":"Save","n":1.50,"steps":["Save","x"],"errors":{"name":"Only 3 left","l":["Save"],"deep":{"x":"Save"}},` +
		`"records":[{"label":"Save","state":"Save","meta":{"label":"Save"}}],"o":[{"label":"Save \"q\""},{"label":"Customers"}],"message":null,"menu":[{"name":"Save","items":[{"name":"Save"}]}],"errors2":{"name":"Save"}}`
	want := `{"name":"Save","label":"حفظ","n":1.50,"steps":["حفظ","x"],"errors":{"name":"بقي 3 فقط","l":["Save"],"deep":{"x":"Save"}},` +
		`"records":[{"label":"Save","state":"حفظ","meta":{"label":"حفظ"}}],"o":[{"label":"Save \"q\""},{"label":"العملاء"}],"message":null,"menu":[{"name":"حفظ","items":[{"name":"Save"}]}],"errors2":{"name":"Save"}}`
	got := string(p.TranslateJSON("ar", []byte(in), what))
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if !json.Valid([]byte(got)) {
		t.Error("not JSON")
	}
	if got := string(p.TranslateJSON("en", []byte(in), what)); got != in {
		t.Error("English changed")
	}
	if got := string(p.TranslateJSON("ar", []byte(`{"label":"Sa`), what)); got != `{"label":"Sa` {
		t.Error("broken JSON changed")
	}
}

func BenchmarkTranslateJSON(b *testing.B) {
	p := NewPhrases().Add("ar", map[string]string{"Save": "حفظ", "Only {n} left": "بقي {n} فقط"})
	in := []byte(`[` + string(make([]byte, 0)) + `{"label":"Save","name":"abc"}]`)
	for b.Loop() {
		p.TranslateJSON("ar", in, JSONText{Keys: map[string]bool{"label": true}})
	}
}

func TestPhrasesPluralPlaceholders(t *testing.T) {
	p := NewPhrases()
	if err := p.AddJSON("ar", []byte(`{"{n} item{s}":"عدد العناصر: {n}"}`)); err != nil {
		t.Fatal(err)
	}
	if got := p.Translate("ar", "3 items") + p.Translate("ar", "1 item"); got != "عدد العناصر: 3عدد العناصر: 1" {
		t.Fatal(got)
	}
	if err := p.AddJSON("ar", []byte(`{"{n} item{s}":"عناصر"}`)); err == nil {
		t.Fatal("a lost {n} passed")
	}
}

func TestPhrasesWeakPatterns(t *testing.T) {
	p := NewPhrases().Add("ar", map[string]string{
		"{a} of {b}": "{a} من {b}", "By {a}": "بواسطة {a}", "{a}: {b}": "{a}: {b}", "Email": "البريد",
		"{a} is not an address": "{a} ليس عنوانًا", "A price": "سعر",
		"Due: {raw_what}":     "المستحق: {raw_what}",
		"{num_a} Dec {num_b}": "{num_a} ديسمبر {num_b}",
	})
	for in, want := range map[string]string{
		"3 of 12":                     "3 من 12",
		"A price of LKR 20.00":        "سعر من LKR 20.00",
		"By Nimal Bandara":            "بواسطة Nimal Bandara",
		"Email: a@b.co":               "البريد: a@b.co",
		"Terms of service":            "Terms of service",
		"By signing up you accept it": "By signing up you accept it",
		"Email: the service that delivers our messages":  "Email: the service that delivers our messages",
		"26 Dec 2026, 14:05":                             "26 ديسمبر 2026, 14:05",
		"Due: the goods that came back last week broken": "المستحق: the goods that came back last week broken",
		"In effect from 26 Dec 2026":                     "In effect from 26 Dec 2026",
		"what you wrote is not an address":               "what you wrote ليس عنوانًا",
	} {
		if got := p.Translate("ar", in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestTranslateJSONOnlyUnderNames(t *testing.T) {
	p := NewPhrases()
	p.Add("ar", map[string]string{"Edit": "تعديل"})
	what := JSONText{Keys: map[string]bool{"label": true}, Skip: map[string]bool{"records": true}, Only: map[string]bool{"pages.*": true}}
	in := `{"pages":{"records":{"actions":[{"label":"Edit"}]}},"records":[{"label":"Edit"}]}`
	want := `{"pages":{"records":{"actions":[{"label":"تعديل"}]}},"records":[{"label":"Edit"}]}`
	if got := string(p.TranslateJSON("ar", []byte(in), what)); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
