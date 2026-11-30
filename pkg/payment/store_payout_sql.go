package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/golaravel/golaravel/pkg/database"
)

// Payout tables, created by SQLStore.Migrate next to the payment tables:
// payout_accounts, payouts, payout_batches and payout_events (with the
// store's prefix). Searchable fields are columns; the rest is a JSON body.

func (s *SQLStore) payoutTables() (accounts, payouts, batches, events string) {
	return s.prefix + "payout_accounts", s.prefix + "payouts", s.prefix + "payout_batches", s.prefix + "payout_events"
}

func (s *SQLStore) migratePayouts(ctx context.Context) error {
	accounts, payouts, batches, evs := s.payoutTables()
	k := s.d.KeyType()
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', gateway_id %s NOT NULL, status %s NOT NULL,
			owner_type %s, owner_id %s, gateway_ref %s, mode %s NOT NULL, version INTEGER NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL, body %s NOT NULL)`, accounts, k, k, k, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', account_id %s NOT NULL, gateway_id %s NOT NULL,
			batch_id %s, idem_key %s NOT NULL, status %s NOT NULL, mode %s NOT NULL, reference %s, gateway_ref %s,
			submitted INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body %s NOT NULL)`,
			payouts, k, k, k, k, k, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', gateway_id %s NOT NULL, status %s NOT NULL,
			mode %s NOT NULL, version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body %s NOT NULL)`,
			batches, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, subject_id %s NOT NULL, event_id %s, created_at BIGINT NOT NULL, body %s NOT NULL)`,
			evs, k, k, k, text),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	idx := []struct {
		table, name, cols string
		unique            bool
	}{
		{accounts, "tenant", "tenant_id, created_at", false},
		{accounts, "gref", "gateway_id, gateway_ref", false},
		{accounts, "owner", "owner_type, owner_id", false},
		{payouts, "key", "tenant_id, idem_key", true},
		{payouts, "tenant", "tenant_id, created_at", false},
		{payouts, "account", "account_id", false},
		{payouts, "batch", "batch_id", false},
		{payouts, "gref", "gateway_id, gateway_ref", false},
		{payouts, "unsettled", "status, submitted", false},
		{batches, "tenant", "tenant_id, created_at", false},
		{evs, "subject", "subject_id, created_at", false},
	}
	for _, i := range idx {
		name := i.table + "_" + i.name + "_idx"
		u := ""
		if i.unique {
			u = "UNIQUE "
		}
		q := fmt.Sprintf("CREATE %sINDEX IF NOT EXISTS %s ON %s (%s)", u, name, i.table, i.cols)
		if s.d == database.MySQL {
			q = fmt.Sprintf("CREATE %sINDEX %s ON %s (%s)", u, name, i.table, i.cols)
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

func nullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// updateBody runs an optimistic update: the row's version must still be
// the record's.
func (s *SQLStore) updateBody(ctx context.Context, table string, version *int, id string, sets string, args ...any) error {
	*version++
	res, err := s.db.ExecContext(ctx, s.q("UPDATE "+table+" SET "+sets+", version = ? WHERE id = ? AND version = ?"),
		append(args, *version, id, *version-1)...)
	if err != nil {
		*version--
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		*version--
		var one int
		if err := s.db.QueryRowContext(ctx, s.q("SELECT 1 FROM "+table+" WHERE id = ?"), id).Scan(&one); err != nil {
			return ErrNotFound
		}
		return ErrVersionConflict
	}
	return nil
}

func (s *SQLStore) CreatePayoutAccount(ctx context.Context, a *PayoutAccount) error {
	t, _, _, _ := s.payoutTables()
	b, _ := json.Marshal(a)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+
		" (id, tenant_id, gateway_id, status, owner_type, owner_id, gateway_ref, mode, version, created_at, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		a.ID, a.TenantID, a.GatewayID, string(a.Status), nullStr(a.Recipient.OwnerType), nullStr(a.Recipient.OwnerID),
		nullStr(a.GatewayRef), string(a.Mode), a.Version, a.CreatedAt.UnixMilli(), string(b))
	return err
}

func (s *SQLStore) UpdatePayoutAccount(ctx context.Context, a *PayoutAccount) error {
	t, _, _, _ := s.payoutTables()
	a.Version++
	b, _ := json.Marshal(a)
	a.Version--
	return s.updateBody(ctx, t, &a.Version, a.ID, "status = ?, owner_type = ?, owner_id = ?, gateway_ref = ?, body = ?",
		string(a.Status), nullStr(a.Recipient.OwnerType), nullStr(a.Recipient.OwnerID), nullStr(a.GatewayRef), string(b))
}

func (s *SQLStore) PayoutAccount(ctx context.Context, id string) (*PayoutAccount, error) {
	t, _, _, _ := s.payoutTables()
	return scanBody[PayoutAccount](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE id = ?"), id))
}

func (s *SQLStore) PayoutAccountByGatewayRef(ctx context.Context, gatewayID, ref string) (*PayoutAccount, error) {
	if ref == "" {
		return nil, ErrNotFound
	}
	t, _, _, _ := s.payoutTables()
	return scanBody[PayoutAccount](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+
		" WHERE gateway_id = ? AND gateway_ref = ? ORDER BY created_at DESC LIMIT 1"), gatewayID, ref))
}

func (s *SQLStore) PayoutAccounts(ctx context.Context, q PayoutAccountQuery) ([]*PayoutAccount, int, error) {
	t, _, _, _ := s.payoutTables()
	w := &where{}
	w.tenant(q.TenantID, q.AllTenants)
	w.eq("gateway_id", q.GatewayID)
	w.eq("status", string(q.Status))
	w.eq("owner_type", q.OwnerType)
	w.eq("owner_id", q.OwnerID)
	w.eq("mode", string(q.Mode))
	w.search(q.Search, "id", "gateway_ref", "owner_id", "body")
	return listBodies[PayoutAccount](ctx, s, t, w, "created_at DESC, id DESC", q.Page, q.PerPage)
}

func b2iSubmitted(p *Payout) int {
	if p.SubmittedAt.IsZero() {
		return 0
	}
	return 1
}

func (s *SQLStore) CreatePayout(ctx context.Context, p *Payout) error {
	_, t, _, _ := s.payoutTables()
	b, _ := json.Marshal(p)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+
		" (id, tenant_id, account_id, gateway_id, batch_id, idem_key, status, mode, reference, gateway_ref, submitted, version, created_at, body)"+
		" VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		p.ID, p.TenantID, p.AccountID, p.GatewayID, nullStr(p.BatchID), p.Key, string(p.Status), string(p.Mode),
		nullStr(p.Reference), nullStr(p.GatewayRef), b2iSubmitted(p), p.Version, p.CreatedAt.UnixMilli(), string(b))
	return err
}

func (s *SQLStore) UpdatePayout(ctx context.Context, p *Payout) error {
	_, t, _, _ := s.payoutTables()
	p.Version++
	b, _ := json.Marshal(p)
	p.Version--
	return s.updateBody(ctx, t, &p.Version, p.ID, "status = ?, reference = ?, gateway_ref = ?, submitted = ?, body = ?",
		string(p.Status), nullStr(p.Reference), nullStr(p.GatewayRef), b2iSubmitted(p), string(b))
}

func (s *SQLStore) Payout(ctx context.Context, id string) (*Payout, error) {
	_, t, _, _ := s.payoutTables()
	return scanBody[Payout](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE id = ?"), id))
}

func (s *SQLStore) PayoutByKey(ctx context.Context, tenantID, key string) (*Payout, error) {
	_, t, _, _ := s.payoutTables()
	return scanBody[Payout](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE tenant_id = ? AND idem_key = ?"), tenantID, key))
}

func (s *SQLStore) PayoutByGatewayRef(ctx context.Context, gatewayID, ref string) (*Payout, error) {
	if ref == "" {
		return nil, ErrNotFound
	}
	_, t, _, _ := s.payoutTables()
	return scanBody[Payout](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+
		" WHERE gateway_id = ? AND gateway_ref = ? ORDER BY created_at DESC LIMIT 1"), gatewayID, ref))
}

func (s *SQLStore) Payouts(ctx context.Context, q PayoutQuery) ([]*Payout, int, error) {
	_, t, _, _ := s.payoutTables()
	w := &where{}
	w.tenant(q.TenantID, q.AllTenants)
	w.eq("account_id", q.AccountID)
	w.eq("gateway_id", q.GatewayID)
	w.eq("batch_id", q.BatchID)
	w.eq("status", string(q.Status))
	w.eq("mode", string(q.Mode))
	w.eq("reference", q.Reference)
	if q.Unsettled {
		w.conds = append(w.conds, "submitted = 1", "status IN (?, ?)")
		w.args = append(w.args, string(PayoutPending), string(PayoutProcessing))
	}
	w.search(q.Search, "id", "reference", "gateway_ref", "idem_key")
	return listBodies[Payout](ctx, s, t, w, "created_at DESC, id DESC", q.Page, q.PerPage)
}

func (s *SQLStore) CreatePayoutBatch(ctx context.Context, b *PayoutBatch) error {
	_, _, t, _ := s.payoutTables()
	body, _ := json.Marshal(b)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+
		" (id, tenant_id, gateway_id, status, mode, version, created_at, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?)"),
		b.ID, b.TenantID, b.GatewayID, string(b.Status), string(b.Mode), b.Version, b.CreatedAt.UnixMilli(), string(body))
	return err
}

func (s *SQLStore) UpdatePayoutBatch(ctx context.Context, b *PayoutBatch) error {
	_, _, t, _ := s.payoutTables()
	b.Version++
	body, _ := json.Marshal(b)
	b.Version--
	return s.updateBody(ctx, t, &b.Version, b.ID, "status = ?, body = ?", string(b.Status), string(body))
}

func (s *SQLStore) PayoutBatch(ctx context.Context, id string) (*PayoutBatch, error) {
	_, _, t, _ := s.payoutTables()
	return scanBody[PayoutBatch](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE id = ?"), id))
}

func (s *SQLStore) PayoutBatches(ctx context.Context, q PayoutBatchQuery) ([]*PayoutBatch, int, error) {
	_, _, t, _ := s.payoutTables()
	w := &where{}
	w.tenant(q.TenantID, q.AllTenants)
	w.eq("gateway_id", q.GatewayID)
	w.eq("status", string(q.Status))
	w.eq("mode", string(q.Mode))
	return listBodies[PayoutBatch](ctx, s, t, w, "created_at DESC, id DESC", q.Page, q.PerPage)
}

func (s *SQLStore) AddPayoutEvent(ctx context.Context, e *PayoutEvent) error {
	_, _, _, t := s.payoutTables()
	b, _ := json.Marshal(e)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+" (id, subject_id, event_id, created_at, body) VALUES (?, ?, ?, ?, ?)"),
		e.ID, e.SubjectID, nullStr(e.EventID), e.CreatedAt.UnixNano(), string(b))
	return err
}

func (s *SQLStore) PayoutEvents(ctx context.Context, subjectID string) ([]*PayoutEvent, error) {
	_, _, _, t := s.payoutTables()
	w := &where{}
	w.eq("subject_id", subjectID)
	out, _, err := listBodies[PayoutEvent](ctx, s, t, w, "created_at, id", 0, 0)
	return out, err
}

func (s *SQLStore) SeenPayoutEvent(ctx context.Context, subjectID, eventID string) (bool, error) {
	if eventID == "" {
		return false, nil
	}
	_, _, _, t := s.payoutTables()
	var one int
	err := s.db.QueryRowContext(ctx, s.q("SELECT 1 FROM "+t+" WHERE subject_id = ? AND event_id = ? LIMIT 1"), subjectID, eventID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *SQLStore) ClearPayoutTestData(ctx context.Context, tenantID string) (int, error) {
	accounts, payouts, batches, evs := s.payoutTables()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int64
	for _, t := range []string{payouts, accounts, batches} {
		where := " WHERE tenant_id = ? AND mode <> ?"
		if _, err := tx.ExecContext(ctx, s.q("DELETE FROM "+evs+" WHERE subject_id IN (SELECT id FROM "+t+where+")"),
			tenantID, string(ModeLive)); err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, s.q("DELETE FROM "+t+where), tenantID, string(ModeLive))
		if err != nil {
			return 0, err
		}
		if t == payouts {
			n, _ = res.RowsAffected()
		}
	}
	return int(n), tx.Commit()
}
