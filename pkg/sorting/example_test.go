package sorting_test

import (
	"fmt"

	"github.com/hmmdlthf/golaravel/pkg/sorting"
)

func ExampleSorter_Apply() {
	shop := sorting.Sorter{Fields: []sorting.Field{{Name: "category"}}}
	rules := sorting.Rules{
		Options: []sorting.Option{
			{Name: "Size", AtEnd: true, Values: []sorting.Value{{Value: "Small", Words: []string{"s"}}, {Value: "Medium", Words: []string{"m"}}}},
			{Name: "Colour", Values: []sorting.Value{{Value: "Black", Words: []string{"blk"}}, {Value: "White"}}},
		},
		Labels: []sorting.Label{{Words: []string{"tee"}, Set: map[string]string{"category": "Tees"}}},
	}
	if err := shop.Check(rules); err != nil {
		panic(err)
	}
	res := shop.Apply(rules, []sorting.Item{
		{ID: "1", Name: "Acid Tee - Blk - M"},
		{ID: "2", Name: "Acid Tee White S"},
		{ID: "3", Name: "Gift Card"},
	}, false)
	for _, g := range res.Groups {
		fmt.Println(g.Name, g.Options)
		for _, m := range g.Members {
			fmt.Println(" ", m.ID, m.Options)
		}
	}
	fmt.Println(res.Items[0].Set, res.Counts().Unknown)
	// Output:
	// Acid Tee [Size Colour]
	//   2 map[Colour:White Size:Small]
	//   1 map[Colour:Black Size:Medium]
	// map[category:Tees] 1
}
