# Multi-Channel Notifications Engine 🔔 (PRD §7)

GoLaravel provides a unified, multi-channel notification engine inspired by Laravel's notification architecture. A single notification class can deliver across **Email**, **In-App Database Alerts**, **Realtime WebSockets/SSE Broadcasting**, **Slack Webhooks**, and **SMS (Twilio/Log)** either synchronously or asynchronously via background queue workers.


> Want people to choose what they are told and where, with a bell, a table of types and retries? Use
> [one gate for every notification](notification-center.md).

---

## 1. Generating Notifications with Artisan

You can generate a new notification class using the Artisan CLI:

```bash
artisan make:notification InvoicePaid
# or using Go:
go run cmd/artisan/main.go make:notification InvoicePaid
```

This creates `app/notifications/invoice_paid_notification.go` with boilerplates for `Via`, `ToMail`, `ToDatabase`, `ToBroadcast`, `ToSlack`, and `ToSMS`.

---

## 2. Notification Definition & Channel Interfaces

A notification in GoLaravel is any struct implementing the `notification.Notification` interface (`Via(recipient Notifiable) []string`). It optionally implements channel-specific interfaces:

| Channel Interface | Method Required | Purpose |
|---|---|---|
| `MailableNotification` | `ToMail(recipient Notifiable) *mail.Message` | Send formatted transactional email |
| `DatabaseNotification` | `ToDatabase(recipient Notifiable) *DatabaseMessage` | Store persistent in-app notifications |
| `BroadcastNotification` | `ToBroadcast(recipient Notifiable) *broadcast.Message` | Broadcast to WebSockets & SSE subscribers |
| `SlackNotification` | `ToSlack(recipient Notifiable) *SlackMessage` | Send rich webhook messages to Slack |
| `SMSNotification` | `ToSMS(recipient Notifiable) *SMSMessage` | Send SMS messages via Twilio or Log |
| `ShouldQueue` | `ShouldQueue() bool` | Defer delivery to asynchronous queue workers |

### Example Notification:
```go
package notifications

import (
	"fmt"
	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	"github.com/hmmdlthf/golaravel/pkg/mail"
	"github.com/hmmdlthf/golaravel/pkg/notification"
)

type InvoicePaidNotification struct {
	InvoiceNumber string
	CustomerName  string
	Amount        float64
}

func NewInvoicePaidNotification(invNum, customer string, amount float64) *InvoicePaidNotification {
	return &InvoicePaidNotification{InvoiceNumber: invNum, CustomerName: customer, Amount: amount}
}

// Via determines which channels the notification should be dispatched through.
func (n *InvoicePaidNotification) Via(notifiable notification.Notifiable) []string {
	return []string{
		notification.ChannelMail,
		notification.ChannelDatabase,
		notification.ChannelBroadcast,
	}
}

func (n *InvoicePaidNotification) ToMail(notifiable notification.Notifiable) *mail.Message {
	return mail.NewMessage().
		Subject(fmt.Sprintf("Payment Receipt: %s", n.InvoiceNumber)).
		Body(fmt.Sprintf("Dear %s,\n\nWe received your payment of $%.2f. Thank you!", n.CustomerName, n.Amount))
}

func (n *InvoicePaidNotification) ToDatabase(notifiable notification.Notifiable) *notification.DatabaseMessage {
	return &notification.DatabaseMessage{
		Type: "InvoicePaid",
		Data: map[string]any{
			"invoice_number": n.InvoiceNumber,
			"amount":         n.Amount,
		},
	}
}

func (n *InvoicePaidNotification) ToBroadcast(notifiable notification.Notifiable) *broadcast.Message {
	return &broadcast.Message{
		Channel: "invoices",
		Event:   "invoice.paid",
		Data: map[string]any{
			"invoice_number": n.InvoiceNumber,
			"amount":         n.Amount,
		},
	}
}
```

---

## 3. Recipients (`Notifiable`)

Any struct that implements `RouteNotificationFor(channel string) string` can receive notifications.

### Ent Model Implementation:
```go
func (u *User) RouteNotificationFor(channel string) string {
    switch channel {
    case "mail":
        return u.Email
    case "sms":
        return u.Phone
    case "database":
        return fmt.Sprintf("user_%d", u.ID)
    case "slack":
        return u.SlackWebhookURL
    default:
        return ""
    }
}
```

### On-Demand Anonymous Notifiables:
When sending notifications to ad-hoc recipients that aren't stored users (e.g. guest checkouts or dynamic webhooks):

```go
recipient := notification.OnDemand("mail", "billing@acme.com").
    Route("sms", "+15551234567").
    Route("slack", "https://hooks.slack.com/services/xxx/yyy/zzz")

_ = notification.SendOne(ctx, recipient, notif)
```

> [!NOTE]
> If a notification's `Via()` lists multiple channels (e.g. `mail` and `sms`), but a recipient does not have a phone number configured (`RouteNotificationFor("sms") == ""`), GoLaravel gracefully skips the unrouted channels and dispatches to the available ones.

---

## 4. Sending Notifications

### Synchronous Dispatch (`SendNow`)
Deliver immediately on the current goroutine:
```go
err := notification.SendNow(ctx, notif, recipient1, recipient2)
```

### Asynchronous Queue Dispatch (`Send`)
If the notification implements `ShouldQueue` returning `true`, or when calling `SendAsync`, delivery is automatically queued to prevent network latency (SMTP, Slack, Twilio) from stalling the HTTP request:

```go
// Dispatches to pkg/queue workers if ShouldQueue() is true
err := notification.Send(ctx, notif, user)
```

---

## 5. In-App Notifications (`DatabaseStore`)

In-app alerts are stored using the thread-safe `DatabaseStore`:

```go
store := notification.GetDatabaseStore()

// Retrieve all unread notifications for a user
unread, err := store.GetUnread(ctx, fmt.Sprintf("user_%d", user.ID))

// Mark a specific notification as read
err = store.MarkAsRead(ctx, notificationID)

// Mark all as read
err = store.MarkAllAsRead(ctx, fmt.Sprintf("user_%d", user.ID))
```

---

## 6. Supported Delivery Channels

1. **Email Channel (`mail`)**: Dispatches through `pkg/mail` using SMTP or local log driver.
2. **Database Channel (`database`)**: Stores in-app alerts in persistent storage with read/unread tracking.
3. **Broadcast Channel (`broadcast`)**: Dispatches live updates to WebSockets (`/api/ws`) and Server-Sent Events (`/api/broadcast/sse`).
4. **Slack Channel (`slack`)**: Posts rich JSON webhooks with customizable sender usernames and markdown formatting.
5. **SMS Channel (`sms`)**: Dispatches text messages via Twilio API driver or local log driver.
5b. **WhatsApp Channel (`whatsapp`)**: Dispatches WhatsApp messages through a `WhatsAppDriver` the app supplies (the WhatsApp Business Cloud API, Twilio, a local gateway); the default driver logs. A notification implements `ToWhatsApp(notifiable) (*WhatsAppMessage, error)`, and the number comes from the message or `RouteNotificationFor("whatsapp")` (no number: skipped). Business-initiated messages usually need an approved template: set `Template`, `Language` and `Params`. Register it with `mgr.RegisterChannel("whatsapp", notification.NewWhatsAppChannel(driver))`.

## 7. Devices for push (`DeviceStore`)

Pushes go to the apps a person is signed in on: native Android and iOS apps (FCM or APNs tokens) and
installed web apps (a Web Push subscription stored as JSON in `Token`). `notification.DeviceStore`
records them:

- `Register` adds or refreshes a device, and moves its token when another account signs in on it.
- `Remove` forgets a token, on sign-out or when the provider reports it dead.
- `Devices` lists an account's devices.

Back it with a table in the app. `NewMemoryDeviceStore()` is for tests. `verify.AppSender` uses it to
push sign-in codes.

## 8. Firebase Cloud Messaging (HTTP v1)

```go
sa, _ := os.ReadFile("firebase-service-account.json") // Project settings › Service accounts › Generate new private key
fcm, err := notification.NewFCMDriver(sa)
fcm.RemoveInvalidFrom(deviceStore) // forget tokens FCM says are gone
manager.Channel("push", notification.NewPushChannel(fcm))
```

- **One Firebase project reaches every installed app.** It covers Android apps, iOS apps (upload the APNs
  key in the Firebase console and FCM forwards to Apple) and web apps that use the Firebase JS SDK.
- **Each message goes to its `Token`, each of its `Tokens` (a few at a time) or its `Topic`.**
  - `Title` and `Body` become the notification.
  - `Data` values are turned into strings, as FCM requires.
  - `Sound` and `Badge` go to Android and APNs.
  - An `https://` `ClickAction` becomes the Web Push link.
- **Failures are handled for you.**
  - The access token is cached and refreshed after a 401.
  - A 429 or 5xx is retried once.
  - Unregistered or invalid tokens go to `OnInvalidToken` and don't fail the send.

The old `FCMPushDriver` used the legacy API, which Google shut down in 2024. It is deprecated.
