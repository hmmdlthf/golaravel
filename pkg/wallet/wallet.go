// Package wallet keeps money a platform collects for others: customers pay
// into the platform's own gateway, each owner (a shop, a seller, a driver)
// sees what is theirs, and the money is sent on when they ask, on a
// schedule, or when staff press the button.
//
//	w, _ := wallet.New(wallet.Options{Payments: payments, Ledger: l, Store: store})
//	p, err := w.Checkout(ctx, "shop-42", payment.CheckoutRequest{Reference: "ORD-1", Amount: 250000, Currency: "LKR"})
//	// the customer pays at payments.PayURL(p); the sale lands in the wallet by itself
//	bal, _ := w.Balance(ctx, "shop-42", payment.ModeLive) // on hold, available, on the way
//	po, err := w.Withdraw(ctx, wallet.Withdrawal{Owner: "shop-42", Mode: payment.ModeLive, Currency: "LKR", By: "nimal"})
//
// It stands on pkg/payment (gateways, payments, payouts) and pkg/ledger
// (the book of record). Every movement is worked out from the payment's or
// payout's own state and posted under a key that can exist once, so events
// may come twice, late, or not at all: Run catches up.
//
// Test and live money never mix: each mode has its own accounts.
//
// Holding other businesses' money is regulated in most countries, and many
// gateways' terms forbid it without an agreement. No live payment is taken
// into a wallet until ApproveLive records who confirmed it.
package wallet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

var (
	// ErrInvalid is returned for wrong input or settings.
	ErrInvalid = errors.New("wallet: invalid")
	// ErrNotFound: no such movement in the owner's wallet.
	ErrNotFound = errors.New("wallet: not found")
	// ErrOff: the owner has no wallet.
	ErrOff = errors.New("wallet: not switched on")
	// ErrNoGateway: no gateway of the platform can take the payment.
	ErrNoGateway = errors.New("wallet: no payment gateway for wallets")
	// ErrLiveNotApproved: nobody confirmed yet that the platform may hold
	// other businesses' money.
	ErrLiveNotApproved = errors.New("wallet: real money isn't approved yet")
	// ErrInsufficient: there is less in the wallet than asked for.
	ErrInsufficient = errors.New("wallet: not enough money available")
	// ErrNoAccount: the owner has no account to be paid to.
	ErrNoAccount = errors.New("wallet: no bank details to pay to")
	// ErrWithdrawalClosed: the key belongs to a withdrawal that didn't go
	// through and whose money is back in the wallet. Ask with a new key.
	ErrWithdrawalClosed = errors.New("wallet: that withdrawal was given up")
)

// Metadata keys on payments and payouts of a wallet.
const (
	MetaOwner = "wallet_owner"
	MetaKey   = "wallet_key"
)

// Options configure Wallets.
type Options struct {
	// Payments takes and sends the money. Wallet payments and payouts are
	// the platform's own records in it.
	Payments *payment.Manager
	// Ledger holds the balances. Give it tables of its own.
	Ledger *ledger.Ledger
	// Store keeps the settings (in memory when nil).
	Store Store
	// OwnerType is written on payout accounts ("wallet" when empty).
	OwnerType string
	// Location decides which day it is for schedules (UTC when nil).
	Location *time.Location
	Now      func() time.Time
	Logger   *slog.Logger
}

// Wallets is the platform's set of wallets.
type Wallets struct {
	pay       *payment.Manager
	l         *ledger.Ledger
	store     Store
	ownerType string
	loc       *time.Location
	now       func() time.Time
	log       *slog.Logger
}

// New returns the wallets and listens to the manager's payments and payouts.
func New(o Options) (*Wallets, error) {
	if o.Payments == nil || o.Ledger == nil {
		return nil, errors.New("wallet: Payments and Ledger are required")
	}
	w := &Wallets{pay: o.Payments, l: o.Ledger, store: o.Store, ownerType: payment.Pick(o.OwnerType, "wallet"),
		loc: o.Location, now: o.Now, log: o.Logger}
	if w.store == nil {
		w.store = NewMemoryStore()
	}
	if w.loc == nil {
		w.loc = time.UTC
	}
	if w.now == nil {
		w.now = time.Now
	}
	if w.log == nil {
		w.log = slog.Default()
	}
	w.pay.OnStatusChange(func(ctx context.Context, e payment.StatusEvent) {
		if err := w.SyncPayment(context.WithoutCancel(ctx), e.Payment); err != nil {
			w.log.Error("wallet: payment not recorded; the next run tries again", "payment", e.Payment.ID, "error", err)
		}
	})
	w.pay.Events().Listen(payment.EventPayoutUpdated, func(v any) error {
		if e, ok := v.(payment.PayoutStatusEvent); ok {
			if err := w.SyncPayout(context.Background(), e.Payout); err != nil {
				w.log.Error("wallet: payout not recorded; the next run tries again", "payout", e.Payout.ID, "error", err)
			}
		}
		return nil
	})
	return w, nil
}

// Ledger returns the ledger, for reports and for mirroring it into books.
func (w *Wallets) Ledger() *ledger.Ledger { return w.l }

// Payments returns the payment manager.
func (w *Wallets) Payments() *payment.Manager { return w.pay }

func platform(ctx context.Context) context.Context {
	return payment.ForPlatform(ledger.ForPlatform(ctx))
}

func checkOwner(owner string) error {
	if owner == "" || len(owner) > 80 || strings.ContainsAny(owner, ": \t\n#") {
		return invalid("owner %q", owner)
	}
	return nil
}

func checkMode(m payment.Mode) error {
	if m != payment.ModeTest && m != payment.ModeLive {
		return invalid("mode %q", m)
	}
	return nil
}

// Accounts of the ledger. Each mode has its own set.
const (
	// Received: taken by the platform's gateway for owners (asset).
	Received = "received"
	// Sent: paid to owners from the platform's bank (asset, below zero).
	Sent = "sent"
	// Owner: what an owner is owed (liability).
	Owner = "owner"
	// Paying: on its way to an owner (liability).
	Paying = "paying"
	// Fees: what the platform kept (revenue).
	Fees = "fees"
	// Adjustments: given to or taken from owners by staff (expense).
	Adjustments = "adjustments"
)

// AccountCode is the ledger code of an account; owner only for Owner and
// Paying.
func AccountCode(mode payment.Mode, kind, owner string) string {
	c := "wallet:" + string(mode) + ":" + kind
	if owner != "" {
		c += ":" + owner
	}
	return c
}

// ParseCode undoes AccountCode.
func ParseCode(code string) (mode payment.Mode, kind, owner string, ok bool) {
	p := strings.SplitN(code, ":", 4)
	if len(p) < 3 || p[0] != "wallet" {
		return "", "", "", false
	}
	if len(p) == 4 {
		owner = p[3]
	}
	return payment.Mode(p[1]), p[2], owner, true
}

func (w *Wallets) account(ctx context.Context, mode payment.Mode, kind, owner string) (string, error) {
	t := ledger.Asset
	switch kind {
	case Owner, Paying:
		t = ledger.Liability
	case Fees:
		t = ledger.Revenue
	case Adjustments:
		t = ledger.Expense
	}
	a, err := w.l.EnsureAccount(ctx, ledger.Account{Code: AccountCode(mode, kind, owner), Type: t})
	if err != nil {
		return "", err
	}
	return a.ID, nil
}

func (w *Wallets) accounts(ctx context.Context, mode payment.Mode, owner string, kinds ...string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range kinds {
		o := ""
		if k == Owner || k == Paying {
			o = owner
		}
		id, err := w.account(ctx, mode, k, o)
		if err != nil {
			return nil, err
		}
		out[k] = id
	}
	return out, nil
}

// ---- money in ------------------------------------------------------------------

// Gateway returns the platform's gateway for an owner's sales in a currency.
// It answers ErrOff, ErrNoGateway or ErrLiveNotApproved when there is none to
// use. A gateway in test mode takes no real money, so it only serves owners
// whose wallet was switched on by name, never everyone.
func (w *Wallets) Gateway(ctx context.Context, owner, currency string) (*payment.Option, error) {
	ctx = platform(ctx)
	t, err := w.Terms(ctx, owner)
	if err != nil {
		return nil, err
	}
	if !t.On {
		return nil, ErrOff
	}
	opts, err := w.pay.Options(ctx, strings.ToUpper(currency))
	if err != nil {
		return nil, err
	}
	for _, o := range opts {
		if t.GatewayID != "" && o.ID != t.GatewayID {
			continue
		}
		if o.Test && !t.Chosen {
			continue
		}
		if !o.Test && t.LiveApproval == nil {
			return nil, ErrLiveNotApproved
		}
		return &o, nil
	}
	return nil, ErrNoGateway
}

// Checkout starts a customer's payment to an owner. Send the customer to
// Payments().PayURL. The payment is the platform's; it names the owner.
func (w *Wallets) Checkout(ctx context.Context, owner string, req payment.CheckoutRequest) (*payment.Payment, error) {
	gw, err := w.Gateway(ctx, owner, req.Currency)
	if err != nil {
		return nil, err
	}
	meta := map[string]string{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	meta[MetaOwner] = owner
	req.Metadata = meta
	return w.pay.Checkout(platform(ctx), gw.ID, req)
}

// OwnerOf returns the owner a payment was taken for, "" when it is not a
// wallet's.
func OwnerOf(p *payment.Payment) string {
	if p == nil || p.TenantID != "" {
		return "" // a tenant's own payment, whatever its metadata says
	}
	return p.Metadata[MetaOwner]
}

// Payment returns a payment taken for owner, payment.ErrNotFound for any
// other.
func (w *Wallets) Payment(ctx context.Context, owner, id string) (*payment.Payment, error) {
	p, err := w.pay.Payment(platform(ctx), id)
	if err != nil {
		return nil, err
	}
	if owner == "" || OwnerOf(p) != owner {
		return nil, payment.ErrNotFound
	}
	return p, nil
}

func paymentRef(id string) string { return "payment:" + id }

// SyncPayment brings the wallet in line with a payment: the sale, and what
// was refunded of it. Payments that aren't a wallet's are left alone.
func (w *Wallets) SyncPayment(ctx context.Context, p *payment.Payment) error {
	owner := OwnerOf(p)
	if owner == "" || !p.Status.Successful() {
		return nil
	}
	if err := checkOwner(owner); err != nil {
		return err
	}
	ctx = platform(ctx)
	acc, err := w.accounts(ctx, p.Mode, owner, Received, Owner, Fees)
	if err != nil {
		return err
	}
	for range 5 {
		txs, _, err := w.l.Transactions(ctx, ledger.TxQuery{Ref: paymentRef(p.ID)})
		if err != nil {
			return err
		}
		tx := ledger.Transaction{Ref: paymentRef(p.ID), Meta: map[string]string{"payment": p.ID, "reference": p.Reference}}
		if len(txs) == 0 {
			t, err := w.Terms(ctx, owner)
			if err != nil {
				return err
			}
			fee := t.Fee(p.Amount, p.Currency)
			tx.Key, tx.Description = "sale:"+p.ID, "Sale "+p.Reference
			tx.PostedAt = w.now()
			if p.PaidAt != nil {
				tx.PostedAt = *p.PaidAt
			}
			tx.Entries = []ledger.Entry{ledger.Debit(acc[Received], p.Amount, p.Currency)}
			if p.Amount > fee {
				tx.Entries = append(tx.Entries, ledger.Credit(acc[Owner], p.Amount-fee, p.Currency))
			}
			if fee > 0 {
				tx.Entries = append(tx.Entries, ledger.Credit(acc[Fees], fee, p.Currency))
			}
		} else {
			// what is still at the gateway of this payment: the rest was refunded
			var left int64
			for _, t := range txs {
				left += entry(t, acc[Received])
			}
			done := p.Amount - left
			back := p.Refunded - done
			if back <= 0 {
				return nil // an older copy of the payment, or nothing new
			}
			// the platform's fee is not given back
			tx.Key, tx.Description = fmt.Sprintf("refund:%s:%d", p.ID, done), "Refund of "+p.Reference
			tx.Entries = []ledger.Entry{ledger.Debit(acc[Owner], back, p.Currency), ledger.Credit(acc[Received], back, p.Currency)}
		}
		if _, err := w.l.Post(ctx, tx); err != nil && !errors.Is(err, ledger.ErrKeyConflict) {
			return err
		}
		// round again: a refund may follow the sale, or another posting won
	}
	return fmt.Errorf("wallet: payment %s keeps changing", p.ID)
}

// entry is what a transaction does to an account, debits positive.
func entry(tx *ledger.Transaction, account string) int64 {
	var n int64
	for _, e := range tx.Entries {
		if e.AccountID == account {
			n += e.Amount
		}
	}
	return n
}

// Refund gives a customer money back out of the owner's wallet. It refuses
// more than is in the wallet, on hold included: the platform would be paying
// for the owner. by is who asked.
func (w *Wallets) Refund(ctx context.Context, owner, paymentID string, amount int64, reason, by string) (*payment.Payment, error) {
	p, err := w.Payment(ctx, owner, paymentID)
	if err != nil {
		return nil, err
	}
	if amount == 0 {
		amount = p.Refundable()
	}
	bal, err := w.BalanceIn(ctx, owner, p.Mode, p.Currency)
	if err != nil {
		return nil, err
	}
	if amount > bal.Total {
		return nil, fmt.Errorf("%w: %s in the wallet", ErrInsufficient, payment.FormatMoney(max(bal.Total, 0), p.Currency))
	}
	if by != "" {
		reason = strings.TrimSpace(reason + " (by " + by + ")")
	}
	return w.pay.Refund(platform(ctx), paymentID, amount, reason)
}

// Adjust adds to an owner's wallet, or takes from it (amount below zero):
// a chargeback, a correction, a gift. It may leave the wallet below zero,
// which later sales make up for. key makes it happen once.
func (w *Wallets) Adjust(ctx context.Context, owner string, mode payment.Mode, amount int64, currency, reason, by, key string) error {
	if err := errors.Join(checkOwner(owner), checkMode(mode)); err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" || strings.TrimSpace(by) == "" {
		return invalid("a change needs who and why")
	}
	if amount == 0 {
		return invalid("no amount")
	}
	ctx = platform(ctx)
	acc, err := w.accounts(ctx, mode, owner, Owner, Adjustments)
	if err != nil {
		return err
	}
	_, err = w.l.Post(ctx, ledger.Transaction{Key: "adjust:" + payment.Pick(key, ledger.NewID("adj")), Description: strings.TrimSpace(reason),
		Meta: map[string]string{"by": by}, Entries: []ledger.Entry{
			{AccountID: acc[Adjustments], Amount: amount, Currency: currency}, {AccountID: acc[Owner], Amount: -amount, Currency: currency}}})
	return err
}

// ---- balances ------------------------------------------------------------------

// Balance is an owner's money in one currency, in minor units.
type Balance struct {
	Currency string `json:"currency"`
	// Total is everything the owner is owed that isn't being sent:
	// Available + Held. It is below zero when refunds took more than there was.
	Total int64 `json:"total"`
	// Held was sold too recently to send on.
	Held int64 `json:"held"`
	// Available can be sent on now.
	Available int64 `json:"available"`
	// OnTheWay is being sent.
	OnTheWay int64 `json:"on_the_way"`
}

func (b Balance) empty() bool { return b.Total == 0 && b.Held == 0 && b.OnTheWay == 0 }

// Wallet is an owner's money in one mode.
type Wallet struct {
	Owner    string       `json:"owner"`
	Mode     payment.Mode `json:"mode"`
	Balances []Balance    `json:"balances"`
}

// In returns the balance in a currency, zero when there is none.
func (x *Wallet) In(currency string) Balance {
	for _, b := range x.Balances {
		if strings.EqualFold(b.Currency, currency) {
			return b
		}
	}
	return Balance{Currency: strings.ToUpper(currency)}
}

// Balance returns an owner's money in one mode.
func (w *Wallets) Balance(ctx context.Context, owner string, mode payment.Mode) (*Wallet, error) {
	if err := errors.Join(checkOwner(owner), checkMode(mode)); err != nil {
		return nil, err
	}
	ctx = platform(ctx)
	acc, err := w.accounts(ctx, mode, owner, Owner, Paying)
	if err != nil {
		return nil, err
	}
	t, err := w.Terms(ctx, owner)
	if err != nil {
		return nil, err
	}
	held, err := w.held(ctx, acc[Owner], t.HoldDays, func(id string) (string, int) {
		if id != acc[Owner] {
			return "", 0
		}
		return owner, t.HoldDays
	})
	if err != nil {
		return nil, err
	}
	own, err := w.l.Balances(ctx, acc[Owner])
	if err != nil {
		return nil, err
	}
	paying, err := w.l.Balances(ctx, acc[Paying])
	if err != nil {
		return nil, err
	}
	return build(owner, mode, own, paying, held[owner]), nil
}

// BalanceIn is Balance for one currency.
func (w *Wallets) BalanceIn(ctx context.Context, owner string, mode payment.Mode, currency string) (Balance, error) {
	x, err := w.Balance(ctx, owner, mode)
	if err != nil {
		return Balance{}, err
	}
	return x.In(currency), nil
}

func build(owner string, mode payment.Mode, own, paying []ledger.Balance, held map[string]int64) *Wallet {
	by := map[string]*Balance{}
	at := func(cur string) *Balance {
		if by[cur] == nil {
			by[cur] = &Balance{Currency: cur}
		}
		return by[cur]
	}
	for _, b := range own {
		at(b.Currency).Total = b.Normal
	}
	for _, b := range paying {
		at(b.Currency).OnTheWay = b.Normal
	}
	for cur, n := range held {
		at(cur).Held = n
	}
	x := &Wallet{Owner: owner, Mode: mode}
	for _, b := range by {
		b.Available = b.Total - b.Held
		x.Balances = append(x.Balances, *b)
	}
	slices.SortFunc(x.Balances, func(a, b Balance) int { return strings.Compare(a.Currency, b.Currency) })
	return x
}

// held adds up, per owner and currency, what is left of the sales of the
// last days. of names an owner account's owner and hold; accountID narrows
// it to one account.
func (w *Wallets) held(ctx context.Context, accountID string, days int, of func(accountID string) (string, int)) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	if days <= 0 {
		return out, nil
	}
	now := w.now()
	txs, _, err := w.l.Transactions(ctx, ledger.TxQuery{AccountID: accountID, From: now.AddDate(0, 0, -days)})
	if err != nil {
		return nil, err
	}
	type sale struct {
		owner, currency string
		left            int64
	}
	sales := map[string]*sale{}
	for _, tx := range txs { // refunds are never older than their sale
		if !strings.HasPrefix(tx.Key, "sale:") {
			continue
		}
		for _, e := range tx.Entries {
			owner, hold := of(e.AccountID)
			if owner != "" && tx.PostedAt.After(now.AddDate(0, 0, -hold)) {
				sales[tx.Ref+"|"+e.AccountID] = &sale{owner, e.Currency, -e.Amount}
			}
		}
	}
	for _, tx := range txs {
		if !strings.HasPrefix(tx.Key, "refund:") {
			continue
		}
		for _, e := range tx.Entries {
			if s := sales[tx.Ref+"|"+e.AccountID]; s != nil {
				s.left -= e.Amount
			}
		}
	}
	for _, s := range sales {
		if s.left > 0 {
			if out[s.owner] == nil {
				out[s.owner] = map[string]int64{}
			}
			out[s.owner][s.currency] += s.left
		}
	}
	return out, nil
}

// All returns every wallet that ever had money in one mode, by owner.
func (w *Wallets) All(ctx context.Context, mode payment.Mode) ([]*Wallet, error) {
	if err := checkMode(mode); err != nil {
		return nil, err
	}
	ctx = platform(ctx)
	terms, _, err := w.allTerms(ctx)
	if err != nil {
		return nil, err
	}
	own, _, err := w.l.BalancesByPrefix(ctx, ledger.AccountQuery{CodePrefix: AccountCode(mode, Owner, "") + ":"})
	if err != nil {
		return nil, err
	}
	pay, _, err := w.l.BalancesByPrefix(ctx, ledger.AccountQuery{CodePrefix: AccountCode(mode, Paying, "") + ":"})
	if err != nil {
		return nil, err
	}
	owners, days := map[string]string{}, 0
	for _, a := range own {
		_, _, o, _ := ParseCode(a.Account.Code)
		owners[a.Account.ID] = o
		days = max(days, terms(o).HoldDays)
	}
	held, err := w.held(ctx, "", days, func(id string) (string, int) { return owners[id], terms(owners[id]).HoldDays })
	if err != nil {
		return nil, err
	}
	paying := map[string][]ledger.Balance{}
	for _, a := range pay {
		_, _, o, _ := ParseCode(a.Account.Code)
		paying[o] = a.Balances
	}
	var out []*Wallet
	for _, a := range own {
		o := owners[a.Account.ID]
		x := build(o, mode, a.Balances, paying[o], held[o])
		if len(x.Balances) > 0 {
			out = append(out, x)
		}
	}
	return out, nil
}

// Movement kinds.
const (
	KindSale       = "sale"
	KindRefund     = "refund"
	KindPayout     = "payout"
	KindPayoutBack = "payout_back"
	KindAdjustment = "adjustment"
)

// Movement is one change of an owner's money.
type Movement struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Currency string    `json:"currency"`
	// Amount is the change of the wallet; Fee what the platform kept of a
	// sale (already taken off Amount).
	Amount      int64  `json:"amount"`
	Fee         int64  `json:"fee,omitempty"`
	Description string `json:"description"`
	PaymentID   string `json:"payment_id,omitempty"`
	Reference   string `json:"reference,omitempty"`
	By          string `json:"by,omitempty"`
}

// Movements lists what changed an owner's wallet, newest first, and how many
// there are.
func (w *Wallets) Movements(ctx context.Context, owner string, mode payment.Mode, limit, offset int) ([]Movement, int, error) {
	if err := errors.Join(checkOwner(owner), checkMode(mode)); err != nil {
		return nil, 0, err
	}
	ctx = platform(ctx)
	acc, err := w.accounts(ctx, mode, owner, Owner, Fees)
	if err != nil {
		return nil, 0, err
	}
	txs, n, err := w.l.Transactions(ctx, ledger.TxQuery{AccountID: acc[Owner], Limit: limit, Offset: offset})
	if err != nil {
		return nil, 0, err
	}
	out := make([]Movement, 0, len(txs))
	for _, tx := range txs {
		out = append(out, movement(tx, acc))
	}
	return out, n, nil
}

// Movement returns one change of an owner's wallet, ErrNotFound for anyone
// else's.
func (w *Wallets) Movement(ctx context.Context, owner string, mode payment.Mode, id string) (*Movement, error) {
	if err := errors.Join(checkOwner(owner), checkMode(mode)); err != nil {
		return nil, err
	}
	ctx = platform(ctx)
	acc, err := w.accounts(ctx, mode, owner, Owner, Fees)
	if err != nil {
		return nil, err
	}
	tx, err := w.l.Transaction(ctx, id)
	if errors.Is(err, ledger.ErrNotFound) || (err == nil && entry(tx, acc[Owner]) == 0) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m := movement(tx, acc)
	return &m, nil
}

func movement(tx *ledger.Transaction, acc map[string]string) Movement {
	m := Movement{ID: tx.ID, At: tx.PostedAt, Amount: -entry(tx, acc[Owner]), Fee: -entry(tx, acc[Fees]),
		Description: tx.Description, PaymentID: tx.Meta["payment"], Reference: tx.Meta["reference"], By: tx.Meta["by"]}
	if len(tx.Entries) > 0 {
		m.Currency = tx.Entries[0].Currency
	}
	switch kind, _, _ := strings.Cut(tx.Key, ":"); {
	case kind == "sale":
		m.Kind = KindSale
	case kind == "refund":
		m.Kind = KindRefund
	case kind == "payout" && m.Amount > 0:
		m.Kind = KindPayoutBack
	case kind == "payout":
		m.Kind = KindPayout
	default:
		m.Kind = KindAdjustment
	}
	return m
}
