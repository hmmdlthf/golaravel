// Package images makes pictures with AI from words and photos. It is
// provider-neutral, as pkg/ai is for chat: pkg/ai/images/gemini asks
// Google's models, and Fake stands in for one in tests.
//
//	maker, _ := gemini.New(gemini.Config{APIKey: key})
//	maker = images.Charged(maker, budget, tenantID) // an ai.Budget, such as a credits.Meter's
//	pic, err := maker.Make(ctx, images.Request{Prompt: "The product on a wooden table.", Photos: [][]byte{photo}, Width: 1600, Height: 1280})
//
// See docs/ai-images.md.
package images

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

var (
	// ErrInvalid is returned for a request that cannot be sent.
	ErrInvalid = errors.New("images: invalid request")
	// ErrRefused says that the provider would not make this picture, usually
	// because of its rules on people, brands or safety. Asking again rarely
	// helps; other words may.
	ErrRefused = errors.New("images: the AI would not make this picture")
	// ErrBusy says that the provider has no room or that a limit of the
	// account was reached. Trying again later helps.
	ErrBusy = errors.New("images: the AI is busy")
)

// MaxPrompt is the longest prompt, in bytes.
const MaxPrompt = 20_000

// Request asks for one picture.
type Request struct {
	Prompt string
	// Photos are shown to the AI, such as one of the real product: JPEG, PNG
	// or WebP. Say in the prompt what they are.
	Photos [][]byte
	// Width and Height give the shape and the least size that is useful. A
	// provider makes the nearest one it can: check the picture itself.
	Width, Height int
}

// Check reports a request no provider can use.
func (r Request) Check() error {
	switch {
	case strings.TrimSpace(r.Prompt) == "":
		return fmt.Errorf("%w: no prompt", ErrInvalid)
	case len(r.Prompt) > MaxPrompt:
		return fmt.Errorf("%w: the prompt is too long", ErrInvalid)
	case r.Width <= 0 || r.Height <= 0:
		return fmt.Errorf("%w: Width and Height are required", ErrInvalid)
	}
	for _, p := range r.Photos {
		switch imaging.Sniff(p) {
		case imaging.JPEG, imaging.PNG, imaging.WebP:
		default:
			return fmt.Errorf("%w: a photo is not a JPEG, PNG or WebP picture", ErrInvalid)
		}
	}
	return nil
}

// Picture is what the AI made.
type Picture struct {
	Data []byte
	// Usage is what it cost. A picture counts as output tokens.
	Usage ai.Usage
}

// Maker is an AI that makes pictures.
type Maker interface {
	// Make takes up to a minute or so. Its error is ErrRefused or ErrBusy
	// when it is one of those.
	Make(ctx context.Context, r Request) (*Picture, error)
}

// Nearest is the shape of choices ("4:3" is {4, 3}) that is closest to
// width by height.
func Nearest(choices [][2]int, width, height int) [2]int {
	var best [2]int
	least := math.Inf(1)
	want := math.Log(float64(width) / float64(height))
	for _, c := range choices {
		if d := math.Abs(math.Log(float64(c[0])/float64(c[1])) - want); d < least-1e-9 {
			best, least = c, d
		}
	}
	return best
}

// Charged is m paid by key out of b: no picture is made without budget
// (ai.ErrOverBudget), and one that was made is charged even when the caller
// has gone. A refusal is not charged.
func Charged(m Maker, b ai.Budget, key string) Maker { return charged{m, b, key} }

type charged struct {
	m   Maker
	b   ai.Budget
	key string
}

func (c charged) Make(ctx context.Context, r Request) (*Picture, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	if err := c.b.Allow(ctx, c.key); err != nil {
		return nil, err
	}
	pic, err := c.m.Make(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := c.b.Spend(context.WithoutCancel(ctx), c.key, pic.Usage); err != nil {
		slog.ErrorContext(ctx, "ai images: use not recorded", "account", c.key, "error", err)
	}
	return pic, nil
}

// Fake returns Picture, or Err when it is set, and remembers what it was
// asked.
type Fake struct {
	Picture Picture
	Err     error

	mu    sync.Mutex
	asked []Request
}

// Make implements Maker.
func (f *Fake) Make(_ context.Context, r Request) (*Picture, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r)
	if f.Err != nil {
		return nil, f.Err
	}
	p := f.Picture
	return &p, nil
}

// Asked are the requests so far.
func (f *Fake) Asked() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.asked...)
}
