# Double-Entry Ledger 📒 (`pkg/ledger`)

`pkg/ledger` is the book of record for money your app owes or is owed outside a payment gateway: commissions owed to agents, reseller margins, customer credit, payout wallets. It is a double-entry ledger:

- **Accounts** have a type: asset, liability, equity, revenue or expense.
- **Transactions** are made of entries, and they always balance in each currency: the debits equal the credits.
- **Balances** are sums of entries. Nothing is ever updated or deleted. A mistake is undone with `Reverse`, which posts the opposite entries.

Amounts are integers in the currency's minor unit (cents), as in [`pkg/payment`](./payment-gateways.md).

---

## 1. Setup

```go
store, _ := ledger.NewSQLStore(db, database.Postgres) // SQLite, MySQL or Postgres
_ = store.Migrate(ctx)                                // ledger_accounts, ledger_transactions, ledger_entries

l := ledger.New(ledger.Options{Store: store})
```

`ledger.New(ledger.Options{})` with no store keeps everything in memory, for tests.

On SQLite, open the database with `_txlock=immediate` (or a single connection) so concurrent postings wait for each other instead of failing with "database is locked".

## 2. Accounts

```go
cash, _ := l.EnsureAccount(ctx, ledger.Account{Code: "cash:stripe", Type: ledger.Asset})
sales, _ := l.EnsureAccount(ctx, ledger.Account{Code: "revenue:subscriptions", Type: ledger.Revenue})
owed, _ := l.EnsureAccount(ctx, ledger.Account{
	Code:       "partner:42:commission",
	Name:       "Commission owed to Partner 42",
	Type:       ledger.Liability,
	Currency:   "USD", // optional: refuse entries in other currencies
	NoNegative: true,  // optional: never let the balance go below zero
})
```

- **Codes:** a code is unique within a tenant. Use a naming scheme that makes listing easy: `l.Accounts(ctx, ledger.AccountQuery{CodePrefix: "partner:42:"})`.
- **EnsureAccount:** it returns the existing account, so it's safe to call on every posting.

## 3. Posting

A positive entry amount is a **debit**, a negative one a **credit**. `ledger.Debit` and `ledger.Credit` build them:

```go
tx, err := l.Post(ctx, ledger.Transaction{
	Key:         "commission:" + invoiceID, // idempotency key
	Ref:         "invoice:" + invoiceID,
	Description: "Commission on INV-00042",
	Entries: []ledger.Entry{
		ledger.Debit(commissionExpense.ID, 1500, "USD"),
		ledger.Credit(owed.ID, 1500, "USD"),
	},
})
```

`Post` refuses a transaction when:

- its entries don't balance in every currency (`ErrUnbalanced`);
- it has fewer than two entries, or an amount is zero (`ErrInvalid`);
- an entry names an account of another tenant, or a currency the account doesn't take;
- it would take a `NoNegative` account below zero (`ErrInsufficientFunds`).

The `NoNegative` check runs with the touched accounts locked, so two payouts posted at the same moment can't both spend the same balance.

### Idempotency

Posting the same `Key` again returns the first transaction with `Duplicate: true` and posts nothing. A replayed webhook, a retried job, or two workers handling the same event all post once. Reusing a key with *different* entries is a bug, and returns `ErrKeyConflict`.

Use the event that caused the posting as the key: `"commission:inv_123"`, a webhook event id, `"payout:po_9"`.

### Back-dating

`PostedAt` defaults to now. Set it to when the money moved (a late webhook, say), and balances and statements count it on that date.

## 4. Reversing

```go
rev, err := l.Reverse(ctx, tx.ID, "Refunded: commission voided")
```

The reversal posts the opposite entries with `ReversalOf` set. Reversing the same transaction again returns the first reversal. Find reversals with `l.Transactions(ctx, ledger.TxQuery{ReversalOf: tx.ID})`.

## 5. Balances and statements

```go
b, _ := l.Balance(ctx, owed.ID, "USD")              // now
b, _ = l.Balance(ctx, owed.ID, "USD", endOfMarch)   // as of a date
all, _ := l.Balances(ctx, owed.ID)                  // every currency
```

A `Balance` has `Debits`, `Credits`, `Net` (debits − credits) and `Normal`, the balance on the account's normal side. Assets and expenses grow with debits, while liabilities, equity and revenue grow with credits. So 15.00 owed to a partner shows `Normal: 1500` on its liability account.

A statement lists one currency's activity over a period, with a running balance. A partner's monthly commission statement is one example:

```go
st, _ := l.Statement(ctx, owed.ID, "USD", march1, april1)
// st.Opening, st.Lines[i].Amount / .Balance / .Description / .Ref, st.Closing
```

### Every account under a prefix

A screen of every partner's or affiliate's balances should not cost a query per account. `BalancesByPrefix` lists the accounts that match an `AccountQuery` with their balances: one query for the accounts and one for all their balances, however many there are.

```go
rows, total, _ := l.BalancesByPrefix(ctx, ledger.AccountQuery{CodePrefix: "affiliate:", Type: ledger.Liability, Limit: 50})
for _, r := range rows {
	r.Account.Code // "affiliate:42:payable"
	r.Balances     // per currency, with Normal as above
}
```

The scope rules below apply, and an optional `asOf` works as for `Balances`. Stores that implement `ledger.BulkSummer` (the memory and SQL stores do) do the totals in one query; for others it falls back to one `Sums` call per account.

## 6. Tenants

With `Options{Tenancy: true}`, accounts and transactions belong to a tenant, and the platform's own books are under `""`. The scope comes from the context, as in `pkg/payment`:

| Context | Scope |
|---|---|
| `ledger.ForPlatform(ctx)` | the platform's books |
| `ledger.ForTenant(ctx, id)` or `privacy.WithTenantID(ctx, id)` | that tenant's books |
| `privacy.WithBypassTenancy(ctx)` | reads across tenants (a support screen). Writes need a tenant. |
| none | `privacy.ErrTenantMissing` |

Another tenant's accounts and transactions answer `ErrNotFound`, and a transaction can't mix tenants. Keys are per tenant.

`l.Tenancy()` reports whether the ledger is kept per tenant, so a module handed a ledger can refuse one that is not. The scope rule itself is exported as `pkg/tenantscope` for modules that follow it.

## 7. Testing your store

`pkg/ledger/ledgertest` is the conformance suite the built-in stores pass. Run it against your own `ledger.Store`, or against the SQL store on each database you deploy to:

```go
func TestLedgerStore(t *testing.T) { ledgertest.Run(t, myStore) }
```

It covers balancing, idempotency (including concurrent replays), the no-negative guard under concurrent payouts, reversals, statements and tenant isolation.
