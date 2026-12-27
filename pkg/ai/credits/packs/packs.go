// Package packs sells packs of AI credits (pkg/ai/credits) through any
// gateway of pkg/payment. The customer pays, and the credits are added once
// the payment is confirmed, however often that is reported.
//
//	sales, _ := packs.New(meter, payments, packs.Config{})
//	offers, _ := sales.Offers(ctx, "LKR")
//	p, _ := sales.Buy(ctx, packs.Order{Account: tenantID, Pack: "small", Currency: "LKR", Gateway: "payhere"})
//	http.Redirect(w, r, sales.PayURL(p), http.StatusSeeOther)
//
// An app that bills with invoices can sell the same packs on an invoice
// instead: gofilament-saas does, with Billing.SellCredits.
package packs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai/credits"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// What a credit payment carries in its Metadata.
const (
	metaAccount = "credit_account"
	metaPack    = "credit_pack"
	metaCredits = "credit_amount"
)

var (
	// ErrNotForSale is returned for a pack that is hidden, gone, or has no
	// price in the order's currency.
	ErrNotForSale = errors.New("packs: this pack is not for sale")
	// ErrTestMode is returned in production for a gateway in test mode: its
	// payments bring in no money.
	ErrTestMode = errors.New("packs: the payment method is in test mode")
)

// Config configures the sale.
type Config struct {
	// Logger hears of credits that could not be added (nil: slog.Default).
	// Settle adds them later.
	Logger *slog.Logger
}

// Sales sells one meter's packs.
type Sales struct {
	meter    *credits.Meter
	payments *payment.Manager
	log      *slog.Logger
}

// New sells meter's packs through payments, with the gateways of the
// platform (payment.ForPlatform) when payments keeps them per tenant. Call it
// once per manager, before payments come in.
func New(meter *credits.Meter, payments *payment.Manager, cfg Config) (*Sales, error) {
	if meter == nil || payments == nil {
		return nil, errors.New("packs: a meter and a payment manager are required")
	}
	s := &Sales{meter: meter, payments: payments, log: cfg.Logger}
	if s.log == nil {
		s.log = slog.Default()
	}
	payments.OnStatusChange(func(ctx context.Context, e payment.StatusEvent) {
		if e.Payment == nil || e.Payment.Status != payment.StatusPaid {
			return
		}
		// the money is taken: closing the page must not lose the credits
		if err := s.settle(context.WithoutCancel(ctx), e.Payment); err != nil {
			s.log.Error("ai credits: bought credits not added", "payment", e.Payment.ID, "error", err)
		}
	})
	return s, nil
}

// Offer is a pack at its price in one currency.
type Offer struct {
	credits.Pack
	Currency string
	Price    int64 // minor units
}

// Offers are the packs on sale in currency.
func (s *Sales) Offers(ctx context.Context, currency string) ([]Offer, error) {
	set, err := s.meter.Settings(ctx)
	if err != nil {
		return nil, err
	}
	currency = strings.ToUpper(currency)
	var out []Offer
	for _, p := range set.Packs {
		if price := p.Prices[currency]; !p.Hidden && price > 0 {
			out = append(out, Offer{Pack: p, Currency: currency, Price: price})
		}
	}
	return out, nil
}

// Gateways are the ways to pay in currency.
func (s *Sales) Gateways(ctx context.Context, currency string) ([]payment.Option, error) {
	all, err := s.payments.Options(payment.ForPlatform(ctx), strings.ToUpper(currency))
	if err != nil || !s.production() {
		return all, err
	}
	var live []payment.Option
	for _, o := range all {
		if !o.Test {
			live = append(live, o)
		}
	}
	return live, nil
}

// Order is a pack somebody buys. The price is always the pack's own.
type Order struct {
	Account  string // who gets the credits
	Pack     string // its key
	Currency string
	Gateway  string // empty: the first of Gateways
	Customer payment.Customer
	Locale   string
	// SuccessURL and CancelURL are where the customer lands afterwards.
	SuccessURL, CancelURL string
}

// Buy starts the payment of a pack. Send the customer to
// PayURL, or use the payment's Action.
func (s *Sales) Buy(ctx context.Context, o Order) (*payment.Payment, error) {
	if o.Account == "" {
		return nil, credits.ErrNoAccount
	}
	offers, err := s.Offers(ctx, o.Currency)
	if err != nil {
		return nil, err
	}
	var offer *Offer
	for i := range offers {
		if offers[i].Key == o.Pack {
			offer = &offers[i]
		}
	}
	if offer == nil {
		return nil, ErrNotForSale
	}
	ctx = payment.ForPlatform(ctx)
	if o.Gateway == "" {
		ways, err := s.Gateways(ctx, offer.Currency)
		if err != nil {
			return nil, err
		}
		if len(ways) == 0 {
			return nil, fmt.Errorf("packs: no payment method accepts %s", offer.Currency)
		}
		o.Gateway = ways[0].ID
	} else if s.production() {
		g, err := s.payments.GatewayConfig(ctx, o.Gateway)
		if err != nil {
			return nil, err
		}
		if g.Mode != payment.ModeLive {
			return nil, ErrTestMode
		}
	}
	return s.payments.Checkout(ctx, o.Gateway, payment.CheckoutRequest{
		Reference: reference(o.Account) + newID(), // gateways such as PayPal refuse a used one
		Amount:    offer.Price, Currency: offer.Currency, Description: offer.Name,
		Customer: o.Customer, Locale: o.Locale, SuccessURL: o.SuccessURL, CancelURL: o.CancelURL,
		Items: []payment.Item{{SKU: offer.Key, Name: offer.Name, Quantity: 1, UnitAmount: offer.Price}},
		Metadata: map[string]string{metaAccount: o.Account, metaPack: offer.Key,
			metaCredits: strconv.FormatInt(offer.Credits, 10)},
	})
}

// openFor is how long an unpaid order is offered to be paid. Gateways end
// their checkouts after a while, and a new order costs nothing.
const openFor = time.Hour

// Open are an account's unpaid orders of the last hour, newest first. Send
// the customer to PayURL to finish one.
func (s *Sales) Open(ctx context.Context, account string) ([]*payment.Payment, error) {
	list, err := s.orders(ctx, account, payment.StatusPending)
	if err != nil {
		return nil, err
	}
	var out []*payment.Payment
	for _, p := range list {
		if time.Since(p.CreatedAt) < openFor {
			out = append(out, p)
		}
	}
	return out, nil
}

// PayURL is where to send the customer to pay an order.
func (s *Sales) PayURL(p *payment.Payment) string { return s.payments.PayURL(p) }

// PackOf is the key of the pack a payment buys, "" for other payments.
func PackOf(p *payment.Payment) string { return p.Metadata[metaPack] }

// orders are the account's latest payments for credits in one status.
func (s *Sales) orders(ctx context.Context, account string, status payment.Status) ([]*payment.Payment, error) {
	if account == "" {
		return nil, credits.ErrNoAccount
	}
	list, _, err := s.payments.Payments(payment.ForPlatform(ctx), payment.PaymentQuery{
		Search: reference(account), Status: status, Desc: true, Page: 1, PerPage: 20})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(p *payment.Payment) bool { return p.Metadata[metaAccount] != account }), nil
}

// Settle adds the credits of an account's paid orders that are still
// missing, such as those paid while the credits store was down. Call it on
// the page that shows the balance; it is safe to call again.
func (s *Sales) Settle(ctx context.Context, account string) error {
	list, err := s.orders(ctx, account, payment.StatusPaid)
	if err != nil {
		return err
	}
	for _, p := range list {
		err = errors.Join(err, s.settle(ctx, p))
	}
	return err
}

func (s *Sales) settle(ctx context.Context, p *payment.Payment) error {
	account := p.Metadata[metaAccount]
	// a tenant's own gateway never pays for the platform's credits
	if account == "" || p.TenantID != "" {
		return nil
	}
	if s.production() && p.Mode != payment.ModeLive {
		return ErrTestMode
	}
	n, err := strconv.ParseInt(p.Metadata[metaCredits], 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("packs: credits on payment %s: %q", p.ID, p.Metadata[metaCredits])
	}
	added, err := s.meter.Add(ctx, credits.Entry{ID: "payment:" + p.ID, Account: account, Kind: credits.Bought,
		Amount: credits.Credits(n), Note: payment.Pick(p.Description, p.Reference)})
	if added {
		s.log.Info("ai credits: bought", "account", account, "payment", p.ID, "credits", n)
	}
	return err
}

func (s *Sales) production() bool { return strings.EqualFold(s.payments.Environment(), "production") }

func reference(account string) string { return "credits:" + account + ":" }

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
