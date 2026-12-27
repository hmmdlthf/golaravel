package payment

import (
	"context"
	"errors"
	"fmt"
)

func errSplitFee(fee int64, p *Payment) error {
	return fmt.Errorf("payment: a fee of %s leaves the seller nothing of %s", FormatMoney(fee, p.Currency), p.Money())
}

// splitSeller checks a checkout's Split and returns the seller's account, or
// nil without one.
func (m *Manager) splitSeller(ctx context.Context, cfg *GatewayConfig, d *Driver, req *CheckoutRequest, invoice bool) (*PayoutAccount, error) {
	s := req.Split
	if s == nil {
		return nil, nil
	}
	if !d.Features.Splits {
		return nil, fmt.Errorf("%w: %s doesn't take payments for sellers", ErrNotSupported, d.Label)
	}
	if invoice {
		return nil, fmt.Errorf("%w: an invoice can't be split with a seller", ErrNotSupported)
	}
	if s.Fee < 0 {
		return nil, errors.New("payment: the fee of a split can't be negative")
	}
	if s.Fee >= req.Amount {
		return nil, errSplitFee(s.Fee, &Payment{Amount: req.Amount, Currency: req.Currency})
	}
	a, err := m.rawAccount(ctx, s.AccountID)
	if err != nil {
		return nil, fmt.Errorf("payout account %q: %w", s.AccountID, err)
	}
	switch {
	case a.GatewayID != cfg.ID:
		return nil, fmt.Errorf("payment: the seller's account is at the gateway %q, not at %q", a.GatewayID, cfg.ID)
	case a.Mode != cfg.Mode:
		return nil, fmt.Errorf("%w: the account was opened in %s mode, the gateway runs in %s mode", ErrModeMismatch, a.Mode, cfg.Mode)
	case a.Status != AccountActive:
		return nil, fmt.Errorf("%w (%s)", ErrPayoutAccountNotReady, a.Status)
	}
	return m.openDetails(a)
}

// sellerUpdate checks a notification from a seller's account: it has to be
// about a payment that was split with this seller. A payment's status is then
// read from the gateway. It returns nil when there is nothing to do.
func (m *Manager) sellerUpdate(ctx context.Context, gw Gateway, cfg *GatewayConfig, upd *Update) (*Update, error) {
	about := upd
	if u := upd.Dispute; u != nil {
		about = &Update{PaymentID: u.PaymentID, GatewayRef: u.PaymentRef}
	}
	p, err := m.find(ctx, cfg.ID, about)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if p.PayoutAccountID == "" {
		return nil, nil
	}
	a, err := m.payouts.PayoutAccount(ctx, p.PayoutAccountID)
	if errors.Is(err, ErrNotFound) || err == nil && a.GatewayRef != upd.SellerRef {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if upd.Dispute != nil || upd.DisputeAlert != nil {
		return upd, nil
	}
	f, ok := gw.(StatusFetcher)
	if !ok {
		return nil, nil
	}
	now, err := f.FetchStatus(ctx, p)
	if err != nil || now == nil {
		return nil, err
	}
	now.PaymentID, now.EventID, now.Event = p.ID, upd.EventID, upd.Event
	return now, nil
}
