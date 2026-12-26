# Panel themes

`pkg/paneltheme` describes how an admin panel or app looks, as plain data an app can store as JSON.

```go
preset, _ := paneltheme.Find("forest")   // a ready-made theme; Presets() lists them all
theme := preset.Theme
theme.Radius = paneltheme.Int(4)

theme, err := theme.Clean()              // checks what somebody typed; the error can be shown to them
theme = theme.Readable()                 // moves colours that are hard to read just far enough
png, err := theme.Picture(480, 300, paneltheme.Theme{}) // a small drawing of a panel in this theme
```

`Clean` answers a wrong value with a `*FieldError`: the field and what is wrong with it, to show beside the input.

Every field is optional. An empty one keeps the panel's own look, so a theme can be one colour.

## A theme written by an AI

```go
idea, err := paneltheme.Write(ctx, provider, paneltheme.Brief{
    Wishes:   "calm green for a tea shop, soft corners",
    Business: "Leaf & Cup",
    Primary:  "#166534", // the brand's colour, optional
})
// idea.Name, idea.Theme (clean and readable)
```

`provider` is any `ai.Provider`. Give it a metered one (`pkg/ai/credits`) to charge the call. A brief costs one call.
`ErrNoBrief`, `ErrDeclined` and `ErrNoTheme` say what went wrong; the provider's own errors are wrapped.

## Fonts

`Fonts` lists the fonts a theme can use, with TrueType files for weights 400, 600 and 700 on Google Fonts, for apps
that draw their own text. All are free to use under the SIL Open Font License.

## Seasonal looks

A `Season` is a decoration on top of any theme for some days: snow and lights at Christmas, lanterns at Vesak. It
changes no colour, font or shape, so the panel stays readable and keeps its own look.

```go
for _, s := range paneltheme.Seasons() { ... }      // in the order of the year
s, ok := paneltheme.FindSeason("christmas")
from, until, ok := s.Usual(time.Now())               // 1 to 28 December, this year or next
```

`Usual` answers false for the ones that follow the moon (Ramadan and Eid, Vesak, Deepavali): ask for their days.
`Effect` is what drifts behind the page and `Trim` what hangs below the top bar; `Effects` and `Trims` list what a client
has to draw. The dates are days in the account's own time zone.

GoFilament's `pkg/panelthemes` stores who uses which theme and gives users the screens to pick, change and create one.
