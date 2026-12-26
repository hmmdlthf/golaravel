package saleskit

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/database"
	_ "github.com/mattn/go-sqlite3"
)

func TestKit(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	store, err := NewSQLStore(db, database.SQLite, "app_")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	k := New(store)
	first, err := k.Save(ctx, "a", Message{Title: " Hello ", Text: "See {link}\r\n"})
	if err != nil || first.ID == "" || first.Title != "Hello" || first.Text != "See {link}" {
		t.Fatalf("saved %+v, %v", first, err)
	}
	if _, err := k.Save(ctx, "a", Message{Title: "Second", Text: "Text"}); err != nil {
		t.Fatal(err)
	}
	list, err := k.Messages(ctx, "a")
	if err != nil || len(list) != 2 || list[0].ID != first.ID {
		t.Fatalf("list %+v, %v", list, err)
	}
	if list, _ := k.Messages(ctx, "b"); len(list) != 0 {
		t.Errorf("another owner sees %+v", list)
	}
	if _, err := k.Message(ctx, "b", first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner reads: %v", err)
	}
	if err := k.Delete(ctx, "b", first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner deletes: %v", err)
	}

	mine, theirs := list[0], list[0]
	mine.Text = "Mine"
	if _, err := k.Save(ctx, "a", mine); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Save(ctx, "a", theirs); !errors.Is(err, ErrConflict) {
		t.Errorf("an old copy was saved: %v", err)
	}
	if _, err := k.Save(ctx, "a", Message{ID: "x", Title: "t", Text: "t"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a made-up id: %v", err)
	}
	if err := k.Delete(ctx, "a", first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := k.Messages(ctx, "a"); len(list) != 1 {
		t.Errorf("after deleting: %+v", list)
	}
	for field, m := range map[string]Message{"title": {Text: "x"}, "text": {Title: "x"}, "note": {Title: "x", Text: "x", Note: strings.Repeat("n", 201)}} {
		var f *FieldError
		if _, err := k.Save(ctx, "a", m); !errors.As(err, &f) || f.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestFill(t *testing.T) {
	values := map[string]string{"app": "GoPOS", "link": "https://example.com", "price": ""}
	got := Fill("Try {app}.\nFrom {price}.\n\n{link} {nmae}", values)
	if want := "Try GoPOS.\n\nhttps://example.com {nmae}"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Unknown("{nmae} {app} {nmae} {Name}", values); !slices.Equal(got, []string{"{nmae}"}) {
		t.Errorf("unknown %v", got)
	}
	// what goes with it is one empty line
	if got := Fill("Hello!\n\nPass it on:\n\n{link}\n\nThank you", map[string]string{"link": ""}); got != "Hello!\n\nPass it on:\n\nThank you" {
		t.Errorf("%q", got)
	}
	if got := Fill("Hello!\n\n\nBye", nil); got != "Hello!\n\n\nBye" {
		t.Errorf("%q", got)
	}
}
