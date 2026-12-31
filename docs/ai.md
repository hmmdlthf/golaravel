# AI Providers & Token Budgets (pkg/ai)

`pkg/ai` is a small, provider-neutral interface for chat models. It has one method to implement, a registry of named providers, a Claude driver (`pkg/ai/anthropic`), a scripted `Fake` for tests, and a per-key daily token budget. `pkg/support` uses it for the AI support chat (see [Support Chat](./support-chat.md)); you can use it for anything else that needs a model.

Requests go through `pkg/http`, so the package adds no modules to `go.mod`.

> **Status of the Anthropic driver.** Its unit tests use a fake HTTP client. It was also run once against the live API with the default model: a plain reply and a tool round trip. The model returned no thinking blocks in that run, so passing thinking blocks back was not exercised live. To run it yourself: `GOLARAVEL_TEST_ANTHROPIC_LIVE=1 ANTHROPIC_API_KEY=... go test -run TestLive -v ./pkg/ai/anthropic/`.

---

## Key Capabilities

- **One interface**: `Provider.Complete(ctx, ai.Request) (*ai.Response, error)`.
- **Messages made of parts**: text, tool calls, tool results and provider-private (opaque) blocks.
- **Tool calling**: describe tools with a JSON Schema; the reply lists the calls the model wants to make.
- **Registry**: `ai.Register`, `ai.Use`, `ai.Get`, `ai.Default`.
- **Anthropic driver**: `anthropic.New(anthropic.Config{...})`.
- **Fake provider**: `ai.NewFake(...)` serves scripted replies and records the requests it got.
- **Token budgets**: `ai.NewMemoryBudget` and `ai.NewSQLBudget`, 200,000 tokens per key per UTC day by default.

---

## Registering a provider

```go
claude, err := anthropic.New(anthropic.Config{APIKey: os.Getenv("ANTHROPIC_API_KEY")})
if err != nil {
	log.Fatal(err)
}
ai.Register("anthropic", claude) // the first provider registered is the default

res, err := ai.Default().Complete(ctx, ai.Request{
	System:   "Answer in one sentence.",
	Messages: []ai.Message{ai.Text(ai.RoleUser, "What is a ticket?")},
})
if err != nil {
	return err
}
fmt.Println(res.Text, res.Usage.Total())
```

To make another registered provider the default, call `ai.Use("name")`. `ai.Get("name")` returns one by name, or `nil`.

`anthropic.Config`:

| Field | Default | Notes |
|---|---|---|
| `APIKey` | none, required | Sent as the `x-api-key` header. It is never put in an error string. |
| `Model` | `claude-sonnet-5-5` | |
| `BaseURL` | `https://api.anthropic.com` | Use it for a proxy or a test server. |
| `MaxTokens` | `4096` (`anthropic.DefaultMaxTokens`) | Used when `Request.MaxTokens` is 0. |
| `Timeout` | `60s` | Per call. |
| `Client` | `glhttp.NewClient()` | A `pkg/http` client; pass your own to share settings or to fake the network. |

A failed API call returns an `*anthropic.Error` with `Status`, `Type` and `Message`.

### Why the model stopped: `Response.StopReason`

`Response.StopReason` is the reason the provider gives, unchanged. The Anthropic driver fills it from `stop_reason`: `end_turn`, `tool_use`, `max_tokens`, `refusal`, and so on. It is empty when a provider reports none; the `Fake` leaves it empty unless the scripted response sets it.

Check it before you act on a reply. A reply that stopped at `max_tokens` was cut short: its text is incomplete and its tool calls may be missing arguments, so do not run them. A `refusal` reply should not be shown as an answer. `pkg/support` does both.

### Thinking blocks and `Response.Assistant`

With Claude Sonnet 5.5 the model may return short progress notes as thinking blocks. The driver keeps them as opaque parts (`ai.Part.Opaque`) and sends them back exactly as it received them. For this to work, a caller that continues a conversation after a tool call must append `res.Assistant` unchanged, never a message it rebuilt from `res.Text` and `res.ToolCalls`:

```go
res, _ := p.Complete(ctx, req)
for len(res.ToolCalls) > 0 {
	results := ai.Message{Role: ai.RoleUser}
	for _, tc := range res.ToolCalls {
		r := ai.ToolResult{CallID: tc.ID, Content: run(tc)}
		results.Parts = append(results.Parts, ai.Part{ToolResult: &r})
	}
	// res.Assistant goes back exactly as the provider returned it.
	req.Messages = append(req.Messages, res.Assistant, results)
	res, _ = p.Complete(ctx, req)
}
```

Set `IsError: true` on a `ToolResult` to tell the model a call failed (bad arguments, unknown tool). Never inspect or edit `Opaque` data.

---

## Testing with the fake

`ai.NewFake` serves replies in the order you queue them and never touches the network:

```go
fake := ai.NewFake(&ai.Response{Text: "Open Settings, then Users."})
ai.Register("test", fake)
defer ai.Reset() // empties the registry

res, _ := ai.Default().Complete(ctx, ai.Request{
	Messages: []ai.Message{ai.Text(ai.RoleUser, "Where do I add a user?")},
})
fmt.Println(res.Text)                                    // Open Settings, then Users.
fmt.Println(fake.Requests()[0].Messages[0].Parts[0].Text) // Where do I add a user?
```

- `fake.Push(resp)` queues another reply and `fake.FailNext(err)` queues an error for the next call.
- A reply with no `Assistant` gets one built from `Text` and `ToolCalls`.
- When the queue is empty, `Complete` returns an error.
- `fake.Requests()` returns copies of every request received, so a test can check the system text, the history and the tools sent.

For the support chat you can skip the registry: `svc.SetProvider(fake)`.

---

## Token budgets

A `Budget` caps how many tokens a key (usually a tenant) may spend per UTC day:

```go
type Budget interface {
	Allow(ctx context.Context, key string) error // ai.ErrOverBudget once the key has spent its limit
	Spend(ctx context.Context, key string, u ai.Usage) error
}
```

Call `Allow` before a provider call and `Spend` with `res.Usage` after it. The support service does both for you once you call `svc.SetBudget(budget)`; it uses the ticket's tenant ID as the key, or `"app"` when the ticket has none.

The check happens before a call, so the call that crosses the limit is allowed to finish and later calls are refused. Spend is not rolled back.

### Memory

```go
budget := ai.NewMemoryBudget(ai.FixedLimit(1000))
_ = budget.Spend(ctx, "tenant-1", ai.Usage{InputTokens: 700, OutputTokens: 300})
budget.Allow(ctx, "tenant-1") // ai.ErrOverBudget
budget.Allow(ctx, "tenant-2") // nil
```

Counts live in the process: they are lost on restart and not shared between processes. `Used(ctx, key)` returns today's spend.

### SQL

```go
budget, err := ai.NewSQLBudget(db, database.SQLite, func(key string) int {
	if key == "big-customer" {
		return 0 // 0 = unlimited
	}
	return 50_000
})
if err != nil {
	return err
}
if err := budget.Migrate(ctx); err != nil { // creates ai_usage if missing
	return err
}
```

One row per key and day in `<prefix>ai_usage`; every process that uses the database shares it, and concurrent spenders never lose tokens. An optional last argument is a table-name prefix. It goes through `database.Dialect` and runs in the integration tests on SQLite, MySQL and PostgreSQL. With several SQLite connections, set a busy timeout (for example `?_busy_timeout=5000`).

### Choosing the limit

- Default: `nil` as the limit gives `ai.FixedLimit(ai.DefaultDailyTokens)`, which is 200,000 tokens per key per UTC day.
- `ai.FixedLimit(n)` gives every key the same limit.
- Any `func(key string) int` works, for example one that looks up the tenant's plan.
- **Unlimited**: a limit of 0 means unlimited. Return 0 for a key, or use `ai.FixedLimit(0)` for everyone.

### Several budgets, and credits

`ai.Budgets(a, b)` is several budgets as one: all must allow a call, and each records it. To sell AI use instead of
only capping it, see [AI credits](./ai-credits.md), whose `Budget` fits everywhere this one does.

`Usage` counts tokens served by or written to the provider's prompt cache apart (`CacheReadTokens`,
`CacheWriteTokens`), because they cost different prices. `Total()` includes them.

---

## Product texts and photo prompts

`pkg/ai/describe` writes a product's description and its title and description for search engines:

```go
texts, err := describe.Write(ctx, provider, describe.Item{
	Name:  "Clay pot, 2 litres",
	Facts: []describe.Fact{{Label: "Colour", Value: "Terracotta"}},
	Notes: "handmade in Kandy", // rough notes, or the text to improve
})
```

The model is told to use only those facts. It can still be wrong, so let a person read the texts before they are published. A small model is enough: the call is one short request. Errors to handle: `describe.ErrNoName`, `describe.ErrDeclined`, `describe.ErrNoText` and those of the provider, such as `ai.ErrOverBudget`.

`describe.Advertise` writes the headline and text of a leaflet, poster or post from the same `Item`. Pass the words you already have to get another idea:

```go
words, err := describe.Advertise(ctx, provider, item, "Fresh today") // words.Headline, words.Text
```

`pkg/ai/photoprompt` builds a prompt for an image AI from a `Style` and the product. It is a template, so it costs nothing:

```go
prompt := photoprompt.Build(photoprompt.Style{
	Key: "table", Name: "Family table",
	Scene:      "The product on a dark wooden table, ready to share.",
	Background: "A plain wall in {background}, softly out of focus.",
}, photoprompt.Subject{Name: "Clay pot", Description: texts.Description}, photoprompt.Look{
	Colors: map[string]string{"background": "#fffaf2"},
	Width: 1600, Height: 1600,
})
```

`{background}` is replaced with the shop's colour. `Style.Check("background", "accent")` finds misspelt ones in a test.

---

## Changing a long text on request

`pkg/ai/revise` changes an agreement, a policy or another long text the way its owner asks in their own words, and leaves
the rest as it is: the AI names the passages to replace instead of writing the text again.

```go
res, err := revise.Text(ctx, provider, revise.Request{
	Title: "Reseller agreement",
	Text:  body, // Markdown, with names such as {{partner.name}} that are filled in later
	Ask:   "Make the notice period 60 days and add a part about training",
	Marks: []string{"partner.name", "tier.discount"}, // the names it may use
})
// res.Text, res.Summary (what changed, for the owner), res.Gone (names the new text no longer has)
```

- A passage that isn't in the text exactly once, or a `{{name}}` you didn't list, is sent back to the AI, up to three
  times in all. Then the error is `revise.ErrFailed` and nothing changes.
- An empty `Text` writes a new document.
- Show the result to a person before you use it.
- `revise.Prompt(req)` is the same wish as a text to paste into any AI app.
- Give the provider a timeout of a few minutes: a long text takes a while.

## Writing a custom provider

Anything with a `Complete` method is a provider:

```go
type echo struct{}

func (echo) Complete(_ context.Context, req ai.Request) (*ai.Response, error) {
	last := req.Messages[len(req.Messages)-1]
	var text strings.Builder
	for _, p := range last.Parts {
		text.WriteString(p.Text)
	}
	return &ai.Response{
		Text:      "You said: " + text.String(),
		Assistant: ai.Text(ai.RoleAssistant, "You said: "+text.String()),
		Usage:     ai.Usage{InputTokens: len(text.String()), OutputTokens: len(text.String())},
	}, nil
}

ai.Register("echo", echo{})
```

Rules for a driver:

- Fill `Response.Assistant` with the whole assistant turn in the model's original block order (text, tool calls, opaque blocks). Callers append it to the history as is. Also fill `Text` and `ToolCalls` for convenience.
- Fill `Usage` so budgets work.
- Fill `StopReason` with the service's own value when it reports one.
- Return an error for a failed call; do not put the API key in it.
- Map `Request.System`, `Messages`, `Tools` (each `Schema` is a JSON Schema object) and `MaxTokens` to your service. `Part.Opaque`, when set, belongs to the provider that produced it.
- To hand over the text while the model writes it, also implement `ai.Streamer`: `Stream(ctx, req, onText)` is `Complete` that calls `onText` with each new piece. `ai.Stream(ctx, provider, req, onText)` works with any provider; one without `Stream` hands its text over in one piece at the end. The Anthropic provider and `ai.NewFake` stream.
- Use `pkg/http` for the network call so the app's mocking and retry tools work.

The examples on this page are compiled, and run where they have output, by `go test ./pkg/ai/...` (`pkg/ai/example_test.go`).
