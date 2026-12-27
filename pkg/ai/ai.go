// Package ai defines a small provider-neutral interface for chat models,
// a registry of named providers, and a scripted Fake for tests.
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Role is who wrote a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// ToolCall is a request from the model to run a tool.
type ToolCall struct {
	ID, Name string
	Args     map[string]any
}

// ToolResult is the outcome of a ToolCall, fed back to the model.
type ToolResult struct {
	CallID, Content string
	IsError         bool
}

// Part is one piece of a message. Exactly one field is set.
//
// Opaque is a provider-private block (for example a thinking block with its
// signature). Callers must pass it back untouched and never inspect it.
type Part struct {
	Text       string
	ToolCall   *ToolCall
	ToolResult *ToolResult
	Opaque     json.RawMessage
}

// Message is one turn of a conversation.
type Message struct {
	Role  Role
	Parts []Part
}

// Tool describes a function the model may call. Schema is a JSON Schema object.
type Tool struct {
	Name, Description string
	Schema            map[string]any
}

// Request is one completion request.
type Request struct {
	System    string
	Messages  []Message
	Tools     []Tool
	MaxTokens int
}

// Usage counts the tokens a call consumed. InputTokens leaves out what the
// provider's prompt cache served or stored: those are the two cache counts,
// which cost different prices.
type Usage struct {
	InputTokens, OutputTokens         int
	CacheReadTokens, CacheWriteTokens int
}

// Prompt is every token of the prompt, cached or not.
func (u Usage) Prompt() int { return u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens }

// Total is the prompt plus the output tokens.
func (u Usage) Total() int { return u.Prompt() + u.OutputTokens }

// Response is a model's answer: text, tool calls, or both.
//
// Assistant is the complete assistant turn in the provider's original block
// order, including opaque parts. Append it to the history for the next
// request. Text and ToolCalls are conveniences derived from the same reply.
//
// StopReason is why the model stopped, as the provider reports it (for
// Anthropic: "end_turn", "tool_use", "max_tokens", "refusal", ...). It is
// empty when the provider does not report one. A reply that stopped at
// "max_tokens" was cut short, so its tool calls may be incomplete.
type Response struct {
	Text       string
	ToolCalls  []ToolCall
	Assistant  Message
	Usage      Usage
	StopReason string
}

// Provider is a chat model backend.
type Provider interface {
	Complete(ctx context.Context, req Request) (*Response, error)
}

// Streamer is a Provider that can hand over the text of a reply while the
// model writes it.
type Streamer interface {
	Provider
	// Stream is Complete that calls onText, in order and never at the same
	// time, with each new piece of Response.Text. When it fails after the reply
	// began, the Response is not nil: it holds the Usage known by then.
	Stream(ctx context.Context, req Request, onText func(string)) (*Response, error)
}

// Stream completes req with p, and calls onText with the text as it comes. A
// provider that is no Streamer hands its text over in one piece at the end,
// and none for a reply that calls tools.
func Stream(ctx context.Context, p Provider, req Request, onText func(string)) (*Response, error) {
	if s, ok := p.(Streamer); ok {
		return s.Stream(ctx, req, onText)
	}
	res, err := p.Complete(ctx, req)
	if err == nil && res != nil && res.Text != "" && len(res.ToolCalls) == 0 {
		onText(res.Text)
	}
	return res, err
}

// Text builds a single-part text message.
func Text(role Role, text string) Message {
	return Message{Role: role, Parts: []Part{{Text: text}}}
}

var (
	mu        sync.RWMutex
	providers = map[string]Provider{}
	current   Provider
)

// Register adds a provider under name. The first one registered becomes the default.
func Register(name string, p Provider) {
	mu.Lock()
	defer mu.Unlock()
	providers[name] = p
	if current == nil {
		current = p
	}
}

// Use makes the provider registered under name the default.
func Use(name string) error {
	mu.Lock()
	defer mu.Unlock()
	p, ok := providers[name]
	if !ok {
		return fmt.Errorf("ai: provider %q is not registered", name)
	}
	current = p
	return nil
}

// Get returns the provider registered under name, or nil.
func Get(name string) Provider {
	mu.RLock()
	defer mu.RUnlock()
	return providers[name]
}

// Default returns the current default provider, or nil.
func Default() Provider {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// Reset clears the registry. For tests.
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	providers = map[string]Provider{}
	current = nil
}
