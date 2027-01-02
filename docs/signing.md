# Signing Documents (`pkg/signing`)

Let people read, print and sign a document: a partner agreement, an offer letter, a delivery note, a customer's consent.

They sign in one of three ways:

| Way | What the person does |
|---|---|
| `signing.Drawn` | draws a signature on the screen with a finger, a pen or the mouse |
| `signing.Typed` | types their name |
| `signing.Paper` | prints the document, signs it by hand, and sends photos or a scan |

A `Rule` on the document says which are allowed:

| Rule | Label | Allows |
|---|---|---|
| `signing.Choice` (also empty) | The signer chooses | all three |
| `signing.Electronic` | Only on the screen | drawn and typed |
| `signing.DrawnOnly` | Only on the screen, drawn by hand | drawn |
| `signing.OnPaper` | Only on paper | paper |

## The page

`Site` serves one page where a document is read, printed (or saved as a PDF) and signed, on a phone or a computer. It
needs no signed-in user: a signed link is the permission. Make links in your panel for the person who may sign, and let
them run out within hours.

```go
site, err := signing.NewSite(signing.SiteOptions{
	Key:  []byte(cfg.AppKey),
	Path: "/sign",
	Load: func(ctx context.Context, r signing.Ref) (*signing.Document, error) {
		c, err := contracts.Find(ctx, r.ID)
		if err != nil {
			return nil, signing.ErrNotFound
		}
		d := &signing.Document{Title: c.Title, Body: c.Markdown, From: "Lanka Hardware", Color: "#4f46e5", Rule: c.Rule,
			AskRole: true, Parties: []signing.Party{{Label: "For Lanka Hardware"}, {Label: "For " + c.Buyer, Signature: c.Signature, Signer: true}}}
		if c.Signature != nil {
			d.State = signing.Done
		}
		return d, nil
	},
	Sign: func(ctx context.Context, r signing.Ref, d *signing.Document, s *signing.Signature) error {
		return contracts.Signed(ctx, r.ID, d.Body, s) // keep the text that was signed with the signature
	},
	Dir: "contracts", // on the private "local" disk
})
serve := func(c *context.Context) error { site.ServeHTTP(c.Writer, c.Request); return nil }
app.Router.GET("/sign", serve)
app.Router.POST("/sign", serve) // let bodies up to site.MaxBytes() through

link := site.Link("https://app.example.com", signing.Ref{ID: c.ID, UserID: user.ID, Name: user.Name}, 12*time.Hour)
```

- **`Load`** runs for every request. The text is Markdown; raw HTML in it is left out.
- **`Sign`** gets a signature that was checked against the rule. Return a `signing.Problem("…")` to refuse it with words
  for the signer. When the text changed while the page was open, the signer is shown the new text first.
- **A signed paper** is worth checking before it counts: keep it, return `signing.Checking` as the document's `State`, and
  let a person compare it. `Document.Copies` shows the photos and scans under the document for that
  person, and `site.FileLink` opens one. The **document code** printed at the bottom of every page
  (`signing.Code(text)`) shows which text was signed.
- **`Ref.ReadOnly`** makes a link that only reads and prints.
- **Files** may be JPG, PNG, WebP or PDF, 25 MB together (`MaxBytes`). Their content is checked, not their name.

- **`Document.Sheet`** prints it on the business's letterhead (`brandkit.Header.Sheet`).
- **Already signed**: `Party.Signatures` with the way `signing.Saved`, and `Party.Stamps` for seals, print what the app put
  there. One without a way is a named place for ink. Then the page also has *Print to sign by hand*, which leaves the
  places empty. [`pkg/papers`](papers.md) keeps the signatures and the rules.

## What to keep

Store the `Signature` and the text it was given for. It holds the way, the name and position, the ink as a small PNG or
the files with their SHA-256, the sentence the person agreed to, the SHA-256 of the text (`DocHash`), the time, the
address and the browser. `signing.Hash(text) == s.DocHash` says that the text is still the one that was signed.

## Without the page

An app with its own signature pad, such as a driver's app, uses the parts:

```go
ink, err := signing.Ink(png)   // checks a pad's PNG, cuts it to the ink, clears the background
s := &signing.Signature{Way: signing.Drawn, Name: name, Image: ink, DocHash: signing.Hash(text), At: time.Now()}
err = s.Check(rule)            // a Problem says in words what is missing
```

## Is it legal?

That depends on the country and on the document. Many laws accept electronic signatures for ordinary contracts and leave
some documents out, such as wills or the sale of land. Ask a lawyer before you rely on it, and use `signing.OnPaper` for
documents that need ink.
