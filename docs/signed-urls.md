# Signed URLs (`pkg/auth/signed`)

Tamper-proof links that expire, for email verification, invitations, downloads and the like.

```go
s := signed.New([]byte(secret)) // first key signs, all keys verify (rotation)
link := s.URL("https://app.example.com/accept", "invite", "user_42", time.Hour,
	url.Values{"team": {"7"}})

claims, err := s.Verify(r.URL.String(), "invite") // or r.URL.RawQuery
switch {
case errors.Is(err, signed.ErrExpired): // valid but too old
case err != nil: // tampered, wrong purpose, malformed
default:
	_ = claims.Subject // "user_42"
}
```

- The query carries `s` (subject), `exp` (unix seconds), your params and `sig` (HMAC-SHA256).
- The **purpose** is mixed into the key but is not in the URL, so a link made for one purpose never verifies
  for another. A wrong purpose looks the same as tampering (`ErrBadSignature`, also matching `ErrPurpose`).
- Changing or adding a parameter, or reordering the values of a repeated parameter, breaks the signature;
  the order of different keys does not matter (keys are sorted). A repeated `s`, `exp` or `sig` is
  `ErrMalformed`.
- **Rotation:** `signed.New(newKey, oldKey)` signs with the first and verifies with all.
- **Single use:** `s.WithUsed(signed.NewMemoryUsed())` makes the second successful `Verify` return `ErrUsed`.
  The in-memory store is per process; use a shared store when several instances serve links.
- **Own parameter names:** `SignDetached` and `VerifyDetached` sign and check only the signature over the same
  data, so a caller can keep its own URL format. Email verification does this, keeping `id`, `hash`,
  `expires` and `signature`.

## Email verification

`auth.EmailVerificationBroker` uses the purpose `verify-email`, subject = user id, params `{hash}`. Links sent
before this change used a different HMAC (`id|hash|expires`); `VerifySignature` still accepts them (expiry
first). That legacy check is deprecated and will be removed no earlier than the next major version.

## Not verified

- gofilament and gopos were not re-tested against these links; only this repository's tests ran.
- MySQL and Postgres do not apply here (no SQL store); `MemoryUsed` is the only single-use store.
- No multi-instance single-use store exists yet.
