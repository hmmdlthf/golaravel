# Letters, resolutions and agreements (`pkg/papers`)

Writes the documents of a business, and puts its signatures and seals on them and on what other packages make.

```go
book, err := papers.New(papers.Options{Store: store, Key: key, Seals: seals, Tell: emails, Kinds: []papers.Kind{
	{ID: "quotation", Label: "Quotation", When: papers.Ready},            // made elsewhere
	{ID: "letter", Label: "Letter", Code: "LTR", Written: true},          // written here
	{ID: "agreement", Label: "Agreement", Code: "AGR", Written: true, Both: true}, // another side signs too
}})
```

## Who signs

- `SavePerson` adds somebody with their position, their account and their own seal. `SetInk` keeps their signature, and the
  kinds it may be put on without asking. **Only the user who is that person can.** `RemoveInk` takes it back. Another name or
  account on the person removes the signature too.
- `SaveRule` says for each kind who signs, with which seals, when, and how it is numbered:

| `When` | What happens |
|---|---|
| `Ready` | Signed at once by everyone who allowed it for this kind. The others are asked |
| `Approved` | Each person approves each document |
| `ByHand` | Names and empty places are printed |

Seals wait until everyone has signed.

## Documents

`Save` writes a draft, `Finish` gives it its number and day and signs it or asks, `Approve` and `Return` are for the people
who sign, `Cancel` ends it. Any change takes the signatures off. `Sign` keeps the other side's signature, and `ConfirmPaper`
accepts a copy they signed by hand.

`Book.Site` is the page where documents are read, printed and signed. `ReadLink` is for the owner's own people and shows
drafts too; `SignLink` is for the other side. `Page` is the document for your own [`signing.Site`](signing.md).

Texts have marks such as `{{employee.name}}`, which `Options.Vars` fills in, besides `{{number}}`, `{{date}}`, `{{until}}`
and `{{other.name}}`. `Finish` refuses a document with marks left. `Texts` are ready-made ones; `Options.Starters` come
with the app.

`Rule.Format` makes the numbers: `ACME/LTR/{year}/{n:3}` is ACME/LTR/2027/001, from 1 each year.

## Documents made elsewhere

`Place` puts the marks of the rule on a quotation or an agreement and returns their id. Keep it with the document, and read
the pictures with `Marks`. The pictures are kept as they were, so an old document doesn't change.

## The check page

`Check` serves the page behind the QR code: who issued the document, its kind, number and date, and whether it still counts.
It shows nothing of the text, except the `Facts` the app chooses, such as the name and the dates in a service letter: enough to
notice a changed copy. `CheckCode` can't be guessed. `Import` brings over documents that were issued before, and `ByOld` finds
them by their old code, so printed QR codes keep working.

## The log

`Log` has every document that a signature or seal was put on, when and by whom.

## Storage

`papers.NewSQLStore(db, dialect, prefix)` keeps everything as JSON in `<prefix>paper_records`, and `Migrate` creates it. The
signatures are in there: let only the app read that table.

Ask a lawyer, and a bank, which documents need ink.
