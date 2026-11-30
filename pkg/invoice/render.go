package invoice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/a-h/templ"

	"github.com/golaravel/golaravel/pkg/payment"
)

// ErrNoPDF is returned by Manager.PDF when Options.PDF is not set.
var ErrNoPDF = errors.New("invoice: no PDF renderer configured (Options.PDF)")

// Renderer turns an invoice into an HTML document.
type Renderer interface {
	Render(ctx context.Context, w io.Writer, inv *Invoice) error
}

// RendererFunc adapts a function to Renderer.
type RendererFunc func(ctx context.Context, w io.Writer, inv *Invoice) error

// Render calls f.
func (f RendererFunc) Render(ctx context.Context, w io.Writer, inv *Invoice) error {
	return f(ctx, w, inv)
}

// TemplRenderer renders with a templ component of your own, e.g. one with
// a partner's branding.
func TemplRenderer(component func(inv *Invoice) templ.Component) Renderer {
	return RendererFunc(func(ctx context.Context, w io.Writer, inv *Invoice) error {
		return component(inv).Render(ctx, w)
	})
}

// DefaultRenderer is the built-in layout (Document).
func DefaultRenderer() Renderer { return TemplRenderer(Document) }

// PDFRenderer prints an HTML document as a PDF.
type PDFRenderer interface {
	PDF(ctx context.Context, html []byte, w io.Writer) error
}

// HTML writes an invoice as HTML.
func (m *Manager) HTML(ctx context.Context, id string, w io.Writer) error {
	inv, err := m.Invoice(ctx, id)
	if err != nil {
		return err
	}
	return m.renderer.Render(ctx, w, inv)
}

// PDF writes an invoice as a PDF, through Options.PDF.
func (m *Manager) PDF(ctx context.Context, id string, w io.Writer) error {
	if m.pdf == nil {
		return ErrNoPDF
	}
	inv, err := m.Invoice(ctx, id)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := m.renderer.Render(ctx, &buf, inv); err != nil {
		return err
	}
	return m.pdf.PDF(ctx, buf.Bytes(), w)
}

// ChromePDF prints with headless Chrome or Chromium. path is the browser
// binary; empty looks for chromium, chromium-browser, google-chrome and
// google-chrome-stable on PATH. args are extra command-line flags, such as
// "--no-sandbox" where the browser's sandbox can't start (some containers
// and CI runners): it only renders the app's own invoice HTML, but leave
// the sandbox on wherever it works.
func ChromePDF(path string, args ...string) PDFRenderer { return chromePDF{path: path, args: args} }

type chromePDF struct {
	path string
	args []string
}

func (c chromePDF) PDF(ctx context.Context, html []byte, w io.Writer) error {
	bin := c.path
	if bin == "" {
		for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"} {
			if p, err := exec.LookPath(name); err == nil {
				bin = p
				break
			}
		}
	}
	if bin == "" {
		return fmt.Errorf("invoice: no Chrome or Chromium found for PDF rendering")
	}
	dir, err := os.MkdirTemp("", "invoice-pdf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "invoice.html"), filepath.Join(dir, "invoice.pdf")
	if err := os.WriteFile(in, html, 0o600); err != nil {
		return err
	}
	args := append([]string{"--headless=new", "--disable-gpu", "--no-pdf-header-footer",
		"--disable-extensions", "--disable-background-networking", "--user-data-dir=" + filepath.Join(dir, "profile"),
		"--print-to-pdf=" + out}, c.args...)
	cmd := exec.CommandContext(ctx, bin, append(args, "file://"+in)...)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("invoice: chrome: %v: %s", err, bytes.TrimSpace(msg))
	}
	f, err := os.Open(out)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// ---- template helpers ------------------------------------------------------

func money(amount int64, currency string) string { return payment.FormatMoney(amount, currency) }

func issuerOf(inv *Invoice) *Issuer {
	if inv.Issuer != nil {
		return inv.Issuer
	}
	return &Issuer{}
}

func statusLabel(s Status) string {
	switch s {
	case Uncollectible:
		return "Uncollectible"
	case "":
		return ""
	}
	return string(s[0]-'a'+'A') + string(s[1:])
}
