package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// The disputes table, created by SQLStore.Migrate. Searchable fields are
// columns; the rest is a JSON body.

func (s *SQLStore) disputeTable() string { return s.prefix + "payment_disputes" }

func (s *SQLStore) migrateDisputes(ctx context.Context) error {
	t, k, text := s.disputeTable(), s.d.KeyType(), "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', payment_id %s NOT NULL, gateway_id %s NOT NULL, gateway_ref %s NOT NULL,
		status %s NOT NULL, mode %s NOT NULL, reference %s, customer_email %s, version INTEGER NOT NULL DEFAULT 0,
		opened_at BIGINT NOT NULL, body %s NOT NULL)`, t, k, k, k, k, k, k, k, k, k, text)); err != nil {
		return err
	}
	for _, i := range []struct{ kind, name, cols string }{
		{"UNIQUE INDEX", "gref", "gateway_id, gateway_ref"},
		{"INDEX", "payment", "payment_id"},
		{"INDEX", "tenant", "tenant_id, opened_at"},
	} {
		q := fmt.Sprintf("CREATE %s IF NOT EXISTS %s_%s_idx ON %s (%s)", i.kind, t, i.name, t, i.cols)
		if s.d == database.MySQL {
			q = strings.Replace(q, "IF NOT EXISTS ", "", 1)
		}
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			if s.d == database.MySQL && strings.Contains(err.Error(), "Duplicate key name") {
				continue
			}
			return err
		}
	}
	return nil
}

func (s *SQLStore) CreateDispute(ctx context.Context, d *Dispute) error {
	b, _ := json.Marshal(d)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+s.disputeTable()+
		" (id, tenant_id, payment_id, gateway_id, gateway_ref, status, mode, reference, customer_email, version, opened_at, body)"+
		" VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		d.ID, d.TenantID, d.PaymentID, d.GatewayID, d.GatewayRef, string(d.Status), string(d.Mode), nullStr(d.Reference),
		nullStr(d.CustomerEmail), d.Version, d.OpenedAt.UnixMilli(), string(b))
	return err
}

func (s *SQLStore) UpdateDispute(ctx context.Context, d *Dispute) error {
	d.Version++
	b, _ := json.Marshal(d)
	d.Version--
	return s.updateBody(ctx, s.disputeTable(), &d.Version, d.ID, "status = ?, body = ?", string(d.Status), string(b))
}

func (s *SQLStore) Dispute(ctx context.Context, id string) (*Dispute, error) {
	return scanBody[Dispute](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+s.disputeTable()+" WHERE id = ?"), id))
}

func (s *SQLStore) DisputeByGatewayRef(ctx context.Context, gatewayID, ref string) (*Dispute, error) {
	return scanBody[Dispute](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+s.disputeTable()+
		" WHERE gateway_id = ? AND gateway_ref = ?"), gatewayID, ref))
}

func (s *SQLStore) Disputes(ctx context.Context, q DisputeQuery) ([]*Dispute, int, error) {
	w := &where{}
	w.tenant(q.TenantID, q.AllTenants)
	w.eq("payment_id", q.PaymentID)
	w.eq("gateway_id", q.GatewayID)
	w.eq("status", string(q.Status))
	w.eq("mode", string(q.Mode))
	if q.Open {
		w.conds = append(w.conds, "status IN (?, ?)")
		w.args = append(w.args, string(DisputeNeedsResponse), string(DisputeUnderReview))
	}
	w.search(q.Search, "id", "payment_id", "gateway_ref", "reference", "customer_email")
	return listBodies[Dispute](ctx, s, s.disputeTable(), w, "opened_at DESC, id DESC", q.Page, q.PerPage)
}

func (s *SQLStore) ClearDisputeTestData(ctx context.Context, tenantID string) (int, error) {
	res, err := s.db.ExecContext(ctx, s.q("DELETE FROM "+s.disputeTable()+" WHERE tenant_id = ? AND mode <> ?"), tenantID, string(ModeLive))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
