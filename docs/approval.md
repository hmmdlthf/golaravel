# Approval stages ✅ (`pkg/approval`)

`pkg/approval` lets people say yes before something happens: a quotation goes to a customer, a bill is paid, a discount is given. The owner chooses how many stages there are, which roles approve each one, and from which amount or discount a stage is needed.

```go
flow := approval.Flow{Stages: []approval.Stage{
	{Name: "Sales manager", Roles: []string{"MANAGER"}},
	{Name: "Finance", Roles: []string{"ACCOUNTANT"}, Amount: 100_000_00, Discount: 20},
}}
err := flow.Check() // says what is wrong, for the person who typed it

run := flow.Start(kamal, approval.Subject{Amount: 250_000_00, Discount: 5})
err = run.Approve(nimal, "Looks good", time.Now()) // stage 1
run.State()                                        // waiting: run.Next() is Finance
```

- Stages are done in order, and the last one has the final say. Any one person with a role of the stage can approve it.
- A stage with an `Amount` or a `Discount` is only needed from there on. With both, one of them is enough.
- Nobody approves what they asked for themselves (`ErrOwn`). `Person.Owner` may, and may approve every stage: in a business of one person nobody else could.
- `Return` sends it back with a reason. Start a new `Run` after the change, and after every other change of what was approved.
- A `Run` keeps the stages it started with, so changing the `Flow` doesn't move the goalposts of what is waiting.

Nothing is stored: a `Flow` and a `Run` are plain values that turn into JSON. [`pkg/quotes`](./quotes.md) uses them this way.
