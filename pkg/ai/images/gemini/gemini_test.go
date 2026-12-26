package gemini_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/credits"
	"github.com/hmmdlthf/golaravel/pkg/ai/images"
	"github.com/hmmdlthf/golaravel/pkg/ai/images/gemini"
)

func TestMake(t *testing.T) {
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	status, answer := http.StatusOK, ""
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-nano-banana-2.1:generateContent" || r.Header.Get("x-goog-api-key") != "secret" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		sent = nil
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	m, err := gemini.New(gemini.Config{APIKey: "secret", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ask := images.Request{Prompt: "A cup", Photos: [][]byte{photo.Bytes()}, Width: 1600, Height: 1280}

	answer = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hm","thought":true},{"inlineData":{"mimeType":"image/png","data":"aGk="}}]},"finishReason":"STOP"}],
		"usageMetadata":{"promptTokenCount":300,"candidatesTokenCount":1690,"thoughtsTokenCount":35,"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":1680}]}}`
	pic, err := m.Make(context.Background(), ask)
	if err != nil || string(pic.Data) != "hi" {
		t.Fatal(pic, err)
	}
	// 10 tokens of text and 35 of thinking cost as much as 12 of a picture
	if pic.Usage != (ai.Usage{InputTokens: 300, OutputTokens: 1692}) {
		t.Fatalf("usage: %+v", pic.Usage)
	}
	raw, _ := json.Marshal(sent)
	for _, want := range []string{`"aspectRatio":"5:4"`, `"imageSize":"2K"`, `"mimeType":"image/png"`, `"text":"A cup"`, `"responseModalities":["IMAGE"]`, `"store":false`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the request lacks %s: %s", want, raw)
		}
	}

	for _, c := range []struct {
		status int
		answer string
		want   error
	}{
		{200, `{"promptFeedback":{"blockReason":"SAFETY"}}`, images.ErrRefused},
		{200, `{"candidates":[{"finishReason":"IMAGE_SAFETY"}]}`, images.ErrRefused},
		{429, `{"error":{"code":429,"message":"slow down","status":"RESOURCE_EXHAUSTED"}}`, images.ErrBusy},
	} {
		status, answer = c.status, c.answer
		if _, err := m.Make(context.Background(), ask); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.answer, err)
		}
	}
	status, answer = 400, `{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT"}}`
	var e *gemini.Error
	if _, err := m.Make(context.Background(), ask); !errors.As(err, &e) || e.Message != "API key not valid" || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	status, answer = 200, `{"candidates":[{"finishReason":"OTHER"}]}`
	if _, err := m.Make(context.Background(), ask); err == nil || errors.Is(err, images.ErrRefused) {
		t.Fatal(err)
	}
}

func TestPrices(t *testing.T) {
	p, err := credits.Claude().With(gemini.Prices()).Of(gemini.DefaultModel)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Cost(ai.Usage{OutputTokens: gemini.Typical("", 1000, 1000).OutputTokens}).Dollars(); got != 0.0336 {
		t.Fatal(got)
	}
	if got := p.Cost(ai.Usage{OutputTokens: gemini.Typical("", 1600, 1280).OutputTokens}).Dollars(); got != 0.0504 {
		t.Fatal(got)
	}
	if _, err := gemini.New(gemini.Config{APIKey: "k", Model: "other"}); err == nil {
		t.Fatal("a model without a price")
	}
}
