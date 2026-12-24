# Custom Domains (`pkg/customdomain`)

Let customers of a multi-tenant app use a domain they own. The package cleans up what they type, says which DNS records
to create, and checks them. Your app stores the domain, its token and its state.

```go
domains := customdomain.Config{
	Target: "app.example.com",   // where customers point their domain
	Prefix: "_example-verify",   // first label of the TXT record (default "_golaravel-verify")
}

name, err := customdomain.Normalize(input, "app.example.com") // refuses your own addresses
records := domains.Records(ctx, name, token)                 // show these to the customer
problem := domains.Check(ctx, name, token)                   // "" once both are in place
```

Use a random token per domain, and only serve a domain after `Check` returned `""`.

## The records

| Domain | Records |
| --- | --- |
| `shop.example.com` | `TXT` with the token, `CNAME` to the target |
| `example.com` (no subdomain, so no CNAME is allowed) | `TXT` with the token, `A` / `AAAA` with the target's addresses |

Each `Record` has the full `Name` and the `Host` most DNS providers ask for: `_example-verify.shop` and `shop`, or `@`
for the domain itself. Endings such as `.com.lk` and `.co.uk` are known.

`Check` also accepts an ALIAS or flattened CNAME that resolves to the target's addresses. A proxy in front of the domain
(Cloudflare's orange cloud) hides them, so customers turn it off for these records. `CheckOwner` and `CheckTarget` check
one half each. Problems are worded for the customer, and `Invalid` errors answer HTTP 422.

In GoFilament, `infolists.DomainSetup` shows the records with copy buttons.
