# Payment Gateways (pkg/payment)

`pkg/payment` is one payment API for any gateway, covering one-off payments, saved cards and subscriptions. The core runs the parts every gateway shares:

- creating a payment
- sending the customer to the gateway
- verifying the result
- refunds and captures
- the status history

Each gateway is a **driver plugin** that only translates to and from its provider's API.

Built-in drivers:

| Driver | Region | Checkout | Webhook verification | Refunds | Capture | Saved cards + charging | Subscriptions |
|---|---|---|---|---|---|---|---|
| `stripe` | Global | Stripe Checkout (redirect), or [on your page](#the-form-on-your-own-page) | `Stripe-Signature` HMAC-SHA256, 5 min tolerance | Full and partial | Manual-capture mode | ✅ SetupIntent, off-session charges | ✅ Stripe Billing |
| `paypal` | Global | PayPal Checkout (Orders v2), captured on return | PayPal's verify-webhook-signature API | Full and partial | Automatic | — | ✅ PayPal Billing |
| `payhere` | Sri Lanka | Hosted form (auto-posted) | `md5sig` | Full and partial, needs a business app | — | ✅ Preapproval + Charging API | ✅ Recurring + Subscription Manager |
| `onepay` | Sri Lanka | Payment link (redirect) | Confirmed against the status API | — | — | — | — |
| `tabby` | UAE, KSA, Kuwait | Hosted checkout (redirect) | Shared header, then the payment is read back | Full and partial | Yes | — | — |
| `tamara` | GCC | Hosted checkout (redirect) | `tamaraToken` HS256 JWT, then the order is read back | Full and partial | Yes, and the order is authorised automatically | — | — |
| `whop` | Global | Whop's checkout page (redirect), or [on your page](#the-form-on-your-own-page) | Standard Webhooks HMAC-SHA256, 5 min tolerance | Full and partial | Saved-card charges, in full | ✅ Setup checkout, off-session charges | ✅ Memberships, with trials, pausing and price changes |
| `test` | — | Local "Pay / Decline / Insufficient funds / Cancel" page, plus [scenarios](#the-test-gateway) | HMAC | Yes | Optional | ✅ Charges ending in .13 decline, .51 fail with insufficient funds | ✅ |

> **OnePay:** OnePay doesn't publish its API reference. The driver follows the v3 integration that OnePay gives merchants, and both endpoint paths are settings. Check them against a sandbox account before going live. Callbacks are never trusted on their own: the driver reads the transaction back from OnePay's status endpoint and refuses the callback if it can't.

> **Whop:** The API key and the webhook secret come from Dashboard → Developer. Add a webhook for the gateway's URL with the `payment.*`, `refund.*`, `setup_intent.*`, `membership.*`, `dispute.*`, `dispute_alert.created` and `resolution_center_case.*` events. The sandbox is a separate account at [sandbox.whop.com](https://sandbox.whop.com/dashboard/developer), and test mode uses it. Whop only sends customers back to `https://` addresses, so `BaseURL` must be one, also while you develop. Whop has no cancel link: a customer who leaves the page keeps a pending payment. Each checkout can be paid once. The customer pays the amount you ask for: golaravel has Whop count any tax as part of it. Only where Whop itself is the seller towards the customer do the account's tax settings decide. Whop refuses the checkout for a currency it can't process, such as KWD.

> Paying money **out** (sellers, partners, agents) uses the same gateways: see [Payouts](./payouts.md). For a payment that goes to a seller while you keep a fee, see [Marketplaces](./payouts.md#5-marketplaces-a-payment-for-a-seller).

---

## Setup

```go
import (
    "database/sql"

    "github.com/hmmdlthf/golaravel/pkg/database"
    "github.com/hmmdlthf/golaravel/pkg/middleware"
    "github.com/hmmdlthf/golaravel/pkg/payment"
    "github.com/hmmdlthf/golaravel/pkg/payment/gateways"
    "github.com/hmmdlthf/golaravel/pkg/session"
)

store, _ := payment.NewSQLStore(db, database.SQLite) // or payment.NewMemoryStore()
_ = store.Migrate(ctx)

mgr := payment.NewManager(payment.Options{
    BaseURL:   "https://shop.example.com",               // public URL: gateways call back here
    Store:     store,
    Encrypter: session.NewEncrypter(os.Getenv("APP_KEY")), // secret settings are encrypted at rest
})

app.Use(middleware.CSRF("/payments/webhooks/*")) // gateways post webhooks without a CSRF token
app.RegisterProvider(gateways.Provider(mgr))     // installs the drivers and mounts the routes
```

The provider mounts these routes:

| Route | Purpose |
|---|---|
| `GET /payments/{payment}/pay` | Sends the customer to the gateway (redirect or auto-posted form) |
| `GET\|POST /payments/{payment}/return` | The customer comes back. The result is confirmed with the gateway before it counts. |
| `POST /payments/webhooks/{gateway}` | Gateway notifications. Register this URL in the gateway's dashboard. |
| `GET /payments/test-gateway` | The `test` driver's checkout page |

## Configuring gateways

A configured gateway is a driver plus its settings. You can configure the same driver more than once, for example `stripe-us` and `stripe-eu`. Admin panels such as gofilament render the settings form from the driver's `Fields`.

```go
err := mgr.SaveGateway(ctx, &payment.GatewayConfig{
    ID:      "tabby",           // used in the webhook URL: /payments/webhooks/tabby
    Driver:  "tabby",
    Name:    "Pay in 4 with Tabby",
    Enabled: true,
    Mode:    payment.ModeTest,  // or payment.ModeLive
    AutoCapture: true,          // capture as soon as the payment is authorized
    Settings: map[string]string{
        "secret_key": "sk_test_…", "merchant_code": "sa", "region": "sa", "webhook_secret": "…",
    },
})
```

- Settings are checked against the driver's schema: required fields, select options and the mode/key match (see [Test and live keys](#test-and-live-keys)).
- Secret fields are encrypted, and they're shown back as `payment.MaskedValue`. Saving the mask, or a blank secret field, keeps the stored value.
- `mgr.TestGateway(ctx, id)` checks the credentials when the driver supports it.
- `mgr.Options(ctx, "SAR")` lists the enabled gateways that accept a currency, for your checkout page's payment method picker.

## Test and live keys

Every gateway keeps **two key sets**, one for the provider's sandbox and one for live, in `ModeSettings`. `Mode` says which set it runs with, and `Settings` is that set. Switching `Mode` keeps both sets, so going back to the sandbox to debug is one save.

```go
// fill in the live keys while still testing in the sandbox
mgr.SaveGateway(ctx, &payment.GatewayConfig{ID: "stripe", Driver: "stripe", Enabled: true, Mode: payment.ModeTest,
    ModeSettings: map[payment.Mode]map[string]string{
        payment.ModeLive: {"secret_key": "sk_live_…", "webhook_secret": "whsec_…"},
    }})

// later: switch (both sets are kept; this only passes once the go-live checklist does)
mgr.SaveGateway(ctx, &payment.GatewayConfig{ID: "stripe", Driver: "stripe", Enabled: true, Mode: payment.ModeLive})
```

- Sets left out of a save are kept as stored. `Settings`, when given, is the set for `Mode`.
- The set for the mode the gateway runs in must be complete. The other set may be partly filled in.
- `Driver.CheckKeys` refuses a key saved in the wrong set. Stripe and Tabby check key prefixes (`sk_test_` / `sk_live_`) with `payment.PrefixKeys`.
- Gateways saved before key sets existed keep working: their settings become the set of their mode.

### Environment guard

`Options.Environment` (default `$APP_ENV`) says where the app runs. Outside `production`, live mode is refused, both when saving a gateway and when using one, unless `Options.AllowLive` or `PAYMENT_ALLOW_LIVE=true`. So a production database copied to staging can't charge real cards. With no environment set there is no guard.

`mgr.Warnings(ctx)` lists what an admin should know: an enabled gateway left in test mode in production (no real money is taken), or a live gateway where live mode isn't allowed. `mgr.InTestMode(ctx)` says whether any enabled gateway is in test mode, for a "Test mode" badge, and each checkout `Option` has `Test`.

## Taking a payment

```go
p, err := mgr.Checkout(ctx, "stripe", payment.CheckoutRequest{
    Reference:  order.Number,       // your order or invoice number
    Amount:     order.TotalCents,   // minor units: cents, fils, …
    Currency:   "USD",
    Customer:   payment.Customer{FirstName: "Sam", LastName: "Lee", Email: "sam@example.com", Phone: "+15550001"},
    Items:      []payment.Item{{SKU: "MUG", Name: "Mug", Quantity: 2, UnitAmount: 1250}},
    SuccessURL: "https://shop.example.com/orders/" + order.Number,
    CancelURL:  "https://shop.example.com/cart",
})
if err != nil { /* p may still exist, with status failed and the reason */ }
return c.Redirect(http.StatusSeeOther, mgr.PayURL(p))
```

The customer comes back to `SuccessURL?payment=<id>` or `CancelURL?payment=<id>`. On the success page, read the payment and show "paid" or "processing". Don't treat the visit itself as proof of payment, because some gateways confirm a few seconds later by webhook.

### The form on your own page

By default the customer pays on the gateway's page. With `OnPage: true`, Stripe and Whop show their form on a page of yours instead (`Features.OnPage`). Card details still go straight to the gateway, never to your server. It works for `Checkout`, `SavePaymentMethod` and `Subscribe`.

```go
p, err := mgr.Checkout(ctx, "whop", payment.CheckoutRequest{ /* as above */ OnPage: true})

form, err := mgr.OnPageHTML(ctx, p.ID, nonce) // a <div> and two <script>s
```

Put `form` in your template where the form belongs, unescaped. `nonce` is the one in your page's `Content-Security-Policy`, or `""` without one. Everything after that is the same: the customer goes to `SuccessURL`, and the webhook confirms the payment.

- **Without a page of your own**, send the customer to `mgr.PayURL(p)` as usual. It shows a plain page with the form and a Cancel link.
- **Content-Security-Policy**: the gateway's script loads other scripts and frames. `script-src 'nonce-…' 'strict-dynamic'` is enough for the scripts. If you also limit frames or connections, allow the hosts that the gateway's documentation lists.
- **In a JavaScript app**, use `p.Action.Fields` with the gateway's own library: `client_secret` and `publishable_key` for Stripe, and `checkout_configuration`, `environment`, `email` and `promo_code` for Whop.
- **HTTPS**: both need the page on `https://`. Only test keys work on `http://localhost`.
- **Stripe** needs the publishable key in the gateway's settings.

### Lifecycle

```
pending ──► authorized ──► paid ──► partially_refunded ──► refunded
   │             │
   └► failed / canceled / expired   (a late success can still move these to paid)
```

The state machine ignores stale or out-of-order notifications, so a late `pending` never undoes `paid`. Repeated webhook deliveries are recognised by event id and applied once.

### Fulfilling orders

```go
mgr.OnStatusChange(func(ctx context.Context, e payment.StatusEvent) {
    if e.Payment.Status == payment.StatusPaid {
        orders.MarkPaid(ctx, e.Payment.Reference)
    }
})
// or the dispatcher: mgr.Events().Listen("payment.paid", func(v any) error { … })
```

### Refunds, captures and voids

```go
mgr.Refund(ctx, paymentID, 2500, "damaged item") // 0 refunds whatever is left
mgr.Capture(ctx, paymentID, 0)                   // authorized → paid
mgr.Cancel(ctx, paymentID)                       // void an authorization, or abandon a pending payment
mgr.Sync(ctx, paymentID)                         // ask the gateway for the current status
```

## Invoices by email

```go
p, err := mgr.SendInvoice(ctx, "stripe", payment.InvoiceRequest{
    CheckoutRequest: payment.CheckoutRequest{Reference: "INV-1042", Amount: 250000, Currency: "USD",
        Customer: payment.Customer{FirstName: "Sam", Email: "sam@example.com"},
        Items:    []payment.Item{{Name: "Website", Quantity: 1, UnitAmount: 250000}}},
    DueAt: time.Now().AddDate(0, 0, 14),
    Memo:  "Thank you for your business",
})
mgr.Cancel(ctx, p.ID) // void it, so it can't be paid anymore
```

The gateway emails the invoice, and the customer pays on its page, which `p.Action.URL` opens too. It needs `Features.Invoices` (Stripe, Whop, the test gateway).

- An invoice is an ordinary payment: `payment.paid` fires when it's paid, and refunds work as usual. `p.IsInvoice()` and `p.Overdue(time.Now())` tell invoices and late ones apart.
- A declined card or a closed page leaves it `pending`, because the customer can try again.
- When the lines, shipping and tax don't add up to `Amount`, or there is a discount, the invoice has one line with the total.
- **Stripe**: the key needs access to customers and invoices, and the webhook needs `invoice.paid`, `invoice.payment_failed` and `invoice.voided`. Stripe doesn't send emails in test mode.
- **Whop**: only accounts with a verified identity can send invoices, in the sandbox too. Whop works out the tax from the customer's address, so fill in `Customer.Address`; without one it can refuse the invoice.
- For invoices with your own numbers, tax and design, use `pkg/invoice`.

## Promo codes

```go
mgr.SavePromoCode(ctx, &payment.PromoCode{Code: "LAUNCH20", Percent: 20, MaxUses: 100, OncePerCustomer: true})
mgr.SavePromoCode(ctx, &payment.PromoCode{Code: "FIVEOFF", AmountOff: 500, Currency: "USD", MinAmount: 2000})

quote, err := mgr.CheckPromoCode(ctx, payment.PromoCheck{GatewayID: "stripe", Code: typed, Reference: "ORD-7", Amount: 4000, Currency: "USD", Email: email})
if errors.Is(err, payment.ErrPromoCode) { /* show err to the customer: "promo code: this code has expired" */ }

mgr.Checkout(ctx, "stripe", payment.CheckoutRequest{Reference: "ORD-7", Amount: 4000, PromoCode: typed, /* … */})
```

- Give `Checkout` the full price. The payment's `Amount` is what's left, and `Discount` and `PromoCodeID` say what was taken off. The discount counts on the whole `Amount`, shipping and tax included.
- One-off payments and subscriptions billed to a saved card take codes with every gateway. A subscription the gateway runs needs `Features.Discounts` (Stripe, Whop, the test gateway).
- `Periods` is how many periods of a subscription get the discount; 0 is all of them. `sub.AmountFor(period)` is the price of a period. For days off the start, use `TrialDays`.
- Limits: `MaxUses`, `OncePerCustomer`, `NewCustomersOnly`, `References` (only these orders or plans), `MinAmount`, `StartsAt` and `ExpiresAt`. Customers are told apart by email.
- A started checkout holds a use for an hour. A failed one gives it back, and a paid one counts, even when the customer pays later than that. `mgr.PromoUses` lists them.
- A code can't make something free. Codes aren't deleted; set `Disabled`. Test-mode uses don't count against live ones.
- **Stripe**: each subscription gets its own coupon, so the key needs access to coupons. A discount for more than one period needs a monthly or yearly subscription.
- **Whop**: each subscription gets its own promo code at Whop, such as `launch20-1a2b3c4d`, which its page fills in and shows. The key needs access to promo codes.

Codes and their uses are in the `payment_promo_codes` and `payment_promo_uses` tables, which `SQLStore.Migrate` adds.

## Disputes

A dispute (chargeback) is a customer asking their bank to take a payment back. Stripe and Whop report disputes by webhook, and you can answer them from your app (`Features.Disputes`). For the other gateways, use the provider's dashboard.

```go
mgr.Events().Listen(payment.EventDisputeCreated, func(v any) error {
    d := v.(payment.DisputeEvent).Dispute
    return notifyStaff(d.Reference, d.Money(), d.Reason, d.DueAt) // answer before DueAt
})

open, total, _ := mgr.Disputes(ctx, payment.DisputeQuery{Status: payment.DisputeNeedsResponse})

mgr.RespondDispute(ctx, d.ID, payment.DisputeEvidence{
    ProductDescription: "Two mugs",
    ShippingCarrier:    "DHL",
    TrackingNumber:     "123456",
    Files: []payment.DisputeFile{{Kind: payment.DisputeFileShipping, Name: "delivery.pdf", ContentType: "application/pdf", Data: pdf}},
})
mgr.AcceptDispute(ctx, d.ID) // give in: the customer keeps the money
```

- Evidence can be handed in once, so collect everything first. Accepting can't be undone.
- Statuses: `needs_response → under_review → won / lost`. A dispute can also be `prevented` (settled early, and the customer got the money) or `closed` (an inquiry that ended well). `Inquiry` means the bank only asks for now and hasn't taken money.
- The payment keeps its status. `mgr.Refund` returns `payment.ErrDisputed` while a dispute holds the money or after it is lost, so a customer isn't paid twice. During an inquiry you can still refund.
- **Events**: `dispute.created` once, `dispute.updated` and `dispute.<status>` for every change of status, and `dispute.alert` for an early warning, when a refund still avoids the dispute. Changes also show in the payment's history.
- `mgr.SyncDisputes(ctx, gatewayID, since)` picks up disputes whose notification was missed. Run it daily.
- **Stripe**: add `charge.dispute.*` and `radar.early_fraud_warning.created` to the webhook. Evidence takes one file of each kind, PDF, JPEG or PNG, 4.5 MB together.
- **Whop**: add `dispute.*` and `dispute_alert.created` to the webhook, and allow the API key to manage disputes and files. Shipping details and the IP address go into the notes, because Whop has no fields for them. Whop checks the evidence after you hand it in. If it is refused, the dispute goes back to `needs_response` with a `FailureReason`, and you can answer again. Whop doesn't let you accept an inquiry.

### Complaints at the gateway (Whop's Resolution Center)

Whop's customers can also ask Whop for their money back, without their bank. These cases are in the same list, with `AtGateway` set. You answer them in the same way, and there is one thing more:

```go
mgr.RespondDispute(ctx, d.ID, payment.DisputeEvidence{Notes: "It was delivered on Monday."}) // refuse the refund, and say why
mgr.AcceptDispute(ctx, d.ID)                       // Whop refunds the payment
mgr.AskCustomer(ctx, d.ID, "Which size did you order?") // the case waits for the customer
```

- The case comes back to `needs_response` when the customer writes again, so it can take several answers. Answer before `DueAt`.
- Whop takes a text and up to 3 files at a time. The other evidence fields are added to the text.
- `won` means that you keep the money, `lost` that Whop refunds it, and `closed` that the customer withdrew.
- Add `resolution_center_case.*` to the webhook, and allow the API key to manage the Resolution Center.

Disputes are in the `payment_disputes` table, which `SQLStore.Migrate` adds.

## Payment rules

A rule tells the gateway what to do with a payment before it takes the money. Whop has these in its API (`Features.Rules`). For the other gateways, use the provider's dashboard.

```go
rule, err := mgr.SavePaymentRule(ctx, "whop", payment.PaymentRule{
    Name:   "Check big payments",
    Action: payment.RuleReview,
    Conditions: []payment.RuleCondition{ // all of them must match
        {Field: "amount_in_usd", Operator: "gt", Value: 500},
        {Field: "card_country", Operator: "in", Value: []string{"US", "CA"}},
    },
})
fields, err := mgr.RuleFields(ctx, "whop") // what you can compare, and how
rules, err := mgr.PaymentRules(ctx, "whop")
err = mgr.DeletePaymentRule(ctx, "whop", rule.ID)
```

- **Actions**: `RuleBlock` declines the payment, `Rule3DS` asks for 3-D Secure, `RuleAllow` skips your other rules, and `RuleReview` holds the money. A held payment is `authorized`, for you to `Capture` or `Cancel`. If you do nothing, Whop takes the money after 48 hours. A gateway with `AutoCapture` on takes it straight away, so turn that off to review payments.
- Whop sends no webhook for a payment that a rule blocked. It stays `pending`, so the customer can try another card, until `mgr.Sync` reads it as `failed`.
- Whop takes some minutes to start using a new rule, and to stop using one that you changed, turned off or deleted.
- To change a rule, pass it again with its `ID`. Set `Disabled` to turn it off. Keep the rule you get back, because Whop gives a changed rule a new ID.
- Rules count for every payment in the Whop account, not only for those from your app. They live at Whop, and golaravel stores nothing.
- The API key must be allowed to manage payment rules.

## Saved cards, charging and subscriptions

### Saving a card (preapproval) and charging it later

```go
pm, _ := mgr.SavePaymentMethod(ctx, "payhere", payment.PreapprovalRequest{
    CustomerRef: user.ID, Customer: payment.Customer{FirstName: "Nimal", Email: "nimal@example.com"},
    Currency: "LKR", SuccessURL: "https://shop.example.com/account/cards",
})
return c.Redirect(http.StatusSeeOther, mgr.PayURL(&payment.Payment{ID: pm.ID})) // the gateway's save-card page

// later, without the customer: a merchant-initiated charge
p, err := mgr.Charge(ctx, pm.ID, payment.ChargeRequest{Reference: "INV-1042", Amount: 250000})
// p.Status is paid or failed; a decline is a failed payment, not an error.
// It can also stay pending when the bank is slow: a webhook or mgr.Sync settles it.
```

- The gateway's token for the card is encrypted at rest. `PaymentMethod` and `PaymentMethods` never return it.
- `mgr.PaymentMethods(ctx, payment.MethodQuery{CustomerRef: user.ID})` lists a customer's cards.
- `ChargeRequest{CaptureLater: true}` only holds the amount: the payment arrives `authorized`, and `mgr.Capture` takes the money or `mgr.Cancel` releases it. Auto-capture leaves these alone. Drivers with `Features.HoldCharges` can do it (Stripe, Whop, the test gateway).
- `mgr.RevokePaymentMethod(ctx, id)` removes a card, at the gateway too where the driver supports it.

### Subscriptions

There are two ways to run a subscription:

| | Who charges each period | Works with |
|---|---|---|
| **Gateway-billed** (`BillingGateway`) | The gateway (PayHere Recurring, Stripe Billing, PayPal Billing), which reports each renewal by webhook | Drivers with `Subscriptions` |
| **Manager-billed** (`BillingManager`) | The manager charges a saved card on schedule, with retries | Any driver with `Charging` |

```go
// gateway-billed: the customer signs up on the gateway's page
sub, _ := mgr.Subscribe(ctx, "stripe", payment.SubscriptionRequest{
    Reference: "PLAN-PRO-" + user.ID, Amount: 1500, Currency: "USD",
    Interval: payment.Month, Cycles: 12, // 0 = until canceled
    Customer: payment.Customer{Email: user.Email},
    SuccessURL: "https://app.example.com/welcome", CancelURL: "https://app.example.com/plans",
})
return c.Redirect(http.StatusSeeOther, mgr.PayURL(&payment.Payment{ID: sub.ID}))

// manager-billed: a saved card is charged now, then every period
sub, _ := mgr.Subscribe(ctx, "", payment.SubscriptionRequest{
    Reference: "PLAN-PRO-" + user.ID, Amount: 150000, Interval: payment.Month, PaymentMethodID: pm.ID,
})

// run renewals from the scheduler (safe to run often and from several instances)
schedule.Call(func(ctx context.Context) error {
    _, err := mgr.RunDueSubscriptions(ctx)
    return err
}).EveryFifteenMinutes()
```

Subscription statuses: `pending → active ⇄ past_due → canceled / completed / failed`. An active or past due subscription can also be `paused` and resumed.

- **Renewals**: every paid period is recorded as an ordinary payment with `SubscriptionID` set, so refunds and history work on it. `mgr.SubscriptionPayments(ctx, id, page, perPage)` lists them.
- **Retries for manager-billed subscriptions**: a declined renewal makes the subscription `past_due`. It's retried after 1, 3 and 5 days (`payment.DefaultRetryPolicy`), and then it's `failed`.
- **Retries for gateway-billed subscriptions**: the gateway runs its own retries.
- **Finishing**: when the last of `Cycles` is paid, the subscription is `completed` and the manager cancels it at the gateway. This covers gateways that bill until canceled, such as Stripe.
- **Free trials**: `SubscriptionRequest.TrialDays` starts with free days, and the first charge comes after them. The subscription is `active` during the trial; `sub.Trialing()` and `sub.TrialEndsAt` tell them apart.
- **Pausing**: `mgr.PauseSubscription` stops the billing and `mgr.ResumeSubscription` starts it again. On a manager-billed subscription, time spent paused is not charged later: a period that was already paid for keeps its end date, and otherwise the next period starts (and is charged) when it is resumed.
- **Changing the plan**: `mgr.ChangeSubscription(ctx, id, payment.SubscriptionChange{Reference: "PRO", Amount: 2500})` sets a new price or period from the next renewal on. Nothing is charged or paid back for the period that is running.
- Trials, pausing and changes work on every manager-billed subscription. On a gateway-billed one the driver has to support them (`Features.Trials`, `PauseSubscriptions`, `ChangeSubscriptions`), and otherwise the call returns `payment.ErrNotSupported`.
- `mgr.CancelSubscription`, `mgr.RetrySubscription` (a failed renewal, now) and `mgr.SyncSubscription` (read it from the gateway).
- **Events**: `subscription.renewed` for every paid period, `subscription.changed` for a new price or period, `subscription.updated` and `subscription.<status>` for every change of status, and `payment_method.updated` and `payment_method.<status>` for saved cards.

Gateway notes:

- **PayHere**: preapproval posts to `/pay/preapprove`, with the checkout hash computed on a zero amount. Recurring checkout sends `recurrence` and `duration`, and PayHere bills only weekly, monthly or yearly. Charging and the Subscription Manager need the business app ID and secret. Check the preapproval hash against a sandbox merchant before going live.
- **Stripe**: saved cards use a Checkout Session in setup mode, which creates a Stripe customer. Charges are off-session PaymentIntents, and a card that needs authentication fails the charge. Subscribe to `invoice.paid`, `invoice.payment_failed` and `customer.subscription.*` as well as the checkout events.
- **PayPal**: each subscription creates its own product and plan for the price. Saving cards in PayPal's vault isn't supported yet.
- **Whop**: a saved card belongs to a Whop member, and charges to it are made off-session. A held charge is captured in full only. Subscriptions are Whop memberships under one product, "Subscriptions" unless you set another. Whop counts periods in days, from a week to a year: a month is 30 days and a year 365. A paused member keeps what is already paid for. The price of a running subscription can change, but not its period. Failed renewals are retried with `mgr.RetrySubscription`.

## Going live

`mgr.ReadyForLive(ctx, id)` runs the go-live checklist. `SaveGateway` refuses to switch a gateway to live until every required item passes. The error wraps `payment.ErrNotReadyForLive` and lists what's missing.

| Item | Done when |
|---|---|
| `live_keys` | the live set is complete and passes `CheckKeys` |
| `live_connection` | *Test connection* with the live keys succeeds (not required for drivers that can't test) |
| `webhook` | a signed webhook was received and verified |
| `sandbox_payment` | a test-mode payment through this gateway went through |
| `sandbox_refund` | a test-mode payment was refunded (drivers with refunds) |
| `sandbox_recurring` | a sandbox subscription or saved-card charge went through (optional) |
| `https` | the gateway's base URL is `https://` |

Someone allowed to can skip an item: `mgr.OverrideCheck(ctx, id, payment.CheckHTTPS, "ops@example.com", "TLS ends at the load balancer")`. Who and why are kept on the gateway, and `payment.EventCheckOverridden` fires for your audit log. Live keys can't be skipped. `Options.SkipGoLiveChecklist` turns the check off, for tests and imports.

## Testing

### Each provider's sandbox

`Driver.Sandbox` describes each provider's test environment:

- where to get sandbox keys;
- its testing guide;
- short notes;
- its published test cards (Stripe, PayHere, Whop);
- how to get webhooks to a development machine, for example `stripe listen --forward-to localhost:<port>/payments/webhooks/<gateway id>`, or a tunnel for providers that only call public HTTPS addresses.

Admin panels show it while a gateway is in test mode.

### The test gateway

The `test` driver needs no account. Besides its Pay, Decline, Insufficient funds and Cancel buttons, a checkout can ask for a scenario with `Metadata: map[string]string{payment.TestScenarioKey: …}`:

| Scenario | What happens |
|---|---|
| `payment.TestScenario3DS` | Pay opens a 3-D Secure challenge: *Complete authentication* or *Fail authentication* |
| `payment.TestScenarioDelayedWebhook` | the customer's return doesn't settle the payment; it stays pending until a webhook arrives |
| `payment.TestScenarioRefundFails` | refunds are refused |
| `payment.TestScenarioDeclineCharges` | (on a saved method's preapproval) every charge to the method is declined, so renewals fail |

Charges to saved cards ending in `.13` are declined and ending in `.51` fail with insufficient funds. `payment.TestWebhookBody(secret, ref, outcome)` builds a signed notification (the outcomes `dispute`, `inquiry`, `dispute_won`, `dispute_lost` and `fraud_warning` test disputes), and `payment.TestWebhookEvent(…, eventID)` repeats one event id to simulate a duplicate delivery.

### The driver conformance suite

`pkg/payment/paymenttest` is the suite every driver passes, built-in or yours. `paymenttest.Run(t, provider)` checks a driver against a fake of its provider:

- checkout;
- a webhook that settles the payment;
- a forged webhook, which changes nothing;
- the same notification twice, which is applied once;
- a late failure, which doesn't undo a payment;
- refunds;
- two tenants with their own keys, who can't reach each other's payments.

`paymenttest.Sandbox(t, driver, currency)` runs a driver against the provider's **real** sandbox when its settings are in `PAYMENT_SANDBOX_<DRIVER>_<FIELD>` (for example `PAYMENT_SANDBOX_STRIPE_SECRET_KEY`), and skips otherwise. golaravel's nightly *Payment sandboxes* workflow runs it for every built-in driver whose secrets are set.

Drivers that post a form (PayHere) are also submitted to the provider the way a page on `PAYMENT_SANDBOX_<DRIVER>_ORIGIN` (default `http://localhost`) would, and the test fails if the provider shows an error page. No payment is made. If a provider's sandbox is down (a timeout, a gateway error such as 522, or a page saying the sandbox is unavailable), its test is skipped and the workflow run shows a warning; refused keys still fail. PayHere needs these repository secrets:

| Secret | Where in sandbox.payhere.lk |
|---|---|
| `PAYMENT_SANDBOX_PAYHERE_MERCHANT_ID` | Integrations |
| `PAYMENT_SANDBOX_PAYHERE_MERCHANT_SECRET` | Integrations → Add Domain/App → `localhost`, once approved |
| `PAYMENT_SANDBOX_PAYHERE_APP_ID`, `PAYMENT_SANDBOX_PAYHERE_APP_SECRET` | Settings → API Keys, allowed domain `*` (optional: without them the API login isn't checked) |

PayHere can't deliver `notify_url` to localhost, so this check doesn't cover a completed payment. The fake-provider tests cover the notification.

Whop's checks go further. The `TestWhopSandbox…` tests open Whop's pages in Chrome with test cards: they pay, get declined and refund; save cards, charge, hold, capture and remove them; and subscribe, start a trial, use a promo code, pause, resume, change the price and cancel; send, pay, refund and void invoices; and take a payment for a seller, refund it and pay the seller out. The payout is left out while the sandbox account has no settled money. Whop's sandbox can't make a dispute, so for those only the list and the file upload are checked. They read back the notifications Whop sent. Whop renews a day later at the earliest, so each run leaves a trial that ends the next day, and a later run checks its renewal. They need one repository secret, `WHOP_API_KEY`, a key from sandbox.whop.com with all permissions, of an account that has verified its identity there. To run them yourself, install `playwright-core` and set `PAYMENT_SANDBOX_WHOP_API_KEY` and `PAYMENT_SANDBOX_BROWSER=1`.

### Test data

Every payment, saved method and subscription records its mode, and every list can filter on `Mode`. Count real money with `Mode: payment.ModeLive`. `mgr.ClearTestData(ctx)` deletes the scope's test-mode payments (with their history), saved methods, subscriptions and disputes, and keeps live records, other tenants' records and the gateways.

## Payments per tenant

In a multi-tenant app, such as a Shopify-like platform, each tenant can have its own gateways, keys and mode beside the platform's own:

```go
mgr := payment.NewManager(payment.Options{
    BaseURL: "https://platform.example.com",
    Store:   store,
    Tenancy: true,
    // each store's customers stay on its domain
    BaseURLFor: func(ctx context.Context, tenant string) string { return "https://" + tenant + ".shops.example.com" },
})

storeCtx := privacy.WithTenantID(ctx, "acme")          // a store's own gateways and payments
mgr.SaveGateway(storeCtx, &payment.GatewayConfig{Driver: "stripe", Settings: acmeKeys}) // id generated

platformCtx := payment.ForPlatform(ctx)               // the platform's own billing
mgr.Checkout(platformCtx, "stripe", planInvoice)
```

- Every call works in the scope its context names: `payment.ForPlatform(ctx)` or `payment.ForTenant(ctx, id)`, else `privacy.WithTenantID`. `privacy.WithBypassTenancy` lets reads see every tenant (a super admin screen) but can't add gateways. With no scope the call fails with `privacy.ErrTenantMissing`.
- A record outside the scope answers `ErrNotFound`, never "forbidden", so a tenant can't probe another's ids. That covers reading, refunding, capturing, charging a saved card and deleting a gateway.
- A tenant's new gateways get generated, unguessable ids. Webhooks, the customer's return visit and the billing run take the tenant from the record, and verify with that tenant's own secret. A request from another tenant's domain doesn't see the record.
- Key sets, test/live mode, the go-live checklist and `ClearTestData` all work per tenant.
- `Migrate` adds `tenant_id` to tables from older versions, and their rows become the platform's. Without `Tenancy` nothing changes.
- Custom stores must filter lists on the `TenantID` and `AllTenants` query fields. The manager also drops rows outside the scope.

## Writing a gateway plugin

A driver is a `*payment.Driver` with a settings schema and a constructor. The gateway it builds needs only two methods. Optional interfaces add more:

- `StatusFetcher`
- `Refunder`
- `Capturer`
- `Canceler`
- `ReturnHandler`
- `ConnectionTester`
- for saved cards and charging: `Preapprover`, `Charger`, `MethodRevoker`
- for subscriptions: `Subscriber`, `SubscriptionCanceler`, `SubscriptionRetrier`, `SubscriptionFetcher`, `SubscriptionPauser`, `SubscriptionChanger`
- for saved-card and subscription return visits: `RecordReturnHandler`

A webhook `Update` can carry a `Method` or `Subscription` part, and a subscription part can carry an `Installment` (one period's payment). Record ids tell drivers what a gateway reference points at: `pay_…`, `pm_…` and `sub_…` (`payment.Kind(id)`).

```go
package mypay

func Driver() *payment.Driver {
    return &payment.Driver{
        Name: "mypay", Label: "MyPay", Description: "Cards in Atlantis.",
        Currencies: []string{"ATL"},
        Features:   payment.Features{Refunds: true},
        Fields: []payment.Field{
            {Name: "api_key", Label: "API key", Type: payment.FieldSecret, Required: true},
        },
        New: func(cfg payment.Config) (payment.Gateway, error) {
            return &gateway{key: cfg.Get("api_key"), http: cfg.Client(), sandbox: cfg.Test()}, nil
        },
    }
}

type gateway struct{ /* … */ }

func (g *gateway) Checkout(ctx context.Context, req *payment.GatewayCheckout) (*payment.Session, error) {
    // create the payment at the provider; req.ReturnURL / CancelReturnURL / NotifyURL are ready to pass on
    return &payment.Session{GatewayRef: id, Action: payment.Action{Type: payment.ActionRedirect, URL: hostedURL}}, nil
}

func (g *gateway) ParseWebhook(ctx context.Context, r *http.Request, body []byte) (*payment.Update, error) {
    // verify first: return payment.ErrInvalidSignature for anything you cannot authenticate
    return &payment.Update{GatewayRef: id, Status: payment.StatusPaid, EventID: eventID}, nil
}
```

Also set:

- `Sandbox`, so admins know how to test it;
- `CheckKeys`, when keys show their mode;
- `Config.TenantID`, which tells the gateway whose it is.

Run `paymenttest.Run` against a fake of your provider. Install the driver with `mgr.RegisterDriver(mypay.Driver())`. You can also call `payment.RegisterDriver` from the package's `init`, so that a blank import installs it.

`payment.Call` is a small JSON/form client with error decoding. Use `cfg.Client()` for outbound calls, so tests and proxies can stand in for the provider. Point the driver at an `httptest` server through a base-URL setting. The built-in drivers' tests in `pkg/payment/gateways` work this way.

## Admin panel

gofilament's `payments` package gives you, on top of this manager:

- a **Payment Gateways** resource: pick a driver, fill in its fields, enable it, switch between test and live, and test the connection
- a **Payments** resource: filters, the status history, refund, capture, void and sync actions
