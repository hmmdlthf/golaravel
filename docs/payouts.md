# Payouts 💸 (`pkg/payment`)

Payouts move money **out**: to marketplace sellers, drivers, resellers or referral agents. They run through the same configured gateways as [payments](./payment-gateways.md). That means the same keys, test and live modes, go-live checklist, tenancy and webhook URL, using drivers that can pay out:

| Driver | How | What the gateway needs |
|---|---|---|
| `stripe` | **Stripe Connect.** Each recipient gets an Express connected account and finishes Stripe's hosted onboarding. A payout is a **transfer** from the platform's balance to that account, and Stripe pays the account out to its bank on its schedule. | Connect enabled (Dashboard → Connect). A second webhook endpoint for *events on connected accounts* at the same URL, with its secret in **Connect webhook signing secret**. |
| `paypal` | **PayPal Payouts**, to a PayPal email, PayPal ID or phone. A payout batch goes in one call. | Payouts enabled on the app. For live, PayPal must approve the account for Payouts. Subscribe the webhook to *Payouts item* events. |
| `manual_payout` | No API: staff transfer the money (bank, cash, cheque) and mark each payout paid with its reference. Bank details are encrypted. | Nothing. It takes no payments and never shows at checkout. |
| `test` | Pretend payouts for development and CI. | Nothing. |

Third-party drivers (Wise, Payoneer, a bank's bulk-transfer file) implement `payment.Payouter` and pass `paymenttest.RunPayouts`.

---

## 1. Setup

Nothing new to wire. `SQLStore.Migrate` adds the `payout_accounts`, `payouts`, `payout_batches` and `payout_events` tables, and `Manager.Routes` adds the onboarding return routes. A Stripe or PayPal gateway you already have can pay out once the provider has payouts enabled. For manual transfers, add a gateway with the **Manual transfer** driver.

```go
m := payment.NewManager(payment.Options{
	Store: store, Encrypter: enc, BaseURL: "https://app.example.com",
	// optional: no account receives more than this per day and currency
	PayoutDailyLimit: func(ctx context.Context, a *payment.PayoutAccount, currency string) int64 { return 500000 },
})
```

## 2. Payout accounts

```go
acct, err := m.CreatePayoutAccount(ctx, "stripe", payment.PayoutAccountRequest{
	Recipient: payment.Recipient{OwnerType: "partner", OwnerID: "42", Name: "Acme Reseller", Email: "pay@acme.test", Country: "GB"},
})
// Stripe: acct.Status is pending_onboarding until the recipient finishes Stripe's form
link, err := m.PayoutOnboardingLink(ctx, acct.ID, "https://app.example.com/partner/payouts")
// send the recipient to link; afterwards they land on /payments/payout-accounts/{id}/return,
// the account is synced, and they go on to the URL you gave
```

| Status | Meaning |
|---|---|
| `pending_onboarding` | the recipient has to finish the gateway's onboarding |
| `pending_verification` | onboarding is done and the gateway is checking it |
| `active` | can receive payouts |
| `restricted` | the gateway needs more (`RequirementsDue`) |
| `disabled` | switched off, by the gateway or with `DisablePayoutAccount` |

- **Account changes:** they arrive by webhook (Stripe's `account.updated`), or on `SyncPayoutAccount`.
- **Mode:** an account belongs to the gateway's mode when it was opened. A test-mode account can't receive live payouts (`ErrModeMismatch`).
- **Account details:** manual accounts take bank details (`Details`, from the driver's `PayoutFields`). Secret ones, the account number and IBAN, are encrypted at rest and shown masked (`••••••••7890`).

```go
m.CreatePayoutAccount(ctx, "bank", payment.PayoutAccountRequest{
	Recipient: payment.Recipient{Name: "Reseller A"},
	Details:   map[string]string{"account_holder": "Reseller A (Pvt) Ltd", "bank_name": "HNB", "account_number": "001234567890"},
})
```

## 3. Sending a payout

```go
p, err := m.SendPayout(ctx, payment.PayoutRequest{
	AccountID:  acct.ID,
	Amount:     150000, // minor units
	Currency:   "USD",
	Key:        "commission-statement:2026-03:partner-42", // idempotency key
	Reference:  "March commissions",
	ApprovedBy: currentUser.Email,
})
```

- **Idempotent:** the same `Key` returns the first payout and pays nothing more, even when requests arrive at once. The same key with a different amount or account is refused with `ErrPayoutKeyConflict`. Use what the payout is *for* as the key.
- **Checks before sending:** the account must be `active`. The amount must be at least the driver's minimum. The daily limit, if set, must not be exceeded.
- **Network failures:** when the gateway can't be reached, the payout stays `pending` with `LastError`. `RetryPayout` or `SyncPayouts` sends it again with the **same** gateway idempotency key (Stripe's `Idempotency-Key`, PayPal's `sender_batch_id`), so it is never paid twice.
- **Audit:** every payout records who approved it, and its history (`PayoutEvents`) records each change and who made it.

### Status

```
pending ──▶ processing ──▶ paid ──▶ returned
   │            │
   ├──▶ failed ◀┘   (RetryPayout: a new attempt)
   └──▶ canceled
```

| Status | Meaning |
|---|---|
| `processing` | the gateway accepted it (PayPal), or staff are to make the transfer (manual) |
| `paid` | the money left the platform. A Stripe transfer is paid at once. |
| `returned` | the payout came back after being paid: a bounced transfer, an unclaimed PayPal payout after 30 days, or a reversed Stripe transfer |

Webhooks, syncs and staff actions all go through the same transitions. A replayed notification is recorded once (by event id), and a late *failed* after *paid* is ignored.

### Manual payouts

```go
m.MarkPayoutPaid(ctx, p.ID, "HNB-TRX-88213", "ops@example.com")
m.MarkPayoutFailed(ctx, p.ID, "Account closed", "ops@example.com")
m.MarkPayoutReturned(ctx, p.ID, "Bounced", "ops@example.com")
```

Only drivers with `ManualPayouts` allow these, and they need to say who did it.

### Cancel, retry, sync

- **`CancelPayout`:** stops a pending payout at once. A processing one is canceled through the gateway: PayPal cancels unclaimed items, and manual payouts are canceled by hand.
- **`RetryPayout`:** sends a failed payout again.
- **`SyncPayouts(ctx, limit)`:** run it on a schedule, every 15 minutes or so. It resends unsent payouts and asks the gateway about processing ones. With no tenant in the context it covers every tenant.

## 4. Batches

```go
b, _ := m.CreatePayoutBatch(ctx, "paypal", []payment.PayoutRequest{
	{AccountID: a1, Amount: 12000, Currency: "USD", Key: "stmt:2026-03:a1"},
	{AccountID: a2, Amount: 8000, Currency: "USD", Key: "stmt:2026-03:a2"},
}, "March commissions", "ops@example.com")

summary, payouts, _ := m.PayoutBatchSummary(ctx, b.ID) // count, per status, totals per currency
b, _ = m.SendPayoutBatch(ctx, b.ID, "cfo@example.com")  // approve and send
```

- **Draft batches:** nothing is sent until `SendPayoutBatch`, which records the approver on every payout. `CancelPayoutBatch` drops a draft.
- **Sending:** PayPal sends the whole batch in one call. Other drivers send payout by payout.

## 5. Events

| Event | Payload |
|---|---|
| `payout.updated`, `payout.paid`, `payout.failed`, `payout.returned`, `payout.canceled`, `payout.processing` | `payment.PayoutStatusEvent{Payout, From, Source, By}` |
| `payout_account.updated` | `payment.PayoutAccountEvent{Account, From, Source}` |

Listeners keep the books. With [`pkg/ledger`](./ledger.md), post the payout from the partner's balance on `payout.paid`, and reverse it on `payout.returned` so the money is owed again.

## 6. Testing and going live

Payouts follow the [sandbox-first rules](./payment-gateways.md):

- **Test gateway:**
  - payouts of an amount ending in **.13** fail at once;
  - a sync reports the rest paid, or **returned** for amounts ending in **.66**;
  - `TestWebhookBody(secret, payout.GatewayRef, "paid" | "failed" | "returned")` simulates notifications;
  - an account opened with `Data[payment.TestScenarioKey] = payment.TestScenarioOnboarding` waits for onboarding.
- **Stripe test mode:**
  - onboard with the test data Stripe's form offers;
  - add available balance by paying with `4000 0000 0000 0077`.
- **PayPal sandbox:** pay out to a sandbox personal account's email.
- **Go-live checklist:**
  - it gains **A sandbox payout was paid**, which is optional for gateways that also take payments and required for payout-only ones;
  - a manual-transfer gateway needs no webhook.
- **Clearing test data:** `ClearTestData` also removes test-mode payout accounts, payouts and batches.

`paymenttest.RunPayouts` checks a payout driver against a fake of its provider:

- an account opens and a payout reaches paid, once per key;
- forged notifications change nothing, and replayed ones apply once;
- a late failure doesn't undo a paid payout;
- a returned payout is handled;
- one tenant's notifications can't move another tenant's payouts.

## 7. Tenants

With `Options{Tenancy: true}`, payout accounts, payouts and batches belong to the gateway's tenant, as payments do. A reseller can then pay its own agents through its own Stripe or PayPal account. Another tenant's records answer `ErrNotFound`, and webhooks only move payouts of the gateway they arrive on.
