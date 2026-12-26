package describe

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func TestAdvertise(t *testing.T) {
	ctx := context.Background()
	words := func(h, s string) *ai.Response {
		return &ai.Response{StopReason: "tool_use", ToolCalls: []ai.ToolCall{{ID: "1", Name: advertTool, Args: map[string]any{"headline": h, "text": s}}}}
	}
	f := ai.NewFake(words(" Still warm  at seven. ", strings.Repeat("word ", 60)))
	got, err := Advertise(ctx, f, Item{Name: "Butter cake", Language: "Sinhala"}, "Fresh today", " ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Headline != "Still warm at seven" || len(got.Text) > MaxAdText {
		t.Errorf("advert = %+v", got)
	}
	msg := f.Requests()[0].Messages[0].Parts[0].Text
	if !strings.Contains(msg, "Write in Sinhala.") || strings.Count(msg, "another angle") != 1 || !strings.Contains(msg, "Fresh today") {
		t.Error(msg)
	}
	if _, err := Advertise(ctx, ai.NewFake(), Item{}); !errors.Is(err, ErrNoName) {
		t.Errorf("no name: %v", err)
	}
	if _, err := Advertise(ctx, ai.NewFake(words("", "x")), Item{Name: "Cake"}); !errors.Is(err, ErrNoText) {
		t.Errorf("no headline: %v", err)
	}
}
