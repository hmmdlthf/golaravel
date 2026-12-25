package wallet

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// PayoutGateway returns the platform's gateway that pays owners: the one in
// the settings, else the first enabled one, those that only pay out first.
func (w *Wallets) PayoutGateway(ctx context.Context) (*payment.GatewayConfig, *payment.Driver, error) {
	ctx = platform(ctx)
	s, err := w.Settings(ctx)
	if err != nil {
		return nil, nil, err
	}
	list, err := w.pay.GatewayConfigs(ctx)
	if err != nil {
		return nil, nil, err
	}
	var best *payment.GatewayConfig
	var bestDriver *payment.Driver
	for _, g := range list {
		d, ok := w.pay.Registry().Driver(g.Driver)
		if !ok || !g.Enabled || !d.Features.Payouts || (s.PayoutGatewayID != "" && g.ID != s.PayoutGatewayID) {
			continue
		}
		if best == nil || (d.Features.PayoutsOnly && !bestDriver.Features.PayoutsOnly) {
			best, bestDriver = g, d
		}
	}
	if best == nil {
		return nil, nil, fmt.Errorf("%w: no gateway pays out", ErrNoGateway)
	}
	return best, bestDriver, nil
}

// SetPayoutAccount keeps where an owner is paid: details fill the payout
// gateway's PayoutFields. It takes the place of earlier ones there.
func (w *Wallets) SetPayoutAccount(ctx context.Context, owner, name, email string, details map[string]string) (*payment.PayoutAccount, error) {
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	ctx = platform(ctx)
	g, _, err := w.PayoutGateway(ctx)
	if err != nil {
		return nil, err
	}
	old, err := w.payoutAccounts(ctx, owner, g.Mode)
	if err != nil {
		return nil, err
	}
	a, err := w.pay.CreatePayoutAccount(ctx, g.ID, payment.PayoutAccountRequest{
		Recipient: payment.Recipient{OwnerType: w.ownerType, OwnerID: owner, Name: name, Email: email}, Details: details})
	if err != nil {
		return nil, err
	}
	for _, o := range old {
		if o.Status != payment.AccountDisabled {
			if _, err := w.pay.DisablePayoutAccount(ctx, o.ID, "Replaced by newer details"); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

func (w *Wallets) payoutAccounts(ctx context.Context, owner string, mode payment.Mode) ([]*payment.PayoutAccount, error) {
	list, _, err := w.pay.PayoutAccounts(platform(ctx), payment.PayoutAccountQuery{OwnerType: w.ownerType, OwnerID: owner, Mode: mode, PerPage: 100})
	return list, err
}

// PayoutAccount returns where an owner is paid in one mode, secrets masked;
// ErrNoAccount when there is nowhere yet.
func (w *Wallets) PayoutAccount(ctx context.Context, owner string, mode payment.Mode) (*payment.PayoutAccount, error) {
	if err := checkOwner(owner); err != nil {
		return nil, err
	}
	list, err := w.payoutAccounts(ctx, owner, mode)
	if err != nil {
		return nil, err
	}
	for _, a := range list { // newest first
		if a.Status == payment.AccountActive {
			return a, nil
		}
	}
	return nil, ErrNoAccount
}

// Withdrawal asks for an owner's money to be sent.
type Withdrawal struct {
	Owner    string
	Mode     payment.Mode
	Currency string
	// Amount in minor units; zero sends everything available.
	Amount int64
	// Key makes asking twice send once (a new one when empty).
	Key string
	By  string
}

func payoutRef(key string) string { return "payout:" + key }

// Withdraw sends an owner's available money to their account. The money
// leaves the wallet first, checked with the wallet locked, so two requests
// at once can't send it twice; it comes back when the payout fails or is
// canceled.
//
// How it is sent is the payout gateway's matter: with payment's manual driver
// staff make the transfer and mark the payout paid.
func (w *Wallets) Withdraw(ctx context.Context, r Withdrawal) (*payment.Payout, error) {
	if err := errors.Join(checkOwner(r.Owner), checkMode(r.Mode)); err != nil {
		return nil, err
	}
	ctx = platform(ctx)
	r.Currency = strings.ToUpper(strings.TrimSpace(r.Currency))
	if r.Key == "" {
		r.Key = ledger.NewID("wd")
	}
	if len(r.Key) > 150 || strings.Contains(r.Key, "#") {
		return nil, invalid("key %q", r.Key)
	}
	if r.Amount < 0 {
		return nil, invalid("an amount above zero is needed")
	}
	first, err := w.l.TransactionByKey(ctx, payoutRef(r.Key)+"#0")
	if err != nil && !errors.Is(err, ledger.ErrNotFound) {
		return nil, err
	}
	if first != nil {
		return w.resume(ctx, r, first)
	}
	acct, err := w.PayoutAccount(ctx, r.Owner, r.Mode)
	if err != nil {
		return nil, err
	}
	bal, err := w.BalanceIn(ctx, r.Owner, r.Mode, r.Currency)
	if err != nil {
		return nil, err
	}
	if r.Amount == 0 {
		r.Amount = bal.Available
	}
	short := fmt.Errorf("%w: %s can be sent", ErrInsufficient, payment.FormatMoney(max(bal.Available, 0), r.Currency))
	if r.Amount <= 0 || r.Amount > bal.Available {
		return nil, short
	}
	acc, err := w.accounts(ctx, r.Mode, r.Owner, Owner, Paying)
	if err != nil {
		return nil, err
	}
	first, err = w.l.Post(ctx, ledger.Transaction{Key: payoutRef(r.Key) + "#0", Ref: payoutRef(r.Key), Description: "Payout",
		Meta:    map[string]string{"by": r.By, "account": acct.ID},
		Entries: []ledger.Entry{ledger.Debit(acc[Owner], r.Amount, r.Currency), ledger.Credit(acc[Paying], r.Amount, r.Currency)},
		Floor:   map[string]int64{acc[Owner]: bal.Held}})
	if errors.Is(err, ledger.ErrInsufficientFunds) {
		return nil, short
	}
	if err != nil {
		return nil, err
	}
	return w.resume(ctx, r, first)
}

// resume sends the payout of a withdrawal whose money has left the wallet.
func (w *Wallets) resume(ctx context.Context, r Withdrawal, first *ledger.Transaction) (*payment.Payout, error) {
	acc, err := w.accounts(ctx, r.Mode, r.Owner, Owner, Paying)
	if err != nil {
		return nil, err
	}
	amount, currency := entry(first, acc[Owner]), first.Entries[0].Currency
	if amount <= 0 || currency != r.Currency || (r.Amount != 0 && r.Amount != amount) {
		return nil, fmt.Errorf("%w: the key was used for another withdrawal", ErrInvalid)
	}
	if p, err := w.payoutByKey(ctx, r.Key); err != nil || p != nil {
		return p, err
	}
	place, err := w.move(ctx, r.Key, r.Owner, r.Mode, currency, amount, "")
	if err != nil {
		return nil, err
	}
	if place != Paying {
		return nil, ErrWithdrawalClosed
	}
	p, err := w.pay.SendPayout(ctx, payment.PayoutRequest{AccountID: first.Meta["account"], Amount: amount, Currency: currency,
		Key: "wallet:" + r.Key, Reference: r.Owner, Description: "Wallet payout", ApprovedBy: r.By,
		Metadata: map[string]string{MetaOwner: r.Owner, MetaKey: r.Key}})
	if err == nil {
		return p, nil
	}
	made, err2 := w.payoutByKey(ctx, r.Key)
	if err2 != nil {
		return nil, errors.Join(err, err2) // unknown: the next run decides
	}
	if made != nil {
		return made, nil // it exists and is tried again (LastError says why)
	}
	if _, err2 := w.move(ctx, r.Key, r.Owner, r.Mode, currency, amount, Owner); err2 != nil {
		return nil, errors.Join(err, err2)
	}
	return nil, err
}

// payoutByKey returns a withdrawal's payout, nil when none was made.
func (w *Wallets) payoutByKey(ctx context.Context, key string) (*payment.Payout, error) {
	p, err := w.pay.PayoutStore().PayoutByKey(ctx, "", "wallet:"+key)
	if errors.Is(err, payment.ErrNotFound) {
		return nil, nil
	}
	return p, err
}

// move takes a withdrawal's money to where it belongs: Paying, Sent, or back
// to Owner. Where it is now follows from the ledger, so moving twice is
// harmless. An empty to only tells where it is.
func (w *Wallets) move(ctx context.Context, key, owner string, mode payment.Mode, currency string, amount int64, to string) (string, error) {
	kinds := []string{Owner, Paying, Sent}
	acc, err := w.accounts(ctx, mode, owner, kinds...)
	if err != nil {
		return "", err
	}
	// what a withdrawal has done to each account when its money is there
	want := map[string]map[string]int64{Owner: {}, Paying: {Owner: amount, Paying: -amount}, Sent: {Owner: amount, Sent: -amount}}
	words := map[string]string{Owner: "Payout didn't go through, money back", Paying: "Payout", Sent: "Payout paid"}
	for range 5 {
		txs, _, err := w.l.Transactions(ctx, ledger.TxQuery{Ref: payoutRef(key)})
		if err != nil {
			return "", err
		}
		is := map[string]int64{}
		for _, tx := range txs {
			for _, k := range kinds {
				is[k] += entry(tx, acc[k])
			}
		}
		at := Owner
		if is[Paying] != 0 {
			at = Paying
		} else if is[Sent] != 0 {
			at = Sent
		}
		if to == "" || at == to {
			return at, nil
		}
		tx := ledger.Transaction{Key: payoutRef(key) + "#" + strconv.Itoa(len(txs)), Ref: payoutRef(key), Description: words[to]}
		for _, k := range kinds {
			if d := want[to][k] - is[k]; d != 0 {
				tx.Entries = append(tx.Entries, ledger.Entry{AccountID: acc[k], Amount: d, Currency: currency})
			}
		}
		if _, err := w.l.Post(ctx, tx); err != nil && !errors.Is(err, ledger.ErrKeyConflict) {
			return "", err
		}
	}
	return "", fmt.Errorf("wallet: payout %s keeps changing", key)
}

// SyncPayout brings the wallet in line with a payout. Payouts that aren't a
// wallet's are left alone.
func (w *Wallets) SyncPayout(ctx context.Context, p *payment.Payout) error {
	if p == nil || p.TenantID != "" || p.Metadata[MetaOwner] == "" || p.Metadata[MetaKey] == "" {
		return nil
	}
	to := Paying
	switch p.Status {
	case payment.PayoutPaid:
		to = Sent
	case payment.PayoutFailed, payment.PayoutCanceled, payment.PayoutReturned:
		// a failed payout sent again takes the money from the wallet again
		to = Owner
	}
	_, err := w.move(platform(ctx), p.Metadata[MetaKey], p.Metadata[MetaOwner], p.Mode, p.Currency, p.Amount, to)
	return err
}

// Payouts lists an owner's payouts, newest first; every owner's when owner
// is "".
func (w *Wallets) Payouts(ctx context.Context, owner string, mode payment.Mode, limit int) ([]*payment.Payout, error) {
	var out []*payment.Payout
	for page := 1; ; page++ {
		list, n, err := w.pay.Payouts(platform(ctx), payment.PayoutQuery{Mode: mode, Reference: owner, Page: page, PerPage: pageSize})
		if err != nil {
			return nil, err
		}
		for _, p := range list {
			if p.Metadata[MetaOwner] != "" && (owner == "" || p.Metadata[MetaOwner] == owner) {
				if out = append(out, p); limit > 0 && len(out) == limit {
					return out, nil
				}
			}
		}
		if len(list) == 0 || page*pageSize >= n {
			return out, nil
		}
	}
}

// ---- the regular run -------------------------------------------------------------

const (
	pageSize = 200
	// lookBack is how far Run checks payments and payouts again. Changes to
	// older ones still arrive by event.
	lookBack = 120 * 24 * time.Hour
	// orphanAge is how long a withdrawal may be without a payout before its
	// money goes back: longer than sending one takes.
	orphanAge = 15 * time.Minute
)

// Report says what a Run did.
type Report struct {
	// Sent are the payouts started by a schedule.
	Sent []*payment.Payout
	// NoAccount are the owners whose turn it was but who have nowhere to be
	// paid to.
	NoAccount []string
}

// Run catches up with payments and payouts whose events were missed and
// starts the payouts that are due today. Run it a few times a day; running
// it again on the same day sends nothing twice.
func (w *Wallets) Run(ctx context.Context) (*Report, error) {
	ctx = platform(ctx)
	rep := &Report{}
	errs := []error{w.catchUp(ctx)}
	for _, mode := range []payment.Mode{payment.ModeLive, payment.ModeTest} {
		errs = append(errs, w.orphans(ctx, mode), w.payDue(ctx, mode, rep))
	}
	return rep, errors.Join(errs...)
}

func (w *Wallets) catchUp(ctx context.Context) error {
	var errs []error
	since := w.now().Add(-lookBack)
	for page := 1; ; page++ {
		list, n, err := w.pay.Payments(ctx, payment.PaymentQuery{Sort: "created_at", Desc: true, Page: page, PerPage: pageSize})
		if err != nil {
			return err
		}
		for _, p := range list {
			if err := w.SyncPayment(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("payment %s: %w", p.ID, err))
			}
		}
		if len(list) == 0 || page*pageSize >= n || list[len(list)-1].CreatedAt.Before(since) {
			break
		}
	}
	for page := 1; ; page++ {
		list, n, err := w.pay.Payouts(ctx, payment.PayoutQuery{Page: page, PerPage: pageSize})
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, p := range list {
			if err := w.SyncPayout(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("payout %s: %w", p.ID, err))
			}
		}
		if len(list) == 0 || page*pageSize >= n || list[len(list)-1].CreatedAt.Before(since) {
			return errors.Join(errs...)
		}
	}
}

// orphans gives back the money of withdrawals that stopped between leaving
// the wallet and becoming a payout.
func (w *Wallets) orphans(ctx context.Context, mode payment.Mode) error {
	list, _, err := w.l.BalancesByPrefix(ctx, ledger.AccountQuery{CodePrefix: AccountCode(mode, Paying, "") + ":"})
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range list {
		busy := false
		for _, b := range a.Balances {
			busy = busy || b.Net != 0
		}
		if !busy {
			continue
		}
		_, _, owner, _ := ParseCode(a.Account.Code)
		txs, _, err := w.l.Transactions(ctx, ledger.TxQuery{AccountID: a.Account.ID, From: w.now().Add(-lookBack)})
		if err != nil {
			return err
		}
		for _, tx := range txs {
			key, first := strings.CutSuffix(strings.TrimPrefix(tx.Key, "payout:"), "#0")
			if !first || tx.PostedAt.After(w.now().Add(-orphanAge)) {
				continue
			}
			if p, err := w.payoutByKey(ctx, key); err != nil || p != nil {
				errs = append(errs, err)
				continue
			}
			_, err := w.move(ctx, key, owner, mode, tx.Entries[0].Currency, -entry(tx, a.Account.ID), Owner)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (w *Wallets) payDue(ctx context.Context, mode payment.Mode, rep *Report) error {
	terms, _, err := w.allTerms(ctx)
	if err != nil {
		return err
	}
	list, err := w.All(ctx, mode)
	if err != nil {
		return err
	}
	today := w.now().In(w.loc)
	var errs []error
	for _, x := range list {
		t := terms(x.Owner)
		if !t.due(today) {
			continue // a wallet switched off is still paid what is in it
		}
		for _, b := range x.Balances {
			if b.Available <= 0 || b.Available < minor(t.Minimum, b.Currency) {
				continue
			}
			key := strings.Join([]string{"auto", x.Owner, string(mode), b.Currency, today.Format("2006-01-02")}, ":")
			if _, err := w.l.TransactionByKey(ctx, payoutRef(key)+"#0"); err == nil {
				continue // today's went out
			} else if !errors.Is(err, ledger.ErrNotFound) {
				errs = append(errs, err)
				continue
			}
			p, err := w.Withdraw(ctx, Withdrawal{Owner: x.Owner, Mode: mode, Currency: b.Currency, Amount: b.Available, Key: key, By: "schedule"})
			switch {
			case errors.Is(err, ErrNoAccount):
				rep.NoAccount = append(rep.NoAccount, x.Owner)
			case errors.Is(err, ErrInsufficient): // someone asked for it just now
			case err != nil:
				errs = append(errs, fmt.Errorf("payout to %s: %w", x.Owner, err))
			default:
				rep.Sent = append(rep.Sent, p)
			}
		}
	}
	return errors.Join(errs...)
}
