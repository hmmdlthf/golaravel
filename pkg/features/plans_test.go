package features_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/golaravel/golaravel/pkg/events"
	"github.com/golaravel/golaravel/pkg/features"
	"github.com/golaravel/golaravel/pkg/privacy"
)

type recorder struct{ last features.Changed }

func (r *recorder) Dispatch(_ string, p any) error { r.last = p.(features.Changed); return nil }

func TestPlanLayer(t *testing.T) {
	d := newDefs()
	pro := features.NewPlan("pro", "Pro",
		features.Val(d.branches, 10), features.Val(d.recurring, true), features.RawVal("tax.mode", "nonsense"))
	tenantPlans := map[string]string{"acme": "pro", "globex": "missing"}
	var lookups atomic.Int32
	plans := features.NewPlans(func(_ context.Context, tenant string) (string, error) {
		lookups.Add(1)
		return tenantPlans[tenant], nil
	}, pro)
	rec := &recorder{}
	m := features.NewInMemory(features.Options{Plans: plans, Events: rec})
	if err := m.Register(d.recurring, d.taxMode, d.branches, d.footer, d.theme); err != nil {
		t.Fatal(err)
	}
	if err := plans.Check(m); err == nil {
		t.Fatal("Check should catch the invalid tax.mode")
	}
	acme := privacy.WithTenantID(context.Background(), "acme")

	if v := d.branches.Value(acme); v != 10 {
		t.Fatalf("plan value: %d", v)
	}
	if src, _ := d.branches.Source(acme); src != features.FromPlan {
		t.Fatalf("source %s", src)
	}
	if !features.Enabled(acme, d.recurring) {
		t.Fatal("plan turns recurring on")
	}
	// an invalid plan value is ignored, not fatal
	if v := d.taxMode.Value(acme); v != "inclusive" {
		t.Fatalf("invalid plan value should fall back to the default: %s", v)
	}
	// a tenant override beats the plan; Reset goes back to the plan
	if err := d.branches.Set(acme, 25); err != nil {
		t.Fatal(err)
	}
	if v := d.branches.Value(acme); v != 25 {
		t.Fatalf("override: %d", v)
	}
	if err := d.branches.Reset(acme); err != nil {
		t.Fatal(err)
	}
	if rec.last.New != 10 || rec.last.Overridden || rec.last.Old != 25 {
		t.Fatalf("Changed after reset: %+v", rec.last)
	}
	if v := d.branches.Value(acme); v != 10 {
		t.Fatalf("after reset: %d", v)
	}

	all, err := m.All(acme)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		switch r.Key {
		case "branches.max":
			if r.Source != features.FromPlan || r.Plan != "pro" || r.Inherited != 10 || r.InheritedFrom != features.FromPlan || r.Overridden {
				t.Fatalf("resolved: %+v", r)
			}
		case "invoice.footer":
			if r.Source != features.FromDefault || r.InheritedFrom != features.FromDefault {
				t.Fatalf("resolved: %+v", r)
			}
		}
	}
	if pub, _ := m.Public(acme); pub["invoices.recurring"] != true {
		t.Fatalf("public: %v", pub)
	}

	// an unknown plan key or no plan: defaults
	globex := privacy.WithTenantID(context.Background(), "globex")
	if v := d.branches.Value(globex); v != 1 {
		t.Fatalf("unknown plan: %d", v)
	}
	if p, _ := m.Plan(acme); p != "pro" {
		t.Fatalf("plan %q", p)
	}

	// one plan lookup per request memo
	lookups.Store(0)
	memo := features.WithMemo(acme)
	for i := 0; i < 5; i++ {
		_ = d.branches.Value(memo)
		_, _ = m.All(memo)
	}
	if n := lookups.Load(); n != 1 {
		t.Fatalf("plan looked up %d times in one request", n)
	}

	// bypassed tenancy: defaults, no plan lookup
	if v := d.branches.Value(privacy.WithBypassTenancy(context.Background())); v != 1 {
		t.Fatalf("bypass: %d", v)
	}
	// Fake wins over the plan
	if v := d.branches.Value(features.Fake(acme, map[string]any{"branches.max": 3})); v != 3 {
		t.Fatalf("fake: %d", v)
	}
}

func TestPlanLookupFailsClosed(t *testing.T) {
	d := newDefs()
	boom := errors.New("db down")
	m := features.NewInMemory(features.Options{Events: events.NewDispatcher(),
		Plans: features.PlansFunc(func(context.Context, string) (string, map[string]any, error) { return "", nil, boom })})
	if err := m.Register(d.recurring, d.branches); err != nil {
		t.Fatal(err)
	}
	ctx := privacy.WithTenantID(context.Background(), "acme")
	if _, err := d.recurring.Get(ctx); !errors.Is(err, boom) {
		t.Fatalf("Get: %v", err)
	}
	if features.Enabled(ctx, d.recurring) {
		t.Fatal("a failed plan lookup turned a feature on")
	}
	if err := m.CheckPlanValues(map[string]any{"branches.max": 99}); !errors.Is(err, features.ErrInvalidValue) {
		t.Fatalf("out of range: %v", err)
	}
	if err := m.CheckPlanValues(map[string]any{"nope": 1}); !errors.Is(err, features.ErrUnknownFeature) {
		t.Fatalf("unknown: %v", err)
	}
}
