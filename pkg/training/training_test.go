package training

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/records"
)

var lessons = []Lesson{
	{ID: "till", Title: "The till", Parts: []Part{{"Scan", "Scan it."}}, Questions: []Question{
		{ID: "pay", Ask: "How do they pay?", Options: []string{"Cash", "Any way"}, Right: 1, Why: "Read about cards."},
		{ID: "back", Ask: "And returns?", Options: []string{"Yes", "No"}}}},
	{ID: "stock", Title: "Stock", Parts: []Part{{"Count", "Count it."}}},
	{ID: "more", Title: "More", Parts: []Part{{"More", "More."}}, Optional: true},
}

func TestCheck(t *testing.T) {
	if err := Validate(lessons); err != nil {
		t.Fatal(err)
	}
	wrong := lessons[0].Check(map[string]int{"pay": 0})
	if wrong["pay"] != "Not quite. Read about cards." || wrong["back"] != "Choose an answer." {
		t.Fatal(wrong)
	}
	if wrong := lessons[0].Check(map[string]int{"pay": 1, "back": 0}); len(wrong) != 0 {
		t.Fatal(wrong)
	}
	err := Validate([]Lesson{{ID: "a b", Title: "x", Parts: []Part{{}}}, {ID: "b"},
		{ID: "c", Title: "x", Parts: []Part{{}}, Questions: []Question{{ID: "q", Ask: "?", Options: []string{"1", "2"}, Right: 2}}}})
	for _, want := range []string{`"a b"`, `"b": a title`, `question "q"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("no %s in %v", want, err)
		}
	}
}

func TestProgress(t *testing.T) {
	ctx := context.Background()
	tr := New(&records.MemoryStore{})
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	tr.now = func() time.Time { return day }
	p, err := tr.Finish(ctx, "acme", "sam", "till")
	if err != nil {
		t.Fatal(err)
	}
	if _, all := p.All(lessons); all {
		t.Error("one lesson is not all of them")
	}
	if done, of := p.Count(lessons); done != 1 || of != 2 {
		t.Error(done, of)
	}
	tr.now = func() time.Time { return day.AddDate(0, 0, 1) }
	if p, err = tr.Finish(ctx, "acme", "sam", "till"); err != nil || !p.Done["till"].Equal(day) {
		t.Error("the first time counts", p, err)
	}
	if p, err = tr.Finish(ctx, "acme", "sam", "stock"); err != nil {
		t.Fatal(err)
	}
	if at, all := p.All(lessons); !all || !at.Equal(day.AddDate(0, 0, 1)) {
		t.Error(at, all)
	}
	if _, all := p.All(nil); all {
		t.Error("there is nothing to finish")
	}
	if p, _ := tr.Progress(ctx, "other", "sam"); len(p.Done) != 0 {
		t.Error("another owner's", p)
	}
	if all, err := tr.Everyone(ctx, "acme"); err != nil || !all["sam"].Has("stock") || len(all) != 1 {
		t.Error(all, err)
	}
}

func TestFinishAtTheSameTime(t *testing.T) {
	ctx := context.Background()
	tr := New(&records.MemoryStore{})
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b", "c"} {
		wg.Go(func() {
			if _, err := tr.Finish(ctx, "acme", "sam", id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if p, _ := tr.Progress(ctx, "acme", "sam"); len(p.Done) != 3 {
		t.Error(p)
	}
}
