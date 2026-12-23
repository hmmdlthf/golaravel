package describe

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func answer(desc, title, sum string) *ai.Response {
	return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{ID: "1", Name: toolName, Args: map[string]any{
		"description": desc, "search_title": title, "search_description": sum}}}}
}

func TestWrite(t *testing.T) {
	f := ai.NewFake(answer(" A clay pot.\r\n\r\n  Holds   two litres. ", "Clay pot", strings.Repeat("word ", 60)))
	got, err := Write(context.Background(), f, Item{Name: "Clay pot", Notes: "handmade <b>\"well\"</b>", Seller: "Kandy Clay",
		Facts: []Fact{{"Colour", "Terracotta"}, {"Brand", "  "}}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "A clay pot.\n\nHolds two litres." || got.SearchTitle != "Clay pot" {
		t.Fatalf("texts = %+v", got)
	}
	if n := len([]rune(got.SearchSummary)); n > MaxSummary || !strings.HasSuffix(got.SearchSummary, "word") {
		t.Fatalf("summary of %d characters: %q", n, got.SearchSummary)
	}
	req := f.Requests()[0]
	msg := req.Messages[0].Parts[0].Text
	for _, want := range []string{"Clay pot", "Terracotta", "Kandy Clay", "handmade <b>", "language of the owner's notes"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message misses %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "Brand") {
		t.Error("an empty fact was sent")
	}
	if len(req.Tools) != 1 || req.MaxTokens == 0 {
		t.Errorf("request = %+v", req)
	}
}

func TestWriteLanguage(t *testing.T) {
	f := ai.NewFake(answer("x", "", ""))
	if _, err := Write(context.Background(), f, Item{Name: "Pot", Language: "Sinhala"}); err != nil {
		t.Fatal(err)
	}
	if msg := f.Requests()[0].Messages[0].Parts[0].Text; !strings.Contains(msg, "Write in Sinhala.") {
		t.Error(msg)
	}
}

func TestWriteErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := Write(ctx, ai.NewFake(), Item{Name: " "}); !errors.Is(err, ErrNoName) {
		t.Errorf("no name: %v", err)
	}
	for name, c := range map[string]struct {
		res  *ai.Response
		want error
	}{
		"refusal": {&ai.Response{StopReason: "refusal"}, ErrDeclined},
		"text":    {&ai.Response{Text: "Which pot?"}, ErrNoText},
		"empty":   {answer(" ", "t", "s"), ErrNoText},
		"cut":     {func() *ai.Response { r := answer("half a", "", ""); r.StopReason = "max_tokens"; return r }(), ErrNoText},
	} {
		if _, err := Write(ctx, ai.NewFake(c.res), Item{Name: "Pot"}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Write(ctx, ai.NewFake().FailNext(ai.ErrOverBudget), Item{Name: "Pot"}); !errors.Is(err, ai.ErrOverBudget) {
		t.Errorf("over budget: %v", err)
	}
}

func TestShortenWithoutSpaces(t *testing.T) {
	if got := shorten(strings.Repeat("ก", 100), 60); len([]rune(got)) != 60 {
		t.Errorf("%d characters", len([]rune(got)))
	}
}
