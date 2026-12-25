// Package books keeps the accounts of a business: a chart of accounts, a
// journal in which every movement of money is recorded, and the reports made
// from it (profit and loss, balance sheet, trial balance). It sits on
// pkg/ledger, so every entry balances and an event is recorded once however
// often it is reported.
//
//	b := books.New(books.Options{Ledger: l, Settings: store, Base: "USD"})
//	ctx = books.ForPlatform(ctx) // or ForTenant(ctx, id): each has its own books
//	_, err := b.MoneyOut(ctx, books.Movement{For: "6000", Money: books.Bank, Amount: 4900, Currency: "USD", Party: "Hetzner"})
//	_, err = b.SyncInvoice(ctx, inv, books.InvoiceRules{}) // the bill, its payments and credit notes
//	pl, err := b.ProfitAndLoss(ctx, from, to, "")
//
// Amounts are integers in the currency's minor unit, as in pkg/ledger.
package books

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/tenantscope"
)

var (
	// ErrInvalid is returned for input that can't be recorded. Its message
	// is written for the person who typed it (see Message).
	ErrInvalid = errors.New("books: invalid")
	// ErrLocked is returned for an entry dated in a closed period.
	ErrLocked = errors.New("books: closed period")
	// ErrNotFound is returned for an entry that isn't in these books.
	ErrNotFound = errors.New("books: not found")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Message is what to show the person for an ErrInvalid, ErrLocked or
// ErrNotFound; ok is false for other errors, which are not theirs to fix.
func Message(err error) (msg string, ok bool) {
	switch {
	case errors.Is(err, ErrInvalid):
		msg = strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
	case errors.Is(err, ErrLocked):
		msg = strings.TrimPrefix(err.Error(), ErrLocked.Error()+": ")
	case errors.Is(err, ErrNotFound):
		msg = "this entry is not in the books"
	default:
		return "", false
	}
	return strings.ToUpper(msg[:1]) + msg[1:] + ".", true
}

func validCurrency(c string) bool {
	return len(c) == 3 && strings.IndexFunc(c, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0
}

func validType(t ledger.AccountType) bool {
	switch t {
	case ledger.Asset, ledger.Liability, ledger.Equity, ledger.Revenue, ledger.Expense:
		return true
	}
	return false
}

// Options configure Books.
type Options struct {
	// Ledger holds the entries. Give the books a ledger of their own (a
	// table prefix), with Tenancy on when more than one owner has books.
	Ledger *ledger.Ledger
	// Settings defaults to memory.
	Settings SettingsStore
	// Chart is the chart of accounts of an owner (a tenant id, "" for the
	// platform). Default DefaultChart. Add accounts freely; never drop or
	// change the type of one that has entries.
	Chart func(owner string) []Account
	// Defaults are an owner's settings until it changes them. Base falls
	// back to USD, YearStart to January.
	Defaults func(ctx context.Context, owner string) Settings
	// LiveRate, when set, gives today's rate for a currency the owner
	// entered no rate for: what one unit of from is worth in to.
	LiveRate func(ctx context.Context, from, to string) (float64, bool)
	// Location is where days start and end (default UTC).
	Location *time.Location
	// Now defaults to time.Now.
	Now func() time.Time
}

// Books records entries and makes reports.
type Books struct {
	l    *ledger.Ledger
	opts Options
	ids  sync.Map // owner + "\x00" + code → account id; accounts never go
}

// New returns Books.
func New(opts Options) *Books {
	if opts.Ledger == nil {
		opts.Ledger = ledger.New(ledger.Options{Tenancy: true, Now: opts.Now})
	}
	if opts.Settings == nil {
		opts.Settings = &MemorySettings{}
	}
	if opts.Chart == nil {
		opts.Chart = func(string) []Account { return DefaultChart() }
	}
	if opts.Location == nil {
		opts.Location = time.UTC
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Books{l: opts.Ledger, opts: opts}
}

// ForPlatform scopes calls to the platform's own books.
func ForPlatform(ctx context.Context) context.Context { return ledger.ForPlatform(ctx) }

// ForTenant scopes calls to one tenant's books.
func ForTenant(ctx context.Context, tenantID string) context.Context {
	return ledger.ForTenant(ctx, tenantID)
}

// Ledger is the ledger under the books.
func (b *Books) Ledger() *ledger.Ledger { return b.l }

// Location is where the books' days start and end.
func (b *Books) Location() *time.Location { return b.opts.Location }

// Today is the start of today in the books' location.
func (b *Books) Today() time.Time { return b.dayOf(b.opts.Now()) }

func (b *Books) dayOf(t time.Time) time.Time {
	y, m, d := t.In(b.opts.Location).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, b.opts.Location)
}

func (b *Books) owner(ctx context.Context) (string, error) {
	return tenantscope.Write(ctx, "ledger", b.l.Tenancy())
}

func (b *Books) defaults(ctx context.Context, owner string) Settings {
	var s Settings
	if b.opts.Defaults != nil {
		s = b.opts.Defaults(ctx, owner)
	}
	if s.Base == "" {
		s.Base = "USD"
	}
	if s.YearStart == 0 {
		s.YearStart = 1
	}
	return s
}

// Settings returns the settings in effect.
func (b *Books) Settings(ctx context.Context) (Settings, error) {
	owner, err := b.owner(ctx)
	if err != nil {
		return Settings{}, err
	}
	s, ok, err := b.opts.Settings.Settings(ctx, owner)
	if err != nil {
		return Settings{}, err
	}
	if !ok {
		return b.defaults(ctx, owner), nil
	}
	return s, nil
}

// UpdateSettings changes the settings.
func (b *Books) UpdateSettings(ctx context.Context, fn func(*Settings) error) error {
	owner, err := b.owner(ctx)
	if err != nil {
		return err
	}
	return b.opts.Settings.UpdateSettings(ctx, owner, b.defaults(ctx, owner), func(s *Settings) error {
		before := s.clone()
		if err := fn(s); err != nil {
			return err
		}
		return s.check(b.opts.Chart(owner), before)
	})
}

// Accounts is the chart of accounts, the owner's own accounts and names
// included, by code.
func (b *Books) Accounts(ctx context.Context) ([]Account, error) {
	owner, err := b.owner(ctx)
	if err != nil {
		return nil, err
	}
	s, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return b.accounts(owner, s), nil
}

func (b *Books) accounts(owner string, s Settings) []Account {
	// the owner's accounts first: one added to the chart later wins its code
	out := WithAccounts(s.Accounts, b.opts.Chart(owner)...)
	for i := range out {
		if n := s.Names[out[i].Code]; n != "" {
			out[i].Name = n
		}
		out[i].Hidden = s.hidden(out[i].Code)
	}
	return out
}

// Line is one line of an entry: an amount debited to or credited from an
// account.
type Line struct {
	Account  string `json:"account"` // code
	Debit    int64  `json:"debit,omitempty"`
	Credit   int64  `json:"credit,omitempty"`
	Currency string `json:"currency"`
	Memo     string `json:"memo,omitempty"`
}

// Entry is a journal entry to record.
type Entry struct {
	// Key records the entry once: another with the same key returns the
	// first. Empty for one typed by a person.
	Key         string
	Date        time.Time // default now
	Description string
	// Ref points at what the entry is about ("invoice:inv_1").
	Ref   string
	Lines []Line
	// Party is who the money came from or went to, Reference their or the
	// bank's reference, By who recorded it.
	Party, Reference, Note, By string
	Meta                       map[string]string
	// Auto marks an entry the app makes by itself. It can't be reversed by
	// hand, and when its date is in a closed period it is dated the first
	// open day instead of refused.
	Auto bool

	reversalOf string
}

// Meta keys of the books' transactions.
const (
	metaAuto      = "auto"
	metaParty     = "party"
	metaReference = "reference"
	metaNote      = "note"
	metaBy        = "by"
	metaMoved     = "original_date" // where a closed period moved it from
)

// Post records an entry. A known Key returns the entry recorded first.
func (b *Books) Post(ctx context.Context, e Entry) (*ledger.Transaction, error) {
	owner, err := b.owner(ctx)
	if err != nil {
		return nil, err
	}
	if e.Key != "" {
		if tx, err := b.l.TransactionByKey(ctx, e.Key); err == nil {
			tx.Duplicate = true
			return tx, nil
		} else if !errors.Is(err, ledger.ErrNotFound) {
			return nil, err
		}
	}
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	meta := map[string]string{}
	for k, v := range e.Meta {
		meta[k] = v
	}
	for k, v := range map[string]string{metaParty: e.Party, metaReference: e.Reference, metaNote: e.Note, metaBy: e.By} {
		if v = strings.TrimSpace(v); v != "" {
			meta[k] = v
		}
	}
	if e.Auto {
		meta[metaAuto] = "1"
	}
	if e.Date.IsZero() {
		e.Date = b.opts.Now()
	}
	if open, locked := b.locked(set, e.Date); locked {
		if !e.Auto {
			return nil, fmt.Errorf("%w: the books are closed up to %s", ErrLocked, set.LockedThrough)
		}
		meta[metaMoved] = e.Date.In(b.opts.Location).Format(day)
		e.Date = open
	}
	tx := ledger.Transaction{Key: e.Key, Description: strings.TrimSpace(e.Description), Ref: e.Ref, ReversalOf: e.reversalOf,
		Meta: meta, PostedAt: e.Date}
	if tx.Entries, err = b.entries(ctx, owner, set, e.Lines); err != nil {
		return nil, err
	}
	out, err := b.l.Post(ctx, tx)
	if errors.Is(err, ledger.ErrKeyConflict) {
		// another process recorded the event first, from a state of its own
		if out, err = b.l.TransactionByKey(ctx, e.Key); err == nil {
			out.Duplicate = true
		}
	}
	if errors.Is(err, ledger.ErrUnbalanced) {
		return nil, invalid("debits and credits must be equal in each currency")
	}
	return out, err
}

// locked reports whether at is in the closed period, and the first open day.
func (b *Books) locked(s Settings, at time.Time) (open time.Time, locked bool) {
	if s.LockedThrough == "" {
		return at, false
	}
	last, err := time.ParseInLocation(day, s.LockedThrough, b.opts.Location)
	if err != nil {
		return at, false
	}
	open = last.AddDate(0, 0, 1)
	return open, at.Before(open)
}

func (b *Books) entries(ctx context.Context, owner string, set Settings, lines []Line) ([]ledger.Entry, error) {
	type key struct{ account, currency, memo string }
	sums, order := map[key]int64{}, []key(nil)
	for _, ln := range lines {
		if ln.Debit < 0 || ln.Credit < 0 {
			return nil, invalid("amounts can't be negative")
		}
		k := key{strings.TrimSpace(ln.Account), strings.ToUpper(strings.TrimSpace(ln.Currency)), strings.TrimSpace(ln.Memo)}
		if !validCurrency(k.currency) {
			return nil, invalid("%q is not a currency code", ln.Currency)
		}
		if _, ok := sums[k]; !ok {
			order = append(order, k)
		}
		sums[k] += ln.Debit - ln.Credit
	}
	var out []ledger.Entry
	var chart []Account
	for _, k := range order {
		if sums[k] == 0 {
			continue
		}
		id, ok := b.ids.Load(owner + "\x00" + k.account)
		if !ok {
			if chart == nil {
				chart = b.accounts(owner, set)
			}
			i := sort.Search(len(chart), func(i int) bool { return chart[i].Code >= k.account })
			if i == len(chart) || chart[i].Code != k.account {
				return nil, invalid("there is no account %s", k.account)
			}
			a, err := b.l.EnsureAccount(ctx, ledger.Account{Code: k.account, Name: chart[i].Name, Type: chart[i].Type})
			if err != nil {
				return nil, err
			}
			id = a.ID
			b.ids.Store(owner+"\x00"+k.account, id)
		}
		out = append(out, ledger.Entry{AccountID: id.(string), Amount: sums[k], Currency: k.currency, Memo: k.memo})
	}
	if len(out) < 2 {
		return nil, invalid("an entry needs an amount on at least two accounts")
	}
	return out, nil
}

// Journal records an entry typed by a person.
func (b *Books) Journal(ctx context.Context, e Entry) (*ledger.Transaction, error) {
	if strings.TrimSpace(e.Description) == "" {
		return nil, invalid("say what the entry is for")
	}
	e.Key, e.Auto = "", false
	return b.Post(ctx, e)
}

// Reverse undoes an entry a person recorded, with the opposite entry on the
// same day (or today, when that day is closed since). Reversing twice
// returns the first reversal.
func (b *Books) Reverse(ctx context.Context, id, reason, by string) (*ledger.Transaction, error) {
	tx, err := b.l.Transaction(ctx, id)
	if errors.Is(err, ledger.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if tx.Meta[metaAuto] != "" {
		return nil, invalid("this entry was made by the app. Correct what it came from (the invoice, the payout) and the books follow")
	}
	if tx.ReversalOf != "" {
		return nil, invalid("this entry already undoes another one. Record it again instead")
	}
	byID, _, err := b.names(ctx)
	if err != nil {
		return nil, err
	}
	set, err := b.Settings(ctx)
	if err != nil {
		return nil, err
	}
	date := tx.PostedAt
	if _, locked := b.locked(set, date); locked {
		date = b.opts.Now()
	}
	desc := "Undo: " + tx.Description
	e := Entry{Key: "reverse:" + tx.ID, Date: date, Description: desc, Ref: tx.Ref, Party: tx.Meta[metaParty], Note: reason, By: by,
		reversalOf: tx.ID}
	for _, x := range tx.Entries {
		e.Lines = append(e.Lines, signed(byID[x.AccountID].Code, -x.Amount, x.Currency, x.Memo))
	}
	return b.Post(ctx, e)
}

// signed is a line of amount: a debit when above zero, else a credit.
func signed(account string, amount int64, currency, memo string) Line {
	ln := Line{Account: account, Currency: currency, Memo: memo}
	if amount > 0 {
		ln.Debit = amount
	} else {
		ln.Credit = -amount
	}
	return ln
}

// Movement is money that went out or came in.
type Movement struct {
	Date time.Time
	// For is the account that says what it was for: an expense, a bill that
	// is paid, the owner's withdrawal.
	For string
	// Money is the account the money left or entered.
	Money string
	// Amount and Currency are what it was for.
	Amount   int64
	Currency string
	// MoneyAmount and MoneyCurrency say what actually left or entered Money
	// when that was in another currency: a US$20 bill paid with Rs 6,200.
	MoneyAmount   int64
	MoneyCurrency string

	Description, Party, Reference, Note, By string
}

func (b *Books) movement(ctx context.Context, m Movement, sign int64) (*ledger.Transaction, error) {
	if m.Amount <= 0 {
		return nil, invalid("the amount must be more than zero")
	}
	money, err := b.moneyAccount(ctx, m.Money)
	if err != nil {
		return nil, err
	}
	if m.For == m.Money {
		return nil, invalid("choose what the money was for")
	}
	m.Currency = strings.ToUpper(strings.TrimSpace(m.Currency))
	m.MoneyCurrency = strings.ToUpper(strings.TrimSpace(m.MoneyCurrency))
	lines := []Line{signed(m.For, sign*m.Amount, m.Currency, "")}
	if m.MoneyCurrency == "" || m.MoneyCurrency == m.Currency {
		if m.MoneyAmount != 0 && m.MoneyAmount != m.Amount {
			return nil, invalid("the two amounts are in the same currency but differ")
		}
		lines = append(lines, signed(money.Code, -sign*m.Amount, m.Currency, ""))
	} else {
		if m.MoneyAmount <= 0 {
			return nil, invalid("say how much %s left or entered %s", m.MoneyCurrency, money.Name)
		}
		lines = append(lines, exchange(sign*m.Amount, m.Currency, sign*m.MoneyAmount, m.MoneyCurrency)...)
		lines = append(lines, signed(money.Code, -sign*m.MoneyAmount, m.MoneyCurrency, ""))
	}
	if strings.TrimSpace(m.Description) == "" {
		m.Description = b.describe(ctx, m, sign)
	}
	return b.Post(ctx, Entry{Date: m.Date, Description: m.Description, Lines: lines, Party: m.Party, Reference: m.Reference,
		Note: m.Note, By: m.By})
}

// exchange takes amount out of the exchange account in one currency and puts
// paid in, in the other.
func exchange(amount int64, cur string, paid int64, paidCur string) []Line {
	return []Line{signed(Exchange, -amount, cur, ""), signed(Exchange, paid, paidCur, "")}
}

func (b *Books) describe(ctx context.Context, m Movement, sign int64) string {
	name := m.For
	if list, err := b.Accounts(ctx); err == nil {
		for _, a := range list {
			if a.Code == m.For {
				name = a.Name
			}
		}
	}
	switch party := strings.TrimSpace(m.Party); {
	case party == "":
		return name
	case sign > 0:
		return name + ", " + party
	default:
		return name + " from " + party
	}
}

func (b *Books) moneyAccount(ctx context.Context, code string) (*Account, error) {
	list, err := b.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Code == code && list[i].Money {
			return &list[i], nil
		}
	}
	return nil, invalid("choose the bank, cash or other account the money moved through")
}

// MoneyOut records money that left: a cost paid, a bill settled, the owner's
// withdrawal.
func (b *Books) MoneyOut(ctx context.Context, m Movement) (*ledger.Transaction, error) {
	return b.movement(ctx, m, 1)
}

// MoneyIn records money that came in other than through an invoice: the
// owner's own money, a loan, a refund from a supplier.
func (b *Books) MoneyIn(ctx context.Context, m Movement) (*ledger.Transaction, error) {
	return b.movement(ctx, m, -1)
}

// Bill records a cost to pay later: it counts as a cost now and as owed
// until a MoneyOut for the Payable account settles it. Money is not used.
func (b *Books) Bill(ctx context.Context, m Movement) (*ledger.Transaction, error) {
	if m.Amount <= 0 {
		return nil, invalid("the amount must be more than zero")
	}
	if m.For == Payable {
		return nil, invalid("choose what the bill is for")
	}
	if strings.TrimSpace(m.Description) == "" {
		m.Description = "Bill: " + b.describe(ctx, m, 1)
	}
	return b.Post(ctx, Entry{Date: m.Date, Description: m.Description, Party: m.Party, Reference: m.Reference, Note: m.Note, By: m.By,
		Lines: []Line{signed(m.For, m.Amount, m.Currency, ""), signed(Payable, -m.Amount, m.Currency, "")}})
}

// Transfer is money moved between two of the owner's own accounts.
type Transfer struct {
	Date     time.Time
	From, To string
	Amount   int64
	Currency string
	// Received and ReceivedCurrency say what arrived when that was another
	// currency.
	Received         int64
	ReceivedCurrency string
	// Fee was taken from From on top of Amount, in Currency.
	Fee                 int64
	Reference, Note, By string
}

// Transfer records money moved between two accounts, with its fee.
func (b *Books) Transfer(ctx context.Context, t Transfer) (*ledger.Transaction, error) {
	if t.Amount <= 0 || t.Fee < 0 {
		return nil, invalid("the amount must be more than zero")
	}
	from, err := b.moneyAccount(ctx, t.From)
	if err != nil {
		return nil, err
	}
	to, err := b.moneyAccount(ctx, t.To)
	if err != nil {
		return nil, err
	}
	cur, rcur := strings.ToUpper(strings.TrimSpace(t.Currency)), strings.ToUpper(strings.TrimSpace(t.ReceivedCurrency))
	if from.Code == to.Code && (rcur == "" || rcur == cur) {
		return nil, invalid("choose two different accounts")
	}
	lines := []Line{signed(from.Code, -t.Amount-t.Fee, cur, "")}
	if t.Fee > 0 {
		lines = append(lines, signed(BankFees, t.Fee, cur, ""))
	}
	if rcur == "" || rcur == cur {
		if t.Received != 0 && t.Received != t.Amount {
			return nil, invalid("the two amounts are in the same currency but differ. Put the difference in the fee")
		}
		lines = append(lines, signed(to.Code, t.Amount, cur, ""))
	} else {
		if t.Received <= 0 {
			return nil, invalid("say how much %s arrived", rcur)
		}
		lines = append(lines, exchange(-t.Amount, cur, -t.Received, rcur)...)
		lines = append(lines, signed(to.Code, t.Received, rcur, ""))
	}
	return b.Post(ctx, Entry{Date: t.Date, Description: from.Name + " to " + to.Name, Lines: lines, Reference: t.Reference,
		Note: t.Note, By: t.By})
}

// names maps the ledger's accounts to the chart's, by ledger id and by code.
func (b *Books) names(ctx context.Context) (byID, byCode map[string]Account, err error) {
	list, err := b.Accounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID, byCode = map[string]Account{}, map[string]Account{}
	for _, a := range list {
		byCode[a.Code] = a
	}
	ledgerAccounts, _, err := b.l.Accounts(ctx, ledger.AccountQuery{})
	if err != nil {
		return nil, nil, err
	}
	for _, la := range ledgerAccounts {
		a, ok := byCode[la.Code]
		if !ok { // no longer in the chart
			a = Account{Code: la.Code, Name: la.Name, Type: la.Type}
			byCode[la.Code] = a
		}
		byID[la.ID] = a
	}
	return byID, byCode, nil
}

// JournalLine is a line of a recorded entry.
type JournalLine struct {
	Line
	Name string `json:"name"` // of the account
}

// JournalEntry is a recorded entry, ready to show.
type JournalEntry struct {
	ID          string        `json:"id"`
	Key         string        `json:"key"`
	Date        time.Time     `json:"date"`
	Description string        `json:"description"`
	Ref         string        `json:"ref,omitempty"`
	Lines       []JournalLine `json:"lines"`
	Party       string        `json:"party,omitempty"`
	Reference   string        `json:"reference,omitempty"`
	Note        string        `json:"note,omitempty"`
	By          string        `json:"by,omitempty"`
	// Auto entries were made by the app.
	Auto bool `json:"auto,omitempty"`
	// ReversalOf is the entry this one undoes; ReversedBy the one that
	// undid it.
	ReversalOf string `json:"reversal_of,omitempty"`
	ReversedBy string `json:"reversed_by,omitempty"`
	// Moved is the day ("2026-12-01") it belongs to when the books were
	// closed for that day.
	Moved string `json:"moved,omitempty"`
	// RecordedAt is when it was written down.
	RecordedAt time.Time `json:"recorded_at"`
}

// JournalQuery filters Entries.
type JournalQuery struct {
	Account  string // code
	Ref      string
	Search   string
	From, To time.Time // To is not included
	Limit    int
	Offset   int
}

// Entries lists recorded entries, newest first, and how many match.
func (b *Books) Entries(ctx context.Context, q JournalQuery) ([]*JournalEntry, int, error) {
	byID, _, err := b.names(ctx)
	if err != nil {
		return nil, 0, err
	}
	lq := ledger.TxQuery{Ref: q.Ref, Search: q.Search, From: q.From, To: q.To, Limit: q.Limit, Offset: q.Offset}
	if q.Account != "" {
		a, err := b.l.AccountByCode(ctx, q.Account)
		if errors.Is(err, ledger.ErrNotFound) {
			return nil, 0, nil
		}
		if err != nil {
			return nil, 0, err
		}
		lq.AccountID = a.ID
	}
	txs, n, err := b.l.Transactions(ctx, lq)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*JournalEntry, len(txs))
	for i, tx := range txs {
		if out[i], err = b.journalEntry(ctx, tx, byID); err != nil {
			return nil, 0, err
		}
	}
	return out, n, nil
}

// Entry returns one recorded entry.
func (b *Books) Entry(ctx context.Context, id string) (*JournalEntry, error) {
	tx, err := b.l.Transaction(ctx, id)
	if errors.Is(err, ledger.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	byID, _, err := b.names(ctx)
	if err != nil {
		return nil, err
	}
	return b.journalEntry(ctx, tx, byID)
}

func (b *Books) journalEntry(ctx context.Context, tx *ledger.Transaction, byID map[string]Account) (*JournalEntry, error) {
	e := &JournalEntry{ID: tx.ID, Key: tx.Key, Date: tx.PostedAt.In(b.opts.Location), Description: tx.Description, Ref: tx.Ref,
		Party: tx.Meta[metaParty], Reference: tx.Meta[metaReference], Note: tx.Meta[metaNote], By: tx.Meta[metaBy],
		Auto: tx.Meta[metaAuto] != "", ReversalOf: tx.ReversalOf, Moved: tx.Meta[metaMoved], RecordedAt: tx.CreatedAt}
	for _, x := range tx.Entries {
		a := byID[x.AccountID]
		e.Lines = append(e.Lines, JournalLine{Line: signed(a.Code, x.Amount, x.Currency, x.Memo), Name: a.Name})
	}
	if !e.Auto && e.ReversalOf == "" {
		rev, err := b.l.TransactionByKey(ctx, "reverse:"+tx.ID)
		if err == nil {
			e.ReversedBy = rev.ID
		} else if !errors.Is(err, ledger.ErrNotFound) {
			return nil, err
		}
	}
	return e, nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
