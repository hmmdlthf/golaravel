# Seals, business papers and artwork

`pkg/brandkit` draws what a business puts its name on: leaflets and posters, seals and stamps, business cards, letterheads, envelopes and email
signatures. `pkg/artwork` is the drawing underneath, for anything else that gets printed.

```go
shop := brandkit.Business{Name: "Clay & Co", LegalName: "Clay & Co (Pvt) Ltd", CompanyNo: "PV 00123456", Logo: png}

seal := brandkit.NewSeal(brandkit.CompanySeal, shop) // a design to start from, kept as JSON
page, err := seal.Draw(shop)                         // *artwork.Page in its real size
svg, err := page.SVG()                               // for the stamp maker
png, err := page.PNG(600)                            // clear background, to put on a document

card := brandkit.NewPaper(brandkit.Card, shop)
pages, err := card.Draw(shop)                                        // front and back
pdf, err := artwork.PDF(artwork.PDFOptions{Bleed: brandkit.Bleed}, pages...) // for a print shop
a4, err := artwork.PDF(artwork.PDFOptions{}, brandkit.CardSheet(pages[0], pages[1])...) // to print and cut
```

- A design holds only what differs from the `Business`, so a new phone number reaches every paper.
- `Clean` (called by `Draw`) answers a wrong value with a `*FieldError`: the field and what is wrong with it.
- `SealKinds`, `SealShapes`, `PaperKinds`, `PaperStyles` and `CardSizes` are the options with labels, for a form.
- `LetterheadDOCX` is the letterhead as a Word file, `Paper.SignatureHTML` an email signature.
- A company seal must have a registration number, because company law commonly asks for the name and number on it. A
  business stamp doesn't. Drawing a seal proves nothing: let only trusted people make and download them.

## Letterheads

```go
head := brandkit.Header{Style: brandkit.Band, Color: "#1E0554", Color2: "#7A1E8C", Accent: "#F97316", Tagline: "Software for shops",
	Top: []string{brandkit.DetailPhone, brandkit.DetailEmail}, Mark: brandkit.MarkName, Corner: true}
pages, err := head.Draw(shop, "Proposal") // the empty first page and the one after it
docx, err := head.DOCX(shop, "Letter")    // to write in Word
sheet, err := head.Sheet(shop, "Proposal")
```

A `Sheet` goes on a page that is printed from the browser: `sheet.CSS(code)` in its `<style>`, and
`<article class="lh">{{.Sheet.Behind}}{{.Sheet.Head}}<div class="lh-in">…</div>{{.Sheet.Foot}}</article>` in the body.
On paper the first page has the head, the ones after it a small one, and all have the foot with the page numbers. Chrome,
Edge and Android print all of it; Firefox and Safari print the head and the foot once. `Preprinted` leaves room for paper
that has its own head.

## Seals that exist already

`brandkit.Seal{Kind: brandkit.PictureSeal, Picture: png, Size: 40}` is an uploaded one. `SealPicture` prepares the file: it
clears a white background, so the signature under it stays visible.

## Leaflets, posters and online posts

```go
item := brandkit.Item{Name: "Butter cake, 1 kg", Price: "Rs. 1,250", OldPrice: "Rs. 1,500", Photo: jpeg, Link: url}

ad := brandkit.NewAd(shop)
ad.Size, ad.Style = brandkit.A4, brandkit.BoldAd
ad.Headline, ad.Action = "Fresh from the oven at 7", "Order today"
page, err := ad.Draw(shop, item)
pdf, err := page.PDF(artwork.PDFOptions{Bleed: brandkit.Bleed}) // A5, A4 and A3
png, err := page.PNG(brandkit.AdDPI(ad.Size))                   // posts are 1080 pixels wide
```

- `AdSizes` and `AdStyles` are the options with labels. `Printed` tells paper from online posts.
- The item is read when the ad is drawn, so a new price reaches it. `PriceOf` is the price an ad shows: compare it with
  the one it showed at the last download to find prints that are out of date.
- Long words get smaller letters, then fewer lines. Online posts have no QR code, because they are read on the phone.
- A story keeps its top and bottom free, where apps put their own buttons.
- `Banner`, `RollUp` and `Billboard` have a `Width` and `Height` in centimetres. A side over 5 metres is drawn at a tenth of
  its size, which `Scale` tells: a PDF can't hold more, and print shops expect it.
- `Advice` says when a billboard has too many words, or when the photo is too small for the size.
- An offer is an `Item` with its discount as the `Price`, such as "20% off", and a `Code` or `Terms`. The terms are always
  printed.
- `Item.Text` is a sentence about the item, printed when the ad has no `Text`, except on billboards.
- `PicturePrompts` and `DesignPrompt` are texts to give another AI: for a photo to use in the ad, or for a whole design. `PicturePrompt` is one of them with its size and a wish of the user, for [pkg/ai/images](ai-images.md).

## Price lists

`brandkit.PriceList` is one A4 page with plans or packages side by side, what comes on top of the prices, how to reach the business and a QR code:

```go
page, err := brandkit.PriceList{
	Title: "Prices", Terms: "Tax is added.", QR: "https://example.com/start", QRText: "Scan to start",
	Plans: []brandkit.PricePlan{{Name: "Pro", Price: "Rs. 4,900", Period: "a month", Features: []string{"Two tills"}, Featured: true}},
}.Draw(shop)
pdf, err := page.PDF(artwork.PDFOptions{})
```

It holds up to nine plans. The letters get smaller when there is much to say, so nothing is ever cut off.

## Drawing something else

```go
p := artwork.New(210, 297) // millimetres
p.Fill(artwork.Rect(0, 0, 210, 60), "#9A3412")
p.Text("සිංහල, தமிழ், العربية", 20, 40, artwork.Style{Size: 24, Bold: true, Color: "#FFFFFF"})
y := p.Paragraph(long, 20, 80, 170, artwork.Style{Size: 11})
p.Image(photo, 20, y, 80, 60, artwork.Cover)
p.QR("https://example.com", 150, 240, 40, "#000000", "#FFFFFF")
pdf, err := p.PDF(artwork.PDFOptions{Title: "Leaflet", Bleed: 3})
```

- Text becomes shapes, so files look the same everywhere and need no fonts. Latin, Greek, Cyrillic, Sinhala, Tamil and
  Arabic letters are bundled (Noto, OFL licence); `Drawable` says whether a text can be drawn. The fonts add about 4 MB to
  a program that uses the package.
- The first problem is kept and returned when the page is saved, so drawing calls need no checks.
- Colours are RGB. Print shops convert them; ask for a proof when a colour must match exactly.
- `PDFOptions.Scale` makes the file of a large board smaller, such as 0.1 for one to ten.
