package sorting

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// token is a word of a name and where it is.
type token struct {
	fold     string
	from, to int
}

// fold is how words are compared.
func fold(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// tokenize splits a name into words: runs of letters, marks and digits, with
// the apostrophe of "men's" and the point of "1.5" inside.
func tokenize(s string) []token {
	var out []token
	start := -1
	var prev rune
	flush := func(to int) {
		if start >= 0 {
			out = append(out, token{fold: strings.ToLower(strings.ReplaceAll(s[start:to], "’", "'")), from: start, to: to})
			start = -1
		}
	}
	for i, size := 0, 0; i < len(s); i += size {
		var r rune
		r, size = utf8.DecodeRuneInString(s[i:])
		next, _ := utf8.DecodeRuneInString(s[i+size:])
		inside := wordRune(r) ||
			start >= 0 && (r == '\'' || r == '’') && unicode.IsLetter(prev) && unicode.IsLetter(next) ||
			start >= 0 && r == '.' && unicode.IsDigit(prev) && unicode.IsDigit(next)
		switch {
		case inside && start < 0:
			start = i
		case !inside:
			flush(i)
		}
		prev = r
	}
	flush(len(s))
	return out
}

// wordRune includes marks and joiners: Sinhala and Tamil vowel signs are
// marks, and Sinhala conjuncts use the zero-width joiner.
func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '\u200d' || r == '\u200c'
}

// phraseKey is a phrase's words with one space between them.
func phraseKey(s string) string {
	t := tokenize(s)
	w := make([]string, len(t))
	for i := range t {
		w[i] = t[i].fold
	}
	return strings.Join(w, " ")
}

// without is name with the words of cut taken out and what they leave behind
// tidied: "Acid Tee - (Black)" without Black is "Acid Tee".
func without(name string, toks []token, cut func(i int) bool) string {
	var b strings.Builder
	at := 0
	for i, t := range toks {
		b.WriteString(name[at:t.from])
		if !cut(i) {
			b.WriteString(name[t.from:t.to])
		}
		at = t.to
	}
	b.WriteString(name[at:])
	return tidy(b.String())
}

const separators = "-–—/|,_:;*·•+&."

// tidy drops empty brackets, separators with nothing on one side and double
// spaces.
func tidy(s string) string {
	for {
		before := s
		for _, pair := range []string{"()", "[]", "{}"} {
			for i := 0; i < len(s); i++ {
				if s[i] != pair[0] {
					continue
				}
				j := i + 1
				for j < len(s) && (s[j] == ' ' || strings.ContainsRune(separators, rune(s[j]))) {
					j++
				}
				if j < len(s) && s[j] == pair[1] {
					s = s[:i] + " " + s[j+1:]
				}
			}
		}
		// a separator that lost its neighbour: "Tee -  - Cotton", "(- Cotton)"
		words := strings.Fields(s)
		kept := words[:0]
		for _, w := range words {
			lone := strings.Trim(w, separators) == ""
			if lone && len(kept) > 0 && strings.Trim(kept[len(kept)-1], separators) == "" {
				continue
			}
			kept = append(kept, w)
		}
		s = strings.Trim(strings.Join(kept, " "), separators+" ")
		if s == before {
			return s
		}
	}
}
