package revise

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

const doc = "# Agreement\n\n1.1 With {{partner.name}}.\n\n2.1 Notice is 30 days.\n\n2.2 The rate is {{tier.discount}}."

func reply(args map[string]any) *ai.Response {
	return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{ID: "c1", Name: toolName, Args: args}}}
}

func edits(pairs ...string) map[string]any {
	var list []any
	for i := 0; i < len(pairs); i += 2 {
		list = append(list, map[string]any{"find": pairs[i], "replace": pairs[i+1]})
	}
	return map[string]any{"changes": list, "summary": "Changed."}
}

func TestChangesOnlyWhatWasAsked(t *testing.T) {
	f := ai.NewFake(reply(edits("30 days", "60 days")))
	res, err := Text(context.Background(), f, Request{Text: doc, Ask: "60 days notice"})
	if err != nil || res.Text != strings.Replace(doc, "30", "60", 1) || res.Summary != "Changed." || len(res.Gone) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestSaysWhichMarksAreGone(t *testing.T) {
	f := ai.NewFake(reply(edits("{{tier.discount}}", "20%")))
	res, err := Text(context.Background(), f, Request{Text: doc, Ask: "fix the rate"})
	if err != nil || len(res.Gone) != 1 || res.Gone[0] != "tier.discount" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestTriesAgainAfterABadAnswer(t *testing.T) {
	f := ai.NewFake(reply(edits("not there", "x")), reply(edits("Notice", "{{made.up}}")), reply(edits("30 days", "{{payment_terms}}")))
	res, err := Text(context.Background(), f, Request{Text: doc, Ask: "x", Marks: []string{"payment_terms"}})
	if err != nil || !strings.Contains(res.Text, "{{payment_terms}}") {
		t.Fatalf("%+v %v", res, err)
	}
	f = ai.NewFake(reply(edits("2.", "3.")), reply(edits("2.", "3.")), reply(edits("2.", "3.")))
	if _, err := Text(context.Background(), f, Request{Text: doc, Ask: "x"}); !errors.Is(err, ErrFailed) {
		t.Fatal(err)
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := Text(ctx, ai.NewFake(), Request{Text: doc, Ask: " "}); !errors.Is(err, ErrNoAsk) {
		t.Error(err)
	}
	if _, err := Text(ctx, ai.NewFake(&ai.Response{StopReason: "refusal"}), Request{Text: doc, Ask: "x"}); !errors.Is(err, ErrDeclined) {
		t.Error(err)
	}
	if _, err := Text(ctx, ai.NewFake().FailNext(ai.ErrOverBudget), Request{Text: doc, Ask: "x"}); !errors.Is(err, ai.ErrOverBudget) {
		t.Error(err)
	}
	res, err := Text(ctx, ai.NewFake(reply(map[string]any{"changes": []any{}, "whole_text": "# New", "summary": "New."})), Request{Ask: "write one"})
	if err != nil || res.Text != "# New" {
		t.Error(res, err)
	}
}

func TestPrompt(t *testing.T) {
	p := Prompt(Request{Title: "T", Text: doc, Ask: "60 days", Marks: []string{"date"}})
	for _, want := range []string{doc, "60 days", "{{date}}, {{partner.name}}, {{tier.discount}}"} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q", want)
		}
	}
}
