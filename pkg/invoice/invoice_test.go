package invoice_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/events"
	"github.com/golaravel/golaravel/pkg/invoice"
	"github.com/golaravel/golaravel/pkg/invoice/invoicetest"
)

func TestMemoryStore(t *testing.T) { invoicetest.Run(t, invoice.NewMemoryStore()) }

func TestSQLiteStore(t *testing.T) {
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "i.db")+"?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := invoice.NewSQLStore(db, database.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	invoicetest.Run(t, s)
}

func newManager(t *testing.T, opts invoice.Options) (*invoice.Manager, *invoice.Issuer) {
	t.Helper()
	if opts.Events == nil {
		opts.Events = events.NewDispatcher()
	}
	m := invoice.New(opts)
	iss, err := m.SaveIssuer(context.Background(), &invoice.Issuer{Party: invoice.Party{Name: "Acme <Cloud>", Address: "1 Main St\nLondon"},
		Footer: "Bank: 12-34-56"})
	if err != nil {
		t.Fatal(err)
	}
	return m, iss
}

func TestTaxes(t *testing.T) {
	m, iss := newManager(t, invoice.Options{})
	ctx := context.Background()
	cases := []struct {
		name                 string
		reverse              bool
		lines                []invoice.Line
		subtotal, tax, total int64
		taxes                int
	}{
		{"exclusive", false, []invoice.Line{{Description: "a", Amount: 1000, Tax: &invoice.Tax{Name: "VAT", Rate: 2000}}}, 1000, 200, 1200, 1},
		{"inclusive", false, []invoice.Line{{Description: "a", Amount: 1200, Tax: &invoice.Tax{Name: "VAT", Rate: 2000, Inclusive: true}}}, 1000, 200, 1200, 1},
		{"rounding half up", false, []invoice.Line{{Description: "a", Amount: 333, Tax: &invoice.Tax{Name: "GST", Rate: 1500}}}, 333, 50, 383, 1},
		{"fractional rate", false, []invoice.Line{{Description: "a", Amount: 10000, Tax: &invoice.Tax{Name: "Sales tax", Rate: 825}}}, 10000, 825, 10825, 1},
		{"discount before tax", false, []invoice.Line{{Description: "a", Quantity: 2, UnitAmount: 500, Discount: 100, Tax: &invoice.Tax{Name: "VAT", Rate: 1000}}}, 900, 90, 990, 1},
		{"reverse charge", true, []invoice.Line{{Description: "a", Amount: 1000, Tax: &invoice.Tax{Name: "VAT", Rate: 2000}}}, 1000, 0, 1000, 1},
		{"two rates, discount line", false, []invoice.Line{
			{Description: "a", Amount: 1000, Tax: &invoice.Tax{Name: "VAT", Rate: 2000}},
			{Description: "b", Amount: 1000, Tax: &invoice.Tax{Name: "VAT", Rate: 500}},
			{Description: "c", Amount: 1000, Tax: &invoice.Tax{Name: "VAT", Rate: 2000}},
			{Description: "promo", Amount: -500},
		}, 2500, 450, 2950, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inv, err := m.CreateDraft(ctx, invoice.Invoice{IssuerID: iss.ID, Currency: "USD", ReverseCharge: c.reverse, Lines: c.lines})
			if err != nil {
				t.Fatal(err)
			}
			if inv.Subtotal != c.subtotal || inv.TaxTotal != c.tax || inv.Total != c.total || len(inv.Taxes) != c.taxes {
				t.Fatalf("got %d + %d = %d (%d taxes)", inv.Subtotal, inv.TaxTotal, inv.Total, len(inv.Taxes))
			}
		})
	}
	for name, inv := range map[string]invoice.Invoice{
		"no description":   {Lines: []invoice.Line{{Amount: 1}}},
		"bad currency":     {Currency: "US", Lines: []invoice.Line{{Description: "a", Amount: 1}}},
		"negative total":   {Lines: []invoice.Line{{Description: "a", Amount: -1}}},
		"discount too big": {Lines: []invoice.Line{{Description: "a", Amount: 1, Discount: 2}}},
	} {
		inv.IssuerID = iss.ID
		if inv.Currency == "" {
			inv.Currency = "USD"
		}
		if _, err := m.CreateDraft(ctx, inv); !errors.Is(err, invoice.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if (invoice.Tax{Rate: 825}).Percent() != "8.25%" || (invoice.Tax{Rate: 2000}).Percent() != "20%" {
		t.Fatal("percent")
	}
}

func TestRender(t *testing.T) {
	var chromeArgs []string
	if os.Getenv("CI") != "" {
		chromeArgs = append(chromeArgs, "--no-sandbox") // GitHub's Ubuntu runners have no usable sandbox
	}
	m, iss := newManager(t, invoice.Options{PDF: invoice.ChromePDF("", chromeArgs...)})
	ctx := context.Background()
	inv, _ := m.CreateDraft(ctx, invoice.Invoice{IssuerID: iss.ID, Currency: "USD", ReverseCharge: true, Notes: "Thanks!",
		Customer: invoice.Party{Name: "Globex", TaxID: "DE1"},
		Lines:    []invoice.Line{{Description: "Pro <plan>", Quantity: 2, UnitAmount: 125000, Tax: &invoice.Tax{Name: "VAT", Rate: 1900}}}})
	inv, err := m.Finalize(ctx, inv.ID)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := m.HTML(ctx, inv.ID, &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"INV-00001", "USD 2,500.00", "Acme &lt;Cloud&gt;", "Pro &lt;plan&gt;", "Reverse charge", "Tax ID DE1", "Bank: 12-34-56", "Amount due"} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML is missing %q", want)
		}
	}
	if _, err := exec.LookPath("google-chrome"); err != nil {
		if _, err := exec.LookPath("chromium"); err != nil {
			t.Skip("no Chrome for the PDF check")
		}
	}
	buf.Reset()
	if err := m.PDF(ctx, inv.ID, &buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF-")) {
		t.Fatalf("not a PDF: %q", buf.Bytes()[:min(20, buf.Len())])
	}
	plain, _ := newManager(t, invoice.Options{})
	if err := plain.PDF(ctx, inv.ID, &buf); !errors.Is(err, invoice.ErrNoPDF) {
		t.Fatalf("no renderer: %v", err)
	}
}
