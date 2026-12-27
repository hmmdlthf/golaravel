package anthropic_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/anthropic"
	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
)

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		var head struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(e), &head)
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", head.Type, e)
	}
	return b.String()
}

const (
	start    = `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"usage":{"input_tokens":20,"cache_read_input_tokens":5,"output_tokens":1}}}`
	stop     = `{"type":"message_stop"}`
	textHead = `{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`
	textBit  = `{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%q}}`
)

func streamProvider(t *testing.T, body string, status int) (*anthropic.Provider, *glhttp.Client) {
	t.Helper()
	c := glhttp.NewClient()
	c.Fake("*", glhttp.MockResponse(body, status))
	p, err := anthropic.New(anthropic.Config{APIKey: "sk-test", Client: c})
	if err != nil {
		t.Fatal(err)
	}
	return p, c
}

func TestStreamTextAndToolUse(t *testing.T) {
	p, c := streamProvider(t, sse(start, `{"type":"ping"}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c2ln"}}`,
		`{"type":"content_block_stop","index":0}`,
		fmt.Sprintf(textHead, 1), fmt.Sprintf(textBit, 1, "Look"), fmt.Sprintf(textBit, 1, "ing."),
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tu_1","name":"report_bug","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"summ"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"ary\":\"x\"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"tu_2","name":"ping","input":{}}}`,
		`{"type":"content_block_stop","index":3}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30}}`,
		stop), 200)
	var got []string
	res, err := p.Stream(context.Background(), ai.Request{Messages: []ai.Message{ai.Text(ai.RoleUser, "hi")}}, func(s string) { got = append(got, s) })
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"Look", "ing."}) || res.Text != "Looking." || res.StopReason != "tool_use" {
		t.Errorf("text %q, response %+v", got, res)
	}
	if want := []ai.ToolCall{{ID: "tu_1", Name: "report_bug", Args: map[string]any{"summary": "x"}}, {ID: "tu_2", Name: "ping", Args: map[string]any{}}}; !reflect.DeepEqual(res.ToolCalls, want) {
		t.Errorf("tool calls %#v", res.ToolCalls)
	}
	if res.Usage != (ai.Usage{InputTokens: 20, OutputTokens: 30, CacheReadTokens: 5}) {
		t.Errorf("usage %+v", res.Usage)
	}
	var thinking map[string]string
	if err := json.Unmarshal(res.Assistant.Parts[0].Opaque, &thinking); err != nil || !reflect.DeepEqual(thinking, map[string]string{"type": "thinking", "thinking": "hm", "signature": "c2ln"}) {
		t.Errorf("thinking block %s, %v", res.Assistant.Parts[0].Opaque, err)
	}
	var body map[string]any
	_ = json.Unmarshal(c.Recorded()[0].Request.Body(), &body)
	if body["stream"] != true {
		t.Errorf("request body %v", body)
	}
}

func TestStreamJoinsTextBlocksLikeComplete(t *testing.T) {
	p, _ := streamProvider(t, sse(start, fmt.Sprintf(textHead, 0), fmt.Sprintf(textBit, 0, "a"),
		fmt.Sprintf(textHead, 1), fmt.Sprintf(textBit, 1, "b"), stop), 200)
	var got strings.Builder
	res, err := p.Stream(context.Background(), ai.Request{}, func(s string) { got.WriteString(s) })
	if err != nil || res.Text != "a\nb" || got.String() != res.Text {
		t.Fatalf("%q, %+v, %v", got.String(), res, err)
	}
}

func TestStreamFailures(t *testing.T) {
	begun := []string{start, fmt.Sprintf(textHead, 0), fmt.Sprintf(textBit, 0, "Half")}
	for name, tc := range map[string]struct {
		body    string
		status  int
		wantErr string
		usage   int
	}{
		"refused":          {`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, 429, "429 rate_limit_error", 0},
		"error on the way": {sse(append(begun, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)...), 200, "529 overloaded_error", 26},
		"cut off":          {sse(begun...), 200, "unexpected EOF", 26},
		"half a tool call": {sse(start, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"n","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, stop), 200, "tool input", 26},
	} {
		p, _ := streamProvider(t, tc.body, tc.status)
		res, err := p.Stream(context.Background(), ai.Request{}, func(string) {})
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "sk-test") {
			t.Errorf("%s: %v", name, err)
		}
		if used := 0; res != nil {
			if used = res.Usage.Total(); used != tc.usage {
				t.Errorf("%s: usage %d", name, used)
			}
		} else if tc.usage != 0 {
			t.Errorf("%s: no usage", name)
		}
	}
}

func TestStreamAtTokenLimitKeepsTheStopReason(t *testing.T) {
	p, _ := streamProvider(t, sse(start, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"n","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, stop), 200)
	res, err := p.Stream(context.Background(), ai.Request{}, func(string) {})
	if err != nil || res.StopReason != "max_tokens" || len(res.ToolCalls) != 1 {
		t.Fatalf("%+v, %v", res, err)
	}
}

// The text arrives while the answer is still being written, a long answer is
// not cut at Timeout, and a silent one is.
func TestStreamOverTheNetwork(t *testing.T) {
	silent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(s string) { _, _ = w.Write([]byte(sse(s))); w.(http.Flusher).Flush() }
		send(start)
		send(fmt.Sprintf(textHead, 0))
		for range 6 {
			send(fmt.Sprintf(textBit, 0, "x"))
			time.Sleep(100 * time.Millisecond)
		}
		if r.Header.Get("x-api-key") == "silent" {
			<-silent
			return
		}
		send(stop)
	}))
	defer srv.Close()
	defer close(silent)
	for key, wantErr := range map[string]error{"ok": nil, "silent": glhttp.ErrStreamIdle} {
		p, _ := anthropic.New(anthropic.Config{APIKey: key, BaseURL: srv.URL, Timeout: 400 * time.Millisecond})
		began, first := time.Now(), time.Duration(0)
		_, err := p.Stream(context.Background(), ai.Request{}, func(string) {
			if first == 0 {
				first = time.Since(began)
			}
		})
		if !errors.Is(err, wantErr) {
			t.Errorf("%s: %v", key, err)
		}
		if first == 0 || first > 300*time.Millisecond {
			t.Errorf("%s: first text after %v", key, first)
		}
	}
}
