# Invoices & Credit Notes 🧾 (`pkg/invoice`)

`pkg/invoice` issues invoices and credit notes. It covers:

- issuers, each with its own gapless number sequences;
- lines with tax: inclusive or exclusive, any rate, and reverse charge;
- totals and a tax breakdown;
- payments recorded against an invoice;
- a status machine;
- HTML and PDF rendering.

It doesn't collect money: take the payment with [`pkg/payment`](./payment-gateways.md) and record it on the invoice. It doesn't post to the books either: listen to its events and post to [`pkg/ledger`](./ledger.md).

Amounts are integers in the currency's minor unit (cents).

---

## 1. Setup

```go
store, _ := invoice.NewSQLStore(db, database.Postgres) // SQLite, MySQL or Postgres
_ = store.Migrate(ctx)                                 // invoice_issuers, invoices, invoice_sequences

m := invoice.New(invoice.Options{
	Store: store,
	PDF:   invoice.ChromePDF(""), // optional: headless Chrome/Chromium on PATH
})
```

## 2. Issuers

An issuer is whoever puts their name on the invoice. That can be the platform, or a reseller or distributor invoicing its own customers. Each issuer numbers its invoices and its credit notes separately.

```go
iss, _ := m.SaveIssuer(ctx, &invoice.Issuer{
	Party:            invoice.Party{Name: "Acme Cloud Ltd", Address: "1 Main St\nLondon", TaxID: "GB123456789", Email: "billing@acme.test"},
	InvoicePrefix:    "INV-",  // default
	CreditNotePrefix: "CN-",   // default
	Padding:          5,       // INV-00042 (default 5)
	YearlyReset:      true,    // INV-2026-00001, restarting each year
	PaymentTermsDays: 30,      // net 30
	Footer:           "Bank: 12-34-56 / 12345678",
})
```

**Numbering:** numbers are taken when an invoice is finalized, in the same database transaction that stores it. So they never have gaps and are never used twice, even when several invoices are finalized at the same moment. A draft has no number, so deleting one leaves no gap.

**Issuer details:** they are copied onto the invoice when it is finalized (`Invoice.Issuer`). Changing the issuer later doesn't alter invoices already issued.

## 3. Lines and tax

```go
vat := &invoice.Tax{Name: "VAT", Rate: 2000} // basis points: 2000 = 20%, 825 = 8.25%

inv, err := m.CreateDraft(ctx, invoice.Invoice{
	IssuerID: iss.ID,
	Currency: "GBP",
	Customer: invoice.Party{ID: tenantID, Name: "Globex", Email: "ap@globex.test", TaxID: "DE123", Country: "DE"},
	Ref:      "subscription:" + subID,
	Lines: []invoice.Line{
		{Description: "Pro plan, 5 seats", Quantity: 5, UnitAmount: 2900, Tax: vat,
			PeriodStart: start, PeriodEnd: end, Ref: "plan:pro"},
		{Description: "Prorated upgrade", Amount: 1234, Tax: vat}, // computed elsewhere
		{Description: "Launch discount", Amount: -500},           // a discount line
	},
})
```

- **Line amount:** `Quantity × UnitAmount`. If `UnitAmount` is zero, `Amount` is used as given, for prorated charges.
- **Discount:** `Discount` is taken off a line before tax.
- **Exclusive tax** is added on top. **Inclusive tax** (`Inclusive: true`) is already in the amount and gets split out.
- **Rounding:** tax is rounded per line, half away from zero.
- **Reverse charge:** `ReverseCharge: true` charges no tax and prints a note that the customer accounts for it.
- **Totals:** `Subtotal`, `TaxTotal`, `Total` and a `Taxes` breakdown per rate are computed on every save.

Drafts can be edited with `UpdateDraft` (totals are recomputed) and removed with `DeleteDraft`.

## 4. Status

```
draft ──Finalize──▶ open ──payments / credit notes settle it──▶ paid
                     │
                     ├──Void (no payments)──▶ void
                     └──MarkUncollectible──▶ uncollectible ──late payment──▶ paid
```

```go
inv, _ = m.Finalize(ctx, inv.ID) // number, issuer snapshot, IssuedAt, DueAt; paid at once if nothing is due
inv, _ = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: payment.ID, Amount: payment.Amount, Method: "card"})
inv, _ = m.Void(ctx, inv.ID, "Issued twice")
inv, _ = m.MarkUncollectible(ctx, inv.ID, "Customer gone")
```

- **Payments:** a payment's `Ref` is recorded once, so a replayed webhook doesn't pay twice. Partial payments are fine. Paying more than is due returns `ErrOverpaid`.
- **Issued invoices are kept:** a finalized invoice is never edited or deleted. A wrong one is voided (if unpaid) or corrected with a credit note.

A payment recorded by mistake is taken back with `UndoPayment(ctx, inv.ID, ref)`. `books.SyncInvoice` then writes the opposite entry. `SetMeta` keeps your own values on an invoice at any time, and `Invoice.TermsDays` gives one invoice another number of days to pay than the issuer's `Terms`.

## 5. Credit notes

```go
// credit part of an invoice
inv, cn, err := m.CreditNote(ctx, inv.ID, []invoice.Line{{Description: "2 seats removed", Quantity: 2, UnitAmount: 2900, Tax: vat}}, "Downgrade")
// or everything not yet credited
inv, cn, err = m.CreditNote(ctx, inv.ID, nil, "Cancelled")
```

A credit note gets its own number (`CN-00001`) and points to the invoice (`CreditFor`). What it does depends on the invoice:

- **Open invoice:** it lowers what is due, and settles the invoice when nothing is left.
- **Paid invoice:** it is credit the customer is owed. Refund it through `pkg/payment`, or use it on a later invoice.
- **Limit:** you can't credit more than the invoice's total.

## 6. Listing

```go
open, n, _ := m.Invoices(ctx, invoice.Query{Status: invoice.Open, CustomerID: tenantID, Limit: 20})
overdue, _, _ := m.Invoices(ctx, invoice.Query{Overdue: true}) // open and past DueAt: dunning
```

## 7. Events

| Event | When |
|---|---|
| `invoice.finalized` | an invoice or credit note is issued |
| `invoice.payment_recorded` | a payment is added |
| `invoice.paid` | nothing is left due |
| `invoice.voided` | an invoice is voided |
| `invoice.uncollectible` | an invoice is written off |
| `invoice.credited` | a credit note is issued against an invoice |

The payload is `invoice.Event{Invoice, Payment, CreditNote}`. Listeners do the rest: email the PDF, post revenue to the ledger, accrue a commission. A failing listener is logged and doesn't undo the change.

## 8. Rendering

```go
m.HTML(ctx, inv.ID, w) // the built-in layout (invoice.Document, a templ component)
m.PDF(ctx, inv.ID, w)  // the same, printed by Options.PDF
```

Use your own layout, for a partner's branding for example, with `Options.Renderer: invoice.TemplRenderer(MyInvoice)` or any `invoice.Renderer`.

`invoice.ChromePDF(path, args...)` prints with headless Chrome or Chromium. In containers or CI runners where Chrome's sandbox can't start ("No usable sandbox"), pass `"--no-sandbox"` as an extra argument, and only there. To use another engine (wkhtmltopdf, a PDF service), implement `invoice.PDFRenderer`.

## 9. Tenants

With `Options{Tenancy: true}`, issuers and invoices belong to a tenant, and the platform's own are under `""`. A reseller can then invoice its customers with its own issuer and numbers. The scope comes from the context, as in `pkg/payment` and `pkg/ledger`:

- `invoice.ForPlatform(ctx)`, `invoice.ForTenant(ctx, id)` or `privacy.WithTenantID`;
- `privacy.WithBypassTenancy` for reads across tenants.

Other tenants' issuers and invoices answer `ErrNotFound`.

## 10. Payments the customer reports (`pkg/invoice/proofs`)

A customer who pays by bank transfer sends what they paid, the reference and photos or PDFs of the receipts. Staff check
the bank account and accept it, which records the payment, or reject it with a reason the customer sees. Nobody types the
payment in by hand.

```go
store, _ := proofs.NewSQLStore(db, database.Postgres) // table invoice_proofs; store.Migrate(ctx) creates it
m, _ := proofs.New(proofs.Options{Invoices: invoices, Store: store, Disk: "local"})

p, err := m.Submit(ctx, proofs.Submission{InvoiceID: inv.ID, CustomerID: tenantID, Amount: 200_00,
	Reference: "BOC-778812", Files: []proofs.Upload{{Name: "slip.jpg", Data: data}}, By: "owner@shop.lk"})

list, n, _ := m.Proofs(ctx, proofs.Query{Status: proofs.Pending, Limit: 25}) // or by InvoiceIDs, CustomerID, Search
p, err = m.Accept(ctx, p.ID, 0, "staff@example.com")                         // 0: the amount reported
p, err = m.Reject(ctx, p.ID, "This is not in our account", "staff@example.com")
```

- **Several payments:** an invoice can have any number of proofs, each with its own amount and up to `MaxFiles` receipts
  (default 3), and each is decided on its own. Those waiting never add up to more than is due.
- **A reference or a receipt is required.** The same reference, or the same files, can't be sent twice for an invoice
  unless the first was rejected.
- **Receipts** are JPEG, PNG, WebP or PDF, checked by content, up to `MaxBytes` (default 10 MB). They go to a private
  disk. `FileURL` gives a link that expires, `OpenFile` the file itself.
- **Accept** records the payment once, under `Proof.PaymentRef()`, even when two people press at once or the server stops
  halfway.
- **Errors** say what is wrong in words for the user, and match `ErrInvalid`, `ErrDuplicate`, `ErrNothingDue`,
  `ErrDecided`, `ErrConflict` or `ErrNotFound`.
- **Events:** `invoice.proof_submitted`, `invoice.proof_accepted` and `invoice.proof_rejected`, with a `proofs.Event`.
- With `Tenancy: true` the scope comes from the context, as in section 9.

## 11. Testing your store

`pkg/invoice/invoicetest` is the conformance suite the built-in stores pass. It covers the status machine, idempotent payments, credit notes, gapless numbering under concurrency, overdue queries and tenant isolation:

```go
func TestInvoiceStore(t *testing.T) { invoicetest.Run(t, myStore) }
```
