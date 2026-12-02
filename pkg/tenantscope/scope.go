// Package tenantscope is the tenant scope rule shared by pkg/ledger and
// pkg/invoice (pkg/payment has the same rule), exported so modules built on
// golaravel (gofilament-affiliates, gofilament-saas) can follow it too:
//
//   - Platform(ctx): the platform's own records (tenant "");
//   - For(ctx, id), or privacy.WithTenantID: that tenant's records;
//   - privacy.WithBypassTenancy: reads see every tenant, writes need one of
//     the above;
//   - none of these: privacy.ErrTenantMissing.
package tenantscope

import (
	"context"

	"github.com/golaravel/golaravel/pkg/privacy"
)

type key struct{ pkg string }

type value struct{ tenant string }

// Scope is the tenant a call works in. All means every tenant (reads).
type Scope struct {
	Tenant string
	All    bool
}

// Owns reports whether a record of tenant is inside the scope.
func (s Scope) Owns(tenant string) bool { return s.All || s.Tenant == tenant }

// Platform returns ctx scoped to the platform for package pkg.
func Platform(ctx context.Context, pkg string) context.Context { return For(ctx, pkg, "") }

// For returns ctx scoped to tenant for package pkg, winning over a bypass.
func For(ctx context.Context, pkg, tenant string) context.Context {
	return context.WithValue(ctx, key{pkg}, value{tenant})
}

// Resolve returns the scope of ctx. With tenancy off every record is the
// platform's.
func Resolve(ctx context.Context, pkg string, tenancy bool) (Scope, error) {
	if !tenancy {
		return Scope{}, nil
	}
	if v, ok := ctx.Value(key{pkg}).(value); ok {
		return Scope{Tenant: v.tenant}, nil
	}
	if privacy.IsTenancyBypassed(ctx) {
		return Scope{All: true}, nil
	}
	if t, ok := privacy.TenantFromContext(ctx); ok {
		return Scope{Tenant: t}, nil
	}
	return Scope{}, privacy.ErrTenantMissing
}

// Write is Resolve for writes, which need one tenant.
func Write(ctx context.Context, pkg string, tenancy bool) (string, error) {
	s, err := Resolve(ctx, pkg, tenancy)
	if err != nil {
		return "", err
	}
	if s.All {
		return "", privacy.ErrTenantMissing
	}
	return s.Tenant, nil
}
