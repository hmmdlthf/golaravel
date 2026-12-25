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
