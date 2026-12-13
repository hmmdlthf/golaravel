package guide

import (
	"fmt"
	"strings"
)

var allowedVerbs = map[string][]string{
	KindText:     {DoFill},
	KindNumber:   {DoFill},
	KindDate:     {DoFill},
	KindTextarea: {DoFill},
	KindCustom:   {DoFill},
	KindSelect:   {DoChoose},
	KindRadio:    {DoChoose},
	KindCheckbox: {DoCheck, DoUncheck},
	KindButton:   {DoPress},
	KindLink:     {DoPress},
}

// CheckPage checks what a browser reported about a page. Too long labels,
// choices and status text are cut in place; control characters (newlines
// among them) in labels and choices become spaces; a private control loses
// its choices. Anything else out of line is refused with an error wrapping
// ErrBadPage.
func CheckPage(p *Page) error {
	if !strings.HasPrefix(p.Path, "/") || strings.ContainsAny(p.Path, "?#") {
		return fmt.Errorf("%w: path must start with / and carry no query or fragment", ErrBadPage)
	}
	if len(p.Controls) > MaxControls {
		return fmt.Errorf("%w: more than %d controls", ErrBadPage, MaxControls)
	}
	p.Status = cut(p.Status, MaxStatusRunes)
	p.Done = cleanDone(p.Done)
	seen := make(map[string]bool, len(p.Controls))
	for i := range p.Controls {
		c := &p.Controls[i]
		if c.Key == "" {
			return fmt.Errorf("%w: control %d has no key", ErrBadPage, i)
		}
		if seen[c.Key] {
			return fmt.Errorf("%w: key %s is reported twice", ErrBadPage, quote(c.Key))
		}
		if !ValidKey(c.Key) {
			return fmt.Errorf("%w: control key %s is not 1 to %d characters of A-Z a-z 0-9 _ . : -", ErrBadPage, quote(c.Key), MaxKeyRunes)
		}
		seen[c.Key] = true
		if _, ok := allowedVerbs[c.Kind]; !ok {
			return fmt.Errorf("%w: control %s has an unknown kind", ErrBadPage, quote(c.Key))
		}
		c.Label = cut(oneLine(c.Label), MaxLabelRunes)
		if c.Private {
			c.Choices = nil
			continue
		}
		if len(c.Choices) > MaxChoices {
			return fmt.Errorf("%w: control %s has more than %d choices", ErrBadPage, quote(c.Key), MaxChoices)
		}
		for j, ch := range c.Choices {
			c.Choices[j] = cut(oneLine(ch), MaxChoiceRunes)
		}
	}
	return nil
}

// CheckPlan checks a plan against the controls the page reported. Keys match
// exactly. Each error names the rule that broke and the control, without
// echoing long values, so it can be fed back to the planner.
func CheckPlan(mode string, controls []Control, p *Plan) error {
	if mode != ModeGuide && mode != ModeDo {
		return fmt.Errorf("unknown mode %s", quote(mode))
	}
	byKey := make(map[string]*Control, len(controls))
	for i := range controls {
		byKey[controls[i].Key] = &controls[i]
	}
	switch p.Result {
	case ResultSteps:
		if len(p.Need) > 0 || p.Say != "" {
			return fmt.Errorf("result steps must not carry need or say")
		}
		return checkSteps(byKey, p.Steps)
	case ResultNeed, ResultDone, ResultStuck:
		if len(p.Steps) > 0 {
			return fmt.Errorf("result %s must not carry steps", p.Result)
		}
	}
	switch p.Result {
	case ResultNeed:
		if mode == ModeGuide {
			return fmt.Errorf("result need is not allowed in guide mode")
		}
		if len(p.Need) == 0 {
			return fmt.Errorf("result need names no control")
		}
		named := make(map[string]bool, len(p.Need))
		for _, k := range p.Need {
			c := byKey[k]
			if c == nil {
				return fmt.Errorf("need names unknown control %s", quote(k))
			}
			if c.Private || c.Kind == KindCustom {
				return fmt.Errorf("need names private or custom control %s", quote(k))
			}
			if named[k] {
				return fmt.Errorf("need names control %s twice", quote(k))
			}
			named[k] = true
		}
		return nil
	case ResultDone:
		return nil
	case ResultStuck:
		if p.Say == "" {
			return fmt.Errorf("result stuck needs a say line")
		}
		if n := len([]rune(p.Say)); n > MaxSayRunes {
			return fmt.Errorf("stuck say is %d runes, limit %d", n, MaxSayRunes)
		}
		return nil
	}
	return fmt.Errorf("unknown result %s", quote(p.Result))
}

func checkSteps(byKey map[string]*Control, steps []Step) error {
	if len(steps) == 0 {
		return fmt.Errorf("result steps has no steps")
	}
	if len(steps) > MaxSteps {
		return fmt.Errorf("%d steps, limit %d", len(steps), MaxSteps)
	}
	for i, s := range steps {
		c := byKey[s.Control]
		if c == nil {
			return fmt.Errorf("step %d: unknown control %s", i+1, quote(s.Control))
		}
		if !verbFits(c.Kind, s.Do) {
			return fmt.Errorf("step %d: verb %s does not fit control %s of kind %s", i+1, quote(s.Do), quote(c.Key), c.Kind)
		}
		if s.Say == "" {
			return fmt.Errorf("step %d (%s): say is empty", i+1, quote(c.Key))
		}
		if n := len([]rune(s.Say)); n > MaxSayRunes {
			return fmt.Errorf("step %d (%s): say is %d runes, limit %d", i+1, quote(c.Key), n, MaxSayRunes)
		}
		if n := len([]rune(s.Value)); n > MaxValueRunes {
			return fmt.Errorf("step %d (%s): value is %d runes, limit %d", i+1, quote(c.Key), n, MaxValueRunes)
		}
		if (c.Private || c.Kind == KindCustom) && s.Value != "" {
			return fmt.Errorf("step %d: private or custom control %s must carry an empty value", i+1, quote(c.Key))
		}
		if s.Do == DoChoose && !c.Private && !contains(c.Choices, s.Value) {
			return fmt.Errorf("step %d: value for control %s is not one of its choices", i+1, quote(c.Key))
		}
	}
	return nil
}

func verbFits(kind, do string) bool { return contains(allowedVerbs[kind], do) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ValidKey reports whether k can be a control key: 1 to MaxKeyRunes (64)
// characters, each one of A-Z a-z 0-9 _ . : - (no spaces, no other
// punctuation, no non-ASCII).
func ValidKey(k string) bool {
	if k == "" || len(k) > MaxKeyRunes {
		return false
	}
	for i := 0; i < len(k); i++ {
		b := k[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9',
			b == '_', b == '.', b == ':', b == '-':
		default:
			return false
		}
	}
	return true
}

// cleanDone keeps the usable done keys, at most MaxDone of them.
func cleanDone(done []string) []string {
	if len(done) == 0 {
		return done
	}
	out := done[:0]
	for _, k := range done {
		if !ValidKey(k) {
			continue
		}
		if len(out) == MaxDone {
			break
		}
		out = append(out, k)
	}
	return out
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// quote shows a value in an error message, cut so a long one is not echoed.
func quote(s string) string { return fmt.Sprintf("%q", cut(s, 40)) }
