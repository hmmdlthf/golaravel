package campaigns

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/records"
)

func TestCampaigns(t *testing.T) {
	ctx := context.Background()
	c := New(&records.MemoryStore{})
	a, err := c.Save(ctx, "o", Campaign{Name: " Christmas post! ", Where: "Facebook"})
	if err != nil || a.Code != "christmas-post" {
		t.Fatalf("save: %+v %v", a, err)
	}
	b, err := c.Save(ctx, "o", Campaign{Name: "Christmas Post"})
	if err != nil || b.Code != "christmas-post-2" {
		t.Fatalf("same name: %+v %v", b, err)
	}
	if e, err := c.Save(ctx, "accents", Campaign{Name: "Leaflet for cafés"}); err != nil || e.Code != "leaflet-for-cafes" {
		t.Fatal(e, err)
	}
	s, err := c.Save(ctx, "o", Campaign{Name: "නත්තල්"})
	if err != nil || len(s.Code) != 6 {
		t.Fatalf("Sinhala: %+v %v", s, err)
	}
	a.Name, a.Code = "Renamed", "other"
	if a, err = c.Save(ctx, "o", *a); err != nil || a.Code != "christmas-post" {
		t.Fatalf("a link changed: %+v %v", a, err)
	}
	if x, err := c.ByCode(ctx, "o", "Christmas-Post"); err != nil || x.ID != a.ID {
		t.Fatalf("by code: %+v %v", x, err)
	}
	if _, err := c.ByCode(ctx, "other", "christmas-post"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's link: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := c.Count(ctx, "o", a.ID, Opened); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	n, err := c.Counts(ctx, "o")
	if err != nil || n[a.ID][Opened] != 8 {
		t.Fatalf("counts: %v %v", n, err)
	}
	if err := c.Delete(ctx, "o", a.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ = c.Counts(ctx, "o"); len(n) != 0 {
		t.Fatalf("counts of a deleted one: %v", n)
	}
	var f *FieldError
	if _, err := c.Save(ctx, "o", Campaign{}); !errors.As(err, &f) || f.Field != "name" {
		t.Fatalf("no name: %v", err)
	}
}

func TestPage(t *testing.T) {
	ctx := context.Background()
	c := New(&records.MemoryStore{})
	p, err := c.Page(ctx, "o")
	if err != nil || p.On {
		t.Fatalf("a new page: %+v %v", p, err)
	}
	stale := p
	p.On, p.Headline = true, "Hello"
	if err := c.SavePage(ctx, "o", p); err != nil {
		t.Fatal(err)
	}
	if err := c.SavePage(ctx, "o", stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("an old copy: %v", err)
	}
	if p, _ = c.Page(ctx, "o"); !p.On || p.Headline != "Hello" {
		t.Fatalf("page: %+v", p)
	}
}
