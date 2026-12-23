# Sorting a List with Rules (pkg/sorting)

`pkg/sorting` puts a long list of named things in order. An import often has "Acid Tee Black S", "Acid Tee Blk M" and "ACID TEE - WHITE - L" as three things; with a few rules they become one group, Acid Tee, in Size and Colour, with a category and a brand.

The rules are data, not code. People can read and change them, `Check` refuses the ones that make no sense, and `Apply` changes nothing: it returns what would happen, so it is the preview too. An AI can write the rules from a sample of the names, so a list of any length costs one to three calls.

## Rules

```go
shop := sorting.Sorter{Fields: []sorting.Field{
	{Name: "category"}, {Name: "subcategory", Within: "category"}, {Name: "brand"},
}}
if err := shop.Check(rules); err != nil { // sorting.Problems: one sentence each
	return err
}
result := shop.Apply(rules, items, false)
```

| Part of `Rules` | What it does |
|---|---|
| `Options` | What the things in a group differ in, at most `Sorter.MaxOptions` (3). `Values` lists the choices and how each is written, `Units` finds amounts ("250ml"), `Numbers` finds bare numbers in a range. `AtEnd` is for letters and ordinary words, such as S and M, that only count at the end of a name. |
| `Remove` | Words that belong in no name, such as "new stock". |
| `Labels` | Words that put a name under values of the app's fields. For each field the first match wins. |
| `Exceptions` | Single names decided by hand: left alone, or put in a group. |

Words are compared whole, without upper and lower case or punctuation, and longer ones win: "navy blue" isn't "blue". Any script works.

## What comes out

`Result.Groups` has the groups with their members and options; `Result.Items` has every item with the fields to set, and a `Note` where the rules weren't sure. `Result.Counts()` sums it up.

- Names that are the same without their options become a group, from two members up. An option they all share stays in the name: "Polo Black" in S and M.
- Left alone with a note: a name with two colours, a second one with the same options, one without a size among others that have one.
- Items that are in a group already say so with `Item.In`. New items that belong to it come back as a group with `Into` set.
- Fields that hold something are only changed with `replace`. A field with `Within` is only set where that field ends up with the same label's value, so no subcategory lands in another category.

Applying the result, and undoing it, is up to the app. Keep what each item had (`Was` has the replaced fields).

## Rules written by an AI

```go
p := sorting.Proposer{Sorter: shop, Provider: provider, About: "Products of a clothing shop."}
proposal, err := p.Propose(ctx, items, map[string][]string{"category": categories}, "")
```

`Propose` sends the most common words, up to 300 sample names (`Sample`) and the values the fields have now. Nothing else about the items leaves the app. The AI sees what its rules do and may correct them, up to `MaxCalls` (3) calls. The best try is returned, also when a later call fails, for example with `ai.ErrOverBudget`. Rules that `Check` refuses never come back.

Names from an import are untrusted text. The AI can only answer with rules, and rules can only group names and set the fields you listed; still, show the result to a person before you apply it.

Any `ai.Provider` works (see [AI Providers & Token Budgets](./ai.md)). Rules can be long, so give the provider a `Timeout` of a few minutes.
