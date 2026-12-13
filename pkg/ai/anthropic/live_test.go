package anthropic_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/ai/anthropic"
)

// TestLive calls the real Anthropic API. It is skipped unless both
// GOLARAVEL_TEST_ANTHROPIC_LIVE=1 and ANTHROPIC_API_KEY are set, and it
// spends a few hundred tokens:
//
//	GOLARAVEL_TEST_ANTHROPIC_LIVE=1 ANTHROPIC_API_KEY=... go test -run TestLive -v ./pkg/ai/anthropic/
//
// GOLARAVEL_TEST_ANTHROPIC_MODEL picks a model other than the default.
func TestLive(t *testing.T) {
	key := os.Getenv("ANTHROPIC_API_KEY")
	if os.Getenv("GOLARAVEL_TEST_ANTHROPIC_LIVE") != "1" || key == "" {
		t.Skip("set GOLARAVEL_TEST_ANTHROPIC_LIVE=1 and ANTHROPIC_API_KEY to run")
	}
	p, err := anthropic.New(anthropic.Config{
		APIKey: key, Model: os.Getenv("GOLARAVEL_TEST_ANTHROPIC_MODEL"), Timeout: 90 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	t.Run("text", func(t *testing.T) {
		res, err := p.Complete(ctx, ai.Request{
			System:    "You are a support assistant. Answer in one short sentence.",
			Messages:  []ai.Message{ai.Text(ai.RoleUser, "Say hello to Amal.")},
			MaxTokens: 200,
		})
		if err != nil {
			t.Fatalf("complete: %v", err)
		}
		if res.Text == "" || res.Usage.Total() == 0 {
			t.Fatalf("want text and usage, got %q, %+v", res.Text, res.Usage)
		}
		t.Logf("stop=%s usage=%+v text=%q", res.StopReason, res.Usage, res.Text)
	})

	// The shape the support chat uses: a tool call, its result sent back with
	// the assistant message unchanged (thinking blocks included), then text.
	t.Run("tool round trip", func(t *testing.T) {
		req := ai.Request{
			System: "You are a support assistant. When a user describes a defect, call report_bug, then confirm in one sentence.",
			Tools: []ai.Tool{{
				Name: "report_bug", Description: "Record a bug for the team.",
				Schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"summary":  map[string]any{"type": "string"},
						"severity": map[string]any{"type": "string", "enum": []string{"low", "normal", "high", "urgent"}},
					},
					"required": []string{"summary", "severity"},
				},
			}},
			Messages:  []ai.Message{ai.Text(ai.RoleUser, "On the orders screen, pressing Save does nothing. <b>Please</b> log it.")},
			MaxTokens: 1000,
		}
		res, err := p.Complete(ctx, req)
		if err != nil {
			t.Fatalf("first call: %v", err)
		}
		t.Logf("first: stop=%s parts=%d calls=%d", res.StopReason, len(res.Assistant.Parts), len(res.ToolCalls))
		if len(res.ToolCalls) == 0 {
			t.Fatalf("want a tool call, got text %q (stop %s)", res.Text, res.StopReason)
		}
		opaque := 0
		for _, part := range res.Assistant.Parts {
			if part.Opaque != nil {
				opaque++
			}
		}
		t.Logf("opaque (thinking) blocks to pass back: %d", opaque)

		results := ai.Message{Role: ai.RoleUser}
		for _, c := range res.ToolCalls {
			if c.Name != "report_bug" || c.Args["summary"] == nil {
				t.Fatalf("unexpected tool call: %+v", c)
			}
			results.Parts = append(results.Parts, ai.Part{ToolResult: &ai.ToolResult{CallID: c.ID, Content: "recorded as BUG-1"}})
		}
		req.Messages = append(req.Messages, res.Assistant, results)
		res2, err := p.Complete(ctx, req)
		if err != nil {
			t.Fatalf("second call (assistant message and tool result sent back): %v", err)
		}
		if res2.Text == "" {
			t.Fatalf("want a text reply after the tool result, got stop %s", res2.StopReason)
		}
		t.Logf("second: stop=%s usage=%+v text=%q", res2.StopReason, res2.Usage, res2.Text)
	})
}
