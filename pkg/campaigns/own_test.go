package campaigns

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
	_ "github.com/mattn/go-sqlite3"
)

func TestOwn(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	sqlStore, err := NewSQLStore(db, database.SQLite)
	if err == nil {
		err = sqlStore.Migrate(context.Background())
	}
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]records.Store{"memory": &records.MemoryStore{}, "sql": sqlStore} {
		t.Run(name, func(t *testing.T) { testOwn(t, New(store)) })
	}
}

func testOwn(t *testing.T, c *Campaigns) {
	ctx, now := context.Background(), time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { now = now.Add(time.Minute); return now }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shown := func(owner string) string {
		t.Helper()
		p, err := c.Page(ctx, owner)
		must(err)
		html, err := c.Shown(ctx, owner, p)
		must(err)
		return html
	}
	a, err := c.AddOwn(ctx, "o", " First ", "Nimal", "<p>1</p>")
	must(err)
	if a.Name != "First" || shown("o") != "" {
		t.Fatalf("shown before it is published: %+v", a)
	}
	b, err := c.AddOwn(ctx, "o", "Second", "", "<p>2</p>")
	must(err)
	must(c.Publish(ctx, "o", a.ID))
	must(c.Publish(ctx, "o", b.ID))
	if p, _ := c.Page(ctx, "o"); !p.On || shown("o") != "<p>2</p>" {
		t.Fatalf("published: %+v", p)
	}
	must(c.Publish(ctx, "o", a.ID)) // back
	if shown("o") != "<p>1</p>" {
		t.Fatal("can't go back")
	}
	if err := c.Publish(ctx, "other", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's page: %v", err)
	}
	var f *FieldError
	if err := c.DeleteOwn(ctx, "o", a.ID); !errors.As(err, &f) {
		t.Fatalf("deleted the one on show: %v", err)
	}
	for i := range MaxOwns + 2 {
		_, err := c.AddOwn(ctx, "o", fmt.Sprint("More ", i), "", "<p>x</p>")
		must(err)
	}
	list, err := c.Owns(ctx, "o")
	must(err)
	if len(list) != MaxOwns || list[len(list)-1].ID != a.ID || shown("o") != "<p>1</p>" {
		t.Fatalf("the oldest ones: %d, %+v", len(list), list[len(list)-1])
	}

	x, err := c.AddOwn(ctx, "p", "Theirs", "", "<p>t</p>")
	must(err)
	all, err := c.AllOwns(ctx)
	must(err)
	if len(all) != MaxOwns+1 || all[0].Owner != "p" || all[0].Shown || !all[len(all)-1].Shown {
		t.Fatalf("all: %d %+v", len(all), all[0])
	}
	if err := c.TakeDown(ctx, "o", a.ID, " ", false); !errors.As(err, &f) || f.Field != "reason" {
		t.Fatal(err)
	}
	must(c.TakeDown(ctx, "o", a.ID, "Not true", false))
	if p, _ := c.Page(ctx, "o"); shown("o") != "" || !p.On {
		t.Fatal("still there, or the link is dead")
	}
	if err := c.Publish(ctx, "o", a.ID); !errors.As(err, &f) {
		t.Fatalf("back again: %v", err)
	}
	must(c.Publish(ctx, "p", x.ID))
	must(c.TakeDown(ctx, "p", x.ID, "Bad words", true))
	y, err := c.AddOwn(ctx, "p", "Another", "", "<p>y</p>")
	must(err)
	if err := c.Publish(ctx, "p", y.ID); !errors.As(err, &f) {
		t.Fatalf("published while stopped: %v", err)
	}
	must(c.AllowOwn(ctx, "p"))
	must(c.Publish(ctx, "p", y.ID))
	if shown("p") != "<p>y</p>" {
		t.Fatal("allowed again")
	}
}

func TestPageParts(t *testing.T) {
	ctx, c := context.Background(), New(&records.MemoryStore{})
	if err := c.SavePage(ctx, "o", Page{Points: []Point{{" A ", "b"}, {}}}); err != nil {
		t.Fatal(err)
	}
	p, _ := c.Page(ctx, "o")
	if len(p.Points) != 1 || p.Points[0].Title != "A" {
		t.Fatalf("%+v", p)
	}
	var f *FieldError
	for field, bad := range map[string]Page{"points": {Points: []Point{{"", "b"}}}, "questions": {Questions: make([]Point, 0, 1)}, "photos": {Photos: make([]string, MaxPhotos+1)}} {
		if field == "questions" {
			for i := range MaxPoints + 1 {
				bad.Questions = append(bad.Questions, Point{Title: fmt.Sprint(i)})
			}
		}
		if err := c.SavePage(ctx, "x", bad); !errors.As(err, &f) || f.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}
