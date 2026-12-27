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

	"github.com/hmmdlthf/golaravel/pkg/ai"
	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
)

const (
	DefaultModel   = "claude-sonnet-5-5"
	DefaultBaseURL = "https://api.anthropic.com"
	// DefaultMaxTokens is the reply limit used when neither Config.MaxTokens
	// nor Request.MaxTokens is set.
	DefaultMaxTokens = 4096

	apiVersion = "2023-06-01"
)

// Config configures the driver. Only APIKey is required.
type Config struct {
	APIKey    string
	Model     string         // default DefaultModel
	BaseURL   string         // default DefaultBaseURL
	MaxTokens int            // default DefaultMaxTokens, used when Request.MaxTokens is 0
	Timeout   time.Duration  // default 60s; for Stream the longest silence, not the whole call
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
		cfg.MaxTokens = DefaultMaxTokens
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
	raw       json.RawMessage // set for opaque parts: emitted verbatim
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     any             `json:"input,omitempty"` // any, so an empty map is still sent
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

// MarshalJSON emits an opaque block exactly as the API returned it.
func (b block) MarshalJSON() ([]byte, error) {
	if b.raw != nil {
		return b.raw, nil
	}
	type plain block
	return json.Marshal(plain(b))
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
	Stream    bool      `json:"stream,omitempty"`
}

type thinking struct {
	Type string `json:"type"`
}

type responseBlock struct {
	raw   json.RawMessage
	Type  string         `json:"type"`
	Text  string         `json:"text"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

// UnmarshalJSON keeps the raw bytes for blocks that are passed back opaquely.
func (b *responseBlock) UnmarshalJSON(data []byte) error {
	type plain responseBlock
	if err := json.Unmarshal(data, (*plain)(b)); err != nil {
		return err
	}
	b.raw = append(json.RawMessage(nil), data...)
	return nil
}

type usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	CacheRead    int `json:"cache_read_input_tokens"`
	CacheWrite   int `json:"cache_creation_input_tokens"`
}

type responseBody struct {
	Content    []responseBlock `json:"content"`
	StopReason string          `json:"stop_reason"`
	Usage      usage           `json:"usage"`
}

type errorBody struct {
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// payload is the JSON body for req.
func (p *Provider) payload(req ai.Request, stream bool) ([]byte, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = p.cfg.MaxTokens
	}
	body := requestBody{Model: p.cfg.Model, MaxTokens: maxTokens, System: req.System, Stream: stream}
	// Claude Sonnet 5.5 rejects thinking {type:"disabled"}; "between_tools" is
	// its way to turn thinking off. The model may still return short progress
	// updates as thinking blocks; Complete hands those back as opaque parts in
	// Response.Assistant and sends them verbatim on the next request.
	// "between_tools" is a 400 at effort xhigh or max (this driver sends no
	// effort, so the default applies) and a 400 on any other model, hence the
	// model check.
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
			case part.Opaque != nil:
				msg.Content = append(msg.Content, block{raw: part.Opaque})
			case part.Text != "":
				msg.Content = append(msg.Content, block{Type: "text", Text: part.Text})
			}
		}
		if len(msg.Content) == 0 {
			continue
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
	return payload, nil
}

func (p *Provider) request(ctx context.Context) *glhttp.PendingRequest {
	return p.cfg.Client.Request().
		WithContext(ctx).
		Timeout(p.cfg.Timeout).
		WithHeader("x-api-key", p.cfg.APIKey).
		WithHeader("anthropic-version", apiVersion).
		WithHeader("content-type", "application/json")
}

func (p *Provider) url() string { return strings.TrimRight(p.cfg.BaseURL, "/") + "/v1/messages" }

// apiError reads an answer that is not successful.
func apiError(resp *glhttp.Response) *Error {
	e := &Error{Status: resp.StatusCode()}
	var eb errorBody
	if json.Unmarshal(resp.Body(), &eb) == nil {
		e.Type, e.Message = eb.Error.Type, eb.Error.Message
	}
	return e
}

// Complete sends req to the Messages API and maps the reply.
func (p *Provider) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	payload, err := p.payload(req, false)
	if err != nil {
		return nil, err
	}
	resp, err := p.request(ctx).Post(p.url(), payload)
	if err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	if !resp.Successful() {
		return nil, apiError(resp)
	}
	var rb responseBody
	if err := json.Unmarshal(resp.Body(), &rb); err != nil {
		return nil, fmt.Errorf("anthropic: decode response: %w", err)
	}
	return rb.response(), nil
}

func (rb *responseBody) response() *ai.Response {
	out := &ai.Response{
		Usage: ai.Usage{InputTokens: rb.Usage.InputTokens, OutputTokens: rb.Usage.OutputTokens,
			CacheReadTokens: rb.Usage.CacheRead, CacheWriteTokens: rb.Usage.CacheWrite},
		StopReason: rb.StopReason,
	}
	out.Assistant.Role = ai.RoleAssistant
	var texts []string
	for _, b := range rb.Content {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
			out.Assistant.Parts = append(out.Assistant.Parts, ai.Part{Text: b.Text})
		case "tool_use":
			tc := ai.ToolCall{ID: b.ID, Name: b.Name, Args: b.Input}
			out.ToolCalls = append(out.ToolCalls, tc)
			out.Assistant.Parts = append(out.Assistant.Parts, ai.Part{ToolCall: &tc})
		case "thinking", "redacted_thinking":
			out.Assistant.Parts = append(out.Assistant.Parts, ai.Part{Opaque: b.raw})
		}
	}
	out.Text = strings.Join(texts, "\n")
	return out
}

var _ ai.Provider = (*Provider)(nil)
