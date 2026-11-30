package features

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
)

// Plans
//
// A plan (or edition) sets values for a group of tenants: everyone on
// "pro" gets MaxBranches 10 and RecurringInvoices on. A value resolves as
//
//	tenant override ?? plan value ?? code default
//
// so a super admin can still grant one tenant more than its plan, and
// Reset puts a tenant back on its plan's value.
//
// Which plan a tenant is on, and what each plan sets, comes from
// Options.Plans. Plans defined in code use NewPlans; plans kept in a
// database (a SaaS billing module) implement the Plans interface.

// Plans says which plan a tenant is on and what it sets.
type Plans interface {
	// PlanFor returns the tenant's plan key ("" when it has none) and the
	// values the plan sets, feature key → value. Values are checked like
	// Set; invalid ones and keys of unregistered features are ignored.
	PlanFor(ctx context.Context, tenant string) (plan string, values map[string]any, err error)
}

// PlansFunc adapts a function to Plans.
type PlansFunc func(ctx context.Context, tenant string) (string, map[string]any, error)

// PlanFor calls f.
func (f PlansFunc) PlanFor(ctx context.Context, tenant string) (string, map[string]any, error) {
	return f(ctx, tenant)
}

// Source says where a resolved value came from.
type Source string

const (
	// FromTenant is the tenant's own value (an override, or a Fake).
	FromTenant Source = "tenant"
	// FromPlan is the value the tenant's plan sets.
	FromPlan Source = "plan"
	// FromDefault is the code default.
	FromDefault Source = "default"
)

// Plan is a plan defined in code.
type Plan struct {
	Key   string
	Label string
	vals  map[string]any
}

// PlanValue is one feature value of a plan. Build it with Val.
type PlanValue struct {
	key string
	v   any
}

// Val is a typed plan value: features.Val(MaxBranches, 10).
func Val[T any](f *Feature[T], v T) PlanValue { return PlanValue{key: f.meta.Key, v: v} }

// RawVal is a plan value by key, for values read from configuration.
func RawVal(key string, v any) PlanValue { return PlanValue{key: key, v: v} }

// NewPlan returns a plan setting the given values.
func NewPlan(key, label string, values ...PlanValue) *Plan {
	p := &Plan{Key: key, Label: label, vals: map[string]any{}}
	for _, v := range values {
		p.vals[v.key] = v.v
	}
	return p
}

// Values returns a copy of the values the plan sets.
func (p *Plan) Values() map[string]any { return maps.Clone(p.vals) }

// CodePlans is a Plans of plans defined in code, with the app saying which
// plan each tenant is on.
type CodePlans struct {
	plans      map[string]*Plan
	order      []string
	tenantPlan func(ctx context.Context, tenant string) (string, error)
}

// NewPlans returns plans defined in code. tenantPlan returns a tenant's
// plan key ("" for none), for example from the tenants table. A key no
// plan is defined under counts as no plan.
func NewPlans(tenantPlan func(ctx context.Context, tenant string) (string, error), plans ...*Plan) *CodePlans {
	c := &CodePlans{plans: map[string]*Plan{}, tenantPlan: tenantPlan}
	for _, p := range plans {
		if _, dup := c.plans[p.Key]; !dup {
			c.order = append(c.order, p.Key)
		}
		c.plans[p.Key] = p
	}
	return c
}

// PlanFor implements Plans.
func (c *CodePlans) PlanFor(ctx context.Context, tenant string) (string, map[string]any, error) {
	if c.tenantPlan == nil {
		return "", nil, nil
	}
	key, err := c.tenantPlan(ctx, tenant)
	if err != nil || key == "" {
		return "", nil, err
	}
	p, ok := c.plans[key]
	if !ok {
		return "", nil, nil
	}
	return key, p.vals, nil
}

// Plans lists the plans in the order given.
func (c *CodePlans) Plans() []*Plan {
	out := make([]*Plan, 0, len(c.order))
	for _, k := range c.order {
		out = append(out, c.plans[k])
	}
	return out
}

// Check validates every plan's values against the features registered
// with m: unknown keys and invalid values are errors. Call it at startup
// so a typo in a plan fails loudly instead of being ignored.
func (c *CodePlans) Check(m *Manager) error {
	for _, k := range c.order {
		if err := m.CheckPlanValues(c.plans[k].vals); err != nil {
			return fmt.Errorf("features: plan %s: %w", k, err)
		}
	}
	return nil
}

// CheckPlanValues validates plan values against the registered features,
// for a plan editor or a startup check.
func (m *Manager) CheckPlanValues(values map[string]any) error {
	keys := slices.Collect(maps.Keys(values))
	sort.Strings(keys)
	for _, key := range keys {
		d, err := m.definition(key)
		if err != nil {
			return err
		}
		if _, err := d.encode(values[key]); err != nil {
			return err
		}
	}
	return nil
}

// planLayer is a tenant's plan with its values encoded.
type planLayer struct {
	plan string
	vals map[string]string
}

// Plan returns the active tenant's plan key, "" when it has none or no
// Options.Plans is set.
func (m *Manager) Plan(ctx context.Context) (string, error) {
	pl, err := m.planLayer(ctx)
	return pl.plan, err
}

// planLayer loads the active tenant's plan once per request memo.
func (m *Manager) planLayer(ctx context.Context) (planLayer, error) {
	if m.plans == nil {
		return planLayer{}, nil
	}
	t, ok, err := tenant(ctx)
	if err != nil || !ok {
		return planLayer{}, err
	}
	mm := memoFrom(ctx)
	if mm != nil {
		mm.mu.Lock()
		pl, hit := mm.plans[memoKey{m, t}]
		mm.mu.Unlock()
		if hit {
			return pl, nil
		}
	}
	plan, values, err := m.plans.PlanFor(ctx, t)
	if err != nil {
		return planLayer{}, fmt.Errorf("features: plan of tenant %s: %w", t, err)
	}
	pl := planLayer{plan: plan, vals: make(map[string]string, len(values))}
	for key, v := range values {
		d := m.lookup(key)
		if d == nil {
			continue // a feature of another manager, or removed
		}
		raw, err := d.encode(v)
		if err != nil {
			m.log.WarnContext(ctx, "features: plan value is invalid, ignoring it",
				"plan", plan, "key", key, "tenant", t, "error", err)
			continue
		}
		pl.vals[key] = string(raw)
	}
	if mm != nil {
		mm.mu.Lock()
		mm.plans[memoKey{m, t}] = pl
		mm.mu.Unlock()
	}
	return pl, nil
}

// inherited is d's value without the tenant's own: the plan's, or the
// default.
func (m *Manager) inherited(ctx context.Context, d Definition, pl planLayer) (any, Source) {
	if raw, ok := pl.vals[d.Meta().Key]; ok {
		if v, err := d.decode([]byte(raw)); err == nil {
			return v, FromPlan
		}
	}
	return d.defaultValue(), FromDefault
}
