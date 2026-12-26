// Package gemini makes pictures with Google's Gemini image models, for
// pkg/ai/images. It needs an API key of a Google AI account with billing:
// there is no free use of these models.
//
// It calls generateContent with logging off rather than the newer
// Interactions API, which keeps what it is sent by default. Google puts an
// invisible SynthID mark into every picture.
package gemini

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/credits"
	"github.com/hmmdlthf/golaravel/pkg/ai/images"
	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

const (
	DefaultModel   = "gemini-nano-banana-2.1"
	DefaultBaseURL = "https://generativelanguage.googleapis.com"
)

// model is what is known about a model.
type model struct {
	price credits.Price
	// text is how many tokens of thinking or text cost as much as one token
	// of a picture. Usage counts them in tokens of a picture.
	text int
	// per is the tokens of a picture by size.
	per map[string]int
}

// models are Google's list prices, read from ai.google.dev/gemini-api/docs/pricing
// in December 2026.
var models = map[string]model{
	"gemini-nano-banana-2.1": {credits.Price{Input: 1500, Output: 30000}, 4, map[string]int{"1K": 1120, "2K": 1680}},
	"gemini-3.1-flash-image": {credits.Price{Input: 500, Output: 60000}, 20, map[string]int{"1K": 1120, "2K": 1680}},
}

// Prices are the prices of the models, for credits.Config.
func Prices() credits.Prices {
	out := credits.Prices{}
	for id, m := range models {
		out[id] = m.price
	}
	return out
}

// Typical is about what a picture of width by height costs, with one photo
// and a page of text to go by. Use it to say a price beforehand.
func Typical(id string, width, height int) ai.Usage {
	return ai.Usage{InputTokens: 2500, OutputTokens: models[cmp.Or(id, DefaultModel)].per[size(width, height)]}
}

// Config configures the maker. Only APIKey is required.
type Config struct {
	APIKey  string
	Model   string         // default DefaultModel
	BaseURL string         // default DefaultBaseURL
	Timeout time.Duration  // default 90s
	Client  *glhttp.Client // default glhttp.NewClient()
}

// Maker implements images.Maker.
type Maker struct{ cfg Config }

// New validates cfg and fills in its defaults.
func New(cfg Config) (*Maker, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("gemini: APIKey is required")
	}
	cfg.Model = cmp.Or(cfg.Model, DefaultModel)
	if _, ok := models[cfg.Model]; !ok {
		return nil, fmt.Errorf("gemini: unknown model %q", cfg.Model)
	}
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, DefaultBaseURL), "/")
	cfg.Timeout = cmp.Or(cfg.Timeout, 90*time.Second)
	if cfg.Client == nil {
		cfg.Client = glhttp.NewClient()
	}
	return &Maker{cfg}, nil
}

// Model is the model it asks.
func (m *Maker) Model() string { return m.cfg.Model }

// Error is an error response from the API. It never contains the API key.
type Error struct {
	Code            int
	Status, Message string
}

func (e *Error) Error() string { return fmt.Sprintf("gemini: %d %s: %s", e.Code, e.Status, e.Message) }

// shapes are the shapes the models make, without the very long ones.
var shapes = [][2]int{{1, 1}, {4, 5}, {5, 4}, {3, 4}, {4, 3}, {2, 3}, {3, 2}, {9, 16}, {16, 9}, {21, 9}}

// size is the smallest size that is as large as asked, 2K at most.
func size(width, height int) string {
	if width*height <= 1100*1100 {
		return "1K"
	}
	return "2K"
}

type blob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type part struct {
	Text       string `json:"text,omitempty"`
	InlineData *blob  `json:"inlineData,omitempty"`
	Thought    bool   `json:"thought,omitempty"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type tokens struct {
	Modality   string `json:"modality"`
	TokenCount int    `json:"tokenCount"`
}

type answer struct {
	Candidates []struct {
		Content       content `json:"content"`
		FinishReason  string  `json:"finishReason"`
		FinishMessage string  `json:"finishMessage"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount        int      `json:"promptTokenCount"`
		CandidatesTokenCount    int      `json:"candidatesTokenCount"`
		ThoughtsTokenCount      int      `json:"thoughtsTokenCount"`
		CandidatesTokensDetails []tokens `json:"candidatesTokensDetails"`
	} `json:"usageMetadata"`
}

// refusals are the reasons to stop that are about what was asked.
var refusals = []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "NO_IMAGE"}

// Make implements images.Maker.
func (m *Maker) Make(ctx context.Context, r images.Request) (*images.Picture, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	parts := []part{{Text: r.Prompt}}
	for _, p := range r.Photos {
		parts = append(parts, part{InlineData: &blob{imaging.Sniff(p).MimeType(), base64.StdEncoding.EncodeToString(p)}})
	}
	shape := images.Nearest(shapes, r.Width, r.Height)
	payload := map[string]any{
		"store":    false,
		"contents": []content{{Role: "user", Parts: parts}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"IMAGE"},
			"imageConfig":        map[string]string{"aspectRatio": fmt.Sprintf("%d:%d", shape[0], shape[1]), "imageSize": size(r.Width, r.Height)},
		},
	}
	resp, err := m.cfg.Client.Request().WithContext(ctx).Timeout(m.cfg.Timeout).
		WithHeader("x-goog-api-key", m.cfg.APIKey).WithHeader("content-type", "application/json").
		Post(m.cfg.BaseURL+"/v1beta/models/"+m.cfg.Model+":generateContent", payload)
	if err != nil {
		return nil, fmt.Errorf("gemini: %w", err)
	}
	if !resp.Successful() {
		var body struct{ Error Error }
		_ = json.Unmarshal(resp.Body(), &body)
		body.Error.Code = resp.StatusCode()
		if c := body.Error.Code; c == http.StatusTooManyRequests || c == http.StatusServiceUnavailable {
			return nil, fmt.Errorf("%w: %w", images.ErrBusy, &body.Error)
		}
		return nil, &body.Error
	}
	var a answer
	if err := json.Unmarshal(resp.Body(), &a); err != nil {
		return nil, fmt.Errorf("gemini: decode response: %w", err)
	}
	if a.PromptFeedback.BlockReason != "" {
		return nil, fmt.Errorf("%w (%s)", images.ErrRefused, a.PromptFeedback.BlockReason)
	}
	if len(a.Candidates) == 0 {
		return nil, errors.New("gemini: an answer without a picture")
	}
	c := a.Candidates[0]
	for _, p := range c.Content.Parts {
		if p.InlineData == nil || p.Thought {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
		if err != nil {
			return nil, fmt.Errorf("gemini: decode the picture: %w", err)
		}
		return &images.Picture{Data: data, Usage: m.usage(a)}, nil
	}
	if slices.Contains(refusals, c.FinishReason) {
		return nil, fmt.Errorf("%w (%s)", images.ErrRefused, c.FinishReason)
	}
	return nil, fmt.Errorf("gemini: an answer without a picture (%s %s)", c.FinishReason, c.FinishMessage)
}

// usage counts thinking and text as the tokens of a picture they cost.
func (m *Maker) usage(a answer) ai.Usage {
	u := a.UsageMetadata
	picture, listed := 0, false
	for _, d := range u.CandidatesTokensDetails {
		if d.Modality == "IMAGE" {
			picture, listed = picture+d.TokenCount, true
		}
	}
	if !listed {
		picture = u.CandidatesTokenCount
	}
	text := max(u.CandidatesTokenCount-picture, 0) + u.ThoughtsTokenCount
	per := models[m.cfg.Model].text
	return ai.Usage{InputTokens: u.PromptTokenCount, OutputTokens: picture + (text+per-1)/per}
}
