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
