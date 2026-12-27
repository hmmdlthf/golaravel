package translation

import (
	"bytes"
	"encoding/json"
	"strings"
)

// JSONText says which strings of a JSON document are wording to translate.
// Everything else, such as what people typed, is left as it is.
type JSONText struct {
	// Keys are the object keys whose string values are wording: "label",
	// "message". Lists of strings under them are wording too. "menu.name" is
	// the "name" of the object, or of the objects in the list, under "menu";
	// such a key counts inside skipped values too.
	Keys map[string]bool
	// Maps are the keys whose object's values are all wording, whatever
	// their own keys: "errors" {"email": "Enter an email"}. Lists under them
	// are not.
	Maps map[string]bool
	// Skip are the keys whose whole value is data: "records".
	Skip map[string]bool
	// Only names a key inside a skipped value whose value is looked at
	// again: "fields" in {"record": {"fields": ...}}. "pages.*" is every key
	// right under "pages", for objects keyed by names an app picks: a page
	// called "records" is no record.
	Only map[string]bool
}

type jsonScope struct {
	array   bool
	wantKey bool
	key     string
	in      string // the key this object, or the list it is in, is under
	skip    bool   // the values in here are data
	all     bool   // the values in here are wording
}

// keyed reports whether the value at an object's current key is wording.
func (t JSONText) keyed(s jsonScope, skip bool) bool {
	return !skip && t.Keys[s.key] || s.in != "" && t.Keys[s.in+"."+s.key]
}

// TranslateJSON translates the wording of a JSON document, keeping the rest
// byte for byte. Invalid JSON is returned as it is.
func (p *Phrases) TranslateJSON(locale string, data []byte, what JSONText) []byte {
	if !p.Has(locale) || !json.Valid(data) {
		return data
	}
	var out bytes.Buffer
	out.Grow(len(data) + len(data)/4)
	var stack []jsonScope
	top := func() *jsonScope {
		if len(stack) == 0 {
			return &jsonScope{}
		}
		return &stack[len(stack)-1]
	}
	open := func(array bool) {
		parent := *top()
		s := jsonScope{array: array, wantKey: !array}
		if parent.array || len(stack) == 0 {
			s.skip, s.all, s.in = parent.skip, parent.all && array, parent.in
		} else {
			s.in = parent.key
			s.skip = (parent.skip || what.Skip[parent.key]) && !what.Only[parent.key] && (parent.in == "" || !what.Only[parent.in+".*"])
			switch {
			case array:
				s.all = what.keyed(parent, s.skip)
			default:
				s.all = !s.skip && what.Maps[parent.key]
			}
		}
		stack = append(stack, s)
	}
	for i := 0; i < len(data); {
		c := data[i]
		switch c {
		case '{', '[':
			open(c == '[')
			out.WriteByte(c)
			i++
		case '}', ']':
			stack = stack[:len(stack)-1]
			out.WriteByte(c)
			i++
		case ',':
			if s := top(); !s.array {
				s.wantKey = true
			}
			out.WriteByte(c)
			i++
		case ':':
			top().wantKey = false
			out.WriteByte(c)
			i++
		case '"':
			end := i + 1
			for data[end] != '"' {
				if data[end] == '\\' {
					end++
				}
				end++
			}
			raw := data[i : end+1]
			i = end + 1
			s := top()
			if s.wantKey {
				_ = json.Unmarshal(raw, &s.key)
				out.Write(raw)
				continue
			}
			if !s.all && (s.array || !what.keyed(*s, s.skip || what.Skip[s.key])) {
				out.Write(raw)
				continue
			}
			var text string
			if json.Unmarshal(raw, &text) != nil {
				out.Write(raw)
				continue
			}
			to, ok := p.Lookup(locale, text)
			if !ok {
				out.Write(raw)
				continue
			}
			var enc bytes.Buffer
			e := json.NewEncoder(&enc)
			e.SetEscapeHTML(false)
			_ = e.Encode(to)
			out.WriteString(strings.TrimRight(enc.String(), "\n"))
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.Bytes()
}
