package images_test

import (
	"context"
	"errors"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/ai/images"
)

type purse struct {
	empty bool
	spent []ai.Usage
}

func (p *purse) Allow(context.Context, string) error {
	if p.empty {
		return ai.ErrOverBudget
	}
	return nil
}

func (p *purse) Spend(ctx context.Context, _ string, u ai.Usage) error {
	p.spent = append(p.spent, u)
	return ctx.Err()
}

func TestCharged(t *testing.T) {
	fake := &images.Fake{Picture: images.Picture{Data: []byte("x"), Usage: ai.Usage{OutputTokens: 1120}}}
	b := &purse{}
	m := images.Charged(fake, b, "shop")
	ask := images.Request{Prompt: "A cup", Width: 100, Height: 100}

	if _, err := m.Make(context.Background(), ask); err != nil || len(b.spent) != 1 || b.spent[0].OutputTokens != 1120 {
		t.Fatal(err, b.spent)
	}
	fake.Err = images.ErrRefused
	if _, err := m.Make(context.Background(), ask); !errors.Is(err, images.ErrRefused) || len(b.spent) != 1 {
		t.Fatal("a refusal must be free:", err, b.spent)
	}
	b.empty = true
	if _, err := m.Make(context.Background(), ask); !errors.Is(err, ai.ErrOverBudget) || len(fake.Asked()) != 2 {
		t.Fatal("no budget, no call:", err, len(fake.Asked()))
	}
	for _, bad := range []images.Request{{Width: 1, Height: 1}, {Prompt: "x"}, {Prompt: "x", Width: 1, Height: 1, Photos: [][]byte{[]byte("no")}}} {
		if _, err := m.Make(context.Background(), bad); !errors.Is(err, images.ErrInvalid) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

func TestNearest(t *testing.T) {
	shapes := [][2]int{{1, 1}, {4, 5}, {5, 4}, {9, 16}, {16, 9}}
	for _, c := range []struct {
		w, h int
		want [2]int
	}{{1600, 1600, [2]int{1, 1}}, {1600, 1280, [2]int{5, 4}}, {1080, 1920, [2]int{9, 16}}, {3000, 100, [2]int{16, 9}}} {
		if got := images.Nearest(shapes, c.w, c.h); got != c.want {
			t.Errorf("%d×%d: %v", c.w, c.h, got)
		}
	}
}
