package translation

import (
	"reflect"
	"strings"
	"testing"
)

func htmlPhrases() *Phrases {
	return NewPhrases().Add("ar", map[string]string{
		"Features":                     "المزايا",
		"Sign up":                      "سجّل",
		"Read the <1>terms</1> first.": "اقرأ <1>الشروط</1> أولًا.",
		"One<1/>two":                   "واحد<1/>اثنان",
		"{n} shops":                    "{n} متاجر",
		"Search products":              "ابحث عن المنتجات",
		"Broken <1>tag</1>":            "وسم مكسور",
		"Broken":                       "مكسور",
		"Tom & Co":                     "توم & شركاه",
		"Hello {name},":                "مرحبًا {name}،",
		"Your workspace is ready.":     "مساحة عملك جاهزة.",
		"I accept the <1>terms</1>.":   "أوافق على <1>الشروط</1>.",
	})
}

func TestTranslateHTML(t *testing.T) {
	p := htmlPhrases()
	for in, want := range map[string]string{
		`<html lang="en"><title>Features</title>`:                                              `<html lang="ar" dir="rtl"><title>المزايا</title>`,
		`<a href="/f">Features</a>`:                                                            `<a href="/f">المزايا</a>`,
		`<nav><a href="/f">Features</a> <a href="/s">Sign up</a></nav>`:                        `<nav><a href="/f">المزايا</a> <a href="/s">سجّل</a></nav>`,
		"<p>Read the\n <a href=\"/t?a=1&amp;b=2\">terms</a> first.</p>":                        `<p>اقرأ <a href="/t?a=1&amp;b=2">الشروط</a> أولًا.</p>`,
		`<p>One<br>two</p>`:                                                                    `<p>واحد<br>اثنان</p>`,
		`<p><b>12</b></p><p>12 shops</p>`:                                                      `<p><b>12</b></p><p>12 متاجر</p>`,
		`<input placeholder="Search products" value="Features">`:                               `<input placeholder="ابحث عن المنتجات" value="Features">`,
		`<input type="submit" value="Sign up">`:                                                `<input type="submit" value="سجّل">`,
		`<meta name="description" content="Features">`:                                         `<meta name="description" content="المزايا">`,
		`<meta name="theme" content="Features">`:                                               `<meta name="theme" content="Features">`,
		`<p>Broken <b>tag</b></p>`:                                                             `<p>مكسور <b>tag</b></p>`,
		`<p>Tom &amp; Co</p>`:                                                                  `<p>توم &amp; شركاه</p>`,
		`<script>var a = "Features"</script><pre>Features</pre>`:                               `<script>var a = "Features"</script><pre>Features</pre>`,
		`<h1 translate="no">Features <i>x</i></h1><p>Features</p>`:                             `<h1 translate="no">Features <i>x</i></h1><p>المزايا</p>`,
		`<label><input type="checkbox" name="x"> I accept the <a href="/t">terms</a>.</label>`: `<label><input type="checkbox" name="x"> أوافق على <a href="/t">الشروط</a>.</label>`,
		`<option selected>Features</option><option value="f">Features</option>`:                `<option selected value="Features">المزايا</option><option value="f">المزايا</option>`,
		`<p>Not known</p><!-- Features -->`:                                                    `<p>Not known</p><!-- Features -->`,
	} {
		if got := string(p.TranslateHTML("ar", []byte(in))); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
		if got := string(p.TranslateHTML("de", []byte(in))); got != in {
			t.Errorf("a language without phrases changed %s", in)
		}
	}
}

func TestTranslateHTMLEscapes(t *testing.T) {
	p := htmlPhrases()
	got := string(p.TranslateHTML("ar", []byte(`<p>Hello &lt;script&gt;x&lt;/script&gt;,</p>`)))
	if strings.Contains(got, "<script>") || !strings.Contains(got, "مرحبًا") {
		t.Errorf("a name in a phrase came out as %s", got)
	}
	got = string(p.TranslateHTML("ar", []byte(`<p>Hello &lt;1&gt; <b>you</b>,</p>`)))
	if strings.Count(got, "<b>") != 1 {
		t.Errorf("text that looks like a marker: %s", got)
	}
}

func TestMissingHTML(t *testing.T) {
	got := htmlPhrases().MissingHTML("ar", []byte(`<p>Features</p><p>Pay <b>now</b> or later</p><p>12.50</p><img alt="A shop">`))
	want := []string{"Pay <1>now</1> or later", "A shop"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTranslateText(t *testing.T) {
	got := htmlPhrases().TranslateText("ar", "Hello Sam,\n\nYour workspace is ready.\nhttps://example.com\n\nBye")
	want := "مرحبًا Sam،\n\nمساحة عملك جاهزة.\nhttps://example.com\n\nBye"
	if got != want {
		t.Errorf("got %q", got)
	}
}

func TestTranslateTextKeepsToItsLine(t *testing.T) {
	p := NewPhrases().Add("ar", map[string]string{
		"Hello {raw_name},":                   "مرحبًا {raw_name}،",
		"{raw_by} would like you to join us.": "يسعد {raw_by} أن تنضم إلينا.",
		"Pay online: {raw_link}":              "الدفع: {raw_link}",
	})
	for in, want := range map[string]string{
		"Hello little shop,\n\nSam would like you to join us.": "مرحبًا little shop،\n\nيسعد Sam أن تنضم إلينا.",
		"Pay online: https://x.test\nHello Sam,":               "الدفع: https://x.test\nمرحبًا Sam،",
	} {
		if got := p.TranslateText("ar", in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}
