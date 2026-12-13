package anthropic_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-json"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/ai/anthropic"
	glhttp "github.com/golaravel/golaravel/pkg/http"
)

func TestCompleteMapsTextAndToolUse(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("https://api.anthropic.com/v1/messages", glhttp.MockResponse(`{
	  "content":[{"type":"text","text":"Looking."},
	             {"type":"tool_use","id":"tu_1","name":"report_bug","input":{"summary":"x"}}],
	  "usage":{"input_tokens":12,"output_tokens":7}}`, 200))
	p, err := anthropic.New(anthropic.Config{APIKey: "sk-test", Client: c})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Complete(context.Background(), ai.Request{
		System: "sys",
		Messages: []ai.Message{
			ai.Text(ai.RoleUser, "hi"),
			{Role: ai.RoleAssistant, Parts: []ai.Part{{ToolCall: &ai.ToolCall{ID: "tu_0", Name: "search_knowledge", Args: map[string]any{"query": "q"}}}}},
			{Role: ai.RoleUser, Parts: []ai.Part{{ToolResult: &ai.ToolResult{CallID: "tu_0", Content: "none"}}}},
		},
		Tools: []ai.Tool{{Name: "report_bug", Description: "d", Schema: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Looking." {
		t.Errorf("text = %q", res.Text)
	}
	want := []ai.ToolCall{{ID: "tu_1", Name: "report_bug", Args: map[string]any{"summary": "x"}}}
	if !reflect.DeepEqual(res.ToolCalls, want) {
		t.Errorf("tool calls = %#v", res.ToolCalls)
	}
	if res.Usage != (ai.Usage{InputTokens: 12, OutputTokens: 7}) {
		t.Errorf("usage = %+v", res.Usage)
	}

	rec := c.Recorded()
	if len(rec) != 1 {
		t.Fatalf("recorded %d requests", len(rec))
	}
	req := rec[0].Request
	if req.Method() != "POST" {
		t.Errorf("method = %s", req.Method())
	}
	if req.Header("x-api-key") != "sk-test" || req.Header("anthropic-version") != "2023-06-01" {
		t.Errorf("headers = %v", req.Headers())
	}
	var body struct {
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		System    string `json:"system"`
		Messages  []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"input_schema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(req.Body(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != anthropic.DefaultModel || body.MaxTokens != anthropic.DefaultMaxTokens || body.System != "sys" {
		t.Errorf("body = %+v", body)
	}
	if len(body.Messages) != 3 {
		t.Fatalf("messages = %d", len(body.Messages))
	}
	if b := body.Messages[0].Content[0]; b["type"] != "text" || b["text"] != "hi" {
		t.Errorf("msg0 = %v", b)
	}
	if b := body.Messages[1].Content[0]; b["type"] != "tool_use" || b["id"] != "tu_0" || b["name"] != "search_knowledge" {
		t.Errorf("msg1 = %v", b)
	}
	if b := body.Messages[2].Content[0]; b["type"] != "tool_result" || b["tool_use_id"] != "tu_0" || b["content"] != "none" || body.Messages[2].Role != "user" {
		t.Errorf("msg2 = %v", b)
	}
	if !strings.Contains(string(req.Body()), `"thinking":{"type":"between_tools"}`) {
		t.Errorf("thinking field missing: %s", req.Body())
	}
	if len(body.Tools) != 1 || body.Tools[0].Name != "report_bug" || body.Tools[0].InputSchema["type"] != "object" {
		t.Errorf("tools = %+v", body.Tools)
	}
}

func TestRequestMaxTokensAndJoinedText(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Client: c})
	res, err := p.Complete(context.Background(), ai.Request{MaxTokens: 50, Messages: []ai.Message{ai.Text(ai.RoleUser, "x")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "a\nb" {
		t.Errorf("text = %q", res.Text)
	}
	if !strings.Contains(string(c.Recorded()[0].Request.Body()), `"max_tokens":50`) {
		t.Errorf("body = %s", c.Recorded()[0].Request.Body())
	}
}

func TestAPIErrorHidesKey(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, 401))
	p, _ := anthropic.New(anthropic.Config{APIKey: "sk-test", Client: c})
	_, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{ai.Text(ai.RoleUser, "x")}})
	var apiErr *anthropic.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.Status != 401 || apiErr.Type != "authentication_error" {
		t.Errorf("apiErr = %+v", apiErr)
	}
	if strings.Contains(err.Error(), "sk-test") {
		t.Errorf("error leaks key: %v", err)
	}
}

func TestNewRequiresKey(t *testing.T) {
	if _, err := anthropic.New(anthropic.Config{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestToolCallWithoutArgsSendsEmptyInput(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[],"usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Client: c})
	_, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{
		{Role: ai.RoleAssistant, Parts: []ai.Part{{ToolCall: &ai.ToolCall{ID: "a", Name: "n"}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(c.Recorded()[0].Request.Body()), `"input":{}`) {
		t.Errorf("body = %s", c.Recorded()[0].Request.Body())
	}
}

func TestThinkingFieldOnlyForSonnet55(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[],"usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Model: "claude-haiku-5-5", Client: c})
	if _, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{ai.Text(ai.RoleUser, "x")}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(c.Recorded()[0].Request.Body()), "thinking") {
		t.Errorf("body = %s", c.Recorded()[0].Request.Body())
	}
}

func TestThinkingBlocksRoundTrip(t *testing.T) {
	thinking := `{"type":"thinking","thinking":"hmm","signature":"sig123"}`
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[`+thinking+`,{"type":"text","text":"ok"},{"type":"tool_use","id":"tu_1","name":"n","input":{"a":1}}],"usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Client: c})
	res, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{ai.Text(ai.RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	parts := res.Assistant.Parts
	if res.Assistant.Role != ai.RoleAssistant || len(parts) != 3 {
		t.Fatalf("assistant = %+v", res.Assistant)
	}
	if string(parts[0].Opaque) != thinking {
		t.Errorf("opaque = %s", parts[0].Opaque)
	}
	if parts[1].Text != "ok" || parts[2].ToolCall == nil || parts[2].ToolCall.ID != "tu_1" {
		t.Errorf("parts = %+v", parts)
	}

	_, err = p.Complete(context.Background(), ai.Request{Messages: []ai.Message{
		ai.Text(ai.RoleUser, "hi"),
		res.Assistant,
		{Role: ai.RoleUser, Parts: []ai.Part{{ToolResult: &ai.ToolResult{CallID: "tu_1", Content: "done"}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(c.Recorded()[1].Request.Body(), &body); err != nil {
		t.Fatal(err)
	}
	first := body.Messages[1].Content[0]
	if first["type"] != "thinking" || first["signature"] != "sig123" || len(body.Messages[1].Content) != 3 {
		t.Errorf("assistant content = %v", body.Messages[1].Content)
	}
}

func TestEmptyTextPartNotSent(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[],"usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Client: c})
	_, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{
		{Role: ai.RoleUser, Parts: []ai.Part{{Text: ""}, {Text: "real"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	body := string(c.Recorded()[0].Request.Body())
	if strings.Contains(body, `{"type":"text"}`) || !strings.Contains(body, `"text":"real"`) {
		t.Errorf("body = %s", body)
	}
}

func TestStopReasonAndDefaultMaxTokens(t *testing.T) {
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(`{"content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens","usage":{}}`, 200))
	p, _ := anthropic.New(anthropic.Config{APIKey: "k", Client: c})
	res, err := p.Complete(context.Background(), ai.Request{Messages: []ai.Message{ai.Text(ai.RoleUser, "x")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != "max_tokens" {
		t.Errorf("stop reason = %q", res.StopReason)
	}
	if !strings.Contains(string(c.Recorded()[0].Request.Body()), `"max_tokens":4096`) {
		t.Errorf("body = %s", c.Recorded()[0].Request.Body())
	}
}
