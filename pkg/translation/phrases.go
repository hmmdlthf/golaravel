package translation

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Phrases translates whole pieces of English text by the English itself, for
// programs whose wording is written in the code: labels, messages, headings.
// Nothing has to be wrapped or given a key; text without a translation stays
// English.
//
// A phrase can hold placeholders. They match any text, so messages made with
// fmt.Sprintf translate too:
//
//	"Only {n} left"                "بقي {n} فقط"
//	"{name} is already in use"     "{name} مستخدم من قبل"
//
// What a placeholder matched is translated itself when it is a phrase, so
// "Search customers" can be "Search {what}" and "customers". Patterns whose
// name starts with "raw" are put back as they are: {raw}, {raw_name}.
//
// {num} and names starting with "num_" are for digits only: "{num} Dec".
//
// A pattern that says little, such as "{a} of {b}", only takes values that
// look like names or numbers, or that are phrases themselves. A {raw_...}
// right after a label, "Reason: {raw_text}", takes anything.
//
// Safe for use by many goroutines.
type Phrases struct {
	mu      sync.RWMutex
	locales map[string]*phraseBook
}

type phraseBook struct {
	exact    map[string]string
	patterns []phrasePattern // most literal text first
	// index is the patterns by the first byte of their text; those that
	// start with a placeholder are under 0
	index map[byte][]int
	dirty bool
}

type phrasePattern struct {
	english string
	re      *regexp.Regexp
	names   []string
	to      string
	literal int
	words   int    // letters of the text around the placeholders
	labels  []bool // "Reason: {raw_text}": that placeholder takes anything
	prefix  string
	suffix  string
}

var phrasePlaceholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// NewPhrases returns an empty dictionary.
func NewPhrases() *Phrases { return &Phrases{locales: map[string]*phraseBook{}} }

// Add adds or replaces phrases of a language, by their English.
func (p *Phrases) Add(locale string, lines map[string]string) *Phrases {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.locales[locale]
	if b == nil {
		b = &phraseBook{exact: map[string]string{}}
		p.locales[locale] = b
	}
	for en, to := range lines {
		if en != "" && to != "" {
			b.exact[en] = to
		}
	}
	b.dirty = true
	return p
}

// AddJSON adds phrases from a flat JSON object, {"English": "translation"}.
// A translation that loses or invents a placeholder is an error, except that
// {s} and names ending in _s, which hold the ending or verb of an English
// plural ("item{s}"), can be left out.
func (p *Phrases) AddJSON(locale string, data []byte) error {
	var lines map[string]string
	if err := json.Unmarshal(data, &lines); err != nil {
		return fmt.Errorf("translation: phrases of %s: %w", locale, err)
	}
	for en, to := range lines {
		if a, b := placeholderNames(en), placeholderNames(to); a != b && a != placeholderNames(to+pluralNames(en)) {
			return fmt.Errorf("translation: phrases of %s: %q has placeholders [%s], its translation [%s]", locale, en, a, b)
		}
	}
	p.Add(locale, lines)
	return nil
}

// AddFS adds every <dir>/<locale>.json, and <dir>/<locale>/*.json, of fsys.
func (p *Phrases) AddFS(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".json" {
			return err
		}
		locale := strings.TrimSuffix(path.Base(name), ".json")
		if parent := path.Dir(name); parent != path.Clean(dir) {
			locale = path.Base(parent)
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		if err := p.AddJSON(locale, data); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	})
}

func placeholderNames(s string) string {
	seen := map[string]bool{}
	names := []string{}
	for _, m := range phrasePlaceholder.FindAllStringSubmatch(s, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

// pluralNames are the plural placeholders of s.
func pluralNames(s string) string {
	var out strings.Builder
	for _, m := range phrasePlaceholder.FindAllStringSubmatch(s, -1) {
		if isPlural(m[1]) {
			out.WriteString(m[0])
		}
	}
	return out.String()
}

func isNumber(name string) bool { return name == "num" || strings.HasPrefix(name, "num_") }

func isPlural(name string) bool { return name == "s" || strings.HasSuffix(name, "_s") }

// Has reports whether a language has any phrases ("ar-SA" uses "ar").
func (p *Phrases) Has(locale string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.book(locale) != nil
}

func (p *Phrases) book(locale string) *phraseBook {
	if b := p.locales[locale]; b != nil {
		return b
	}
	if i := strings.IndexAny(locale, "-_"); i > 0 {
		return p.locales[locale[:i]]
	}
	return nil
}

// Locales are the languages with phrases, in order.
func (p *Phrases) Locales() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.locales))
	for loc := range p.locales {
		out = append(out, loc)
	}
	sort.Strings(out)
	return out
}

// Lines returns a copy of a language's phrases.
func (p *Phrases) Lines(locale string) map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := map[string]string{}
	if b := p.book(locale); b != nil {
		for k, v := range b.exact {
			out[k] = v
		}
	}
	return out
}

// Translate returns text in locale, or text itself without a translation.
func (p *Phrases) Translate(locale, text string) string {
	out, _ := p.Lookup(locale, text)
	return out
}

// Lookup is Translate that also reports whether there was a translation.
// Space around the text is kept.
func (p *Phrases) Lookup(locale, text string) (string, bool) {
	if text == "" {
		return text, false
	}
	p.mu.RLock()
	b := p.book(locale)
	if b != nil && b.dirty {
		p.mu.RUnlock()
		p.mu.Lock()
		if b.dirty {
			b.compile()
		}
		p.mu.Unlock()
		p.mu.RLock()
	}
	defer p.mu.RUnlock()
	if b == nil {
		return text, false
	}
	return b.lookup(text, 0)
}

// exactly is Lookup without placeholders.
func (p *Phrases) exactly(locale, text string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	b := p.book(locale)
	if b == nil {
		return text, false
	}
	to, ok := b.exact[text]
	return to, ok
}

// maxPhrase is the longest text patterns are tried on.
const maxPhrase = 1000

func (b *phraseBook) lookup(text string, depth int) (string, bool) {
	if to, ok := b.exact[text]; ok {
		return to, true
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text, false
	}
	if trimmed != text {
		if to, ok := b.lookup(trimmed, depth); ok {
			i := strings.Index(text, trimmed)
			return text[:i] + to + text[i+len(trimmed):], true
		}
		return text, false
	}
	if depth > 2 || len(text) > maxPhrase {
		return text, false
	}
	// both lists have the patterns that say more first
	own, open := b.index[text[0]], b.index[0]
	for len(own)+len(open) > 0 {
		var i int
		if len(open) == 0 || len(own) > 0 && own[0] < open[0] {
			i, own = own[0], own[1:]
		} else {
			i, open = open[0], open[1:]
		}
		pt := &b.patterns[i]
		if !strings.HasPrefix(text, pt.prefix) || !strings.HasSuffix(text, pt.suffix) {
			continue
		}
		m := pt.re.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		args, fits := map[string]string{}, true
		for i, name := range pt.names {
			v, known := m[i+1], false
			if !strings.HasPrefix(name, "raw") {
				v, known = b.lookup(v, depth+1)
			}
			if !known && !isPlural(name) && !pt.labels[i] && !pt.takes(v) {
				fits = false
				break
			}
			args[name] = v
		}
		if !fits {
			continue
		}
		return phrasePlaceholder.ReplaceAllStringFunc(pt.to, func(s string) string {
			return args[s[1:len(s)-1]]
		}), true
	}
	return text, false
}

// takes reports whether a value without a translation can stand in the
// pattern. "{a} of {b}" is for "3 of 12" and "a photo of Tea", not for any
// sentence with "of" in it: the less a pattern says itself, the more its
// values have to look like names and numbers.
func (pt *phrasePattern) takes(value string) bool {
	words := strings.Fields(value)
	switch {
	case pt.words >= 16:
		return true
	case pt.words >= 7:
		return len(words) <= 10
	}
	if len(words) > 5 {
		return false
	}
	for _, w := range words {
		// a lower case word is part of a sentence, not a name
		if len(w) > 2 && strings.Trim(w, "abcdefghijklmnopqrstuvwxyz'’,.;:") == "" {
			return false
		}
	}
	return true
}

// compile builds the patterns of the phrases with placeholders.
func (b *phraseBook) compile() {
	b.patterns, b.index = nil, map[byte][]int{}
	for en, to := range b.exact {
		locs := phrasePlaceholder.FindAllStringSubmatchIndex(en, -1)
		if len(locs) == 0 {
			continue
		}
		pt := phrasePattern{english: en, to: to, prefix: en[:locs[0][0]], suffix: en[locs[len(locs)-1][1]:]}
		var re strings.Builder
		re.WriteString(`(?s)^`)
		at := 0
		for _, l := range locs {
			re.WriteString(regexp.QuoteMeta(en[at:l[0]]))
			if isPlural(en[l[2]:l[3]]) {
				re.WriteString(`([a-z' ]{0,8}?)`) // "1 item", "2 items"
			} else if isNumber(en[l[2]:l[3]]) {
				re.WriteString(`([0-9][0-9 .,:/–-]*?)`)
			} else {
				re.WriteString(`(.+?)`)
			}
			pt.literal += l[0] - at
			pt.names = append(pt.names, en[l[2]:l[3]])
			pt.labels = append(pt.labels, strings.HasPrefix(en[l[2]:l[3]], "raw") && l[0] > 4 &&
				(strings.HasSuffix(en[:l[0]], ": ") || len(locs) == 1 && en[l[1]:] == ",")) // "Hello {raw_name},"
			at = l[1]
		}
		re.WriteString(regexp.QuoteMeta(en[at:]) + `$`)
		pt.literal += len(en) - at
		if strings.TrimSpace(phrasePlaceholder.ReplaceAllString(en, "")) == "" {
			continue // would match everything
		}
		for _, r := range phrasePlaceholder.ReplaceAllString(en, "") {
			if unicode.IsLetter(r) {
				pt.words++
			}
		}
		pt.re = regexp.MustCompile(re.String())
		b.patterns = append(b.patterns, pt)
	}
	sort.Slice(b.patterns, func(i, j int) bool {
		x, y := b.patterns[i], b.patterns[j]
		if x.literal != y.literal {
			return x.literal > y.literal
		}
		return x.english < y.english
	})
	for i, pt := range b.patterns {
		var key byte
		if pt.prefix != "" {
			key = pt.prefix[0]
		}
		b.index[key] = append(b.index[key], i)
	}
	b.dirty = false
}
