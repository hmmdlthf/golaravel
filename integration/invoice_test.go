package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/invoice"
	"github.com/golaravel/golaravel/pkg/invoice/invoicetest"
)

func TestInvoiceStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			prefix := "iti" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"invoices", "invoice_issuers", "invoice_sequences"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			s, err := invoice.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := s.Migrate(context.Background()); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			invoicetest.Run(t, s)
		})
	}
}
