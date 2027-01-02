# One Gate for Every Notification (pkg/notification/center)

The app says what happened. The center knows which kinds of notifications there are, who each kind is for, and on which
channels each person wants it: the bell in the app, email, WhatsApp, SMS, push, or any channel of your own. It writes in each
person's language, keeps what was told and tries failed messages again.

```go
c, err := center.New(center.Options{
	DB: db, Dialect: database.Postgres, Prefix: "app_",
	Types: []center.Type{{
		Key: "order.placed", Group: "Orders", Name: "New order", Level: center.Success,
		Title: "New order {number}", Body: "{customer} ordered for {total}.", Action: "Open the order",
		Routes: []center.Route{
			{Audience: "shop", On: []string{center.InApp, center.EmailKey}, Also: []string{center.WhatsAppKey}, Permission: "orders"},
			{Audience: "platform", On: []string{center.InApp}},
		},
	}},
	Audiences: []center.Audience{{Key: "shop", Label: "Shop staff", People: shopPeople, URL: shopURL}, …},
	Channels:  []center.Channel{center.Email(mailer, "app@example.com"), center.WhatsApp(whatsapp, "update")},
	Words:     phrases.Translate,
})
err = c.Migrate(ctx) // or a migration of your own
err = c.Sync(ctx)    // writes the types into their table
c.Start(ctx)         // sends in the background

err = c.Notify(ctx, center.Notice{
	Type: "order.placed", Key: order.ID, // told once per order, however often this runs
	Values: map[string]string{"number": "1042", "customer": "Kamal", "total": "Rs 500"},
	Link:   "resources/orders/" + order.ID + "/view",
}, center.To{Audience: "shop", Owner: shopID}, center.To{Audience: "platform"})
```

## Who is told, and where

- **Audience**: a group of people with a bell of their own. `People` finds them by `Owner`, `People` and `Permission`.
- **Route**: who a type goes to. `On` are the channels used unless someone chooses otherwise, `Also` may be switched on,
  `Always` can't be switched off. `Permission` is what people need to be told.
- What a person chose comes first, then what the owner chose (`Box` with no `Person`), then the route.
- A **paid** channel (WhatsApp, SMS) is only used when the owner or the route has it on. A person can switch it off.

`SetRoutes` and `Reset` change a type's routes in its table, without a release. `Sync` keeps those changes, adds new types and
updates wording.

## Wording

`Title`, `Body` and `Action` are English with `{values}`. `Words` translates the sentence, then `Values` go in as they are.
`Notice.Words` are values that are wording themselves, such as a status: they are translated too. `Details` is what somebody
wrote; it is quoted and never translated. The bell is translated when it is opened, so it follows a change of language.

## The bell

`List`, `Unread`, `Mark`, `MarkAll`, `Clear` take a `Box`: audience, owner and person. The same person in two shops, or with the
same id in another audience, has separate bells. `Add` puts one thing into one bell that is no type, such as a finished export.

## Messages

Each message on a channel is a row that is sent in the background. After an error it is tried again after 1 minute, 5 minutes,
30 minutes and 2 hours (`Options.Tries`), unless the error is `Permanent`. `Deliveries` lists them with the problem and `Retry`
sends a failed one again. Several processes may run `Start`; a message is claimed by one of them. If a process dies while
sending, another one sends that message after 5 minutes, so in that case it can arrive twice.

## Channels

| Channel | Made with | Needs |
|---|---|---|
| Email | `center.Email(driver, from)` | a `mail.Driver`. With [pkg/mailboxes](mailboxes.md), `Sender.Mailbox` picks the account |
| WhatsApp | `center.WhatsApp(driver, template)` | `notification.NewWhatsAppCloudDriver(phoneNumberID, token)` and a template |
| SMS | `center.SMS(driver)` | a `notification.SMSDriver` |
| Push | `center.Push(driver, devices)` | `notification.NewFCMDriver` and a `DeviceStore` whose subjects are `center.Subject` |
| Your own | `center.Func{…}` | a function for the address and one that sends |

Give the center only channels that really send: people see them in their settings.

**WhatsApp templates.** A business may only write first with a template Meta approved. The center fills three variables: the
title, the text and the link. Submit one under the name you pass to `center.WhatsApp`, in the category *Utility*, for example:

```
*{{1}}*
{{2}}
Open it here: {{3}}
You get this because notifications are switched on in your account.
```

Add it in every language people read; where it is missing, the message goes out with the English one.
