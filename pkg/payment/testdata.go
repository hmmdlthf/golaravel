package payment

import (
	"context"
	"fmt"
	"strings"
)

// Test data
//
// Every payment, saved method and subscription records the mode its
// gateway ran in. Lists filter on Mode; reports and anything that counts
// real money should ask for ModeLive. ClearTestData removes a scope's
// sandbox records once testing is done, leaving live ones alone.

// EventTestDataCleared fires after ClearTestData (payload: TestDataCleared).
const EventTestDataCleared = "payment.test_data_cleared"

// TestDataCleared says what ClearTestData removed.
type TestDataCleared struct {
	TenantID      string `json:"tenant_id"`
	Payments      int    `json:"payments"`
	Methods       int    `json:"methods"`
	Subscriptions int    `json:"subscriptions"`
	// Payouts counts test-mode payouts removed (with their accounts and
	// batches).
	Payouts int `json:"payouts"`
	// Disputes counts test-mode disputes removed.
	Disputes int `json:"disputes"`
}

// TestDataClearer is implemented by stores that can delete test-mode
// records (MemoryStore and SQLStore do).
type TestDataClearer interface {
	ClearTestData(ctx context.Context, tenantID string) (TestDataCleared, error)
}

// ClearTestData deletes the test-mode payments (with their history), saved
// methods, subscriptions, disputes and payouts (with their accounts and batches) of the context's scope. Live records and the
// gateways themselves are kept.
func (m *Manager) ClearTestData(ctx context.Context) (TestDataCleared, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return TestDataCleared{}, err
	}
	if sc.all {
		return TestDataCleared{}, fmt.Errorf("payment: clear test data for one tenant (or ForPlatform), not all of them")
	}
	c, ok := m.raw.(TestDataClearer)
	if !ok {
		return TestDataCleared{}, ErrNotSupported
	}
	out, err := c.ClearTestData(ctx, sc.tenant)
	if err != nil {
		return out, err
	}
	if out.Payouts, err = m.payouts.ClearPayoutTestData(ctx, sc.tenant); err != nil {
		return out, err
	}
	if out.Disputes, err = m.disputes.ClearDisputeTestData(ctx, sc.tenant); err != nil {
		return out, err
	}
	if err := m.promos.ClearPromoTestData(ctx, sc.tenant); err != nil {
		return out, err
	}
	out.TenantID = sc.tenant
	_ = m.events.Dispatch(EventTestDataCleared, out)
	return out, nil
}

// InTestMode reports whether any enabled gateway of the scope runs in test
// mode, for a "Test mode" badge or banner.
func (m *Manager) InTestMode(ctx context.Context) (bool, error) {
	gs, err := m.store.Gateways(ctx)
	if err != nil {
		return false, err
	}
	for _, g := range gs {
		if g.Enabled && g.Mode != ModeLive {
			return true, nil
		}
	}
	return false, nil
}

// Warnings lists gateway problems worth showing to an admin: a gateway left
// in test mode in production (customers cannot really pay), or a live one
// where live mode is not allowed (it will refuse payments).
func (m *Manager) Warnings(ctx context.Context) ([]string, error) {
	gs, err := m.store.Gateways(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	prod := strings.EqualFold(m.env, "production")
	for _, g := range gs {
		if !g.Enabled {
			continue
		}
		switch {
		case prod && g.Mode != ModeLive:
			out = append(out, fmt.Sprintf("%s is in test mode in production: no real money is taken.", g.Name))
		case g.Mode == ModeLive && !m.LiveAllowed():
			out = append(out, fmt.Sprintf("%s is live, but live mode is not allowed in %s: it will refuse payments.", g.Name, m.env))
		}
	}
	return out, nil
}

// ---- stores -------------------------------------------------------------------

func (s *MemoryStore) ClearTestData(_ context.Context, tenantID string) (TestDataCleared, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out TestDataCleared
	for id, p := range s.payments {
		if p.TenantID == tenantID && p.Mode != ModeLive {
			delete(s.payments, id)
			delete(s.logs, id)
			out.Payments++
		}
	}
	for id, pm := range s.methods {
		if pm.TenantID == tenantID && pm.Mode != ModeLive {
			delete(s.methods, id)
			delete(s.logs, id)
			out.Methods++
		}
	}
	for id, sub := range s.subs {
		if sub.TenantID == tenantID && sub.Mode != ModeLive {
			delete(s.subs, id)
			delete(s.logs, id)
			out.Subscriptions++
		}
	}
	return out, nil
}

func (s *SQLStore) ClearTestData(ctx context.Context, tenantID string) (TestDataCleared, error) {
	var out TestDataCleared
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	clear := func(table string) (int, error) {
		where := " WHERE tenant_id = ? AND mode <> ?"
		if _, err := tx.ExecContext(ctx, s.q("DELETE FROM "+s.logs+" WHERE payment_id IN (SELECT id FROM "+table+where+")"),
			tenantID, string(ModeLive)); err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, s.q("DELETE FROM "+table+where), tenantID, string(ModeLive))
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		return int(n), nil
	}
	if out.Payments, err = clear(s.payments); err != nil {
		return out, err
	}
	if out.Methods, err = clear(s.methods); err != nil {
		return out, err
	}
	if out.Subscriptions, err = clear(s.subs); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
