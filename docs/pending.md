# Confirming an email first

`pkg/pending` keeps a request until the person proves that its email address is theirs: a sign-up, a newsletter, a new
address on an account. Nothing is created for an address nobody confirmed.

```go
store, err := pending.NewStore(db, database.Postgres, "pending_signups")
err = store.Migrate(ctx)

token, err := store.Create(ctx, email, signup, 24*time.Hour) // signup: any value JSON can hold
// email https://example.com/signup/confirm?t=<token>
```

The link opens a page with a button, and the button sends a `POST`. **Don't carry the request out when the link is
opened**: mail scanners and previews open links too.

```go
req, err := store.Get(ctx, token) // GET: show what will happen

req, err := store.Claim(ctx, token) // POST: exactly one caller gets it
switch {
case errors.Is(err, pending.ErrNotFound): // wrong, expired, or done already
case errors.Is(err, pending.ErrBusy):     // pressed twice: the first press is still at work
}
var v Signup
err = req.Decode(&v)
if err := create(v); err != nil {
	store.Release(ctx, token) // the link works again
	return err
}
store.Done(ctx, token) // forgets the request
```

- The table holds the token's SHA-256 hash, not the token.
- A claim ends by itself after two minutes, in case the process stopped halfway.
- Expired requests, with the personal data in them, are deleted when the next one is stored, or by `Prune`.
- Hash a password before you store it in a request.
- Limit how many emails one address and one visitor can cause, for example with `pkg/ratelimit`.
