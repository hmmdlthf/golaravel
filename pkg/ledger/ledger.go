// Package ledger is a double-entry ledger: accounts, and transactions
// whose entries always balance, per currency. It is the book of record for
// money an app owes or is owed outside a payment gateway: commissions,
// reseller margins, credit balances, payout wallets.
//
//	l := ledger.New(ledger.Options{Store: store})
//	sales, _ := l.EnsureAccount(ctx, ledger.Account{Code: "revenue:sales", Type: ledger.Revenue})
//	agent, _ := l.EnsureAccount(ctx, ledger.Account{Code: "partner:42:commission", Type: ledger.Liability, NoNegative: true})
//	tx, err := l.Post(ctx, ledger.Transaction{
//		Key:         "commission:inv_123",   // posting the same key twice is a no-op
//		Description: "Commission on INV-0007",
//		Entries:     []ledger.Entry{ledger.Debit(sales.ID, 1500, "USD"), ledger.Credit(agent.ID, 1500, "USD")},
//	})
//
// Amounts are integers in the currency's minor unit (cents), as in
// pkg/payment. In an entry a positive amount is a debit and a negative one a
// credit. Nothing is ever updated or deleted: a mistake is undone with
// Reverse, which posts the opposite entries.
package ledger

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/tenantscope"
)

var (
	// ErrNotFound is returned for an account or transaction that does not
	// exist in the caller's scope.
	ErrNotFound = errors.New("ledger: not found")
	// ErrUnbalanced is returned when a transaction's debits and credits
	// differ in some currency.
	ErrUnbalanced = errors.New("ledger: entries do not balance")
	// ErrInvalid is returned for a malformed account or transaction.
	ErrInvalid = errors.New("ledger: invalid")
	// ErrInsufficientFunds is returned when a posting would take a
	// NoNegative account below zero.
	ErrInsufficientFunds = errors.New("ledger: insufficient funds")
	// ErrKeyConflict is returned when a key was already used for a
	// transaction with different entries.
	ErrKeyConflict = errors.New("ledger: key already used for a different transaction")
	// ErrDuplicate is returned by stores when a key or account code exists.
	// Ledger methods handle it; callers normally don't see it.
	ErrDuplicate = errors.New("ledger: duplicate")
)

// AccountType is an account's class in the accounting equation.
type AccountType string

const (
	Asset     AccountType = "asset"
	Liability AccountType = "liability"
	Equity    AccountType = "equity"
	Revenue   AccountType = "revenue"
	Expense   AccountType = "expense"
)

// DebitNormal reports whether the type's balance grows with debits (assets
// and expenses). Liabilities, equity and revenue grow with credits.
func (t AccountType) DebitNormal() bool { return t == Asset || t == Expense }

func (t AccountType) valid() bool {
	switch t {
	case Asset, Liability, Equity, Revenue, Expense:
		return true
	}
	return false
}

// Account is a ledger account.
type Account struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	// Code is unique within the tenant, e.g. "partner:42:commission".
	Code string      `json:"code"`
	Name string      `json:"name"`
	Type AccountType `json:"type"`
	// Currency, when set, is the only currency the account takes.
	Currency string `json:"currency,omitempty"`
	// NoNegative refuses postings that would take the account's balance
	// (on its normal side) below zero in any currency, e.g. a wallet that
	// is paid out from.
	NoNegative bool              `json:"no_negative,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
}

// Entry is one line of a transaction.
type Entry struct {
	AccountID string `json:"account_id"`
	// Amount in minor units: positive is a debit, negative a credit.
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Memo     string `json:"memo,omitempty"`
}

// Debit is an entry debiting amount (> 0) to account.
func Debit(accountID string, amount int64, currency string) Entry {
	return Entry{AccountID: accountID, Amount: amount, Currency: currency}
}

// Credit is an entry crediting amount (> 0) to account.
func Credit(accountID string, amount int64, currency string) Entry {
	return Entry{AccountID: accountID, Amount: -amount, Currency: currency}
}

// Transaction is a set of entries posted together.
type Transaction struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	// Key makes posting idempotent: a second Post with the same key returns
	// the first transaction. Use the event that caused it, e.g.
	// "commission:inv_123" or a webhook event id. Defaults to ID.
	Key         string `json:"key"`
	Description string `json:"description,omitempty"`
	// Ref points at what the transaction is about ("invoice:inv_123").
	Ref string `json:"ref,omitempty"`
	// ReversalOf is the transaction this one reverses.
	ReversalOf string            `json:"reversal_of,omitempty"`
	Entries    []Entry           `json:"entries"`
	Meta       map[string]string `json:"meta,omitempty"`
	// PostedAt is when the transaction counts for balances (defaults to
	// now). It may be in the past, for a late webhook.
	PostedAt  time.Time `json:"posted_at"`
	CreatedAt time.Time `json:"created_at"`
	// Floor refuses this posting (ErrInsufficientFunds) when it would leave
	// an account's balance, on its normal side, below a value, by account id.
	// It is checked with the accounts locked, so of two withdrawals made at
	// once only what is there leaves. Unlike NoNegative it binds one posting:
	// a wallet that refunds may take below zero still can't be overdrawn by
	// a withdrawal. Not stored.
	Floor map[string]int64 `json:"-"`
	// Duplicate is set (not stored) when Post found the key already
	// posted and returned the earlier transaction.
	Duplicate bool `json:"-"`
}

// Balance is an account's balance in one currency.
type Balance struct {
	Currency string `json:"currency"`
	Debits   int64  `json:"debits"`
	Credits  int64  `json:"credits"`
	// Net is Debits − Credits.
	Net int64 `json:"net"`
	// Normal is the balance on the account's normal side: Net for assets
	// and expenses, −Net for liabilities, equity and revenue. A partner's
	// commission account (a liability) owed 15.00 shows Normal 1500.
	Normal int64 `json:"normal"`
}

// Options configure a Ledger.
type Options struct {
	Store Store
	// Tenancy keeps accounts and transactions per tenant (TenantID), with
	// the platform's own under "". The scope comes from the context, as in
	// pkg/payment: ForPlatform, ForTenant, privacy.WithTenantID, or
	// privacy.WithBypassTenancy for reads across tenants.
	Tenancy bool
	// Now defaults to time.Now.
	Now func() time.Time
}

// Ledger posts transactions and reports balances.
type Ledger struct {
	store   Store
	tenancy bool
	now     func() time.Time
}

// New returns a Ledger. A nil Store keeps everything in memory.
func New(opts Options) *Ledger {
	if opts.Store == nil {
		opts.Store = NewMemoryStore()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Ledger{store: opts.Store, tenancy: opts.Tenancy, now: opts.Now}
}

const scopePkg = "ledger"

// Tenancy reports whether the ledger is kept per tenant (Options.Tenancy),
// so a module handed a ledger can check it before it posts.
func (l *Ledger) Tenancy() bool { return l.tenancy }

// ForPlatform scopes ledger calls to the platform's own books.
func ForPlatform(ctx context.Context) context.Context { return tenantscope.Platform(ctx, scopePkg) }

// ForTenant scopes ledger calls to one tenant's books, winning over a
// tenancy bypass.
func ForTenant(ctx context.Context, tenantID string) context.Context {
	return tenantscope.For(ctx, scopePkg, tenantID)
}

func (l *Ledger) scope(ctx context.Context) (tenantscope.Scope, error) {
	return tenantscope.Resolve(ctx, scopePkg, l.tenancy)
}

func (l *Ledger) writeTenant(ctx context.Context) (string, error) {
	return tenantscope.Write(ctx, scopePkg, l.tenancy)
}

// NewID returns a random id with a prefix ("acct_…", "ltx_…").
func NewID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// CreateAccount adds an account. Its code must be new in the tenant.
func (l *Ledger) CreateAccount(ctx context.Context, a Account) (*Account, error) {
	t, err := l.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	a.TenantID = t
	if err := a.normalize(); err != nil {
		return nil, err
	}
	if a.ID == "" {
		a.ID = NewID("acct")
	}
	a.CreatedAt = l.now()
	if err := l.store.CreateAccount(ctx, &a); err != nil {
		if errors.Is(err, ErrDuplicate) {
			return nil, fmt.Errorf("%w: account code %q exists", ErrInvalid, a.Code)
		}
		return nil, err
	}
	return &a, nil
}

// EnsureAccount returns the account with a's code, creating it from a when
// there is none. Safe to call on every posting.
func (l *Ledger) EnsureAccount(ctx context.Context, a Account) (*Account, error) {
	t, err := l.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	if got, err := l.store.AccountByCode(ctx, t, strings.TrimSpace(a.Code)); err == nil {
		return got, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	got, err := l.CreateAccount(ctx, a)
	if errors.Is(err, ErrInvalid) {
		// created concurrently
		if again, err2 := l.store.AccountByCode(ctx, t, strings.TrimSpace(a.Code)); err2 == nil {
			return again, nil
		}
	}
	return got, err
}

func (a *Account) normalize() error {
	a.Code = strings.TrimSpace(a.Code)
	a.Currency = strings.ToUpper(strings.TrimSpace(a.Currency))
	if a.Code == "" || len(a.Code) > 191 {
		return fmt.Errorf("%w: account code is required (at most 191 characters)", ErrInvalid)
	}
	if !a.Type.valid() {
		return fmt.Errorf("%w: account type %q", ErrInvalid, a.Type)
	}
	if a.Currency != "" && !validCurrency(a.Currency) {
		return fmt.Errorf("%w: currency %q", ErrInvalid, a.Currency)
	}
	if a.Name == "" {
		a.Name = a.Code
	}
	return nil
}

// Account returns an account by id.
func (l *Ledger) Account(ctx context.Context, id string) (*Account, error) {
	s, err := l.scope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := l.store.Account(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.Owns(a.TenantID) {
		return nil, ErrNotFound
	}
	return a, nil
}

// AccountByCode returns the scope's account with code.
func (l *Ledger) AccountByCode(ctx context.Context, code string) (*Account, error) {
	t, err := l.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	return l.store.AccountByCode(ctx, t, code)
}

// AccountQuery filters Accounts.
type AccountQuery struct {
	// CodePrefix matches codes starting with it ("partner:42:").
	CodePrefix string
	Type       AccountType
	Limit      int
	Offset     int
	// set by the ledger
	TenantID   string
	AllTenants bool
}

// Accounts lists the scope's accounts, by code, and the total count.
func (l *Ledger) Accounts(ctx context.Context, q AccountQuery) ([]*Account, int, error) {
	s, err := l.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = s.Tenant, s.All
	return l.store.Accounts(ctx, q)
}

// Post records a transaction. Its entries must balance in every currency
// and name accounts of the same tenant. With a key already posted it
// returns the earlier transaction (Duplicate set), or ErrKeyConflict when
// the entries differ, so retries and replayed webhooks post once.
func (l *Ledger) Post(ctx context.Context, tx Transaction) (*Transaction, error) {
	t, err := l.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	tx.TenantID = t
	tx.Duplicate = false
	if tx.ID == "" {
		tx.ID = NewID("ltx")
	}
	tx.Key = strings.TrimSpace(tx.Key)
	if tx.Key == "" {
		tx.Key = tx.ID
	}
	if len(tx.Key) > 191 {
		return nil, fmt.Errorf("%w: key longer than 191 characters", ErrInvalid)
	}
	if prev, err := l.store.TransactionByKey(ctx, t, tx.Key); err == nil {
		return duplicateOf(prev, &tx)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	accounts, err := l.check(ctx, &tx)
	if err != nil {
		return nil, err
	}
	now := l.now()
	tx.CreatedAt = now
	if tx.PostedAt.IsZero() {
		tx.PostedAt = now
	}
	guard := func(balance func(accountID, currency string) (int64, error)) error {
		for _, a := range accounts {
			floor, given := tx.Floor[a.ID]
			if a.NoNegative && (!given || floor < 0) {
				floor, given = 0, true
			}
			if !given {
				continue
			}
			for cur := range touched(&tx, a.ID) {
				net, err := balance(a.ID, cur)
				if err != nil {
					return err
				}
				if normal(a.Type, net) < floor {
					return fmt.Errorf("%w: %s (%s)", ErrInsufficientFunds, a.Code, cur)
				}
			}
		}
		return nil
	}
	if err := l.store.Post(ctx, &tx, guard); err != nil {
		if errors.Is(err, ErrDuplicate) {
			prev, err2 := l.store.TransactionByKey(ctx, t, tx.Key)
			if err2 != nil {
				return nil, err2
			}
			return duplicateOf(prev, &tx)
		}
		return nil, err
	}
	return &tx, nil
}

// duplicateOf answers a repeated key: the earlier transaction when the
// entries match, ErrKeyConflict when they don't.
func duplicateOf(prev, tx *Transaction) (*Transaction, error) {
	if !sameEntries(prev.Entries, tx.Entries) {
		return nil, fmt.Errorf("%w: %s", ErrKeyConflict, tx.Key)
	}
	out := *prev
	out.Duplicate = true
	return &out, nil
}

func sameEntries(a, b []Entry) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(e Entry) string {
		return fmt.Sprintf("%s|%s|%d", e.AccountID, strings.ToUpper(e.Currency), e.Amount)
	}
	ka, kb := make([]string, len(a)), make([]string, len(b))
	for i := range a {
		ka[i], kb[i] = key(a[i]), key(b[i])
	}
	sort.Strings(ka)
	sort.Strings(kb)
	for i := range ka {
		if ka[i] != kb[i] {
			return false
		}
	}
	return true
}

// check validates the entries and returns the accounts they touch.
func (l *Ledger) check(ctx context.Context, tx *Transaction) ([]*Account, error) {
	if len(tx.Entries) < 2 {
		return nil, fmt.Errorf("%w: a transaction needs at least two entries", ErrInvalid)
	}
	sums := map[string]int64{}
	accounts := map[string]*Account{}
	for i := range tx.Entries {
		e := &tx.Entries[i]
		e.Currency = strings.ToUpper(strings.TrimSpace(e.Currency))
		if e.Amount == 0 {
			return nil, fmt.Errorf("%w: entry %d has no amount", ErrInvalid, i+1)
		}
		if !validCurrency(e.Currency) {
			return nil, fmt.Errorf("%w: entry %d currency %q", ErrInvalid, i+1, e.Currency)
		}
		a, ok := accounts[e.AccountID]
		if !ok {
			got, err := l.store.Account(ctx, e.AccountID)
			if errors.Is(err, ErrNotFound) || (err == nil && got.TenantID != tx.TenantID) {
				return nil, fmt.Errorf("%w: entry %d: account %q", ErrNotFound, i+1, e.AccountID)
			}
			if err != nil {
				return nil, err
			}
			a, accounts[e.AccountID] = got, got
		}
		if a.Currency != "" && a.Currency != e.Currency {
			return nil, fmt.Errorf("%w: account %s takes %s only, not %s", ErrInvalid, a.Code, a.Currency, e.Currency)
		}
		sums[e.Currency] += e.Amount
	}
	for cur, sum := range sums {
		if sum != 0 {
			return nil, fmt.Errorf("%w: %s is off by %d", ErrUnbalanced, cur, sum)
		}
	}
	out := make([]*Account, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func touched(tx *Transaction, accountID string) map[string]bool {
	out := map[string]bool{}
	for _, e := range tx.Entries {
		if e.AccountID == accountID {
			out[e.Currency] = true
		}
	}
	return out
}

func normal(t AccountType, net int64) int64 {
	if t.DebitNormal() {
		return net
	}
	return -net
}

// Reverse posts the opposite of a transaction, undoing it. Reversing the
// same transaction again returns the first reversal.
func (l *Ledger) Reverse(ctx context.Context, txID, description string) (*Transaction, error) {
	orig, err := l.Transaction(ctx, txID)
	if err != nil {
		return nil, err
	}
	rev := Transaction{
		Key:         "reverse:" + orig.ID,
		Description: description,
		Ref:         orig.Ref,
		ReversalOf:  orig.ID,
	}
	if rev.Description == "" {
		rev.Description = "Reversal of " + orig.Key
	}
	for _, e := range orig.Entries {
		e.Amount = -e.Amount
		rev.Entries = append(rev.Entries, e)
	}
	return l.Post(ForTenant(ctx, orig.TenantID), rev)
}

// Transaction returns a transaction by id.
func (l *Ledger) Transaction(ctx context.Context, id string) (*Transaction, error) {
	s, err := l.scope(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := l.store.Transaction(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.Owns(tx.TenantID) {
		return nil, ErrNotFound
	}
	return tx, nil
}

// TransactionByKey returns the scope's transaction posted with key.
func (l *Ledger) TransactionByKey(ctx context.Context, key string) (*Transaction, error) {
	t, err := l.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	return l.store.TransactionByKey(ctx, t, key)
}

// TxQuery filters Transactions.
type TxQuery struct {
	AccountID  string
	Ref        string
	ReversalOf string
	// Search matches part of the description, reference or key, in any case.
	Search   string
	From, To time.Time // on PostedAt, To exclusive
	Limit    int
	Offset   int
	// set by the ledger
	TenantID   string
	AllTenants bool
}

// Transactions lists transactions, newest first, and the total count.
func (l *Ledger) Transactions(ctx context.Context, q TxQuery) ([]*Transaction, int, error) {
	s, err := l.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = s.Tenant, s.All
	return l.store.Transactions(ctx, q)
}

// Balances returns an account's balance in each currency it has entries
// in. asOf, when given, counts only entries posted before it.
func (l *Ledger) Balances(ctx context.Context, accountID string, asOf ...time.Time) ([]Balance, error) {
	a, err := l.Account(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var at time.Time
	if len(asOf) > 0 {
		at = asOf[0]
	}
	sums, err := l.store.Sums(ctx, accountID, at)
	if err != nil {
		return nil, err
	}
	out := make([]Balance, 0, len(sums))
	for _, s := range sums {
		s.Net = s.Debits - s.Credits
		s.Normal = normal(a.Type, s.Net)
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Currency < out[j].Currency })
	return out, nil
}

// Balance returns an account's balance in one currency (zero when it has
// no entries in it).
func (l *Ledger) Balance(ctx context.Context, accountID, currency string, asOf ...time.Time) (Balance, error) {
	cur := strings.ToUpper(currency)
	all, err := l.Balances(ctx, accountID, asOf...)
	if err != nil {
		return Balance{Currency: cur}, err
	}
	for _, b := range all {
		if b.Currency == cur {
			return b, nil
		}
	}
	return Balance{Currency: cur}, nil
}

// AccountBalance is an account with its balances in each currency.
type AccountBalance struct {
	Account  *Account  `json:"account"`
	Balances []Balance `json:"balances"`
}

// BulkSummer is implemented by stores that total many accounts in one
// query. Both stores in this package do; for others BalancesByPrefix falls
// back to one Sums call per account.
type BulkSummer interface {
	// SumsFor returns the debits and credits per currency of each account,
	// counting entries posted before asOf (all when zero). Accounts without
	// entries are absent.
	SumsFor(ctx context.Context, accountIDs []string, asOf time.Time) (map[string][]Balance, error)
}

// BalancesByPrefix lists the scope's accounts that match q (CodePrefix,
// Type, Limit, Offset) with their balances, by code, and the total count of
// matching accounts. It is one query for the accounts and one for their
// balances, however many there are: use it for a screen of every affiliate's
// or partner's balances ("partner:" or "affiliate:"). asOf, when given,
// counts only entries posted before it.
func (l *Ledger) BalancesByPrefix(ctx context.Context, q AccountQuery, asOf ...time.Time) ([]AccountBalance, int, error) {
	accts, n, err := l.Accounts(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	var at time.Time
	if len(asOf) > 0 {
		at = asOf[0]
	}
	ids := make([]string, len(accts))
	for i, a := range accts {
		ids[i] = a.ID
	}
	var sums map[string][]Balance
	if bs, ok := l.store.(BulkSummer); ok {
		if sums, err = bs.SumsFor(ctx, ids, at); err != nil {
			return nil, 0, err
		}
	} else {
		sums = map[string][]Balance{}
		for _, id := range ids {
			if sums[id], err = l.store.Sums(ctx, id, at); err != nil {
				return nil, 0, err
			}
		}
	}
	out := make([]AccountBalance, len(accts))
	for i, a := range accts {
		bals := make([]Balance, 0, len(sums[a.ID]))
		for _, b := range sums[a.ID] {
			b.Net = b.Debits - b.Credits
			b.Normal = normal(a.Type, b.Net)
			bals = append(bals, b)
		}
		sort.Slice(bals, func(x, y int) bool { return bals[x].Currency < bals[y].Currency })
		out[i] = AccountBalance{Account: a, Balances: bals}
	}
	return out, n, nil
}

// StatementLine is one entry on a statement, with the running balance.
type StatementLine struct {
	TxID        string    `json:"tx_id"`
	Key         string    `json:"key"`
	Description string    `json:"description,omitempty"`
	Ref         string    `json:"ref,omitempty"`
	Memo        string    `json:"memo,omitempty"`
	PostedAt    time.Time `json:"posted_at"`
	// Amount and Balance are on the account's normal side.
	Amount  int64 `json:"amount"`
	Balance int64 `json:"balance"`
}

// Statement is an account's activity in one currency over a period.
type Statement struct {
	Account  *Account        `json:"account"`
	Currency string          `json:"currency"`
	From     time.Time       `json:"from"`
	To       time.Time       `json:"to"`
	Opening  int64           `json:"opening"`
	Lines    []StatementLine `json:"lines"`
	Closing  int64           `json:"closing"`
}

// Statement returns the entries of an account in currency posted in
// [from, to), oldest first, with opening and closing balances on the
// account's normal side: a partner's monthly commission statement.
func (l *Ledger) Statement(ctx context.Context, accountID, currency string, from, to time.Time) (*Statement, error) {
	a, err := l.Account(ctx, accountID)
	if err != nil {
		return nil, err
	}
	cur := strings.ToUpper(currency)
	open := Balance{}
	if !from.IsZero() { // a zero time would count everything, not nothing
		if open, err = l.Balance(ctx, accountID, cur, from); err != nil {
			return nil, err
		}
	}
	lines, err := l.store.Lines(ctx, accountID, cur, from, to)
	if err != nil {
		return nil, err
	}
	st := &Statement{Account: a, Currency: cur, From: from, To: to, Opening: open.Normal}
	bal := open.Normal
	for _, ln := range lines {
		ln.Amount = normal(a.Type, ln.Amount)
		bal += ln.Amount
		ln.Balance = bal
		st.Lines = append(st.Lines, ln)
	}
	st.Closing = bal
	return st, nil
}

func validCurrency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}
