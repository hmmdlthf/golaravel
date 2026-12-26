# AI pictures (pkg/ai/images)

`pkg/ai/images` makes a picture from words and photos. It is provider-neutral, as [pkg/ai](ai.md) is for chat.

```go
maker, err := gemini.New(gemini.Config{APIKey: key}) // pkg/ai/images/gemini
pic, err := maker.Make(ctx, images.Request{
	Prompt: "The cake on a wooden table, soft daylight. Keep the cake exactly as in my photo.",
	Photos: [][]byte{photo}, // JPEG, PNG or WebP
	Width:  1600, Height: 1280, // the nearest shape and size the AI makes
})
// pic.Data is the picture; look at its real size before you use it
```

- `images.ErrRefused`: the AI would not make it. Other words may help. `images.ErrBusy`: try again later.
- A picture takes 10 to 60 seconds. `gemini.Config.Timeout` is 90 seconds unless you say otherwise.
- `images.Fake` stands in for the AI in tests, and remembers what it was asked.
- For another company's AI, implement `images.Maker` (one method).

## Charging for it

```go
meter, _ := credits.New(credits.Config{Store: store, Prices: credits.Claude().With(gemini.Prices())})
budget, _ := meter.Budget("pictures", maker.Model())
pic, err := images.Charged(maker, budget, tenantID).Make(ctx, req) // ai.ErrOverBudget without credits

about, _ := meter.Estimate(ctx, maker.Model(), gemini.Typical(maker.Model(), 1600, 1280)) // to show first
```

A refusal is not charged. `Usage` counts a picture as output tokens. Thinking and text cost less than a picture with
these models, so they are counted as the number of picture tokens they cost.

## Google's models

You need an API key of a Google AI account with billing; there is no free use of the image models. List prices read in
December 2026: `gemini-nano-banana-2.1` (the default) $0.034 for a picture of about 1,000 pixels and $0.050 for about
2,000. Check [Google's prices](https://ai.google.dev/gemini-api/docs/pricing) before you start.

Requests go to `generateContent` with `store: false`. Google puts an invisible SynthID mark into every picture.
