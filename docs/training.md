# Training 🎓 (`pkg/training`)

`pkg/training` teaches people your app in short lessons: a few minutes of reading, then questions that are asked until they are answered right. You write the lessons in Go; the package keeps who finished which.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/training` has a ready-made screen for it.

```go
var lessons = []training.Lesson{{
	ID: "till", Title: "The till", About: "Make a bill", Minutes: 3,
	Parts: []training.Part{{Title: "Scan or search", Text: "Scan the product, or type its name."}},
	Questions: []training.Question{{ID: "pay", Ask: "Can one bill be paid with cash and card?",
		Options: []string{"No", "Yes"}, Right: 1, Why: "Think of a customer who is short of cash."}},
}}

store, _ := training.NewSQLStore(db, database.Postgres) // one table, training
_ = store.Migrate(ctx)                                  // or copy its schema to a migration

t := training.New(store)
if wrong := lessons[0].Check(answers); len(wrong) == 0 { // wrong: what to say, by question
	p, err := t.Finish(ctx, owner, learner, "till")
	_, done := p.All(lessons)
}
```

- An owner is a company or a shop, a learner one of its people. `Everyone` gives the progress of all of them.
- A lesson's `ID` never changes. A lesson added later opens the training again, unless it is `Optional`.
- `Validate` finds mistakes in lessons. Call it in a test.
