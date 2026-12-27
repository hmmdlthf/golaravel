package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

type fakeStep struct {
	resp *Response
	err  error
}

// Fake is a scripted Provider for tests. Replies and failures are served in
// the order they were queued.
type Fake struct {
	mu       sync.Mutex
	steps    []fakeStep
	requests []Request
}

// NewFake returns a Fake with replies queued.
func NewFake(replies ...*Response) *Fake {
	f := &Fake{}
	for _, r := range replies {
		f.Push(r)
	}
	return f
}

// Push queues a reply.
func (f *Fake) Push(r *Response) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, fakeStep{resp: r})
	return f
}

// FailNext queues an error for the next unserved call.
func (f *Fake) FailNext(err error) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, fakeStep{err: err})
	return f
}

// Complete records the request and serves the next queued step.
func (f *Fake) Complete(_ context.Context, req Request) (*Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, cloneRequest(req))
	if len(f.steps) == 0 {
		return nil, errors.New("ai: fake has no scripted reply")
	}
	s := f.steps[0]
	f.steps = f.steps[1:]
	return fillAssistant(s.resp), s.err
}

// Stream serves the next queued step like Complete, with its text handed to
// onText word by word.
func (f *Fake) Stream(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	res, err := f.Complete(ctx, req)
	if err == nil && res != nil {
		for _, word := range strings.SplitAfter(res.Text, " ") {
			if word != "" {
				onText(word)
			}
		}
	}
	return res, err
}

// fillAssistant returns r with Assistant built from Text and ToolCalls when
// the script left it empty. It works on a copy, so r is never mutated.
func fillAssistant(r *Response) *Response {
	if r == nil || len(r.Assistant.Parts) > 0 {
		return r
	}
	c := *r
	c.Assistant = Message{Role: RoleAssistant}
	if r.Text != "" {
		c.Assistant.Parts = append(c.Assistant.Parts, Part{Text: r.Text})
	}
	for i := range r.ToolCalls {
		tc := r.ToolCalls[i]
		c.Assistant.Parts = append(c.Assistant.Parts, Part{ToolCall: &tc})
	}
	return &c
}

// Requests returns copies of the requests received, in call order.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Request, len(f.requests))
	for i, r := range f.requests {
		out[i] = cloneRequest(r)
	}
	return out
}

func cloneRequest(r Request) Request {
	c := r
	c.Messages = make([]Message, len(r.Messages))
	for i, m := range r.Messages {
		m.Parts = append([]Part(nil), m.Parts...)
		for j, p := range m.Parts {
			if p.Opaque != nil {
				m.Parts[j].Opaque = append(json.RawMessage(nil), p.Opaque...)
			}
		}
		c.Messages[i] = m
	}
	c.Tools = append([]Tool(nil), r.Tools...)
	return c
}
