package paneltheme

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func TestPresetsAreCleanAndReadable(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Presets() {
		if seen[p.Key] || p.Name == "" || p.Description == "" {
			t.Errorf("%s: twice, or without a name", p.Key)
		}
		seen[p.Key] = true
		c, err := p.Theme.Clean()
		if err != nil {
			t.Errorf("%s: %v", p.Key, err)
		}
		if r := c.Readable(); !reflect.DeepEqual(r, p.Theme) {
			t.Errorf("%s is not readable as it is:\n%+v\n%+v", p.Key, p.Theme, r)
		}
	}
	// a caller can't change the shared list
	*Presets()[0].Theme.Radius = 99
	if *Presets()[0].Theme.Radius == 99 {
		t.Error("the presets are shared")
	}
}

func TestClean(t *testing.T) {
	c, err := Theme{Primary: " 3b8 ", Font: "inter", ButtonShape: "Pill", Radius: Int(0)}.Clean()
	if err != nil || c.Primary != "#33BB88" || c.Font != "Inter" || c.ButtonShape != "pill" || *c.Radius != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []Theme{{Primary: "red"}, {DarkText: "#12345"}, {Font: "Comic Sans"}, {Radius: Int(99)}, {Radius: Int(-1)}, {Mode: "sepia"}, {Density: "x"}} {
		if _, err := bad.Clean(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestReadable(t *testing.T) {
	r := Theme{Primary: "#FDE047", Text: "#DDDDDD", Surface: "#FFFFFF", Background: "#F0F0F0", Sidebar: "#102040", Topbar: "#FFEEAA"}.Readable()
	for name, v := range map[string]float64{
		"primary": Contrast(r.Primary, "#FFFFFF"), "text": Contrast(r.Text, r.Background),
		"side menu": Contrast(r.SidebarText, r.Sidebar), "top bar": Contrast(r.TopbarText, r.Topbar),
	} {
		if v < 4.5 {
			t.Errorf("%s: contrast %.1f in %+v", name, v, r)
		}
	}
	if r.DarkText != "" || !(Theme{}).Readable().IsZero() {
		t.Error("an empty theme must stay empty")
	}
	if Contrast("#000", "#fff") < 20.9 || Contrast("x", "#fff") != 0 {
		t.Error("contrast")
	}
}

func TestPicture(t *testing.T) {
	for _, p := range Presets() {
		b, err := p.Theme.Picture(400, 300, Theme{})
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil || img.Bounds().Dx() != 400 {
			t.Fatalf("%s: %v", p.Key, err)
		}
		if dir := os.Getenv("PICTURES"); dir != "" {
			_ = os.WriteFile(dir+"/"+p.Key+".png", b, 0o644)
		}
	}
}

type reply struct {
	res *ai.Response
	err error
	req ai.Request
}

func (r *reply) Complete(_ context.Context, req ai.Request) (*ai.Response, error) {
	r.req = req
	return r.res, r.err
}

func TestWrite(t *testing.T) {
	ctx := context.Background()
	p := &reply{res: &ai.Response{ToolCalls: []ai.ToolCall{{Name: toolName, Args: map[string]any{
		"name": "  Tea   garden ", "primary": "#8FD14F", "accent": "nonsense", "surface": "#FFFFFF", "background": "#F7FAF3",
		"text": "#EEEEEE", "sidebar": "#1F3A1A", "font": "Lora", "heading_font": "Lora", "radius": 90.0, "button_shape": "PILL", "mode": "",
	}}}}}
	idea, err := Write(ctx, p, Brief{Wishes: "calm green", Business: "Tea & Co", Primary: "8fd14f"})
	if err != nil {
		t.Fatal(err)
	}
	th := idea.Theme
	if idea.Name != "Tea garden" || th.Accent != "" || *th.Radius != MaxRadius || th.ButtonShape != "pill" || th.HeadingFont != "" ||
		Contrast(th.Primary, "#FFFFFF") < 4.5 || Contrast(th.Text, th.Surface) < 4.5 || Contrast(th.SidebarText, th.Sidebar) < 4.5 {
		t.Fatalf("%+v", idea)
	}
	if _, err := th.Clean(); err != nil {
		t.Fatal(err)
	}
	if msg := p.req.Messages[0].Parts[0].Text; !strings.Contains(msg, `"brand_colour":"#8FD14F"`) || !strings.Contains(msg, "Tea & Co") {
		t.Errorf("message %s", msg)
	}
	if _, err := Write(ctx, p, Brief{Wishes: " "}); !errors.Is(err, ErrNoBrief) {
		t.Errorf("empty: %v", err)
	}
	for want, r := range map[error]*reply{
		ErrDeclined:      {res: &ai.Response{StopReason: "refusal"}},
		ErrNoTheme:       {res: &ai.Response{Text: "Here you go"}},
		ai.ErrOverBudget: {err: ai.ErrOverBudget},
	} {
		if _, err := Write(ctx, r, Brief{Wishes: "x"}); !errors.Is(err, want) {
			t.Errorf("want %v, got %v", want, err)
		}
	}
	cutShort := &reply{res: &ai.Response{StopReason: "max_tokens", ToolCalls: p.res.ToolCalls}}
	if _, err := Write(ctx, cutShort, Brief{Wishes: "x"}); !errors.Is(err, ErrNoTheme) {
		t.Errorf("cut short: %v", err)
	}
}
