# Page titles, icons and link previews

`pkg/seo` writes what search engines, browser tabs and messaging apps (WhatsApp, Facebook, iMessage, Slack) read from
a page's `<head>`.

```go
page := seo.Page{
	Title:       "Tom's Bakery: fresh bread in Kandy",
	Description: "Order bread and cakes online.",
	URL:         "https://toms.example/",
	SiteName:    "Tom's Bakery",
	Image:       "https://toms.example/share.jpg", ImageWidth: seo.ShareWidth, ImageHeight: seo.ShareHeight,
	Icon:        "/icon.png",
	Verify:      seo.Verification{Google: seo.Code(pasted)},
}
```

- `page.HTML()` gives the tags for a page you build yourself.
- `seo.Apply(doc, page)` puts them in a finished document, in place of the ones it has for the same things. Use it when
  the markup isn't yours: a customer's theme, or an index.html from a build. Empty fields change nothing.
- `seo.ShareImage(img, background)` makes the preview's picture: a 1200 × 630 JPEG. Wide pictures fill it; logos and
  square photos are shown whole on the background.
- `seo.Absolute(base, link)` makes a link absolute. Messaging apps ignore pictures with a relative address.
- `seo.Code(pasted)` reads an ownership code from the whole `<meta>` tag that Google and others tell people to copy.

## A Flutter app under several brands

`flutter.Options` takes two functions that run for each request, so one build shows each customer's own name, icon and
link preview, also to crawlers, which don't run the app:

```go
flutter.ServeWeb(r, flutter.Options{
	MountPath: "/app", FS: build, FallbackSPA: true, LoadingConfig: loading,
	PageUsing:    func(c *context.Context) seo.Page { return pageOf(c.Request.Host) },
	LoadingUsing: func(c *context.Context, cfg *flutter.LoadingConfig) { cfg.BrandName = nameOf(c.Request.Host) },
})
```

GoFilament panels do this by themselves when they have `BrandUsing`.
