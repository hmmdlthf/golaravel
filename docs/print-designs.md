# Print designs

`pkg/printdesign` lets the users of an app choose what a printed document shows: which details, where, in what order, in
which words, how big, and what they add themselves (text, lines, spaces, QR codes).

The app describes a `Document`:

```go
var receipt = printdesign.Document{Key: "receipt", Label: "Till receipt",
	Sizes: []string{"Normal", "Large", "Huge"},
	Areas: []printdesign.Area{{Key: "top", Label: "Top", Own: true}, {Key: "bottom", Label: "Bottom", Own: true}},
	Fields: []printdesign.Field{
		{Key: "shop_name", Label: "Shop name", Area: "top", Style: printdesign.Style{Align: "center", Size: 2}},
		{Key: "tax_number", Label: "Tax number", Area: "top", Areas: []string{"bottom"}, Caption: "Tax No."},
	},
	Options: []printdesign.Option{{Key: "copies", Label: "Copies", Type: printdesign.Number, Min: 1, Max: 3, Default: "1"}},
}
```

A user's choice is a `Design`, which the app stores as JSON.

- `receipt.Standard()` is the design of someone who changed nothing.
- `receipt.Check(design)` says what is wrong with a design, in words for the user. Call it before saving.
- `receipt.Complete(saved)` makes a saved design fit the document as it is now. New fields start switched off, so what a
  user approved never changes by itself.
- `receipt.Show(design, "top")` is what to print there, in order. `b.With(value)` puts the caption before the value,
  `b.Roll()` is the style for `pkg/printing`, and `b.Own(roll)` prints the user's own blocks.

`Presets` are ready-made designs to start from. GoFilament's `pkg/printstudio` is the screen that edits all this, with a
preview.

`money.Words(1250.5, "LKR")` writes an amount in words, for invoices and cheques.

## Paper sizes

`PaperOptions` lets users choose the paper: ready sizes, or a width and height of their own, which are only asked for then
(`Option.When`). `Document.Paper` gives the choice back as a `printing.Paper`.

```go
Options: printdesign.PaperOptions("a4", "", nil),        // every sheet size
...
if p, ok := invoice.Paper(design); ok { css = p.CSS() }
```
