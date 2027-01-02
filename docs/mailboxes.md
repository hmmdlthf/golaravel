# Customers' own email accounts 📮 (`pkg/mailboxes`)

`pkg/mailboxes` lets each customer of your app (a shop, a partner, any owner) send its emails from its own email account. The owner types the address and password of its mailbox once. Every message that names the owner then goes out from there.

```go
store, err := mailboxes.NewSQLStore(db, database.Postgres, "app_") // table app_mailboxes; store.Migrate creates it
boxes, err := mailboxes.New(mailboxes.Options{
	Store:     store,
	Encrypter: session.NewEncrypter("mailboxes:" + appKey), // passwords are never readable in the database
	App:       mail.NewSMTPDriver(appAccount),              // the app's own account
	Identity: func(ctx context.Context, owner string) mailboxes.Identity {
		return mailboxes.Identity{Name: "Kade", ReplyTo: "hello@kade.lk"}
	},
})

err = boxes.Save(ctx, "shop-7", mailboxes.Box{Provider: "google", Username: "kade@gmail.com", Password: appPassword})
err = boxes.Test(ctx, "shop-7", mail.NewMessage().To("me@kade.lk").Subject("It works"))

// *Boxes is a mail.Driver: give it to the code that sends, and name the owner
err = boxes.Send(mail.NewMessage().From(appAddress).To(customer).Subject("Order 12").Text(text).For("shop-7"))
```

- `Save` signs in first and keeps nothing that doesn't work. What is wrong is a `*Problem`, with the field and words for the person who typed it.
- **Without a mailbox** the app's account sends the message, with the owner's name and with replies to the owner (`Identity`). Messages without an owner are the app's own.
- **A mailbox that stops working** doesn't lose emails: when its server took nothing, the app's account sends the message instead. `Get` then returns `Problem` and `FailedAt`, to show the owner, until an email goes out again. The mailbox is left alone for five minutes (`Rest`), so a dead server doesn't slow every checkout down.
- **Safe with settings from strangers**: only servers on the internet, only ports of mail servers, always encrypted. A saved password is asked again when the server or the username changes, so nobody can have it sent to a server of their own.
- `Providers` knows the servers of Gmail, Microsoft 365 and Zoho, and says what each needs, such as an app password.

The settings screen is `pkg/mailboxes` of GoFilament.
