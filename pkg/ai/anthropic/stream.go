package anthropic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

// Stream is Complete with the reply's text handed to onText as Claude writes
// it. It implements ai.Streamer.
func (p *Provider) Stream(ctx context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	payload, err := p.payload(req, true)
	if err != nil {
		return nil, err
	}
	st := &streamed{onText: onText}
	resp, err := p.request(ctx).Stream(http.MethodPost, p.url(), st.read, payload)
	if err == nil && !resp.Successful() {
		return nil, apiError(resp)
	}
	if err == nil && !st.done {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		var partial *ai.Response
		if st.begun {
			partial = &ai.Response{Usage: st.body.response().Usage}
		}
		var apiErr *Error
		if errors.As(err, &apiErr) {
			return partial, apiErr
		}
		return partial, fmt.Errorf("anthropic: %w", err)
	}
	return st.body.response(), nil
}

// streamed puts a reply together from its server-sent events.
type streamed struct {
	onText      func(string)
	body        responseBody
	blocks      []*streamedBlock
	texts       int
	begun, done bool
}

type streamedBlock struct {
	start json.RawMessage
	kind  string
	text  strings.Builder // text, thinking, or the JSON of a tool's input
	sig   strings.Builder // the signature of a thinking block
}

// streamEvent is every event of the stream; Type says which fields are set.
type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage json.RawMessage `json:"usage"`
	} `json:"message"`
	ContentBlock json.RawMessage `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage json.RawMessage `json:"usage"`
	errorBody
}

func (s *streamed) read(r io.Reader) error {
	br := bufio.NewReader(r)
	for !s.done {
		line, err := br.ReadBytes('\n')
		// Each event of this API is one data line that names its own type, so
		// the event lines, the blank ones and comments carry nothing new.
		if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			if err := s.event(data); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil // Stream reports an answer that ended too early
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *streamed) event(data []byte) error {
	var e streamEvent
	if err := json.Unmarshal(data, &e); err != nil {
		return fmt.Errorf("decode stream: %w", err)
	}
	switch e.Type {
	case "message_start":
		s.begun = true
		return s.usage(e.Message.Usage)
	case "content_block_start":
		b := &streamedBlock{start: e.ContentBlock}
		var head responseBlock
		if err := json.Unmarshal(e.ContentBlock, &head); err != nil {
			return fmt.Errorf("decode stream: %w", err)
		}
		if b.kind = head.Type; b.kind == "text" {
			if s.texts++; s.texts > 1 {
				s.onText("\n") // as Response.Text joins them
			}
			s.write(b, head.Text)
		}
		s.blocks = append(s.blocks, b)
	case "content_block_delta":
		if e.Index < 0 || e.Index >= len(s.blocks) {
			return fmt.Errorf("decode stream: delta for unknown block %d", e.Index)
		}
		b := s.blocks[e.Index]
		switch e.Delta.Type {
		case "text_delta":
			s.write(b, e.Delta.Text)
		case "input_json_delta":
			b.text.WriteString(e.Delta.PartialJSON)
		case "thinking_delta":
			b.text.WriteString(e.Delta.Thinking)
		case "signature_delta":
			b.sig.WriteString(e.Delta.Signature)
		}
	case "message_delta":
		s.body.StopReason = e.Delta.StopReason
		return s.usage(e.Usage)
	case "message_stop":
		for _, b := range s.blocks {
			rb, err := b.finish(s.body.StopReason)
			if err != nil {
				return err
			}
			s.body.Content = append(s.body.Content, rb)
		}
		s.done = true
	case "error":
		// The answer had begun, so there is no status code to report.
		status := http.StatusInternalServerError
		if e.Error.Type == "overloaded_error" {
			status = 529
		}
		return &Error{Status: status, Type: e.Error.Type, Message: e.Error.Message}
	}
	return nil // a ping, or an event added to the API later
}

func (s *streamed) write(b *streamedBlock, text string) {
	if text == "" {
		return
	}
	b.text.WriteString(text)
	s.onText(text)
}

// usage takes over the counts an event names: they are totals so far.
func (s *streamed) usage(data json.RawMessage) error {
	if len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, &s.body.Usage); err != nil {
		return fmt.Errorf("decode stream: %w", err)
	}
	return nil
}

// finish returns the block as an answer that is not streamed would hold it.
func (b *streamedBlock) finish(stopReason string) (responseBlock, error) {
	fields := map[string]any{}
	if err := json.Unmarshal(b.start, &fields); err != nil {
		return responseBlock{}, fmt.Errorf("decode stream: %w", err)
	}
	switch b.kind {
	case "text":
		fields["text"] = b.text.String()
	case "thinking":
		// The start may hold the beginning of either.
		thinking, _ := fields["thinking"].(string)
		sig, _ := fields["signature"].(string)
		fields["thinking"], fields["signature"] = thinking+b.text.String(), sig+b.sig.String()
	case "tool_use":
		if in := strings.TrimSpace(b.text.String()); in != "" {
			input := map[string]any{}
			// A reply cut at the token limit ends in half a call. The caller
			// sees the stop reason and must not run it.
			if err := json.Unmarshal([]byte(in), &input); err != nil && stopReason == "tool_use" {
				return responseBlock{}, fmt.Errorf("decode tool input: %w", err)
			}
			fields["input"] = input
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return responseBlock{}, err
	}
	var rb responseBlock
	err = json.Unmarshal(raw, &rb)
	return rb, err
}

var _ ai.Streamer = (*Provider)(nil)
