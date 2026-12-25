# Wallets: money a platform collects for others

`pkg/wallet` lets many shops be paid through one gateway account, the platform's. Each shop has a wallet that says what
is theirs, and the platform sends the money on.

If each shop should have a gateway account of its own instead, see [merchants.md](merchants.md). Both can run side by
side.

> **Before real money.** Holding other businesses' money is regulated in most countries, and gateways often forbid it in
> their standard terms (PayHere lists multi-vendor platforms as unsupported). Get the gateway's written agreement and
> legal advice first. Until `ApproveLive` records who confirmed it and on what ground, no live payment goes into a wallet.

## Set up

```go
ls, _ := ledger.NewSQLStore(db, dialect, "platform_wallet_") // tables of its own
st, _ := wallet.NewSQLStore(db, dialect, "platform_")        // platform_wallet_settings
_ = ls.Migrate(ctx); _ = st.Migrate(ctx)

w, err := wallet.New(wallet.Options{
	Payments: payments, // the app's payment.Manager
	Ledger:   ledger.New(ledger.Options{Store: ls}),
	Store:    st,
	Location: colombo, // decides which day it is
})
```

The gateways are the platform's own (`payment.ForPlatform`): one that takes payments, and one that pays out. Where no
gateway pays out, `payment.ManualPayoutDriver` lists the transfers for staff, who make them and mark them paid.

Call `w.Run(ctx)` a few times a day. It records payments and payouts whose events were missed and starts the payouts
that are due. Running it twice sends nothing twice.

## A sale

```go
p, err := w.Checkout(ctx, shopID, payment.CheckoutRequest{Reference: "ORD-1", Amount: 250000, Currency: "LKR", SuccessURL: back})
http.Redirect(rw, r, payments.PayURL(p), http.StatusSeeOther)
```

The payment is the platform's and names the shop in its metadata (`wallet.OwnerOf(p)`). When it is paid the wallet
follows by itself. `Gateway` says beforehand whether a shop can be paid this way.

| Balance | Meaning |
| --- | --- |
| `Held` | sold in the last `HoldDays` days; the gateway may not have settled yet |
| `Available` | can be sent now |
| `OnTheWay` | being sent |
| `Total` | `Available + Held`; below zero when refunds took more than there was |

`Movements` lists the sales, refunds, payouts and corrections behind it.

## Paying the shops

`SetPayoutAccount` keeps the shop's bank details (numbers encrypted). `Withdraw` sends what is available, or a part of
it. The money leaves the wallet first, with the wallet locked, so two requests can't send it twice. It returns when the
payout fails, is canceled, or bounces.

The schedule is `Manual`, `Daily`, `Weekly` on a weekday, or `Monthly` on the first. The platform sets the default with
a minimum, and a shop can choose its own (`OwnerSettings`).

## Refunds, fees and corrections

- `Refund` pays the customer back out of the wallet and refuses more than is in it. A refund staff make on the payment
  itself always goes through, and the shop then owes the difference.
- `FeePercent` and `FeeFixed` are what the platform keeps. At zero the shop gets the whole amount, and the platform
  bears what the gateway charges it. A fee isn't returned with a refund.
- `Adjust` adds or takes money by hand, with who and why.

## Rules

- Off for everyone until switched on, for all shops or for chosen ones.
- Test money and real money have separate accounts. A test gateway only serves shops switched on by name, so a
  forgotten test gateway can't mark every shop's orders paid.
- Balances come from the ledger. Accounts are named by `AccountCode`, which other books can mirror.
