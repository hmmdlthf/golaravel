# Landing pages 🛬 (`pkg/landing`)

`pkg/landing` serves one page that says what is on offer and asks visitors to leave their details. It works on every phone, needs no JavaScript, sets no cookies and loads nothing from elsewhere.

```go
site := landing.New(landing.Options{Key: appKey, Submit: func(ctx context.Context, r *http.Request, p *landing.Page, v map[string]string) error {
	return save(ctx, v["name"], v["phone"])
}})

site.Serve(w, r, &landing.Page{
	Name: "Kandy Tech", Color: "#1f4fd8", Headline: "A till for your shop", Text: "Scan, sell and print.",
	Points: []landing.Point{{"Works without internet", "Bills are sent when it is back."}},
	Form: &landing.Form{Title: "We call you", Privacy: "Kandy Tech uses this to call you, for nothing else.",
		Fields: []landing.Field{{Name: "name", Label: "Your name", Required: true}, {Name: "phone", Label: "Phone", Type: "tel", Required: true}}},
})
```

- **Everything is escaped**, and nothing is shown that the app leaves empty: photo, price, plans, questions, form.
- **`Color`** is made darker when white text on it would be hard to read.
- **Spam:** a form has a signed token (not faster than a person, not older than 12 hours), a field only programs fill in, and a limit for each address (`PerHour`). Set `ClientIP` behind a proxy.
- **`Submit`** gets the values of the page's own fields only. A `landing.FieldErrors` goes back to the visitor, next to the field.
- `Address` and a full address in `Photo` give links shared on WhatsApp and Facebook a title and picture.

## Looks, parts and languages

- **`Theme`** is the ID of one of `landing.Themes()`: `clean` (the usual one), `counter`, `night`, `letter`, `poster` and `prices`. All use the page's `Color` and `Logo`.
- **`Parts`** says what is under the headline, from top to bottom: `points`, `about`, `photos`, `form`, `prices`, `questions`. A part that is left out isn't on the page. Without `Parts` each look has its own order, and parts without content are never there.
- **`Lang`** is `en`, `si`, `ta` or `ar`. It sets the page's own words, such as "Send" and the messages of the form, and the direction. Your texts stay as you give them.

## A page made with an AI

An owner can use a page of its own instead. It copies a prompt into any AI, and pastes back what the AI wrote.

```go
brief := landing.Brief{Name: "Kandy Tech", What: "A till for your shop", Facts: facts, Prices: true, Pictures: pictures}
for _, p := range landing.Prompts(brief, "") { … p.Name, p.About, p.Text … }

own, report := landing.Check(html, brief.Rules())
if own == nil {
	show(report.Problems)      // in plain words
	copyable(report.ToFix())   // the text to give back to the AI
}
site.Serve(w, r, &landing.Page{…, Own: own}) // the same page, with this HTML instead of a look
```

- The page has **marks** where the app puts things in: `{{form}}` (needed, once), `{{prices}}`, `{{price}}`, `{{name}}`, `{{phone}}`, `{{email}}`, `{{address}}`, and in links and pictures `{{call}}`, `{{whatsapp}}`, `{{mail}}`, `{{start}}`, `{{logo}}` and `{{picture:name}}` (`Page.Pictures`). So a new price or phone number is right at once.
- **Not allowed:** JavaScript, forms and buttons of its own, frames, and pictures, fonts or styles from other websites. Links may go to parts of the page, to the marks, and to the owner's pages on social media (`landing.SocialHosts`). At most `landing.MaxOwn`.
- `Check` builds the page again from what it allows, so nothing else gets through. The page is also sent with a Content-Security-Policy without scripts, where forms only go to the app itself. Keep the HTML as it was pasted, and check it when you show it, so that newer rules hold for older pages.
- `Site.Look` shows a page without a working form, for its owner, and `landing.LookBoth` shows such an address as on a phone and on a computer.
- [`pkg/campaigns`](./campaigns.md) keeps the pages.
