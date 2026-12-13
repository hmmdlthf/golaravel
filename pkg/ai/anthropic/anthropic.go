// Package anthropic is the Claude driver for pkg/ai. It talks to the
// Messages API through pkg/http.
package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	glhttp "github.com/golaravel/golaravel/pkg/http"
)

const (
	DefaultModel   = "claude-sonnet-5-5"
	DefaultBaseURL = "https://api.anthropic.com"

	apiVersion = "2023-06-01"
)

// Config configures the driver. Only APIKey is required.
type Config struct {
	APIKey    string
	Model     string         // default DefaultModel
	BaseURL   string         // default DefaultBaseURL
	MaxTokens int            // default 1024, used when Request.MaxTokens is 0
	Timeout   time.Duration  // default 60s
	Client    *glhttp.Client // default glhttp.NewClient()
}

// Provider implements ai.Provider against the Anthropic Messages API.
type Provider struct {
	cfg Config
}

// New validates cfg, fills defaults and returns a Provider.
func New(cfg Config) (*Provider, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("anthropic: APIKey is required")
	}
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 1024
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.Client == nil {
		cfg.Client = glhttp.NewClient()
	}
	return &Provider{cfg: cfg}, nil
}

// Error is an error response from the API. It never contains the API key.
type Error struct {
	Status        int
	Type, Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("anthropic: %d %s: %s", e.Status, e.Type, e.Message)
}

type block struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     any    `json:"input,omitempty"` // any, so an empty map is still sent
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

type message struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type requestBody struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    string    `json:"system,omitempty"`
	Messages  []message `json:"messages"`
	Tools     []tool    `json:"tools,omitempty"`
	Thinking  *thinking `json:"thinking,omitempty"`
}

type thinking struct {
	Type string `json:"type"`
}

type responseBlock struct {
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

type responseBody struct {
	Content []responseBlock `json:"content"`
	Usage   struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

type errorBody struct {
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends req to the Messages API and maps the reply.
func (p *Provider) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = p.cfg.MaxTokens
	}
	body := requestBody{Model: p.cfg.Model, MaxTokens: maxTokens, System: req.System}
	// Claude Sonnet 5.5 rejects thinking {type:"disabled"}; "between_tools" is
	// its way to turn thinking off, so replies carry no thinking blocks that a
	// tool loop would have to send back. Other models keep their default.
	if strings.HasPrefix(p.cfg.Model, DefaultModel) {
		body.Thinking = &thinking{Type: "between_tools"}
	}
	for _, m := range req.Messages {
		msg := message{Role: string(m.Role)}
		for _, part := range m.Parts {
			switch {
			case part.ToolCall != nil:
				args := part.ToolCall.Args
				if args == nil {
					args = map[string]any{}
				}
				msg.Content = append(msg.Content, block{Type: "tool_use", ID: part.ToolCall.ID, Name: part.ToolCall.Name, Input: args})
			case part.ToolResult != nil:
				msg.Content = append(msg.Content, block{Type: "tool_result", ToolUseID: part.ToolResult.CallID, Content: part.ToolResult.Content, IsError: part.ToolResult.IsError})
			default:
				msg.Content = append(msg.Content, block{Type: "text", Text: part.Text})
			}
		}
		body.Messages = append(body.Messages, msg)
	}
	for _, t := range req.Tools {
		schema := t.Schema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		body.Tools = append(body.Tools, tool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	resp, err := p.cfg.Client.Request().
		WithContext(ctx).
		Timeout(p.cfg.Timeout).
		WithHeader("x-api-key", p.cfg.APIKey).
		WithHeader("anthropic-version", apiVersion).
		WithHeader("content-type", "application/json").
		Post(strings.TrimRight(p.cfg.BaseURL, "/")+"/v1/messages", payload)
	if err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	if !resp.Successful() {
		apiErr := &Error{Status: resp.StatusCode()}
		var eb errorBody
		if json.Unmarshal(resp.Body(), &eb) == nil {
			apiErr.Type, apiErr.Message = eb.Error.Type, eb.Error.Message
		}
		return nil, apiErr
	}
	var rb responseBody
	if err := json.Unmarshal(resp.Body(), &rb); err != nil {
		return nil, fmt.Errorf("anthropic: decode response: %w", err)
	}
	out := &ai.Response{Usage: ai.Usage{InputTokens: rb.Usage.InputTokens, OutputTokens: rb.Usage.OutputTokens}}
	var texts []string
	for _, b := range rb.Content {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "tool_use":
			out.ToolCalls = append(out.ToolCalls, ai.ToolCall{ID: b.ID, Name: b.Name, Args: b.Input})
		}
	}
	out.Text = strings.Join(texts, "\n")
	return out, nil
}

var _ ai.Provider = (*Provider)(nil)
