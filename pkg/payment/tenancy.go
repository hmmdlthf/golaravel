package payment

import (
	"context"
	"time"

	"github.com/golaravel/golaravel/pkg/privacy"
)

// Tenancy
//
// With Options.Tenancy on, every gateway, payment, saved method and
// subscription belongs to one tenant (TenantID), or to the platform (an
// empty TenantID): the application's own billing. Each call works in the
// scope its context names, and fails closed:
//
//   - ForPlatform(ctx): the platform's own records;
//   - privacy.WithTenantID(ctx, id): that tenant's records;
//   - privacy.WithBypassTenancy(ctx): reads see every tenant (a super admin
//     screen); new gateways need a concrete scope;
//   - none of these: privacy.ErrTenantMissing.
//
// A record outside the scope answers ErrNotFound, never "forbidden", so ids
// of other tenants cannot be probed. Webhooks, return visits and the
// billing run take the scope from the record they touch, not the request.
//
// With Tenancy off (the default) every record is the platform's and the
// context is not consulted.

type scopeKey struct{}

type scopeValue struct{ tenant string }

// ForPlatform scopes payment calls to the platform's own records (an empty
// TenantID), whatever tenant the context carries.
func ForPlatform(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, scopeValue{""})
}

// ForTenant scopes payment calls to one tenant's records. It is the same as
// privacy.WithTenantID, but also wins over a bypass in the context.
func ForTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, scopeKey{}, scopeValue{tenantID})
}

// scope is the tenant a call works in; all means every tenant (reads only).
type scope struct {
	tenant string
	all    bool
}

func (m *Manager) scope(ctx context.Context) (scope, error) {
	if !m.tenancy {
		return scope{}, nil
	}
	if v, ok := ctx.Value(scopeKey{}).(scopeValue); ok {
		return scope{tenant: v.tenant}, nil
	}
	if privacy.IsTenancyBypassed(ctx) {
		return scope{all: true}, nil
	}
	if t, ok := privacy.TenantFromContext(ctx); ok {
		return scope{tenant: t}, nil
	}
	return scope{}, privacy.ErrTenantMissing
}

func (s scope) owns(tenant string) bool { return s.all || s.tenant == tenant }

// Tenancy reports whether payments are kept per tenant.
func (m *Manager) Tenancy() bool { return m.tenancy }

// recordScope is the context for work on a record found by its id alone (a
// return visit, a webhook): scoped to the record's tenant. A request that
// names a different tenant (another store's domain) does not see it.
func (m *Manager) recordScope(ctx context.Context, tenant string) (context.Context, error) {
	if !m.tenancy {
		return ctx, nil
	}
	if v, ok := ctx.Value(scopeKey{}).(scopeValue); ok && v.tenant != tenant {
		return nil, ErrNotFound
	}
	if t, ok := privacy.TenantFromContext(ctx); ok && t != tenant && !privacy.IsTenancyBypassed(ctx) {
		return nil, ErrNotFound
	}
	return ForTenant(ctx, tenant), nil
}

// scopeOfID scopes ctx to the tenant owning a payment, method or
// subscription id.
func (m *Manager) scopeOfID(ctx context.Context, id string) (context.Context, error) {
	if !m.tenancy {
		return ctx, nil
	}
	var tenant string
	switch Kind(id) {
	case "method":
		pm, err := m.raw.Method(ctx, id)
		if err != nil {
			return nil, err
		}
		tenant = pm.TenantID
	case "subscription":
		sub, err := m.raw.Subscription(ctx, id)
		if err != nil {
			return nil, err
		}
		tenant = sub.TenantID
	default:
		p, err := m.raw.Payment(ctx, id)
		if err != nil {
			return nil, err
		}
		tenant = p.TenantID
	}
	return m.recordScope(ctx, tenant)
}

// scopeOfGateway scopes ctx to the tenant owning a gateway.
func (m *Manager) scopeOfGateway(ctx context.Context, gatewayID string) (context.Context, error) {
	if !m.tenancy {
		return ctx, nil
	}
	g, err := m.raw.Gateway(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	return m.recordScope(ctx, g.TenantID)
}

// scopedStore enforces the call's scope on every store access, so no code
// path of the manager can reach another tenant's records.
type scopedStore struct {
	m   *Manager
	raw Store
}

func (s *scopedStore) check(ctx context.Context, tenant string) error {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return err
	}
	if !sc.owns(tenant) {
		return ErrNotFound
	}
	return nil
}

// create checks a new record's tenant: it must be the call's scope (a
// bypass scope accepts the tenant the manager set from the gateway).
func (s *scopedStore) create(ctx context.Context, tenant string) error {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return err
	}
	if !sc.all && sc.tenant != tenant {
		return privacy.ErrTenantMismatch
	}
	return nil
}

func (s *scopedStore) SaveGateway(ctx context.Context, g *GatewayConfig) error {
	if err := s.create(ctx, g.TenantID); err != nil {
		return err
	}
	if old, err := s.raw.Gateway(ctx, g.ID); err == nil && old.TenantID != g.TenantID {
		return privacy.ErrTenantMismatch
	}
	return s.raw.SaveGateway(ctx, g)
}

func (s *scopedStore) DeleteGateway(ctx context.Context, id string) error {
	if _, err := s.Gateway(ctx, id); err != nil {
		return err
	}
	return s.raw.DeleteGateway(ctx, id)
}

func (s *scopedStore) Gateway(ctx context.Context, id string) (*GatewayConfig, error) {
	g, err := s.raw.Gateway(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, g.TenantID); err != nil {
		return nil, err
	}
	g.normalize()
	return g, nil
}

func (s *scopedStore) Gateways(ctx context.Context) ([]*GatewayConfig, error) {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.raw.Gateways(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, g := range all {
		if sc.owns(g.TenantID) {
			g.normalize()
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *scopedStore) CreatePayment(ctx context.Context, p *Payment) error {
	if err := s.create(ctx, p.TenantID); err != nil {
		return err
	}
	return s.raw.CreatePayment(ctx, p)
}

func (s *scopedStore) UpdatePayment(ctx context.Context, p *Payment) error {
	if _, err := s.Payment(ctx, p.ID); err != nil {
		return err
	}
	return s.raw.UpdatePayment(ctx, p)
}

func (s *scopedStore) Payment(ctx context.Context, id string) (*Payment, error) {
	p, err := s.raw.Payment(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, p.TenantID); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *scopedStore) PaymentByGatewayRef(ctx context.Context, gatewayID, ref string) (*Payment, error) {
	p, err := s.raw.PaymentByGatewayRef(ctx, gatewayID, ref)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, p.TenantID); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *scopedStore) Payments(ctx context.Context, q PaymentQuery) ([]*Payment, int, error) {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := s.raw.Payments(ctx, q)
	return keepOwned(sc, list, func(p *Payment) string { return p.TenantID }), n, err
}

// keepOwned drops rows outside the scope: a second line of defence for
// stores that do not filter on TenantID.
func keepOwned[T any](sc scope, rows []*T, tenant func(*T) string) []*T {
	out := rows[:0]
	for _, r := range rows {
		if sc.owns(tenant(r)) {
			out = append(out, r)
		}
	}
	return out
}

func (s *scopedStore) AddLog(ctx context.Context, l *Log) error { return s.raw.AddLog(ctx, l) }

func (s *scopedStore) Logs(ctx context.Context, id string) ([]*Log, error) {
	if s.m.tenancy {
		if err := s.ownsID(ctx, id); err != nil {
			return nil, err
		}
	}
	return s.raw.Logs(ctx, id)
}

func (s *scopedStore) ownsID(ctx context.Context, id string) error {
	var err error
	switch Kind(id) {
	case "method":
		_, err = s.Method(ctx, id)
	case "subscription":
		_, err = s.Subscription(ctx, id)
	default:
		_, err = s.Payment(ctx, id)
	}
	return err
}

func (s *scopedStore) SeenEvent(ctx context.Context, id, eventID string) (bool, error) {
	return s.raw.SeenEvent(ctx, id, eventID)
}

func (s *scopedStore) CreateMethod(ctx context.Context, pm *PaymentMethod) error {
	if err := s.create(ctx, pm.TenantID); err != nil {
		return err
	}
	return s.raw.CreateMethod(ctx, pm)
}

func (s *scopedStore) UpdateMethod(ctx context.Context, pm *PaymentMethod) error {
	if _, err := s.Method(ctx, pm.ID); err != nil {
		return err
	}
	return s.raw.UpdateMethod(ctx, pm)
}

func (s *scopedStore) Method(ctx context.Context, id string) (*PaymentMethod, error) {
	pm, err := s.raw.Method(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, pm.TenantID); err != nil {
		return nil, err
	}
	return pm, nil
}

func (s *scopedStore) Methods(ctx context.Context, q MethodQuery) ([]*PaymentMethod, int, error) {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := s.raw.Methods(ctx, q)
	return keepOwned(sc, list, func(pm *PaymentMethod) string { return pm.TenantID }), n, err
}

func (s *scopedStore) CreateSubscription(ctx context.Context, sub *Subscription) error {
	if err := s.create(ctx, sub.TenantID); err != nil {
		return err
	}
	return s.raw.CreateSubscription(ctx, sub)
}

func (s *scopedStore) UpdateSubscription(ctx context.Context, sub *Subscription) error {
	if _, err := s.Subscription(ctx, sub.ID); err != nil {
		return err
	}
	return s.raw.UpdateSubscription(ctx, sub)
}

func (s *scopedStore) Subscription(ctx context.Context, id string) (*Subscription, error) {
	sub, err := s.raw.Subscription(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, sub.TenantID); err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *scopedStore) SubscriptionByGatewayRef(ctx context.Context, gatewayID, ref string) (*Subscription, error) {
	sub, err := s.raw.SubscriptionByGatewayRef(ctx, gatewayID, ref)
	if err != nil {
		return nil, err
	}
	if err := s.check(ctx, sub.TenantID); err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *scopedStore) Subscriptions(ctx context.Context, q SubscriptionQuery) ([]*Subscription, int, error) {
	sc, err := s.m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := s.raw.Subscriptions(ctx, q)
	return keepOwned(sc, list, func(sub *Subscription) string { return sub.TenantID }), n, err
}

func (s *scopedStore) DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]*Subscription, error) {
	list, err := s.raw.DueSubscriptions(ctx, now, limit)
	if err != nil || !s.m.tenancy {
		return list, err
	}
	// the billing run is a system job: with no scope it sees every tenant
	sc, err := s.m.scope(ctx)
	if err != nil {
		return list, nil
	}
	return keepOwned(sc, list, func(sub *Subscription) string { return sub.TenantID }), nil
}
