package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Promo code tables, created by SQLStore.Migrate: payment_promo_codes and
// payment_promo_uses.

func (s *SQLStore) promoTables() (codes, uses string) {
	return s.prefix + "payment_promo_codes", s.prefix + "payment_promo_uses"
}

func (s *SQLStore) migratePromos(ctx context.Context) error {
	codes, uses := s.promoTables()
	k, text := s.d.KeyType(), "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', code %s NOT NULL,
			version INTEGER NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, body %s NOT NULL)`, codes, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (subject_id %s PRIMARY KEY, promo_code_id %s NOT NULL, tenant_id %s NOT NULL DEFAULT '',
			customer %s NOT NULL DEFAULT '', discount BIGINT NOT NULL, currency %s NOT NULL, status %s NOT NULL, mode %s NOT NULL,
			created_at BIGINT NOT NULL)`, uses, k, k, k, k, k, k, k),
	}
	for _, i := range []struct{ kind, name, table, cols string }{
		{"UNIQUE INDEX", codes + "_code_idx", codes, "tenant_id, code"},
		{"INDEX", uses + "_promo_idx", uses, "promo_code_id, created_at"},
	} {
		q := fmt.Sprintf("CREATE %s IF NOT EXISTS %s ON %s (%s)", i.kind, i.name, i.table, i.cols)
		if s.d == database.MySQL {
			q = strings.Replace(q, "IF NOT EXISTS ", "", 1)
		}
		stmts = append(stmts, q)
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			if s.d == database.MySQL && strings.Contains(err.Error(), "Duplicate key name") {
				continue
			}
			return err
		}
	}
	return nil
}

func (s *SQLStore) CreatePromoCode(ctx context.Context, c *PromoCode) error {
	t, _ := s.promoTables()
	b, _ := json.Marshal(c)
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+" (id, tenant_id, code, version, created_at, body) VALUES (?, ?, ?, ?, ?, ?)"),
		c.ID, c.TenantID, c.Code, c.Version, c.CreatedAt.UnixMilli(), string(b))
	return err
}

func (s *SQLStore) UpdatePromoCode(ctx context.Context, c *PromoCode) error {
	t, _ := s.promoTables()
	c.Version++
	b, _ := json.Marshal(c)
	c.Version--
	return s.updateBody(ctx, t, &c.Version, c.ID, "code = ?, body = ?", c.Code, string(b))
}

func (s *SQLStore) PromoCode(ctx context.Context, id string) (*PromoCode, error) {
	t, _ := s.promoTables()
	return scanBody[PromoCode](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE id = ?"), id))
}

func (s *SQLStore) PromoCodeByCode(ctx context.Context, tenantID, code string) (*PromoCode, error) {
	t, _ := s.promoTables()
	return scanBody[PromoCode](s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+t+" WHERE tenant_id = ? AND code = ?"), tenantID, code))
}

func (s *SQLStore) PromoCodes(ctx context.Context, q PromoCodeQuery) ([]*PromoCode, int, error) {
	t, _ := s.promoTables()
	w := &where{}
	w.tenant(q.TenantID, q.AllTenants)
	w.search(q.Search, "id", "code")
	return listBodies[PromoCode](ctx, s, t, w, "created_at DESC, id DESC", q.Page, q.PerPage)
}

func (s *SQLStore) CreatePromoUse(ctx context.Context, u *PromoUse) error {
	_, t := s.promoTables()
	_, err := s.db.ExecContext(ctx, s.q("INSERT INTO "+t+
		" (subject_id, promo_code_id, tenant_id, customer, discount, currency, status, mode, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		u.SubjectID, u.PromoCodeID, u.TenantID, u.Customer, u.Discount, u.Currency, string(u.Status), string(u.Mode), u.CreatedAt.UnixMilli())
	return err
}

func (s *SQLStore) SetPromoUse(ctx context.Context, subjectID string, status PromoUseStatus) error {
	_, t := s.promoTables()
	_, err := s.db.ExecContext(ctx, s.q("UPDATE "+t+" SET status = ? WHERE subject_id = ?"), string(status), subjectID)
	return err
}

func (s *SQLStore) PromoUses(ctx context.Context, promoCodeID string, page, perPage int) ([]*PromoUse, int, error) {
	_, t := s.promoTables()
	var total int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM "+t+" WHERE promo_code_id = ?"), promoCodeID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT subject_id, promo_code_id, tenant_id, customer, discount, currency, status, mode, created_at FROM "+t+
		" WHERE promo_code_id = ? ORDER BY created_at DESC, subject_id DESC"+limitOffset(page, perPage)), promoCodeID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*PromoUse
	for rows.Next() {
		var u PromoUse
		var created int64
		if err := rows.Scan(&u.SubjectID, &u.PromoCodeID, &u.TenantID, &u.Customer, &u.Discount, &u.Currency, &u.Status, &u.Mode, &created); err != nil {
			return nil, 0, err
		}
		u.CreatedAt = time.UnixMilli(created)
		out = append(out, &u)
	}
	return out, total, rows.Err()
}

func (s *SQLStore) CountPromoUses(ctx context.Context, q PromoCount) (int, error) {
	_, t := s.promoTables()
	w := &where{conds: []string{"(status = ? OR status = ? AND created_at >= ?)"}, args: []any{string(PromoUsed), string(PromoHeld), q.HeldSince.UnixMilli()}}
	w.eq("promo_code_id", q.PromoCodeID)
	w.eq("mode", string(q.Mode))
	w.eq("customer", q.Customer)
	var n int
	err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM "+t+w.sql()), w.args...).Scan(&n)
	return n, err
}

func (s *SQLStore) ClearPromoTestData(ctx context.Context, tenantID string) error {
	_, t := s.promoTables()
	_, err := s.db.ExecContext(ctx, s.q("DELETE FROM "+t+" WHERE tenant_id = ? AND mode <> ?"), tenantID, string(ModeLive))
	return err
}
