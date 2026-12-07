package oauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// SQLStore keeps connectors' clients, codes and tokens in SQL (SQLite,
// MySQL, Postgres): tables <prefix>mcp_clients, <prefix>mcp_auth_codes and
// <prefix>mcp_tokens. Create them with Migrate, or with the app's own
// migration of the same shape. Times are Unix seconds (0 = none).
type SQLStore struct {
	db                   *sql.DB
	d                    database.Dialect
	clients, codes, toks string
}

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: dialect, clients: p + "mcp_clients", codes: p + "mcp_auth_codes", toks: p + "mcp_tokens"}
	for _, t := range []string{s.clients, s.codes, s.toks} {
		if !database.ValidIdentifier(t) {
			return nil, fmt.Errorf("oauth: invalid table name %q", t)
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
			client_id %s PRIMARY KEY, client_name %s NOT NULL, redirect_uris %s NOT NULL,
			created_ip %s NOT NULL DEFAULT '', created_at BIGINT NOT NULL, last_used_at BIGINT NOT NULL DEFAULT 0)`, s.clients, k, k, text, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			code_hash %s PRIMARY KEY, client_id %s NOT NULL, audience %s NOT NULL, tenant_id %s NOT NULL DEFAULT '',
			user_id %s NOT NULL, scopes %s NOT NULL, code_challenge %s NOT NULL, redirect_uri %s NOT NULL,
			expires_at BIGINT NOT NULL, used_at BIGINT NOT NULL DEFAULT 0, areas_off %s)`, s.codes, k, k, text, k, k, k, k, text, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, client_id %s NOT NULL, audience %s NOT NULL, panel %s NOT NULL DEFAULT '',
			tenant_id %s NOT NULL DEFAULT '', user_id %s NOT NULL, scopes %s NOT NULL,
			access_hash %s NOT NULL, access_expires_at BIGINT NOT NULL DEFAULT 0,
			refresh_hash %s, prev_refresh_hash %s, refresh_expires_at BIGINT NOT NULL DEFAULT 0,
			label %s NOT NULL DEFAULT '', created_at BIGINT NOT NULL, last_used_at BIGINT NOT NULL DEFAULT 0,
			last_ip %s NOT NULL DEFAULT '', revoked_at BIGINT NOT NULL DEFAULT 0, areas_off %s)`,
			s.toks, k, k, text, k, k, k, k, k, k, k, k, k, text),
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
		{s.toks, "access", "access_hash", true},
		{s.toks, "refresh", "refresh_hash", true},
		{s.toks, "prev_refresh", "prev_refresh_hash", false},
		{s.toks, "user", "user_id, tenant_id", false},
		{s.toks, "client", "client_id", false},
		{s.codes, "expires", "expires_at", false},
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
	// tables made before per-connection areas (v1.33.0)
	for _, t := range []string{s.codes, s.toks} {
		if s.hasColumn(ctx, t, "areas_off") {
			continue
		}
		if _, err := s.db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN areas_off %s", t, text)); err != nil {
			return fmt.Errorf("oauth: add areas_off to %s: %w", t, err)
		}
	}
	return nil
}

func (s *SQLStore) hasColumn(ctx context.Context, table, col string) bool {
	rows, err := s.db.QueryContext(ctx, "SELECT "+col+" FROM "+table+" WHERE 1 = 0")
	if err != nil {
		return false
	}
	rows.Close()
	return true
}

// areasText stores areas as a JSON array (NULL for none).
func areasText(a []string) any {
	if len(a) == 0 {
		return nil
	}
	raw, _ := json.Marshal(a)
	return string(raw)
}

func parseAreas(ns sql.NullString) []string {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	var out []string
	_ = json.Unmarshal([]byte(ns.String), &out)
	return out
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *SQLStore) CreateClient(ctx context.Context, c *Client) error {
	uris, _ := json.Marshal(c.RedirectURIs)
	_, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf(
		"INSERT INTO %s (client_id, client_name, redirect_uris, created_ip, created_at, last_used_at) VALUES (?, ?, ?, ?, ?, ?)", s.clients)),
		c.ClientID, c.ClientName, string(uris), c.CreatedIP, unix(c.CreatedAt), unix(c.LastUsedAt))
	return err
}

func (s *SQLStore) Client(ctx context.Context, id string) (*Client, error) {
	var c Client
	var uris string
	var created, last int64
	err := s.db.QueryRowContext(ctx, s.q(fmt.Sprintf(
		"SELECT client_id, client_name, redirect_uris, created_ip, created_at, last_used_at FROM %s WHERE client_id = ?", s.clients)), id).
		Scan(&c.ClientID, &c.ClientName, &uris, &c.CreatedIP, &created, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(uris), &c.RedirectURIs)
	c.CreatedAt, c.LastUsedAt = fromUnix(created), fromUnix(last)
	return &c, nil
}

func (s *SQLStore) TouchClient(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf("UPDATE %s SET last_used_at = ? WHERE client_id = ?", s.clients)), unix(at), id)
	return err
}

func (s *SQLStore) CreateCode(ctx context.Context, c *AuthCode) error {
	_, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf(
		`INSERT INTO %s (code_hash, client_id, audience, tenant_id, user_id, scopes, code_challenge, redirect_uri, expires_at, used_at, areas_off)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`, s.codes)),
		c.CodeHash, c.ClientID, c.Audience, c.TenantID, c.UserID, joinScopes(c.Scopes), c.CodeChallenge, c.RedirectURI, unix(c.ExpiresAt), areasText(c.AreasOff))
	return err
}

func (s *SQLStore) ConsumeCode(ctx context.Context, h string, at time.Time) (*AuthCode, error) {
	var c AuthCode
	var scopes string
	var exp, used int64
	var areas sql.NullString
	err := s.db.QueryRowContext(ctx, s.q(fmt.Sprintf(
		`SELECT code_hash, client_id, audience, tenant_id, user_id, scopes, code_challenge, redirect_uri, expires_at, used_at, areas_off
		 FROM %s WHERE code_hash = ?`, s.codes)), h).
		Scan(&c.CodeHash, &c.ClientID, &c.Audience, &c.TenantID, &c.UserID, &scopes, &c.CodeChallenge, &c.RedirectURI, &exp, &used, &areas)
	c.AreasOff = parseAreas(areas)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Scopes, c.ExpiresAt, c.UsedAt = splitScopes(scopes), fromUnix(exp), fromUnix(used)
	if used != 0 {
		return &c, ErrCodeUsed
	}
	// Single use: only one concurrent exchange changes the row.
	res, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf("UPDATE %s SET used_at = ? WHERE code_hash = ? AND used_at = 0", s.codes)), unix(at), h)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return &c, ErrCodeUsed
	}
	c.UsedAt = at
	return &c, nil
}

const tokenCols = `t.id, t.client_id, COALESCE(c.client_name, ''), t.audience, t.panel, t.tenant_id, t.user_id, t.scopes,
	t.access_hash, t.access_expires_at, COALESCE(t.refresh_hash, ''), COALESCE(t.prev_refresh_hash, ''), t.refresh_expires_at,
	t.label, t.created_at, t.last_used_at, t.last_ip, t.revoked_at, t.areas_off`

func (s *SQLStore) selectTokens(where string) string {
	return s.q(fmt.Sprintf("SELECT %s FROM %s t LEFT JOIN %s c ON c.client_id = t.client_id WHERE %s", tokenCols, s.toks, s.clients, where))
}

func scanToken(sc interface{ Scan(...any) error }) (*Token, error) {
	var t Token
	var scopes string
	var accExp, refExp, created, last, revoked int64
	var areas sql.NullString
	if err := sc.Scan(&t.ID, &t.ClientID, &t.ClientName, &t.Audience, &t.Panel, &t.TenantID, &t.UserID, &scopes,
		&t.AccessHash, &accExp, &t.RefreshHash, &t.PrevRefreshHash, &refExp, &t.Label, &created, &last, &t.LastIP, &revoked, &areas); err != nil {
		return nil, err
	}
	t.AreasOff = parseAreas(areas)
	t.Scopes = splitScopes(scopes)
	t.AccessExpiresAt, t.RefreshExpiresAt = fromUnix(accExp), fromUnix(refExp)
	t.CreatedAt, t.LastUsedAt, t.RevokedAt = fromUnix(created), fromUnix(last), fromUnix(revoked)
	if t.Static() && t.ClientName == "" {
		t.ClientName = t.Label
	}
	return &t, nil
}

func (s *SQLStore) one(ctx context.Context, where string, args ...any) (*Token, error) {
	t, err := scanToken(s.db.QueryRowContext(ctx, s.selectTokens(where), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *SQLStore) CreateToken(ctx context.Context, t *Token) error {
	_, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf(
		`INSERT INTO %s (id, client_id, audience, panel, tenant_id, user_id, scopes, access_hash, access_expires_at,
		 refresh_hash, prev_refresh_hash, refresh_expires_at, label, created_at, last_used_at, last_ip, revoked_at, areas_off)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.toks)),
		t.ID, t.ClientID, t.Audience, t.Panel, t.TenantID, t.UserID, joinScopes(t.Scopes), t.AccessHash, unix(t.AccessExpiresAt),
		nullStr(t.RefreshHash), nullStr(t.PrevRefreshHash), unix(t.RefreshExpiresAt), t.Label, unix(t.CreatedAt),
		unix(t.LastUsedAt), t.LastIP, unix(t.RevokedAt), areasText(t.AreasOff))
	return err
}

func (s *SQLStore) Token(ctx context.Context, id string) (*Token, error) {
	return s.one(ctx, "t.id = ?", id)
}

func (s *SQLStore) TokenByAccess(ctx context.Context, h string) (*Token, error) {
	return s.one(ctx, "t.access_hash = ?", h)
}

func (s *SQLStore) TokenByRefresh(ctx context.Context, h string) (*Token, bool, error) {
	if h == "" {
		return nil, false, ErrNotFound
	}
	t, err := s.one(ctx, "t.refresh_hash = ?", h)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return t, false, err
	}
	t, err = s.one(ctx, "t.prev_refresh_hash = ?", h)
	return t, err == nil, err
}

func (s *SQLStore) RotateToken(ctx context.Context, id, old string, r Rotation) error {
	res, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf(
		`UPDATE %s SET prev_refresh_hash = refresh_hash, refresh_hash = ?, refresh_expires_at = ?,
		 access_hash = ?, access_expires_at = ?, last_used_at = ?
		 WHERE id = ? AND refresh_hash = ? AND revoked_at = 0`, s.toks)),
		r.RefreshHash, unix(r.RefreshExpiresAt), r.AccessHash, unix(r.AccessExpiresAt), unix(r.At), id, old)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *SQLStore) SetAreasOff(ctx context.Context, id string, areasOff []string) error {
	res, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf("UPDATE %s SET areas_off = ? WHERE id = ?", s.toks)), areasText(areasOff), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Token(ctx, id); err != nil { // MySQL counts changed rows only
			return err
		}
	}
	return nil
}

func (s *SQLStore) TouchToken(ctx context.Context, id string, at time.Time, ip string) error {
	_, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf("UPDATE %s SET last_used_at = ?, last_ip = ? WHERE id = ?", s.toks)), unix(at), ip, id)
	return err
}

func (s *SQLStore) RevokeToken(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, s.q(fmt.Sprintf("UPDATE %s SET revoked_at = ? WHERE id = ? AND revoked_at = 0", s.toks)), unix(at), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Token(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLStore) Tokens(ctx context.Context, f TokenFilter) ([]*Token, error) {
	where := []string{"1 = 1"}
	var args []any
	if f.UserID != "" {
		where, args = append(where, "t.user_id = ?"), append(args, f.UserID)
	}
	if f.TenantID != "" {
		where, args = append(where, "t.tenant_id = ?"), append(args, f.TenantID)
	}
	if f.Audience != "" {
		where, args = append(where, "t.audience = ?"), append(args, f.Audience)
	}
	if f.ActiveOnly {
		now := time.Now().Unix()
		where = append(where, `t.revoked_at = 0 AND (
			(t.client_id = ? AND (t.access_expires_at = 0 OR t.access_expires_at > ?)) OR
			(t.client_id <> ? AND t.refresh_expires_at > ?))`)
		args = append(args, StaticClientID, now, StaticClientID, now)
	}
	rows, err := s.db.QueryContext(ctx, s.selectTokens(strings.Join(where, " AND ")+" ORDER BY t.created_at DESC, t.id DESC"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *SQLStore) Prune(ctx context.Context, now, endedBefore, unusedBefore time.Time) error {
	eb := endedBefore.Unix()
	stmts := []struct {
		q    string
		args []any
	}{
		{fmt.Sprintf("DELETE FROM %s WHERE expires_at < ?", s.codes), []any{now.Unix()}},
		{fmt.Sprintf(`DELETE FROM %s WHERE (revoked_at <> 0 AND revoked_at < ?)
			OR (revoked_at = 0 AND client_id = ? AND access_expires_at <> 0 AND access_expires_at < ?)
			OR (revoked_at = 0 AND client_id <> ? AND refresh_expires_at < ?)`, s.toks),
			[]any{eb, StaticClientID, eb, StaticClientID, eb}},
		{fmt.Sprintf(`DELETE FROM %s WHERE (CASE WHEN last_used_at = 0 THEN created_at ELSE last_used_at END) < ?
			AND client_id NOT IN (SELECT client_id FROM %s)`, s.clients, s.toks), []any{unusedBefore.Unix()}},
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, s.q(st.q), st.args...); err != nil {
			return err
		}
	}
	return nil
}
