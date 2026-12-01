# QR Codes

`pkg/qrcode` draws QR codes for share links, app pairing, TOTP enrolment
and anything else a phone should scan. It draws them as SVG (crisp at any
size, small, safe to inline), as PNG, or as `data:` URIs for an `<img>` or a
JSON response.

```go
import "github.com/golaravel/golaravel/pkg/qrcode"

svg, err := qrcode.SVG("https://example.com/r/ABC123")          // <svg …>
uri, err := qrcode.DataURI(link, qrcode.Size(200))                // data:image/svg+xml;base64,…
png, err := qrcode.PNG(link, qrcode.Size(512))                    // []byte
pngURI, err := qrcode.PNGDataURI(link)                            // for clients without SVG
```

## Options

| Option | Default | Meaning |
|---|---|---|
| `Size(px)` | 256 | Width and height. SVG scales anyway; this is its default size. |
| `WithLevel(l)` | `Medium` | Error correction: `Low` 7%, `Medium` 15%, `Quartile` 25%, `High` 30% of the code may be damaged or covered (e.g. by a logo). |
| `Colors(dark, light)` | `#000000`, `#ffffff` | CSS hex (`#rgb` or `#rrggbb`). Keep a strong contrast. |
| `NoBorder()` | off | Drops the 4-module quiet zone; only on an already-light background. |

Content can be up to `qrcode.MaxContent` (2953) bytes; longer content and
bad colours are errors.

## Drawing it yourself

`qrcode.Matrix(content)` returns the modules as `[][]bool` (true = dark),
quiet zone included, for a native client that draws its own.

## Serving one

```go
http.HandleFunc("/me/referral-qr.svg", func(w http.ResponseWriter, r *http.Request) {
    svg, err := qrcode.SVG(referralLinkFor(r)) // built on the server
    if err != nil {
        http.Error(w, err.Error(), http.StatusUnprocessableEntity)
        return
    }
    w.Header().Set("Content-Type", "image/svg+xml")
    w.Header().Set("Cache-Control", "private, max-age=3600")
    w.Write([]byte(svg))
})
```

Only encode what you mean to: a QR endpoint that encodes any `text` lets
others make codes on your domain. Prefer building the content on the server
(a referral link from the signed-in user's code, say).
