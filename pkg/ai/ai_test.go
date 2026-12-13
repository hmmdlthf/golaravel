package ai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/golaravel/golaravel/pkg/ai"
)

func TestRegistry(t *testing.T) {
	ai.Reset()
	if ai.Default() != nil {
		t.Fatal("default must be nil when empty")
	}
	a, b := ai.NewFake(), ai.NewFake()
	ai.Register("a", a)
	ai.Register("b", b)
	if ai.Default() != ai.Provider(a) {
		t.Fatal("first registered is default")
	}
	if ai.Get("b") != ai.Provider(b) || ai.Get("zzz") != nil {
		t.Fatal("Get must return the named provider or nil")
	}
	if err := ai.Use("b"); err != nil || ai.Default() != ai.Provider(b) {
		t.Fatal("Use must switch")
	}
	if ai.Use("nope") == nil {
		t.Fatal("unknown name must error")
	}
	ai.Reset()
}

func TestFakeScript(t *testing.T) {
	f := ai.NewFake(&ai.Response{Text: "one"}).FailNext(errors.New("down")).Push(&ai.Response{Text: "two"})
	req := ai.Request{System: "s", Messages: []ai.Message{ai.Text(ai.RoleUser, "hi")}}
	r, err := f.Complete(context.Background(), req)
	_, err2 := f.Complete(context.Background(), req)
	r3, err3 := f.Complete(context.Background(), req)
	_, err4 := f.Complete(context.Background(), req)

	if err != nil || r.Text != "one" {
		t.Fatalf("first: %v %v", r, err)
	}
	if err2 == nil || err2.Error() != "down" {
		t.Fatalf("second: %v", err2)
	}
	if err3 != nil || r3.Text != "two" {
		t.Fatalf("third: %v %v", r3, err3)
	}
	if err4 == nil {
		t.Fatal("unscripted call must error")
	}
	reqs := f.Requests()
	if len(reqs) != 4 || reqs[0].System != "s" || reqs[0].Messages[0].Parts[0].Text != "hi" {
		t.Fatalf("requests: %+v", reqs)
	}
}

func TestUsageTotal(t *testing.T) {
	if (ai.Usage{InputTokens: 3, OutputTokens: 4}).Total() != 7 {
		t.Fatal("Total must sum input and output")
	}
}

func TestFakeRequestsAreCopies(t *testing.T) {
	f := ai.NewFake(&ai.Response{Text: "x"})
	msgs := []ai.Message{ai.Text(ai.RoleUser, "orig")}
	_, _ = f.Complete(context.Background(), ai.Request{Messages: msgs})
	msgs[0].Parts[0].Text = "mutated"
	if got := f.Requests()[0].Messages[0].Parts[0].Text; got != "orig" {
		t.Fatalf("recorded request aliased caller data: %q", got)
	}
}

func TestFakeFillsAssistant(t *testing.T) {
	scripted := &ai.Response{Text: "hi", ToolCalls: []ai.ToolCall{{ID: "1", Name: "n"}}}
	custom := &ai.Response{Text: "x", Assistant: ai.Message{Role: ai.RoleAssistant, Parts: []ai.Part{{Opaque: []byte(`{"type":"thinking"}`)}}}}
	f := ai.NewFake(scripted, custom)
	r, _ := f.Complete(context.Background(), ai.Request{})
	if r.Assistant.Role != ai.RoleAssistant || len(r.Assistant.Parts) != 2 ||
		r.Assistant.Parts[0].Text != "hi" || r.Assistant.Parts[1].ToolCall == nil || r.Assistant.Parts[1].ToolCall.ID != "1" {
		t.Fatalf("assistant = %+v", r.Assistant)
	}
	if len(scripted.Assistant.Parts) != 0 {
		t.Fatal("scripted response was mutated")
	}
	r2, _ := f.Complete(context.Background(), ai.Request{})
	if len(r2.Assistant.Parts) != 1 || string(r2.Assistant.Parts[0].Opaque) != `{"type":"thinking"}` {
		t.Fatalf("scripted assistant changed: %+v", r2.Assistant)
	}
}

func TestFakeRequestsCopyOpaque(t *testing.T) {
	f := ai.NewFake(&ai.Response{})
	op := []byte(`{"type":"thinking"}`)
	_, _ = f.Complete(context.Background(), ai.Request{Messages: []ai.Message{{Role: ai.RoleAssistant, Parts: []ai.Part{{Opaque: op}}}}})
	op[2] = 'X'
	if got := string(f.Requests()[0].Messages[0].Parts[0].Opaque); got != `{"type":"thinking"}` {
		t.Fatalf("opaque not copied: %s", got)
	}
}
