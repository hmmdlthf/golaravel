# Receipts and tickets

`pkg/printing` builds what a business prints on a receipt printer: receipts, tickets, slips, reports.

```go
r := printing.NewRoll(80).Title("INV-7").          // 58 or 80 mm paper
	Image(logoURL).
	Text("Corner Shop", printing.Center, printing.Bold, printing.Large).
	Divider().
	Pair("Total LKR", "1,250.00", printing.Bold).
	Next().                                        // cut; the next receipt, such as a second copy
	Text("Shop copy", printing.Center)

page := r.HTML()
```

`page` prints two ways:

- **With the browser's dialog.** One page per receipt, as wide as the paper and as long as the content. The length is
  measured in the browser, because CSS has no "as long as needed".
- **Without a dialog, through [TraySpool](https://github.com/hmmdlthf/trayspool)**, a small app on the computer with the
  printer. The page holds its receipts as TraySpool documents, as JSON in `<script id="print-documents">`.
  `r.Documents()` returns the same. The GoFilament Flutter client's `Printing` class picks the way by itself.

A picture's address is in the document's `src`. The client that prints it loads the picture and puts it, in base64, in
`image`.

Styles: `Center`, `Right`, `Bold`, `Large` (2×), `Huge` (3×), `Invert` (white on black), `Strike` (crossed out).

`RollCSS` and `RollScript` give the page size to a page with a layout of its own. `BridgeScript` is JavaScript for a page
that builds its documents in the browser, such as a page of labels:

```js
const tray = await TraySpool.connect();   // null when the app is not there, or the site is not allowed
if (tray) await tray.print({id: 'labels-1', kind: 'label', printer: {role: 'label'}, data: doc});
```

## Ordinary printers

A till with an inkjet or laser printer prints on sheets. `Papers` has A4, A5 (also sideways), A6, B5, Letter, half letter
and Legal, `Sheet(width, height)` is any other size in millimetres:

```go
a5, _ := printing.PaperOf("a5")
r.On(a5)      // the receipt in the middle of an A5 page, one page per receipt
```

A page of your own takes `a5.CSS()` for its `@page` rule, and `a5.Scale()` for how much smaller a layout made for A4
prints. Sheets go through the print dialog: the page asks for the paper size, and the user picks the printer.
[Print designs](print-designs.md) can ask users for the paper with `printdesign.PaperOptions`.

## Rows on a roll: labels and price cards

`FlowScript` is JavaScript for a page that prints rows, one under the other. A page cannot choose the printer's paper, the
dialog does, so an `@page` size of one row wastes a whole sheet on every row when the paper is any larger. `RollFlow.css`
gives the style that fits the rows on whatever paper there is: one row on label-sized paper, as many as fit on longer
paper, the roll's gap apart.

```js
// <style id="page-size"></style> … <div class="roll-run"><div class="roll-row">…</div>…</div>
document.getElementById('page-size').textContent = RollFlow.css(100, 25, 3);   // width, height and gap in mm
```
