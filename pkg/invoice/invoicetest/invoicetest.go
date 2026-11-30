// Package invoicetest checks an invoice.Store: run it against your own
// store, or against the SQL store on each database you deploy to.
package invoicetest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/events"
	"github.com/golaravel/golaravel/pkg/invoice"
	"github.com/golaravel/golaravel/pkg/privacy"
)

// Run checks store (empty, migrated) through a Manager with tenancy on.
func Run(t *testing.T, store invoice.Store) {
	t.Helper()
	clock := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Millisecond)
		return clock
	}
	ev := events.NewDispatcher()
	var seen []string
	var seenMu sync.Mutex
	for _, name := range []string{invoice.EventFinalized, invoice.EventPaid, invoice.EventPaymentAdded, invoice.EventVoided, invoice.EventCredited} {
		ev.Listen(name, func(n string) events.Listener {
			return func(any) error { seenMu.Lock(); seen = append(seen, n); seenMu.Unlock(); return nil }
		}(name))
	}
	m := invoice.New(invoice.Options{Store: store, Tenancy: true, Now: now, Events: ev})
	ctx := invoice.ForPlatform(context.Background())

	iss, err := m.SaveIssuer(ctx, &invoice.Issuer{Party: invoice.Party{Name: "Acme Cloud Ltd", TaxID: "GB123"}, PaymentTermsDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	vat := &invoice.Tax{Name: "VAT", Rate: 2000}
	draft := func(t *testing.T, ctx context.Context, issuer string, lines ...invoice.Line) *invoice.Invoice {
		t.Helper()
		inv, err := m.CreateDraft(ctx, invoice.Invoice{IssuerID: issuer, Currency: "usd",
			Customer: invoice.Party{ID: "cust_1", Name: "Globex"}, Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}

	t.Run("draft, finalize, pay", func(t *testing.T) {
		inv := draft(t, ctx, iss.ID, invoice.Line{Description: "Pro plan", Quantity: 3, UnitAmount: 2900, Tax: vat})
		if inv.Subtotal != 8700 || inv.TaxTotal != 1740 || inv.Total != 10440 || inv.Number != "" || inv.Status != invoice.Draft {
			t.Fatalf("draft %+v", inv)
		}
		inv, err := m.UpdateDraft(ctx, inv.ID, func(inv *invoice.Invoice) error {
			inv.Lines = append(inv.Lines, invoice.Line{Description: "Setup", Amount: 1000})
			return nil
		})
		if err != nil || inv.Total != 11440 {
			t.Fatalf("edit draft: %+v %v", inv, err)
		}
		if inv, err = m.Finalize(ctx, inv.ID); err != nil {
			t.Fatal(err)
		}
		if inv.Number != "INV-00001" || inv.Status != invoice.Open || inv.Issuer == nil || inv.Issuer.TaxID != "GB123" ||
			inv.DueAt.Sub(inv.IssuedAt) != 14*24*time.Hour {
			t.Fatalf("finalized %+v", inv)
		}
		if _, err := m.UpdateDraft(ctx, inv.ID, func(*invoice.Invoice) error { return nil }); !errors.Is(err, invoice.ErrStatus) {
			t.Fatalf("edited an issued invoice: %v", err)
		}
		if err := m.DeleteDraft(ctx, inv.ID); !errors.Is(err, invoice.ErrStatus) {
			t.Fatalf("deleted an issued invoice: %v", err)
		}
		if _, err := m.Finalize(ctx, inv.ID); !errors.Is(err, invoice.ErrStatus) {
			t.Fatalf("finalized twice: %v", err)
		}
		// issuer changes don't touch issued invoices
		iss2 := *iss
		iss2.TaxID = "GB999"
		if _, err := m.SaveIssuer(ctx, &iss2); err != nil {
			t.Fatal(err)
		}
		if got, _ := m.Invoice(ctx, inv.ID); got.Issuer.TaxID != "GB123" {
			t.Fatalf("issuer snapshot changed: %s", got.Issuer.TaxID)
		}
		if inv, err = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "pay_1", Amount: 5000}); err != nil || inv.AmountDue != 6440 || inv.Status != invoice.Open {
			t.Fatalf("partial payment %+v %v", inv, err)
		}
		if inv, err = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "pay_1", Amount: 5000}); err != nil || inv.AmountPaid != 5000 {
			t.Fatalf("replayed payment counted twice: %+v %v", inv, err)
		}
		if _, err = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "pay_2", Amount: 7000}); !errors.Is(err, invoice.ErrOverpaid) {
			t.Fatalf("overpaid: %v", err)
		}
		if inv, err = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "pay_2", Amount: 6440}); err != nil || inv.Status != invoice.Paid || inv.PaidAt.IsZero() {
			t.Fatalf("paid %+v %v", inv, err)
		}
		if _, err := m.Void(ctx, inv.ID, "x"); !errors.Is(err, invoice.ErrStatus) {
			t.Fatalf("voided a paid invoice: %v", err)
		}
	})

	t.Run("void and write off", func(t *testing.T) {
		inv := draft(t, ctx, iss.ID, invoice.Line{Description: "A", Amount: 100})
		if err := m.DeleteDraft(ctx, inv.ID); err != nil {
			t.Fatalf("delete draft: %v", err)
		}
		inv = draft(t, ctx, iss.ID, invoice.Line{Description: "B", Amount: 100})
		inv, _ = m.Finalize(ctx, inv.ID)
		if inv.Number != "INV-00002" {
			t.Fatalf("a deleted draft used a number: %s", inv.Number)
		}
		if inv, err = m.Void(ctx, inv.ID, "duplicate"); err != nil || inv.Status != invoice.Void || inv.Number != "INV-00002" {
			t.Fatalf("void %+v %v", inv, err)
		}
		inv = draft(t, ctx, iss.ID, invoice.Line{Description: "C", Amount: 100})
		inv, _ = m.Finalize(ctx, inv.ID)
		if inv, err = m.MarkUncollectible(ctx, inv.ID, "gone"); err != nil || inv.Status != invoice.Uncollectible {
			t.Fatalf("write off %+v %v", inv, err)
		}
		if inv, err = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "late", Amount: 100}); err != nil || inv.Status != invoice.Paid {
			t.Fatalf("late payment %+v %v", inv, err)
		}
	})

	t.Run("credit notes", func(t *testing.T) {
		inv := draft(t, ctx, iss.ID, invoice.Line{Description: "Seats", Quantity: 10, UnitAmount: 1000, Tax: vat})
		inv, _ = m.Finalize(ctx, inv.ID)
		// partial credit on an open invoice lowers what is due
		inv, cn, err := m.CreditNote(ctx, inv.ID, []invoice.Line{{Description: "2 seats removed", Quantity: 2, UnitAmount: 1000, Tax: vat}}, "downgrade")
		if err != nil {
			t.Fatal(err)
		}
		if cn.Number != "CN-00001" || cn.Total != 2400 || cn.Kind != invoice.KindCreditNote || cn.Status != invoice.Paid || cn.CreditFor != inv.ID {
			t.Fatalf("credit note %+v", cn)
		}
		if inv.AmountCredited != 2400 || inv.AmountDue != 9600 || inv.Status != invoice.Open {
			t.Fatalf("credited invoice %+v", inv)
		}
		if _, _, err := m.CreditNote(ctx, inv.ID, []invoice.Line{{Description: "too much", Amount: 9601}}, ""); !errors.Is(err, invoice.ErrOverpaid) {
			t.Fatalf("credit beyond the total: %v", err)
		}
		// crediting the rest settles it
		inv, cn2, err := m.CreditNote(ctx, inv.ID, nil, "cancelled")
		if err != nil || cn2.Total != 9600 || cn2.Number != "CN-00002" || inv.Status != invoice.Paid || inv.AmountDue != 0 {
			t.Fatalf("rest credited: %+v %+v %v", inv, cn2, err)
		}
		if _, _, err := m.CreditNote(ctx, inv.ID, nil, ""); !errors.Is(err, invoice.ErrOverpaid) {
			t.Fatalf("credited twice: %v", err)
		}
		// next invoice number is unaffected by credit notes
		next := draft(t, ctx, iss.ID, invoice.Line{Description: "D", Amount: 1})
		if next, _ = m.Finalize(ctx, next.ID); next.Number != "INV-00005" {
			t.Fatalf("invoice numbers: %s", next.Number)
		}
		list, n, err := m.Invoices(ctx, invoice.Query{Kind: invoice.KindCreditNote})
		if err != nil || n != 2 || len(list) != 2 {
			t.Fatalf("credit notes listed: %d %v", n, err)
		}
	})

	t.Run("numbers are gapless under concurrency", func(t *testing.T) {
		other, _ := m.SaveIssuer(ctx, &invoice.Issuer{Party: invoice.Party{Name: "Reseller"}, InvoicePrefix: "R-", CreditNotePrefix: "RC-", Padding: 3, YearlyReset: true, PaymentTermsDays: 30})
		var ids []string
		for i := 0; i < 10; i++ {
			ids = append(ids, draft(t, ctx, other.ID, invoice.Line{Description: "x", Amount: 10}).ID)
		}
		var wg sync.WaitGroup
		nums := make([]string, len(ids))
		errs := make([]error, len(ids))
		for i, id := range ids {
			wg.Add(1)
			go func(i int, id string) {
				defer wg.Done()
				inv, err := m.Finalize(ctx, id)
				errs[i] = err
				if inv != nil {
					nums[i] = inv.Number
				}
			}(i, id)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		sort.Strings(nums)
		for i, n := range nums {
			if want := fmt.Sprintf("R-2026-%03d", i+1); n != want {
				t.Fatalf("numbers %v", nums)
			}
		}
	})

	t.Run("overdue", func(t *testing.T) {
		list, _, err := m.Invoices(ctx, invoice.Query{Overdue: true, Now: clock.AddDate(0, 0, 15)})
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range list {
			if inv.Status != invoice.Open {
				t.Fatalf("overdue lists %s", inv.Status)
			}
		}
		if len(list) == 0 {
			t.Fatal("no overdue invoices")
		}
		if list, _, _ := m.Invoices(ctx, invoice.Query{Overdue: true, Now: clock}); len(list) != 0 {
			t.Fatalf("overdue before the due date: %d", len(list))
		}
	})

	t.Run("tenants keep separate invoices", func(t *testing.T) {
		a, b := privacy.WithTenantID(context.Background(), "reseller-a"), privacy.WithTenantID(context.Background(), "reseller-b")
		aIss, err := m.SaveIssuer(a, &invoice.Issuer{Party: invoice.Party{Name: "Reseller A"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.CreateDraft(b, invoice.Invoice{IssuerID: aIss.ID, Currency: "USD", Lines: []invoice.Line{{Description: "x", Amount: 1}}}); !errors.Is(err, invoice.ErrNotFound) {
			t.Fatalf("b used a's issuer: %v", err)
		}
		inv := draft(t, a, aIss.ID, invoice.Line{Description: "x", Amount: 1})
		inv, _ = m.Finalize(a, inv.ID)
		if inv.Number != "INV-00001" {
			t.Fatalf("a's own sequence: %s", inv.Number)
		}
		if _, err := m.Invoice(b, inv.ID); !errors.Is(err, invoice.ErrNotFound) {
			t.Fatalf("b read a's invoice: %v", err)
		}
		if _, err := m.RecordPayment(b, inv.ID, invoice.PaymentRecord{Ref: "p", Amount: 1}); !errors.Is(err, invoice.ErrNotFound) {
			t.Fatalf("b paid a's invoice: %v", err)
		}
		if _, err := m.Invoice(context.Background(), inv.ID); !errors.Is(err, privacy.ErrTenantMissing) {
			t.Fatalf("no scope: %v", err)
		}
		list, _, err := m.Invoices(b, invoice.Query{})
		if err != nil || len(list) != 0 {
			t.Fatalf("b lists %d", len(list))
		}
		all, _, err := m.Invoices(privacy.WithBypassTenancy(context.Background()), invoice.Query{Limit: 1000})
		if err != nil || len(all) < 2 {
			t.Fatalf("support view: %d %v", len(all), err)
		}
	})

	seenMu.Lock()
	defer seenMu.Unlock()
	count := map[string]int{}
	for _, n := range seen {
		count[n]++
	}
	if count[invoice.EventFinalized] == 0 || count[invoice.EventPaid] == 0 || count[invoice.EventCredited] != 2 || count[invoice.EventVoided] != 1 {
		t.Fatalf("events %v", count)
	}
}
