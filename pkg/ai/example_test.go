package ai_test

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/ai/anthropic"
	"github.com/golaravel/golaravel/pkg/database"
)

// Register the Anthropic driver once at startup.
func ExampleRegister() {
	claude, err := anthropic.New(anthropic.Config{APIKey: os.Getenv("ANTHROPIC_API_KEY")})
	if err != nil {
		log.Fatal(err)
	}
	ai.Register("anthropic", claude) // the first provider registered is the default

	res, err := ai.Default().Complete(context.Background(), ai.Request{
		System:   "Answer in one sentence.",
		Messages: []ai.Message{ai.Text(ai.RoleUser, "What is a ticket?")},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text, res.Usage.Total())
}

// A Fake serves scripted replies, so tests never reach the network.
func ExampleFake() {
	fake := ai.NewFake(&ai.Response{Text: "Open Settings, then Users."})
	ai.Register("test", fake)
	defer ai.Reset()

	res, _ := ai.Default().Complete(context.Background(), ai.Request{
		Messages: []ai.Message{ai.Text(ai.RoleUser, "Where do I add a user?")},
	})
	fmt.Println(res.Text)
	fmt.Println(fake.Requests()[0].Messages[0].Parts[0].Text)
	// Output:
	// Open Settings, then Users.
	// Where do I add a user?
}

// A budget caps the tokens a key spends per UTC day.
func ExampleBudget() {
	ctx := context.Background()
	budget := ai.NewMemoryBudget(ai.FixedLimit(1000))

	_ = budget.Spend(ctx, "tenant-1", ai.Usage{InputTokens: 700, OutputTokens: 300})
	fmt.Println(budget.Allow(ctx, "tenant-1") == ai.ErrOverBudget)
	fmt.Println(budget.Allow(ctx, "tenant-2"))
	// Output:
	// true
	// <nil>
}

// A budget shared by every process: SQL, one row per key and day.
func ExampleNewSQLBudget() {
	db, err := sql.Open("sqlite3", "app.db?_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	budget, err := ai.NewSQLBudget(db, database.SQLite, func(key string) int {
		if key == "big-customer" {
			return 0 // 0 = unlimited
		}
		return 50_000
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := budget.Migrate(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// echo is a custom provider: anything with a Complete method works.
type echo struct{}

func (echo) Complete(_ context.Context, req ai.Request) (*ai.Response, error) {
	last := req.Messages[len(req.Messages)-1]
	var text strings.Builder
	for _, p := range last.Parts {
		text.WriteString(p.Text)
	}
	return &ai.Response{
		Text:      "You said: " + text.String(),
		Assistant: ai.Text(ai.RoleAssistant, "You said: "+text.String()),
		Usage:     ai.Usage{InputTokens: len(text.String()), OutputTokens: len(text.String())},
	}, nil
}

func ExampleProvider() {
	ai.Register("echo", echo{})
	defer ai.Reset()

	res, _ := ai.Get("echo").Complete(context.Background(), ai.Request{
		Messages: []ai.Message{ai.Text(ai.RoleUser, "hello")},
	})
	fmt.Println(res.Text)
	// Output: You said: hello
}

// Continuing after a tool call: append res.Assistant unchanged, then the results.
func ExampleResponse() {
	p := ai.NewFake(
		&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "weather", Args: map[string]any{"city": "Oslo"}}}},
		&ai.Response{Text: "It is 4 degrees in Oslo."},
	)
	req := ai.Request{
		Messages: []ai.Message{ai.Text(ai.RoleUser, "Weather in Oslo?")},
		Tools: []ai.Tool{{
			Name:        "weather",
			Description: "Current weather for a city.",
			Schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"city": map[string]any{"type": "string"}},
				"required":   []string{"city"},
			},
		}},
	}
	ctx := context.Background()
	res, _ := p.Complete(ctx, req)
	for len(res.ToolCalls) > 0 {
		results := ai.Message{Role: ai.RoleUser}
		for _, tc := range res.ToolCalls {
			r := ai.ToolResult{CallID: tc.ID, Content: "4 degrees, clear"}
			results.Parts = append(results.Parts, ai.Part{ToolResult: &r})
		}
		// res.Assistant goes back exactly as the provider returned it.
		req.Messages = append(req.Messages, res.Assistant, results)
		res, _ = p.Complete(ctx, req)
	}
	fmt.Println(res.Text)
	// Output: It is 4 degrees in Oslo.
}
