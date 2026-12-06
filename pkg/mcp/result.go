package mcp

import (
	"strings"
)

// Content is one block of a tool result.
type Content struct {
	Type     string `json:"type"`               // "text", "image", "audio" or "resource_link"
	Text     string `json:"text,omitempty"`     // text
	Data     string `json:"data,omitempty"`     // image, audio: base64
	MimeType string `json:"mimeType,omitempty"` // image, audio, resource_link
	URI      string `json:"uri,omitempty"`      // resource_link
	Name     string `json:"name,omitempty"`     // resource_link
}

// Result is what a tool returns to the AI app.
type Result struct {
	Content []Content
	// Structured is sent as structuredContent when the tool declares an
	// Output schema (JSON sets it).
	Structured any
	IsError    bool
}

// Text returns a text result.
func Text(s string) Result {
	return Result{Content: []Content{{Type: "text", Text: s}}}
}

// JSON returns v as compact JSON text, also kept for structuredContent.
func JSON(v any) Result {
	return Result{Content: []Content{{Type: "text", Text: string(rawJSON(v))}}, Structured: v}
}

// Error returns an error result the model reads and can act on: what was
// wrong, then hints on how to fix it, one per line.
func Error(msg string, hints ...string) Result {
	var b strings.Builder
	b.WriteString(msg)
	for _, h := range hints {
		if h = strings.TrimSpace(h); h != "" {
			b.WriteString("\n- ")
			b.WriteString(h)
		}
	}
	return Result{Content: []Content{{Type: "text", Text: b.String()}}, IsError: true}
}

func (r Result) wire(withStructured bool) map[string]any {
	content := r.Content
	if content == nil {
		content = []Content{}
	}
	m := map[string]any{"content": content, "isError": r.IsError}
	if withStructured && r.Structured != nil && !r.IsError {
		m["structuredContent"] = r.Structured
	}
	return m
}

func (r Result) size() int {
	n := 0
	for _, c := range r.Content {
		n += len(c.Text) + len(c.Data)
	}
	return n
}

func (r Result) text() string {
	var parts []string
	for _, c := range r.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}
