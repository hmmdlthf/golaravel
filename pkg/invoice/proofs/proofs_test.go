package proofs_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/events"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/invoice/proofs"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

var (
	png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	pdf = []byte("%PDF-1.4 receipt")
)

type env struct {
	t    *testing.T
	inv  *invoice.Manager
	m    *proofs.Manager
	ctx  context.Context
	iss  string
	disk *storage.LocalDriver
	mu   sync.Mutex
	seen map[string]int
}

func stores(t *testing.T, run func(t *testing.T, s proofs.Store)) {
	t.Run("memory", func(t *testing.T) { run(t, proofs.NewMemoryStore()) })
	sqlStore := func(t *testing.T, db *sql.DB, d database.Dialect) {
		s, err := proofs.NewSQLStore(db, d, "t_")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := s.Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.Exec("DELETE FROM t_invoice_proofs"); err != nil {
			t.Fatal(err)
		}
		run(t, s)
	}
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "p.db")+"?_busy_timeout=5000&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		sqlStore(t, db, database.SQLite)
	})
	if url := os.Getenv("PROOFS_POSTGRES_URL"); url != "" {
		t.Run("postgres", func(t *testing.T) {
			db, err := sql.Open("pgx", url)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sqlStore(t, db, database.Postgres)
		})
	}
}

func newEnv(t *testing.T, s proofs.Store, inv invoice.Store) *env {
	t.Helper()
	e := &env{t: t, seen: map[string]int{}, ctx: invoice.ForPlatform(context.Background())}
	var err error
	if e.disk, err = storage.NewLocalDriver(t.TempDir(), "/storage", "secret"); err != nil {
		t.Fatal(err)
	}
	name := "proofs-" + t.Name()
	storage.RegisterDisk(name, e.disk)
	ev := events.NewDispatcher()
	for _, n := range []string{proofs.EventSubmitted, proofs.EventAccepted, proofs.EventRejected, invoice.EventPaid} {
		ev.Listen(n, func(any) error { e.mu.Lock(); e.seen[n]++; e.mu.Unlock(); return nil })
	}
	e.inv = invoice.New(invoice.Options{Tenancy: true, Events: ev, Store: inv})
	if e.m, err = proofs.New(proofs.Options{Invoices: e.inv, Store: s, Tenancy: true, Disk: name, Events: ev}); err != nil {
		t.Fatal(err)
	}
	iss, err := e.inv.SaveIssuer(e.ctx, &invoice.Issuer{Party: invoice.Party{Name: "Acme"}})
	if err != nil {
		t.Fatal(err)
	}
	e.iss = iss.ID
	return e
}

func (e *env) invoice(customer string, total int64) *invoice.Invoice {
	e.t.Helper()
	d, err := e.inv.CreateDraft(e.ctx, invoice.Invoice{IssuerID: e.iss, Currency: "LKR", Customer: invoice.Party{ID: customer, Name: "Shop " + customer},
		Lines: []invoice.Line{{Description: "Credits", UnitAmount: total}}})
	if err == nil {
		d, err = e.inv.Finalize(e.ctx, d.ID)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) submit(s proofs.Submission) *proofs.Proof {
	e.t.Helper()
	p, err := e.m.Submit(e.ctx, s)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) refused(kind error, what string, err error) {
	e.t.Helper()
	if !errors.Is(err, kind) {
		e.t.Fatalf("%s: got %v, want %v", what, err, kind)
	}
}

// One invoice paid in several transfers, each with its own receipts, each
// decided on its own.
func TestSeveralPayments(t *testing.T) {
	stores(t, func(t *testing.T, s proofs.Store) {
		e := newEnv(t, s, nil)
		inv := e.invoice("a", 35000)
		other := e.invoice("b", 10000)

		p1 := e.submit(proofs.Submission{InvoiceID: inv.ID, CustomerID: "a", Amount: 20000, Reference: " BOC  77 ", By: "owner",
			Files: []proofs.Upload{{Name: `C:\pics\my slip.png`, Data: png}, {Name: "bank.pdf", Data: pdf}}})
		if p1.Reference != "BOC 77" || len(p1.Files) != 2 || p1.Files[0].Name != "my slip.png" || p1.Files[1].ContentType != "application/pdf" {
			t.Fatalf("proof %+v", p1)
		}
		r, f, err := e.m.OpenFile(e.ctx, p1.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(r); !bytes.Equal(b, pdf) || f.Name != "bank.pdf" {
			t.Fatalf("receipt %q %+v", b, f)
		}
		r.Close()
		if e.m.FileURL(p1.Files[0], time.Minute) == "" {
			t.Fatal("no link to the receipt")
		}
		_, _, err = e.m.OpenFile(e.ctx, p1.ID, 2)
		e.refused(proofs.ErrNotFound, "a receipt it does not have", err)

		_, err = e.m.Submit(e.ctx, proofs.Submission{InvoiceID: inv.ID, Amount: 100, Reference: "boc77"})
		e.refused(proofs.ErrDuplicate, "the same reference again", err)
		_, err = e.m.Submit(e.ctx, proofs.Submission{InvoiceID: inv.ID, Amount: 15001, Reference: "x"})
		e.refused(proofs.ErrInvalid, "more than is left", err)

		p2 := e.submit(proofs.Submission{InvoiceID: inv.ID, Files: []proofs.Upload{{Name: "2.pdf", Data: pdf}}}) // the rest
		if p2.Amount != 15000 {
			t.Fatalf("the rest is %d", p2.Amount)
		}
		_, err = e.m.Submit(e.ctx, proofs.Submission{InvoiceID: inv.ID, Reference: "more"})
		e.refused(proofs.ErrNothingDue, "everything is already reported", err)
		e.submit(proofs.Submission{InvoiceID: other.ID, Reference: "BOC 77"}) // one transfer can pay two invoices

		by, err := e.m.WaitingByInvoice(e.ctx, inv.ID, other.ID)
		if err != nil || by[inv.ID] != (proofs.Totals{Count: 2, Amount: 35000}) || by[other.ID].Count != 1 {
			t.Fatalf("waiting %+v %v", by, err)
		}
		if by, _ := e.m.WaitingByCustomer(e.ctx, "a"); len(by) != 1 {
			t.Fatalf("waiting of a: %+v", by)
		}

		if p1, err = e.m.Accept(e.ctx, p1.ID, 0, "staff"); err != nil || p1.Status != proofs.Accepted || p1.AcceptedAmount != 20000 {
			t.Fatalf("accept %+v %v", p1, err)
		}
		got, _ := e.inv.Invoice(e.ctx, inv.ID)
		if got.Status != invoice.Open || got.AmountDue != 15000 {
			t.Fatalf("after the first: %s, %d due", got.Status, got.AmountDue)
		}
		_, err = e.m.Accept(e.ctx, p1.ID, 0, "staff")
		e.refused(proofs.ErrDecided, "accept twice", err)
		_, err = e.m.Reject(e.ctx, p1.ID, "late", "staff")
		e.refused(proofs.ErrDecided, "reject an accepted one", err)

		_, err = e.m.Reject(e.ctx, p2.ID, "  ", "staff")
		e.refused(proofs.ErrInvalid, "reject without a reason", err)
		if p2, err = e.m.Reject(e.ctx, p2.ID, "Not readable", "staff"); err != nil || p2.Status != proofs.Rejected || p2.Reason != "Not readable" {
			t.Fatalf("reject %+v %v", p2, err)
		}
		p3 := e.submit(proofs.Submission{InvoiceID: inv.ID, Files: []proofs.Upload{{Name: "2.pdf", Data: pdf}}}) // a rejected receipt may come again
		_, err = e.m.Accept(e.ctx, p3.ID, 15001, "staff")
		e.refused(proofs.ErrInvalid, "accept more than is due", err)
		if _, err = e.m.Accept(e.ctx, p3.ID, 15000, "staff"); err != nil {
			t.Fatal(err)
		}
		if got, _ = e.inv.Invoice(e.ctx, inv.ID); got.Status != invoice.Paid || len(got.Payments) != 2 {
			t.Fatalf("in the end: %+v", got)
		}
		_, err = e.m.Submit(e.ctx, proofs.Submission{InvoiceID: inv.ID, Reference: "late"})
		e.refused(proofs.ErrNothingDue, "a paid invoice", err)
		if e.seen[proofs.EventSubmitted] != 4 || e.seen[proofs.EventAccepted] != 2 || e.seen[proofs.EventRejected] != 1 || e.seen[invoice.EventPaid] != 1 {
			t.Fatalf("events %v", e.seen)
		}

		list, n, err := e.m.Proofs(e.ctx, proofs.Query{Limit: 2})
		if err != nil || n != 4 || len(list) != 2 || list[0].Status != proofs.Pending || list[1].ID != p3.ID {
			t.Fatalf("list %d %+v %v", n, list, err)
		}
		if _, n, _ = e.m.Proofs(e.ctx, proofs.Query{Search: "boc 77"}); n != 2 {
			t.Fatalf("search: %d", n)
		}
		if _, n, _ = e.m.Proofs(e.ctx, proofs.Query{Search: "b_c"}); n != 0 {
			t.Fatalf("search takes wildcards: %d", n)
		}
		if list, n, _ = e.m.Proofs(e.ctx, proofs.Query{Offset: 3}); n != 4 || len(list) != 1 {
			t.Fatalf("offset: %d of %d", len(list), n)
		}
	})
}

func TestRefusedSubmissions(t *testing.T) {
	e := newEnv(t, nil, nil)
	inv := e.invoice("a", 1000)
	for what, c := range map[string]struct {
		s    proofs.Submission
		kind error
	}{
		"nothing to go on":     {proofs.Submission{}, proofs.ErrInvalid},
		"someone else's":       {proofs.Submission{CustomerID: "b", Reference: "r"}, proofs.ErrNotFound},
		"negative":             {proofs.Submission{Amount: -1, Reference: "r"}, proofs.ErrInvalid},
		"an empty file":        {proofs.Submission{Files: []proofs.Upload{{Name: "a.png"}}}, proofs.ErrInvalid},
		"a web page as a png":  {proofs.Submission{Files: []proofs.Upload{{Name: "a.png", Data: []byte("<html><script>")}}}, proofs.ErrInvalid},
		"too large":            {proofs.Submission{Files: []proofs.Upload{{Name: "a.png", Data: append(bytes.Clone(png), make([]byte, 10<<20)...)}}}, proofs.ErrInvalid},
		"too many files":       {proofs.Submission{Files: make([]proofs.Upload, 4)}, proofs.ErrInvalid},
		"a good and a bad one": {proofs.Submission{Files: []proofs.Upload{{Name: "a.png", Data: png}, {Name: "b", Data: []byte("text")}}}, proofs.ErrInvalid},
	} {
		c.s.InvoiceID = inv.ID
		_, err := e.m.Submit(e.ctx, c.s)
		if !errors.Is(err, c.kind) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(e.disk.Root(), "payment-proofs", "*", "*")); len(files) != 0 {
		t.Fatalf("refused files were kept: %v", files)
	}
	if _, err := e.m.Submit(e.ctx, proofs.Submission{InvoiceID: "nope", Reference: "r"}); !errors.Is(err, proofs.ErrNotFound) {
		t.Fatal(err)
	}
	// another tenant sees nothing of the platform's
	p := e.submit(proofs.Submission{InvoiceID: inv.ID, Reference: "r"})
	theirs := invoice.ForTenant(context.Background(), "t2")
	if _, err := e.m.Proof(theirs, p.ID); !errors.Is(err, proofs.ErrNotFound) {
		t.Fatal(err)
	}
	if _, n, _ := e.m.Proofs(theirs, proofs.Query{}); n != 0 {
		t.Fatalf("listed %d of the platform's", n)
	}
	// money that came another way first
	if _, err := e.inv.RecordPayment(e.ctx, inv.ID, invoice.PaymentRecord{Ref: "cash", Amount: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Accept(e.ctx, p.ID, 0, "s"); !errors.Is(err, proofs.ErrNothingDue) {
		t.Fatal(err)
	}
}

// Two staff at once, and an accept cut short after the payment.
func TestAcceptOnce(t *testing.T) {
	stores(t, func(t *testing.T, s proofs.Store) {
		e := newEnv(t, s, nil)
		inv := e.invoice("a", 1000)
		p := e.submit(proofs.Submission{InvoiceID: inv.ID, Amount: 400, Reference: "r"})
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if i%2 == 0 {
					_, _ = e.m.Accept(e.ctx, p.ID, 0, fmt.Sprint("staff", i))
				} else {
					_, _ = e.m.Reject(e.ctx, p.ID, "no", "staff")
				}
			})
		}
		wg.Wait()
		got, _ := e.inv.Invoice(e.ctx, inv.ID)
		q, err := e.m.Proof(e.ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if paid := got.AmountPaid; (paid == 400) != (q.Status == proofs.Accepted) || paid != 0 && paid != 400 {
			t.Fatalf("paid %d, proof %s", paid, q.Status)
		}

		p = e.submit(proofs.Submission{InvoiceID: inv.ID, Amount: 100, Reference: "r2"})
		if _, err := e.inv.RecordPayment(e.ctx, inv.ID, invoice.PaymentRecord{Ref: p.PaymentRef(), Amount: 90}); err != nil {
			t.Fatal(err)
		}
		_, err = e.m.Reject(e.ctx, p.ID, "no", "staff")
		e.refused(proofs.ErrDecided, "reject after the payment", err)
		if p, err = e.m.Accept(e.ctx, p.ID, 100, "staff"); err != nil || p.AcceptedAmount != 90 {
			t.Fatalf("finishing it: %+v %v", p, err)
		}
	})
}
