package books

import (
	"sort"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
)

// Account is one account of a chart of accounts.
type Account struct {
	Code string             `json:"code"`
	Name string             `json:"name"`
	Type ledger.AccountType `json:"type"`
	// Money is kept in this account: a bank account, cash, a payment
	// gateway's balance.
	Money bool `json:"money,omitempty"`
	// Direct is, for an expense, a cost of what is sold (the AI provider,
	// partner commissions), taken off before the gross profit.
	Direct bool `json:"direct,omitempty"`
	// Auto accounts are filled by the app. Forms for money in and out leave
	// them out; a manual journal entry can still use them.
	Auto bool `json:"auto,omitempty"`
	// Help says what belongs here.
	Help string `json:"help,omitempty"`
	// Custom accounts were added by the owner of the books; Hidden ones are
	// no longer offered in forms. Both come from Settings.
	Custom bool `json:"custom,omitempty"`
	Hidden bool `json:"hidden,omitempty"`
}

// The accounts the package itself posts to. A chart needs them all; the
// names can change.
const (
	Bank       = "1000"
	Cash       = "1010"
	Gateways   = "1100"
	Receivable = "1200"
	TaxPaid    = "1300"
	Prepaid    = "1500"
	Payable    = "2000"
	TaxDue     = "2200"
	OwnerIn    = "3000"
	OwnerOut   = "3100"
	Opening    = "3900"
	Sales      = "4000"
	Refunds    = "4800"
	OtherSales = "4900"
	BankFees   = "6300"
	BadDebts   = "6900"
	Exchange   = "7000"
)

// DefaultChart is a chart of accounts for a small business that sells
// services. Pass more (or other) accounts with WithAccounts.
func DefaultChart() []Account {
	return []Account{
		{Code: Bank, Name: "Bank", Type: ledger.Asset, Money: true},
		{Code: Cash, Name: "Cash", Type: ledger.Asset, Money: true},
		{Code: Gateways, Name: "Card payments on the way", Type: ledger.Asset, Money: true,
			Help: "Paid online and not yet in your bank. Move it to the bank when it arrives."},
		{Code: Receivable, Name: "Customers owe you", Type: ledger.Asset, Auto: true},
		{Code: TaxPaid, Name: "Tax to claim back", Type: ledger.Asset},
		{Code: Prepaid, Name: "Paid in advance", Type: ledger.Asset},
		{Code: Payable, Name: "Bills to pay", Type: ledger.Liability},
		{Code: TaxDue, Name: "Tax collected", Type: ledger.Liability, Help: "Tax on your invoices that you owe the tax office."},
		{Code: OwnerIn, Name: "Owner's money in", Type: ledger.Equity},
		{Code: OwnerOut, Name: "Owner's withdrawals", Type: ledger.Equity},
		{Code: Opening, Name: "Opening balances", Type: ledger.Equity, Help: "What you had before these books started."},
		{Code: Sales, Name: "Sales", Type: ledger.Revenue},
		{Code: Refunds, Name: "Refunds", Type: ledger.Revenue, Auto: true, Help: "Money given back without a credit note."},
		{Code: OtherSales, Name: "Other income", Type: ledger.Revenue},
		{Code: "6000", Name: "Hosting and software", Type: ledger.Expense},
		{Code: "6100", Name: "Marketing", Type: ledger.Expense},
		{Code: "6200", Name: "Salaries and contractors", Type: ledger.Expense},
		{Code: BankFees, Name: "Bank and payment fees", Type: ledger.Expense},
		{Code: "6400", Name: "Office and phone", Type: ledger.Expense},
		{Code: "6500", Name: "Travel", Type: ledger.Expense},
		{Code: "6600", Name: "Legal and accounting", Type: ledger.Expense},
		{Code: "6700", Name: "Taxes and licences", Type: ledger.Expense},
		{Code: "6800", Name: "Other costs", Type: ledger.Expense},
		{Code: BadDebts, Name: "Bills never paid", Type: ledger.Expense, Auto: true},
		{Code: Exchange, Name: "Currency exchange", Type: ledger.Expense, Auto: true,
			Help: "What moving money between currencies cost you. Below zero is a gain."},
	}
}

// WithAccounts returns chart with accounts added; one with a code the chart
// has replaces it.
func WithAccounts(chart []Account, add ...Account) []Account {
	by := map[string]Account{}
	for _, a := range append(append([]Account(nil), chart...), add...) {
		by[a.Code] = a
	}
	out := make([]Account, 0, len(by))
	for _, a := range by {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
