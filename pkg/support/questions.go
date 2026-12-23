package support

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

// Question is one question the assistant asks, with the answers a client can
// offer as buttons. The user may always type another answer.
type Question struct {
	Text     string   `json:"text"`
	Options  []string `json:"options"`  // empty: the user types the answer
	Multiple bool     `json:"multiple"` // several options may be chosen
}

const (
	maxQuestions     = 6
	maxOptions       = 8
	maxQuestionRunes = 300
	maxOptionRunes   = 100

	optionMark   = "- " // one of the options may be chosen
	multipleMark = "☐ " // several of the options may be chosen
)

// askTool lets the assistant ask its questions with answers to choose from.
// Calling it ends the turn: the questions are the reply.
var askTool = ai.Tool{
	Name:        "ask_user",
	Description: "Ask the user the questions you still need answered. They are shown one at a time with the options as buttons, and the user can also type an answer. This is your reply for the turn: write nothing after it.",
	Schema: objectSchema(map[string]any{
		"intro": stringProp("One short sentence shown before the questions, in the user's language. Optional."),
		"questions": map[string]any{
			"type": "array", "minItems": 1, "maxItems": maxQuestions,
			"items": objectSchema(map[string]any{
				"question": stringProp("The question, in the user's language."),
				"options": map[string]any{
					"type": "array", "maxItems": maxOptions, "items": map[string]any{"type": "string"},
					"description": "Two to six short likely answers, in the user's language. Leave out only when you cannot guess any.",
				},
				"multiple": map[string]any{"type": "boolean", "description": "True when several options can be chosen together."},
			}, "question"),
		},
	}, "questions"),
}

// oneLine joins s into one line of at most n runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
	}
	return s
}

func isQuestion(s string) bool { return strings.HasSuffix(s, "?") || strings.HasSuffix(s, "؟") }

// cleanOption drops the mark a model may put before an option itself.
func cleanOption(s string) string {
	s = oneLine(s, maxOptionRunes)
	for _, mark := range []string{optionMark, multipleMark} {
		s = strings.TrimPrefix(s, mark)
	}
	return strings.TrimSpace(s)
}

// questions reads the arguments of ask_user. Every returned question ends
// with a question mark, so ParseQuestions finds it again in the stored text.
func (a *args) questions(name string) []Question {
	list, ok := a.m[name].([]any)
	if !ok || len(list) == 0 {
		a.problems = append(a.problems, fmt.Sprintf("argument %q must be a list of questions", name))
		return nil
	}
	if len(list) > maxQuestions {
		a.problems = append(a.problems, fmt.Sprintf("ask at most %d questions", maxQuestions))
		return nil
	}
	out := make([]Question, 0, len(list))
	for i, v := range list {
		m, ok := v.(map[string]any)
		if !ok {
			a.problems = append(a.problems, fmt.Sprintf("question %d must be an object", i+1))
			continue
		}
		in := &args{m: m}
		q := Question{Text: in.str("question"), Options: []string{}, Multiple: in.optBool("multiple")}
		seen := map[string]bool{}
		if raw, given := m["options"]; given && raw != nil {
			opts, ok := raw.([]any)
			if !ok {
				in.problems = append(in.problems, `argument "options" must be a list of strings`)
			}
			for _, o := range opts {
				s, ok := o.(string)
				if !ok {
					in.problems = append(in.problems, `argument "options" must be a list of strings`)
					break
				}
				if s = cleanOption(s); s != "" && !seen[strings.ToLower(s)] && len(q.Options) < maxOptions {
					seen[strings.ToLower(s)] = true
					q.Options = append(q.Options, s)
				}
			}
		}
		if err := in.err(); err != nil {
			a.problems = append(a.problems, fmt.Sprintf("question %d: %s", i+1, err))
			continue
		}
		q.Text = oneLine(q.Text, maxQuestionRunes)
		if !isQuestion(q.Text) {
			q.Text = strings.TrimRight(q.Text, ".:;,…! ") + "?"
		}
		if len(q.Options) == 0 {
			q.Multiple = false
		}
		out = append(out, q)
	}
	return out
}

// FormatQuestions writes the questions as the text of a message: the intro,
// then a numbered list with one option per line. ParseQuestions reads it back,
// so a client that knows nothing of questions still shows a readable message.
func FormatQuestions(intro string, qs []Question) string {
	var b strings.Builder
	if intro = strings.TrimSpace(intro); intro != "" {
		b.WriteString(intro + "\n\n")
	}
	for i, q := range qs {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, q.Text)
		mark := optionMark
		if q.Multiple {
			mark = multipleMark
		}
		for _, o := range q.Options {
			b.WriteString(mark + o + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// ParseQuestions finds the questions a message ends with: a list numbered
// from 1 in which every item is a question, each followed by its options. It
// returns the text before them. A list that has no option and only one
// question, or anything else after the first number, is not taken for
// questions: the answer is then the whole content and nil.
func ParseQuestions(content string) (intro string, qs []Question) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "1. ") {
			start = i // the last list numbered from 1
		}
	}
	if start < 0 {
		return content, nil
	}
	options := 0
	for _, l := range lines[start:] {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if text, ok := strings.CutPrefix(l, fmt.Sprintf("%d. ", len(qs)+1)); ok {
			text = strings.TrimSpace(text)
			if !isQuestion(text) || len(qs) == maxQuestions {
				return content, nil
			}
			qs = append(qs, Question{Text: text, Options: []string{}})
			continue
		}
		q := &qs[len(qs)-1]
		opt, multiple := strings.CutPrefix(l, multipleMark)
		if !multiple {
			var ok bool
			if opt, ok = strings.CutPrefix(l, optionMark); !ok {
				return content, nil
			}
		}
		if opt = strings.TrimSpace(opt); opt == "" || len(q.Options) == maxOptions || (len(q.Options) > 0 && q.Multiple != multiple) {
			return content, nil
		}
		q.Options, q.Multiple = append(q.Options, opt), multiple
		options++
	}
	if options == 0 && len(qs) < 2 {
		return content, nil
	}
	return strings.TrimSpace(strings.Join(lines[:start], "\n")), qs
}
