package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// SQLStore keeps the ledger in three tables (ledger_accounts,
// ledger_transactions, ledger_entries by default) on SQLite, MySQL or
// Postgres. Rows are only ever inserted; balances are sums of entries.
type SQLStore struct {
	db       *sql.DB
	d        database.Dialect
	accounts string
	txs      string
	entries  string
}

// NewSQLStore returns the store. prefix, when given, goes in front of the
// table names.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: dialect, accounts: p + "ledger_accounts", txs: p + "ledger_transactions", entries: p + "ledger_entries"}
	for _, t := range []string{s.accounts, s.txs, s.entries} {
		if !database.ValidIdentifier(t) {
			return nil, fmt.Errorf("ledger: invalid table name %q", t)
		}
	}
	return s, nil
}

func (s *SQLStore) q(query string) string { return s.d.Rebind(query) }

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', code %s NOT NULL, name %s NOT NULL, type %s NOT NULL,
			currency %s NOT NULL DEFAULT '', no_negative INTEGER NOT NULL DEFAULT 0, meta %s,
			version BIGINT NOT NULL DEFAULT 0, created_at BIGINT NOT NULL)`, s.accounts, k, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', idem_key %s NOT NULL, description %s, ref %s,
			reversal_of %s, meta %s, posted_at BIGINT NOT NULL, created_at BIGINT NOT NULL)`, s.txs, k, k, k, text, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tx_id %s NOT NULL, tenant_id %s NOT NULL DEFAULT '', account_id %s NOT NULL,
			currency %s NOT NULL, amount BIGINT NOT NULL, memo %s, idx INTEGER NOT NULL,
			posted_at BIGINT NOT NULL, created_at BIGINT NOT NULL)`, s.entries, k, k, k, k, k, text),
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
		{s.accounts, "code", "tenant_id, code", true},
		{s.txs, "key", "tenant_id, idem_key", true},
		{s.txs, "ref", "ref", false},
		{s.txs, "tenant", "tenant_id, posted_at", false},
		{s.txs, "reversal", "reversal_of", false},
		{s.entries, "account", "account_id, currency, posted_at", false},
		{s.entries, "tx", "tx_id", false},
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

func metaJSON(m map[string]string) any {
	if len(m) == 0 {
		return nil
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func parseMeta(ns sql.NullString) map[string]string {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	var m map[string]string
	_ = json.Unmarshal([]byte(ns.String), &m)
	return m
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *SQLStore) CreateAccount(ctx context.Context, a *Account) error {
	if _, err := s.AccountByCode(ctx, a.TenantID, a.Code); err == nil {
		return ErrDuplicate
	}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO `+s.accounts+` (id, tenant_id, code, name, type, currency, no_negative, meta, version, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`),
		a.ID, a.TenantID, a.Code, a.Name, string(a.Type), a.Currency, b2i(a.NoNegative), metaJSON(a.Meta), a.CreatedAt.UnixNano())
	if err != nil {
		if _, err2 := s.AccountByCode(ctx, a.TenantID, a.Code); err2 == nil {
			return ErrDuplicate // lost a race on the unique index
		}
	}
	return err
}

const accountCols = "id, tenant_id, code, name, type, currency, no_negative, meta, created_at"

func scanAccount(sc interface{ Scan(...any) error }) (*Account, error) {
	var a Account
	var typ string
	var noNeg int
	var meta sql.NullString
	var created int64
	if err := sc.Scan(&a.ID, &a.TenantID, &a.Code, &a.Name, &typ, &a.Currency, &noNeg, &meta, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Type, a.NoNegative, a.Meta, a.CreatedAt = AccountType(typ), noNeg != 0, parseMeta(meta), time.Unix(0, created)
	return &a, nil
}

func (s *SQLStore) Account(ctx context.Context, id string) (*Account, error) {
	return scanAccount(s.db.QueryRowContext(ctx, s.q("SELECT "+accountCols+" FROM "+s.accounts+" WHERE id = ?"), id))
}

func (s *SQLStore) AccountByCode(ctx context.Context, tenant, code string) (*Account, error) {
	return scanAccount(s.db.QueryRowContext(ctx, s.q("SELECT "+accountCols+" FROM "+s.accounts+" WHERE tenant_id = ? AND code = ?"), tenant, code))
}

type where struct {
	conds []string
	args  []any
}

func (w *where) add(cond string, args ...any) {
	w.conds = append(w.conds, cond)
	w.args = append(w.args, args...)
}

func (w *where) String() string {
	if len(w.conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.conds, " AND ")
}

func limitOffset(limit, offset int) string {
	out := ""
	if limit > 0 {
		out += " LIMIT " + strconv.Itoa(limit)
	} else if offset > 0 {
		out += " LIMIT 1000000000"
	}
	if offset > 0 {
		out += " OFFSET " + strconv.Itoa(offset)
	}
	return out
}

func (s *SQLStore) Accounts(ctx context.Context, q AccountQuery) ([]*Account, int, error) {
	var w where
	if !q.AllTenants {
		w.add("tenant_id = ?", q.TenantID)
	}
	if q.CodePrefix != "" {
		w.add("SUBSTR(code, 1, ?) = ?", utf8.RuneCountInString(q.CodePrefix), q.CodePrefix)
	}
	if q.Type != "" {
		w.add("type = ?", string(q.Type))
	}
	var n int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM "+s.accounts+w.String()), w.args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT "+accountCols+" FROM "+s.accounts+w.String()+" ORDER BY code"+limitOffset(q.Limit, q.Offset)), w.args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, n, rows.Err()
}

func (s *SQLStore) Post(ctx context.Context, tx *Transaction, guard func(func(string, string) (int64, error)) error) (err error) {
	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = sqlTx.Rollback()
		}
	}()
	// Lock the touched accounts, in id order so two postings can't deadlock.
	ids := map[string]bool{}
	for _, e := range tx.Entries {
		ids[e.AccountID] = true
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		if _, err = sqlTx.ExecContext(ctx, s.q("UPDATE "+s.accounts+" SET version = version + 1 WHERE id = ?"), id); err != nil {
			return err
		}
	}
	posted, created := tx.PostedAt.UnixNano(), tx.CreatedAt.UnixNano()
	_, err = sqlTx.ExecContext(ctx, s.q(`INSERT INTO `+s.txs+` (id, tenant_id, idem_key, description, ref, reversal_of, meta, posted_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		tx.ID, tx.TenantID, tx.Key, tx.Description, tx.Ref, tx.ReversalOf, metaJSON(tx.Meta), posted, created)
	if err != nil {
		_ = sqlTx.Rollback()
		if _, err2 := s.TransactionByKey(ctx, tx.TenantID, tx.Key); err2 == nil {
			err = ErrDuplicate
			return err
		}
		return err
	}
	for i, e := range tx.Entries {
		if _, err = sqlTx.ExecContext(ctx, s.q(`INSERT INTO `+s.entries+` (id, tx_id, tenant_id, account_id, currency, amount, memo, idx, posted_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			tx.ID+":"+strconv.Itoa(i), tx.ID, tx.TenantID, e.AccountID, e.Currency, e.Amount, e.Memo, i, posted, created); err != nil {
			return err
		}
	}
	if err = guard(func(accountID, currency string) (int64, error) {
		var sum sql.NullString
		err := sqlTx.QueryRowContext(ctx, s.q("SELECT SUM(amount) FROM "+s.entries+" WHERE account_id = ? AND currency = ?"),
			accountID, currency).Scan(&sum)
		if err != nil {
			return 0, err
		}
		return parseSum(sum)
	}); err != nil {
		return err
	}
	return sqlTx.Commit()
}

// parseSum reads a SUM, which MySQL and Postgres return as a decimal.
func parseSum(ns sql.NullString) (int64, error) {
	if !ns.Valid || ns.String == "" {
		return 0, nil
	}
	v := ns.String
	if i := strings.IndexByte(v, '.'); i >= 0 {
		v = v[:i]
	}
	return strconv.ParseInt(v, 10, 64)
}

const txCols = "id, tenant_id, idem_key, description, ref, reversal_of, meta, posted_at, created_at"

func scanTx(sc interface{ Scan(...any) error }) (*Transaction, error) {
	var t Transaction
	var desc, ref, rev, meta sql.NullString
	var posted, created int64
	if err := sc.Scan(&t.ID, &t.TenantID, &t.Key, &desc, &ref, &rev, &meta, &posted, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	t.Description, t.Ref, t.ReversalOf, t.Meta = desc.String, ref.String, rev.String, parseMeta(meta)
	t.PostedAt, t.CreatedAt = time.Unix(0, posted), time.Unix(0, created)
	return &t, nil
}

func (s *SQLStore) withEntries(ctx context.Context, txs []*Transaction) error {
	if len(txs) == 0 {
		return nil
	}
	by := map[string]*Transaction{}
	ph := make([]string, len(txs))
	args := make([]any, len(txs))
	for i, t := range txs {
		by[t.ID], ph[i], args[i] = t, "?", t.ID
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT tx_id, account_id, currency, amount, memo FROM "+s.entries+
		" WHERE tx_id IN ("+strings.Join(ph, ", ")+") ORDER BY tx_id, idx"), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var txID string
		var e Entry
		var memo sql.NullString
		if err := rows.Scan(&txID, &e.AccountID, &e.Currency, &e.Amount, &memo); err != nil {
			return err
		}
		e.Memo = memo.String
		by[txID].Entries = append(by[txID].Entries, e)
	}
	return rows.Err()
}

func (s *SQLStore) one(ctx context.Context, cond string, args ...any) (*Transaction, error) {
	t, err := scanTx(s.db.QueryRowContext(ctx, s.q("SELECT "+txCols+" FROM "+s.txs+" WHERE "+cond), args...))
	if err != nil {
		return nil, err
	}
	return t, s.withEntries(ctx, []*Transaction{t})
}

func (s *SQLStore) Transaction(ctx context.Context, id string) (*Transaction, error) {
	return s.one(ctx, "id = ?", id)
}

func (s *SQLStore) TransactionByKey(ctx context.Context, tenant, key string) (*Transaction, error) {
	return s.one(ctx, "tenant_id = ? AND idem_key = ?", tenant, key)
}

// likeEscaper keeps % and _ in a search literal.
var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func (s *SQLStore) Transactions(ctx context.Context, q TxQuery) ([]*Transaction, int, error) {
	var w where
	if !q.AllTenants {
		w.add("tenant_id = ?", q.TenantID)
	}
	if q.Ref != "" {
		w.add("ref = ?", q.Ref)
	}
	if q.Search != "" {
		like := "%" + likeEscaper.Replace(strings.ToLower(q.Search)) + "%"
		w.add("(LOWER(description) LIKE ? ESCAPE '!' OR LOWER(ref) LIKE ? ESCAPE '!' OR LOWER(idem_key) LIKE ? ESCAPE '!')", like, like, like)
	}
	if q.ReversalOf != "" {
		w.add("reversal_of = ?", q.ReversalOf)
	}
	if !q.From.IsZero() {
		w.add("posted_at >= ?", q.From.UnixNano())
	}
	if !q.To.IsZero() {
		w.add("posted_at < ?", q.To.UnixNano())
	}
	if q.AccountID != "" {
		w.add("id IN (SELECT tx_id FROM "+s.entries+" WHERE account_id = ?)", q.AccountID)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM "+s.txs+w.String()), w.args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT "+txCols+" FROM "+s.txs+w.String()+
		" ORDER BY posted_at DESC, created_at DESC"+limitOffset(q.Limit, q.Offset)), w.args...)
	if err != nil {
		return nil, 0, err
	}
	var out []*Transaction
	for rows.Next() {
		t, err := scanTx(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, n, s.withEntries(ctx, out)
}

func (s *SQLStore) Sums(ctx context.Context, accountID string, asOf time.Time) ([]Balance, error) {
	var w where
	w.add("account_id = ?", accountID)
	if !asOf.IsZero() {
		w.add("posted_at < ?", asOf.UnixNano())
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT currency,
		SUM(CASE WHEN amount > 0 THEN amount ELSE 0 END), SUM(CASE WHEN amount < 0 THEN -amount ELSE 0 END)
		FROM `+s.entries+w.String()+" GROUP BY currency"), w.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Balance
	for rows.Next() {
		var b Balance
		var dr, cr sql.NullString
		if err := rows.Scan(&b.Currency, &dr, &cr); err != nil {
			return nil, err
		}
		if b.Debits, err = parseSum(dr); err != nil {
			return nil, err
		}
		if b.Credits, err = parseSum(cr); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *SQLStore) Lines(ctx context.Context, accountID, currency string, from, to time.Time) ([]StatementLine, error) {
	var w where
	w.add("e.account_id = ?", accountID)
	w.add("e.currency = ?", currency)
	if !from.IsZero() {
		w.add("e.posted_at >= ?", from.UnixNano())
	}
	if !to.IsZero() {
		w.add("e.posted_at < ?", to.UnixNano())
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT t.id, t.idem_key, t.description, t.ref, e.memo, e.posted_at, e.amount
		FROM `+s.entries+` e JOIN `+s.txs+` t ON t.id = e.tx_id`+w.String()+
		" ORDER BY e.posted_at, e.created_at, e.tx_id, e.idx"), w.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StatementLine
	for rows.Next() {
		var ln StatementLine
		var desc, ref, memo sql.NullString
		var posted int64
		if err := rows.Scan(&ln.TxID, &ln.Key, &desc, &ref, &memo, &posted, &ln.Amount); err != nil {
			return nil, err
		}
		ln.Description, ln.Ref, ln.Memo, ln.PostedAt = desc.String, ref.String, memo.String, time.Unix(0, posted)
		out = append(out, ln)
	}
	return out, rows.Err()
}

// SumsFor totals many accounts in one query (BulkSummer).
func (s *SQLStore) SumsFor(ctx context.Context, ids []string, asOf time.Time) (map[string][]Balance, error) {
	out := map[string][]Balance{}
	const chunk = 500
	for from := 0; from < len(ids); from += chunk {
		part := ids[from:min(from+chunk, len(ids))]
		var w where
		ph := strings.TrimSuffix(strings.Repeat("?, ", len(part)), ", ")
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		w.add("account_id IN ("+ph+")", args...)
		if !asOf.IsZero() {
			w.add("posted_at < ?", asOf.UnixNano())
		}
		rows, err := s.db.QueryContext(ctx, s.q(`SELECT account_id, currency,
			SUM(CASE WHEN amount > 0 THEN amount ELSE 0 END), SUM(CASE WHEN amount < 0 THEN -amount ELSE 0 END)
			FROM `+s.entries+w.String()+" GROUP BY account_id, currency"), w.args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var b Balance
			var dr, cr sql.NullString
			if err := rows.Scan(&id, &b.Currency, &dr, &cr); err != nil {
				rows.Close()
				return nil, err
			}
			if b.Debits, err = parseSum(dr); err != nil {
				rows.Close()
				return nil, err
			}
			if b.Credits, err = parseSum(cr); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = append(out[id], b)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}
