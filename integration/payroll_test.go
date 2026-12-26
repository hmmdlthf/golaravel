package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payroll"
)

func TestPayrollStore(t *testing.T) {
	ctx := context.Background()
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			prefix := "itp" + suffix() + "_"
			t.Cleanup(func() { _, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + "payroll_records") })
			s, err := payroll.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(s.Migrate(ctx), s.Migrate(ctx)); err != nil {
				t.Fatal(err)
			}
			r := payroll.Record{Owner: "o", Kind: "k", ID: "1", Body: []byte(`{"a":"සිංහල"}`)}
			if err := s.Put(ctx, r); err != nil {
				t.Fatal(err)
			}
			if err := s.Put(ctx, r); !errors.Is(err, payroll.ErrConflict) {
				t.Errorf("added twice: %v", err)
			}
			r.Version = 1
			if err := s.Put(ctx, r); err != nil {
				t.Fatal(err)
			}
			if err := s.Put(ctx, r); !errors.Is(err, payroll.ErrConflict) {
				t.Errorf("changed an old version: %v", err)
			}
			got, err := s.Get(ctx, "o", "k", "1")
			if err != nil || got.Version != 2 || string(got.Body) != string(r.Body) {
				t.Errorf("got %+v, %v", got, err)
			}
			if _, err := s.Get(ctx, "other", "k", "1"); !errors.Is(err, payroll.ErrNotFound) {
				t.Errorf("another owner's: %v", err)
			}
			if list, err := s.List(ctx, "o", "k"); err != nil || len(list) != 1 {
				t.Errorf("list: %v %v", list, err)
			}
			if err := s.Delete(ctx, r); !errors.Is(err, payroll.ErrConflict) {
				t.Errorf("deleted an old version: %v", err)
			}
			if err := s.Delete(ctx, got); err != nil {
				t.Error(err)
			}
		})
	}
}
