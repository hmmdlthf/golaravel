package payment

import (
	"context"
	"errors"
	"net/http"
)

// ManualPayoutDriver pays out by hand: staff transfer the money (bank,
// cash, cheque) and mark each payout paid with its reference. It's the
// fallback where no gateway pays out (Sri Lankan bank transfers, say). It
// takes no payments and never shows at checkout.
//
// A payout account holds the recipient's bank details; the account number
// and IBAN are encrypted at rest and masked when shown. Sent payouts wait
// in processing until someone marks them paid (MarkPayoutPaid), failed or,
// later, returned.
func ManualPayoutDriver() *Driver {
	return &Driver{
		Name:        "manual_payout",
		Label:       "Manual transfer",
		Description: "Pay out by bank transfer, cash or cheque, then mark each payout paid.",
		Features:    Features{Payouts: true, ManualPayouts: true, PayoutsOnly: true, NoWebhooks: true},
		Fields: []Field{
			{Name: "instructions", Label: "Instructions for staff", Type: FieldTextarea,
				Help: "Shown on each payout, e.g. which account to pay from."},
		},
		PayoutFields: []Field{
			{Name: "account_holder", Label: "Account holder", Type: FieldText, Required: true},
			{Name: "bank_name", Label: "Bank", Type: FieldText},
			{Name: "branch", Label: "Branch or sort code", Type: FieldText},
			{Name: "account_number", Label: "Account number", Type: FieldSecret},
			{Name: "iban", Label: "IBAN", Type: FieldSecret},
			{Name: "swift", Label: "SWIFT / BIC", Type: FieldText},
			{Name: "notes", Label: "Notes", Type: FieldTextarea, Help: "Cash or cheque details, if not a bank transfer."},
		},
		Sandbox: &Sandbox{Notes: []string{
			"No account needed: in test mode payouts are recorded the same way, and no money moves until someone transfers it.",
		}},
		New: func(cfg Config) (Gateway, error) { return manualPayouts{instructions: cfg.Get("instructions")}, nil },
	}
}

type manualPayouts struct{ instructions string }

func (manualPayouts) Checkout(context.Context, *GatewayCheckout) (*Session, error) {
	return nil, ErrNotSupported
}

func (manualPayouts) ParseWebhook(context.Context, *http.Request, []byte) (*Update, error) {
	return nil, ErrInvalidSignature
}

func (manualPayouts) CreatePayoutAccount(_ context.Context, a *PayoutAccount) (*PayoutAccountUpdate, error) {
	if a.Details["account_number"] == "" && a.Details["iban"] == "" && a.Details["notes"] == "" {
		return nil, errors.New("payment: give an account number, an IBAN, or notes on how to pay")
	}
	return &PayoutAccountUpdate{Status: AccountActive}, nil
}

func (g manualPayouts) SendPayout(_ context.Context, p *Payout, _ *PayoutAccount) (*PayoutUpdate, error) {
	u := &PayoutUpdate{PayoutID: p.ID, Status: PayoutProcessing}
	if g.instructions != "" {
		u.Data = map[string]string{"instructions": g.instructions}
	}
	return u, nil
}

func (manualPayouts) TestConnection(context.Context) error { return nil }
