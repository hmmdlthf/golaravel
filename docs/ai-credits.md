# AI Credits (pkg/ai/credits)

Sell AI use to your customers. The package records what every AI call really cost, adds your profit, and takes the
result from the account's credits: first the free ones of the month, then the ones it bought.

## Key Capabilities

- **Real costs**: tokens and US dollars per call, with cached tokens at their own price.
- **Your profit**: a percentage on top of the cost, or a share of the selling price, changed while the app runs.
- **A free monthly allowance** per account, for example by plan.
- **Bought, given and adjusted credits**, added once per ID, so a payment reported twice counts once.
- **Two ways in**: an `ai.Budget` for code that takes one (support chat, requests, guide), or an `ai.Provider` that
  checks and charges by itself.
- **Limits for those who don't pay**, such as your staff or partners: a number of tokens a day.
- **Packs sold through any payment gateway** of [pkg/payment](./payment-gateways.md), with `pkg/ai/credits/packs`.

## Setting it up

```go
store, err := credits.NewSQLStore(db, database.Postgres, "app_") // app_credit_accounts, ...
err = store.Migrate(ctx)

m, err := credits.New(credits.Config{
    Store:  store,
    Prices: credits.Claude(),
    Profit: credits.Profit{Percent: 40},
    Free: func(ctx context.Context, account string) (credits.Amount, error) {
        return credits.Credits(500), nil // or credits.Unlimited
    },
    // the app's own staff: recorded, never charged or refused
    Pays: func(ctx context.Context, account string) (bool, error) { return account != "app", nil },
})
```

`credits.Claude()` holds Anthropic's list prices as published in December 2026. Prices change: check them, and pass
your own `credits.Prices` for other models. A model without a price is refused when you create a budget or provider
for it, never charged as free.

## Charging AI calls

```go
// code that takes an ai.Budget: the budget key is the account
budget, err := m.Budget("chat", model)
chat.SetBudget(budget)

// your own calls
sorter, err := m.Provider(claude, "sort-products", model)
res, err := sorter.Complete(credits.For(ctx, tenantID), req)
if errors.Is(err, ai.ErrOverBudget) {
    // no credits left
}
```

Calls are charged after they end, at their real token count. The call that uses up the credits still finishes, and the
account goes slightly below zero; the next credits it gets cover that. `Left()` never shows a number below zero.

`m.ProviderFor(claude, "sort-products", model, tenantID)` is a provider for one account, without `credits.For`.

Use `ai.Budgets(a, b)` to keep a daily token limit next to the credits.

### Accounts that don't pay, and work you pay for

Accounts for which `Pays` is false are never charged. Give them a limit of their own with `Unpaid`:

```go
daily, err := ai.NewSQLBudget(db, database.Postgres, ai.FixedLimit(200_000), "app_")
m, err := credits.New(credits.Config{ /* ... */ Pays: pays, Unpaid: daily})
```

Some work is for a customer but at your expense, such as writing up the bugs they report. `PaidBy` records it on your
own account, takes no credits, and holds each customer to the `Unpaid` limit apart from their other use:

```go
writeUps, err := m.PaidBy("platform", "requests", model) // an ai.Budget, whose key is the customer
```

### Work that nobody gets for free

A picture costs as much as a hundred chat answers. `BoughtBudget` takes only credits an account bought or was given, never
the month's free ones, and asks for enough for one typical call beforehand:

```go
pictures, err := m.BoughtBudget("pictures", model, gemini.Typical(model, 2048, 2048)) // ai.ErrOverBudget without enough
```

## What a credit is worth

A credit buys a fixed amount of AI at the *selling* price: a tenth of a US cent by default, so 1,000 credits are one
dollar. Changing the profit changes how fast credits are used, never how many an account owns. Do not change
`CreditValue` once credits were sold.

| Profit | Cost of a call | Sold at | Credits used |
| --- | --- | --- | --- |
| 0% | $0.010 | $0.010 | 10 |
| 40% `Markup` (added to the cost) | $0.010 | $0.014 | 14 |
| 40% `Margin` (of the selling price) | $0.010 | $0.0167 | 16.67 |

## Settings and packs

```go
err = m.UpdateSettings(ctx, func(s *credits.Settings) error {
    s.Profit.Percent = 50 // calls that end from now on
    s.Packs = append(s.Packs, credits.Pack{Key: "small", Name: "1,000 credits", Credits: 1000,
        Prices: map[string]int64{"LKR": 35000}}) // minor units
    return nil
})
sells, costs := m.PackValue(1000, credits.Profit{Percent: 50}) // compare a pack's price with these
```

### Selling packs through a payment gateway

`pkg/ai/credits/packs` takes the payment with any gateway of your `payment.Manager` (Stripe, PayHere, Whop, ...) and adds
the credits when it is confirmed, once, however often the gateway reports it:

```go
sales, err := packs.New(m, payments, packs.Config{}) // once, at start

offers, err := sales.Offers(ctx, "LKR")
ways, err := sales.Gateways(ctx, "LKR") // the customer's choice of gateway
p, err := sales.Buy(ctx, packs.Order{Account: tenantID, Pack: "small", Currency: "LKR", Gateway: ways[0].ID,
    Customer: payment.Customer{Email: user.Email}, SuccessURL: back, CancelURL: back})
http.Redirect(w, r, sales.PayURL(p), http.StatusSeeOther)
```

`sales.Open(ctx, tenantID)` lists the unpaid orders of the last hour, to finish one instead of starting again.

Call `sales.Settle(ctx, tenantID)` on the page that shows the balance: it adds the credits of a payment that came in while
the credits store was down. In production (`payment.Options.Environment`) a gateway in test mode sells nothing. When
payments are kept per tenant, the platform's own gateways are used. Credits stay when a payment is refunded: take them back
with an `Adjusted` entry.

gofilament's `pkg/aicredits` has the buying screen.

### Selling packs on an invoice

An app that bills with invoices adds the credits when the invoice is paid. gofilament-saas does this with
`Billing.SellCredits`; by hand it is:

```go
added, err := m.Add(ctx, credits.Entry{ID: "invoice:" + inv.ID, Account: tenantID,
    Kind: credits.Bought, Amount: credits.Credits(1000), Note: "1,000 credits"})
```

`Given` is for gifts and `Adjusted` for corrections, which may be below zero.

## Showing use

```go
b, err := m.Balance(ctx, account)            // b.Left().Float(), b.FreeLeft(), b.Bought, b.Renews, b.Empty()
list, total, err := m.Uses(ctx, credits.Query{Account: account, Limit: 20})
byAccount, err := m.Totals(ctx, credits.ByAccount, credits.Query{From: from, To: to})
```

A `Total` has the tokens, the real cost (`Cost.Dollars()`) and the credits taken (`Charged`). Show customers the
credits, and the cost only to the people who run the app. `m.Income(t.Charged - t.FromFree)` is what the use of bought
credits is worth at the selling price.

Months start in `Config.Location` (UTC when nil).
