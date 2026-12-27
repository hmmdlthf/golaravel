package translation

import (
	"bytes"
	"html"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

// Tags that sit inside a sentence. A sentence with them is one phrase, with
// <1>, <2>… for the tags in the order they open:
//
//	Read the <a href="/terms">terms</a> first.   "Read the <1>terms</1> first."
//	One<br>two                                   "One<1/>two"
var inlineTags = set("a", "abbr", "b", "bdi", "bdo", "br", "cite", "code", "em", "i", "img", "input", "kbd", "mark",
	"q", "s", "small", "span", "strong", "sub", "sup", "svg", "time", "u", "wbr")

var voidTags = set("area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr")

// Tags whose text is not wording.
var opaqueTags = set("script", "style", "code", "pre", "svg", "textarea", "kbd", "noscript", "template")

var (
	textAttrs = set("title", "alt", "placeholder", "aria-label", "data-text")
	metaTexts = set("description", "og:title", "og:description", "twitter:title", "twitter:description")

	markerRe = regexp.MustCompile(`</?\d+/?>`)
	spaceRe  = regexp.MustCompile(`\s+`)
	letterRe = regexp.MustCompile(`\pL`)
)

func set(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// htmlPart is a piece of a page: a tag as it was written, or text.
type htmlPart struct {
	raw    string
	text   string // unescaped, of a text
	isText bool
	name   string
	end    bool
	void   bool // a tag with no end, or a whole element that is left alone
	inline bool
	attrs  []xhtml.Attribute
}

// TranslateHTML translates the text of a page or of a piece of HTML, and
// the attributes people read (title, alt, placeholder, aria-label, a
// button's value, a page's description). The <html> tag gets the language
// and its direction. Elements with translate="no", and what is in script,
// style, code and pre, are left as they are.
//
// A sentence with tags in it is one phrase: "Read the <1>terms</1> first."
// Without a translation for the whole, its pieces are looked up one by one.
func (p *Phrases) TranslateHTML(locale string, page []byte) []byte {
	if !p.Has(locale) {
		return page
	}
	return walkHTML(page, locale, func(s string) (string, bool) { return p.Lookup(locale, s) })
}

// MissingHTML returns the texts of a page that have no translation in
// locale, as they should be written in the language's file.
func (p *Phrases) MissingHTML(locale string, page []byte) []string {
	var out []string
	seen := map[string]bool{}
	walkHTML(page, locale, func(s string) (string, bool) {
		if to, ok := p.Lookup(locale, s); ok {
			return to, true
		}
		if !letterRe.MatchString(markerRe.ReplaceAllString(s, "")) || onlyTags(s) {
			return s, false // its pieces are asked for next
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
		return s, true // reported whole, not again in pieces
	})
	return out
}

// onlyTags reports a run with all its text inside tags of their own, such as
// a row of links: "<1>One</1> <2>Two</2>".
func onlyTags(s string) bool {
	depth, at := 0, 0
	marks := markerRe.FindAllStringIndex(s, -1)
	for _, m := range marks {
		if depth == 0 && letterRe.MatchString(s[at:m[0]]) {
			return false
		}
		switch mark := s[m[0]:m[1]]; {
		case strings.HasPrefix(mark, "</"):
			depth--
		case !strings.HasSuffix(mark, "/>"):
			depth++
		}
		at = m[1]
	}
	return len(marks) > 0 && !letterRe.MatchString(s[at:])
}

func walkHTML(page []byte, locale string, look func(string) (string, bool)) []byte {
	parts := htmlParts(page)
	var out bytes.Buffer
	out.Grow(len(page) + len(page)/4)
	for i := 0; i < len(parts); {
		if !parts[i].isText && !parts[i].inline {
			if parts[i].name == "option" && !parts[i].end && i+1 < len(parts) && parts[i+1].isText {
				keepValue(&parts[i], parts[i+1].text)
			}
			out.WriteString(tagWith(parts[i], locale, look))
			i++
			continue
		}
		j := i
		for j < len(parts) && (parts[j].isText || parts[j].inline) {
			j++
		}
		writeRun(&out, parts[i:j], locale, look)
		i = j
	}
	return out.Bytes()
}

// keepValue gives an <option> that has no value its text as the value: a form
// sends the same in every language.
func keepValue(o *htmlPart, text string) {
	for _, a := range o.attrs {
		if a.Key == "value" {
			return
		}
	}
	text = strings.TrimSpace(spaceRe.ReplaceAllString(text, " "))
	o.raw = strings.TrimSuffix(o.raw, ">") + ` value="` + html.EscapeString(text) + `">`
}

// writeRun writes a run of text and inline tags, translated.
func writeRun(out *bytes.Buffer, run []htmlPart, locale string, look func(string) (string, bool)) {
	// what surrounds the sentence: space, and tags with no text before or
	// after them
	first, last := -1, -1
	for i, r := range run {
		if r.isText && strings.TrimSpace(r.text) != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		for _, r := range run {
			out.WriteString(tagWith(r, locale, look))
		}
		return
	}
	first, last = widen(run, first, last)
	for _, r := range run[:first] {
		out.WriteString(tagWith(r, locale, look))
	}
	if to, ok := sentence(run[first:last+1], locale, look); ok {
		out.WriteString(to)
	} else {
		for _, r := range run[first : last+1] {
			if !r.isText {
				out.WriteString(tagWith(r, locale, look))
				continue
			}
			out.WriteString(textWith(r, look))
		}
	}
	for _, r := range run[last+1:] {
		out.WriteString(tagWith(r, locale, look))
	}
}

// widen takes in the tags whose other half is in the sentence.
func widen(run []htmlPart, first, last int) (int, int) {
	for {
		depth, low := 0, 0
		for _, r := range run[first : last+1] {
			if r.isText || r.void {
				continue
			}
			if r.end {
				depth--
			} else {
				depth++
			}
			low = min(low, depth)
		}
		switch {
		case low < 0 && first > 0:
			first--
		case depth > 0 && last < len(run)-1:
			last++
		default:
			return first, last
		}
	}
}

// sentence translates a run as one phrase.
func sentence(run []htmlPart, locale string, look func(string) (string, bool)) (string, bool) {
	var key strings.Builder
	tags := map[string]string{} // marker → tag
	var open []int
	n := 0
	for _, r := range run {
		switch {
		case r.isText:
			if strings.ContainsAny(r.text, "<>") && markerRe.MatchString(r.text) {
				return "", false
			}
			key.WriteString(r.text)
			continue
		case r.void:
			n++
			m := "<" + strconv.Itoa(n) + "/>"
			tags[m] = tagWith(r, locale, look)
			key.WriteString(m)
		case r.end:
			if len(open) == 0 {
				return "", false
			}
			m := "</" + strconv.Itoa(open[len(open)-1]) + ">"
			open = open[:len(open)-1]
			tags[m] = r.raw
			key.WriteString(m)
		default:
			n++
			open = append(open, n)
			m := "<" + strconv.Itoa(n) + ">"
			tags[m] = tagWith(r, locale, look)
			key.WriteString(m)
		}
	}
	if len(open) > 0 {
		return "", false
	}
	whole := key.String()
	text := strings.TrimSpace(spaceRe.ReplaceAllString(whole, " "))
	// a sentence that is all inside one tag is the tag's text
	if outer := "<1>"; strings.HasPrefix(text, outer) && strings.HasSuffix(text, "</1>") {
		inner := text[len(outer) : len(text)-len("</1>")]
		if !strings.Contains(inner, "<") {
			to, ok := look(strings.TrimSpace(inner))
			if !ok {
				return "", false
			}
			return tags[outer] + html.EscapeString(to) + tags["</1>"], true
		}
	}
	to, ok := look(text)
	if !ok {
		return "", false
	}
	// every tag has to be there, once, and opened before it is closed
	marks := markerRe.FindAllStringIndex(to, -1)
	if len(marks) != len(tags) {
		return "", false
	}
	var out strings.Builder
	used := map[string]bool{}
	at := 0
	for _, m := range marks {
		mark := to[m[0]:m[1]]
		tag, known := tags[mark]
		if !known || used[mark] || strings.HasPrefix(mark, "</") && !used["<"+mark[2:]] {
			return "", false
		}
		used[mark] = true
		out.WriteString(html.EscapeString(to[at:m[0]]))
		out.WriteString(tag)
		at = m[1]
	}
	out.WriteString(html.EscapeString(to[at:]))
	lead := whole[:len(whole)-len(strings.TrimLeft(whole, " \t\r\n"))]
	trail := whole[len(strings.TrimRight(whole, " \t\r\n")):]
	return lead + out.String() + trail, true
}

// textWith is one text of a run, on its own.
func textWith(r htmlPart, look func(string) (string, bool)) string {
	trimmed := strings.TrimSpace(r.text)
	if trimmed == "" {
		return r.raw
	}
	to, ok := look(spaceRe.ReplaceAllString(trimmed, " "))
	if !ok {
		return r.raw
	}
	i := strings.Index(r.text, trimmed)
	return r.text[:i] + html.EscapeString(to) + r.text[i+len(trimmed):]
}

// tagWith is a tag with its readable attributes translated.
func tagWith(r htmlPart, locale string, look func(string) (string, bool)) string {
	if r.isText {
		return r.raw
	}
	if r.end || r.name == "" {
		return r.raw
	}
	attr := func(name string) string {
		for _, a := range r.attrs {
			if a.Key == name {
				return a.Val
			}
		}
		return ""
	}
	if attr("translate") == "no" {
		return r.raw
	}
	changed := false
	attrs := append([]xhtml.Attribute(nil), r.attrs...)
	setAttr := func(name, val string) {
		changed = true
		for i := range attrs {
			if attrs[i].Key == name {
				attrs[i].Val = val
				return
			}
		}
		attrs = append(attrs, xhtml.Attribute{Key: name, Val: val})
	}
	if r.name == "html" {
		setAttr("lang", locale)
		setAttr("dir", Direction(locale))
	}
	for _, a := range r.attrs {
		readable := textAttrs[a.Key]
		switch {
		case r.name == "meta" && a.Key == "content":
			readable = metaTexts[attr("name")] || metaTexts[attr("property")]
		case r.name == "input" && a.Key == "value":
			t := strings.ToLower(attr("type"))
			readable = t == "submit" || t == "button" || t == "reset"
		}
		if !readable || a.Val == "" {
			continue
		}
		if to, ok := look(a.Val); ok && to != a.Val {
			setAttr(a.Key, to)
		}
	}
	if !changed {
		return r.raw
	}
	var b strings.Builder
	b.WriteString("<" + r.name)
	for _, a := range attrs {
		b.WriteString(" " + a.Key)
		b.WriteString(`="` + html.EscapeString(a.Val) + `"`)
	}
	b.WriteString(">")
	// an element that was left alone keeps what is in it
	if r.void && !voidTags[r.name] {
		if i := strings.IndexByte(r.raw, '>'); i >= 0 {
			b.WriteString(r.raw[i+1:])
		}
	}
	return b.String()
}

// htmlParts splits a page. An element that is left alone is one part.
func htmlParts(page []byte) []htmlPart {
	z := xhtml.NewTokenizer(bytes.NewReader(page))
	var parts []htmlPart
	for {
		tt := z.Next()
		raw := string(z.Raw())
		if tt == xhtml.ErrorToken {
			if raw != "" {
				parts = append(parts, htmlPart{raw: raw})
			}
			return parts
		}
		switch tt {
		case xhtml.TextToken:
			parts = append(parts, htmlPart{raw: raw, text: html.UnescapeString(raw), isText: true})
		case xhtml.EndTagToken:
			t := z.Token()
			parts = append(parts, htmlPart{raw: raw, name: t.Data, end: true, inline: inlineTags[t.Data]})
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			t := z.Token()
			part := htmlPart{raw: raw, name: t.Data, attrs: t.Attr, inline: inlineTags[t.Data],
				void: voidTags[t.Data] || tt == xhtml.SelfClosingTagToken}
			if !part.void && (opaqueTags[t.Data] || leftAlone(t.Attr)) {
				// up to its end tag
				depth := 1
				for depth > 0 {
					tt := z.Next()
					raw := string(z.Raw())
					part.raw += raw
					if tt == xhtml.ErrorToken {
						break
					}
					name, _ := z.TagName()
					if string(name) != part.name {
						continue
					}
					switch tt {
					case xhtml.StartTagToken:
						depth++
					case xhtml.EndTagToken:
						depth--
					}
				}
				part.void = true
			}
			parts = append(parts, part)
		default: // comments, the doctype
			parts = append(parts, htmlPart{raw: raw})
		}
	}
}

func leftAlone(attrs []xhtml.Attribute) bool {
	for _, a := range attrs {
		if a.Key == "translate" && a.Val == "no" {
			return true
		}
	}
	return false
}

// TranslateText translates a text of several paragraphs, such as an email:
// as a whole when it is a phrase, or else paragraph by paragraph, or else line
// by line. A placeholder never takes more than its own line.
func (p *Phrases) TranslateText(locale, text string) string {
	if !p.Has(locale) {
		return text
	}
	for _, sep := range []string{"", "\n\n", "\n"} {
		if sep == "" {
			if strings.Contains(strings.TrimSpace(text), "\n") {
				if to, ok := p.exactly(locale, text); ok {
					return to
				}
			} else if to, ok := p.Lookup(locale, text); ok {
				return to
			}
			continue
		}
		if !strings.Contains(text, sep) {
			continue
		}
		pieces := strings.Split(text, sep)
		for i, piece := range pieces {
			pieces[i] = p.TranslateText(locale, piece)
		}
		return strings.Join(pieces, sep)
	}
	return text
}
