package support

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// SQLStore keeps tickets, messages, recordings and intakes in SQL (SQLite,
// MySQL, Postgres). Tables: <prefix>support_tickets, support_messages,
// support_recordings and support_intakes. Create them with Migrate, or with
// the app's own migration of the same shape.
//
// With several connections to SQLite, set a busy timeout (for example
// "?_busy_timeout=5000"); every write transaction here begins with a write.
//
// Times are Unix seconds (0 = none), except message and intake creation
// times and the receipts, which are Unix nanoseconds so their order within a
// second holds.
type SQLStore struct {
	db *sql.DB
	d  database.Dialect

	tickets, messages, recordings, intakes string

	mu       sync.Mutex
	lastNano int64
}

var (
	_ Store          = (*SQLStore)(nil)
	_ IntakeStore    = (*SQLStore)(nil)
	_ RecordingStore = (*SQLStore)(nil)
	_ MessageCounter = (*SQLStore)(nil)
)

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{
		db: db, d: d,
		tickets:    p + "support_tickets",
		messages:   p + "support_messages",
		recordings: p + "support_recordings",
		intakes:    p + "support_intakes",
	}
	for _, name := range []string{s.tickets, s.messages, s.recordings, s.intakes} {
		if !database.ValidIdentifier(name) {
			return nil, fmt.Errorf("support: invalid table name %q", name)
		}
	}
	return s, nil
}

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	// MySQL allows no default on a TEXT column before 8.0.13; the other
	// databases, and every insert here, give the value.
	textDefault := " DEFAULT ''"
	if s.d == database.MySQL {
		textDefault = ""
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', panel_id %s NOT NULL DEFAULT '',
			parent_ticket_id %s NOT NULL DEFAULT '', user_key %s NOT NULL DEFAULT '', user_name %s NOT NULL DEFAULT '',
			user_email %s NOT NULL DEFAULT '', subject %s NOT NULL, category %s NOT NULL DEFAULT '',
			mode %s NOT NULL DEFAULT '', status %s NOT NULL DEFAULT '', priority %s NOT NULL DEFAULT '',
			department %s NOT NULL DEFAULT '', language %s NOT NULL DEFAULT '', voice_id %s NOT NULL DEFAULT '',
			feasibility %s NOT NULL DEFAULT '', complexity_notes %s NOT NULL, escalated_at BIGINT NOT NULL DEFAULT 0,
			escalated_reason %s NOT NULL, escalated_by %s NOT NULL DEFAULT '', target_panel %s NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, resolved_at BIGINT NOT NULL DEFAULT 0,
			user_delivered_at BIGINT NOT NULL DEFAULT 0, user_read_at BIGINT NOT NULL DEFAULT 0,
			staff_delivered_at BIGINT NOT NULL DEFAULT 0, staff_read_at BIGINT NOT NULL DEFAULT 0)`,
			s.tickets, k, k, k, k, k, k, k, text, k, k, k, k, k, k, k, k, text, text, k, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, ticket_id %s NOT NULL, sender_type %s NOT NULL DEFAULT '', sender_name %s NOT NULL DEFAULT '',
			sender_role %s NOT NULL DEFAULT '', content %s NOT NULL, original_language %s NOT NULL DEFAULT '',
			translated_english %s NOT NULL, audio_url %s NOT NULL, recording_id %s NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL)`,
			s.messages, k, k, k, k, k, text, k, text, text, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, ticket_id %s NOT NULL, mime_type %s NOT NULL DEFAULT '',
			duration_seconds DOUBLE PRECISION NOT NULL DEFAULT 0, language %s NOT NULL DEFAULT '',
			path %s NOT NULL, url %s NOT NULL, original_text %s NOT NULL, translated_english %s NOT NULL,
			audio %s, created_at BIGINT NOT NULL DEFAULT 0)`,
			s.recordings, k, k, k, k, text, text, text, text, s.d.BlobType()),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, ticket_id %s NOT NULL DEFAULT '', tenant_id %s NOT NULL DEFAULT '',
			kind %s NOT NULL DEFAULT '', summary %s NOT NULL, details %s NOT NULL, level %s NOT NULL DEFAULT '',
			original %s NOT NULL, app_name %s NOT NULL DEFAULT '', app_version %s NOT NULL DEFAULT '',
			status %s NOT NULL DEFAULT '', reason %s NOT NULL%s, recording_id %s NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL)`,
			s.intakes, k, k, k, k, text, text, k, text, k, k, k, text, textDefault, k),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// Tables made by v1.39.0 lack the columns added since.
	for _, c := range []struct{ name, typ string }{{"reason", text}, {"recording_id", k}} {
		if _, err := s.db.ExecContext(ctx, "SELECT "+c.name+" FROM "+s.intakes+" WHERE 1=0"); err == nil {
			continue
		}
		q := "ALTER TABLE " + s.intakes + " ADD COLUMN " + c.name + " " + c.typ + " NOT NULL"
		if c.typ != text {
			q += " DEFAULT ''"
		} else {
			q += textDefault
		}
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	for _, c := range receiptCols {
		if _, err := s.db.ExecContext(ctx, "SELECT "+c+" FROM "+s.tickets+" WHERE 1=0"); err == nil {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+s.tickets+" ADD COLUMN "+c+" BIGINT NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	idx := []struct{ table, name, cols string }{
		{s.tickets, "user", "user_key, tenant_id"},
		{s.tickets, "target", "target_panel, status"},
		{s.tickets, "tenant", "tenant_id"},
		{s.messages, "ticket", "ticket_id, created_at"},
		{s.intakes, "ticket", "ticket_id"},
		{s.intakes, "tenant", "tenant_id, status"},
	}
	for _, i := range idx {
		name := i.table + "_" + i.name + "_idx"
		q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, i.table, i.cols)
		if s.d == database.MySQL {
			q = fmt.Sprintf("CREATE INDEX %s ON %s (%s)", name, i.table, i.cols)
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

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type scanner interface{ Scan(dest ...any) error }

// ticketCols are the ticket columns after id, in the order ticketArgs lists them.
var ticketCols = []string{
	"tenant_id", "panel_id", "parent_ticket_id", "user_key", "user_name", "user_email", "subject", "category",
	"mode", "status", "priority", "department", "language", "voice_id", "feasibility", "complexity_notes",
	"escalated_at", "escalated_reason", "escalated_by", "target_panel", "created_at", "updated_at", "resolved_at",
}

// receiptCols are the ticket's Receipts, in nanoseconds. Only MarkReceipt
// writes them, so they are not among ticketCols.
var receiptCols = []string{"user_delivered_at", "user_read_at", "staff_delivered_at", "staff_read_at"}

func fromNano(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func unixPtr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return unix(*t)
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func fromUnixPtr(n int64) *time.Time {
	if n == 0 {
		return nil
	}
	t := time.Unix(n, 0)
	return &t
}

// nano returns now in Unix nanoseconds, strictly increasing within this store
// so rows added one after another keep their order even on a coarse clock.
func (s *SQLStore) nano() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := time.Now().UnixNano()
	if n <= s.lastNano {
		n = s.lastNano + 1
	}
	s.lastNano = n
	return n
}

func (s *SQLStore) q(query string) string { return s.d.Rebind(query) }

func ticketArgs(t *Ticket) []any {
	voiceID := ""
	if t.Voice != nil {
		voiceID = t.Voice.ID
	}
	return []any{
		t.TenantID, t.PanelID, t.ParentTicketID, t.UserKey, t.UserName, t.UserEmail, t.Subject, t.Category,
		t.Mode, t.Status, t.Priority, t.Department, t.Language, voiceID, t.Feasibility, t.ComplexityNotes,
		unixPtr(t.EscalatedAt), t.EscalatedReason, t.EscalatedBy, t.TargetPanel,
		unix(t.CreatedAt), unix(t.UpdatedAt), unixPtr(t.ResolvedAt),
	}
}

func (s *SQLStore) selectTickets() string {
	return "SELECT id, " + strings.Join(ticketCols, ", ") + ", " + strings.Join(receiptCols, ", ") + " FROM " + s.tickets
}

// scanTicket reads a row of selectTickets; the voice ID comes back separately.
func scanTicket(r scanner) (*Ticket, string, error) {
	var t Ticket
	var voiceID string
	var escalated, created, updated, resolved int64
	var receipts [4]int64
	err := r.Scan(&t.ID, &t.TenantID, &t.PanelID, &t.ParentTicketID, &t.UserKey, &t.UserName, &t.UserEmail,
		&t.Subject, &t.Category, &t.Mode, &t.Status, &t.Priority, &t.Department, &t.Language, &voiceID,
		&t.Feasibility, &t.ComplexityNotes, &escalated, &t.EscalatedReason, &t.EscalatedBy, &t.TargetPanel,
		&created, &updated, &resolved, &receipts[0], &receipts[1], &receipts[2], &receipts[3])
	if err != nil {
		return nil, "", err
	}
	t.EscalatedAt, t.CreatedAt, t.UpdatedAt, t.ResolvedAt = fromUnixPtr(escalated), fromUnix(created), fromUnix(updated), fromUnixPtr(resolved)
	t.Receipts = Receipts{
		UserDeliveredAt: fromNano(receipts[0]), UserReadAt: fromNano(receipts[1]),
		StaffDeliveredAt: fromNano(receipts[2]), StaffReadAt: fromNano(receipts[3]),
	}
	return &t, voiceID, nil
}

func (s *SQLStore) ticketExists(ctx context.Context, x execer, id string) (bool, error) {
	var got string
	err := x.QueryRowContext(ctx, s.q("SELECT id FROM "+s.tickets+" WHERE id = ?"), id).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

var errRecordingNotFound = errors.New("support: recording not found")

func notFound(id string) error { return fmt.Errorf("%w: %s", ErrTicketNotFound, id) }

// inTx runs fn in a transaction, committing when it returns nil.
func (s *SQLStore) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// CreateTicket stores a ticket, filling ID and CreatedAt when empty and
// setting UpdatedAt. A Voice on the ticket is stored as its recording.
func (s *SQLStore) CreateTicket(ctx context.Context, t *Ticket) error {
	if t.ID == "" {
		t.ID = GenerateTicketID()
	}
	now := time.Now()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if t.Voice != nil {
			if err := s.putRecording(ctx, tx, t.ID, t.Voice); err != nil {
				return err
			}
		}
		ph := strings.TrimSuffix(strings.Repeat("?, ", len(ticketCols)+1), ", ")
		_, err := tx.ExecContext(ctx,
			s.q("INSERT INTO "+s.tickets+" (id, "+strings.Join(ticketCols, ", ")+") VALUES ("+ph+")"),
			append([]any{t.ID}, ticketArgs(t)...)...)
		return err
	})
}

// GetTicket returns the ticket with its messages (oldest first) and its
// latest voice recording.
func (s *SQLStore) GetTicket(ctx context.Context, id string) (*Ticket, error) {
	t, voiceID, err := scanTicket(s.db.QueryRowContext(ctx, s.q(s.selectTickets()+" WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(id)
	}
	if err != nil {
		return nil, err
	}
	t.Messages = []SupportMessage{}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, ticket_id, sender_type, sender_name, sender_role, content,
		original_language, translated_english, audio_url, recording_id, created_at
		FROM `+s.messages+` WHERE ticket_id = ? ORDER BY created_at, id`), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m SupportMessage
		var created int64
		if err := rows.Scan(&m.ID, &m.TicketID, &m.SenderType, &m.SenderName, &m.SenderRole, &m.Content,
			&m.OriginalLanguage, &m.TranslatedEnglish, &m.AudioURL, &m.RecordingID, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = time.Unix(0, created)
		t.Messages = append(t.Messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if voiceID != "" {
		_, rec, err := s.GetRecording(ctx, voiceID)
		switch {
		case err == nil:
			t.Voice = rec
		case !errors.Is(err, errRecordingNotFound):
			return nil, err
		}
	}
	return t, nil
}

// likeEscape escapes the LIKE wildcards in v, using "!" as the escape character.
func likeEscape(v string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(v)
}

// ListTickets returns the matching tickets without messages, most recently
// updated first. A tenant or panel filter matches only tickets with exactly
// that tenant or panel.
func (s *SQLStore) ListTickets(ctx context.Context, f TicketFilter) ([]*Ticket, error) {
	var where []string
	var args []any
	eq := func(col, v string) {
		if v != "" {
			where = append(where, col+" = ?")
			args = append(args, v)
		}
	}
	eq("tenant_id", f.TenantID)
	eq("panel_id", f.PanelID)
	eq("category", f.Category)
	eq("mode", f.Mode)
	eq("status", f.Status)
	eq("user_key", f.UserKey)
	eq("department", f.Department)
	if f.TargetPanel != "" {
		if f.IncludeEmptyTarget {
			where = append(where, "(target_panel = '' OR target_panel = ?)")
		} else {
			where = append(where, "target_panel = ?")
		}
		args = append(args, f.TargetPanel)
	}
	if f.Search != "" {
		where = append(where, "(LOWER(subject) LIKE ? ESCAPE '!' OR LOWER(user_name) LIKE ? ESCAPE '!')")
		pat := "%" + likeEscape(strings.ToLower(f.Search)) + "%"
		args = append(args, pat, pat)
	}
	query := s.selectTickets()
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY updated_at DESC, created_at DESC, id"
	if f.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []*Ticket{}
	for rows.Next() {
		t, _, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// AddMessage stores a message on a ticket, filling ID and CreatedAt when
// empty, and marks the ticket updated.
func (s *SQLStore) AddMessage(ctx context.Context, ticketID string, msg *SupportMessage) error {
	if msg.ID == "" {
		msg.ID = GenerateMessageID()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Unix(0, s.nano())
	}
	msg.TicketID = ticketID
	// The transaction starts with a write, so SQLite takes its write lock at
	// once instead of upgrading a read snapshot that another writer can stale.
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, s.q("UPDATE "+s.tickets+" SET updated_at = ? WHERE id = ?"), time.Now().Unix(), ticketID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			// Some engines count only changed rows, so check by ID.
			if ok, err := s.ticketExists(ctx, tx, ticketID); err != nil {
				return err
			} else if !ok {
				return notFound(ticketID)
			}
		}
		_, err = tx.ExecContext(ctx, s.q(`INSERT INTO `+s.messages+` (id, ticket_id, sender_type, sender_name,
			sender_role, content, original_language, translated_english, audio_url, recording_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			msg.ID, ticketID, msg.SenderType, msg.SenderName, msg.SenderRole, msg.Content, msg.OriginalLanguage,
			msg.TranslatedEnglish, msg.AudioURL, msg.RecordingID, msg.CreatedAt.UnixNano())
		return err
	})
}

// UpdateTicket writes the ticket's own columns (not its messages) and stores
// its Voice recording when set. A ticket without Voice keeps its recording.
func (s *SQLStore) UpdateTicket(ctx context.Context, t *Ticket) error {
	t.UpdatedAt = time.Now()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		cols := make([]string, 0, len(ticketCols))
		args := make([]any, 0, len(ticketCols)+1)
		all := ticketArgs(t)
		for i, c := range ticketCols {
			// created_at never changes; voice_id changes only with a Voice.
			if c == "created_at" || c == "voice_id" && t.Voice == nil {
				continue
			}
			cols = append(cols, c+" = ?")
			args = append(args, all[i])
		}
		// Write first (see AddMessage); the recording follows in the same transaction.
		res, err := tx.ExecContext(ctx, s.q("UPDATE "+s.tickets+" SET "+strings.Join(cols, ", ")+" WHERE id = ?"), append(args, t.ID)...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			if ok, err := s.ticketExists(ctx, tx, t.ID); err != nil {
				return err
			} else if !ok {
				return notFound(t.ID)
			}
		}
		if t.Voice != nil {
			return s.putRecording(ctx, tx, t.ID, t.Voice)
		}
		return nil
	})
}

// updateOne runs an UPDATE of one ticket and reports ErrTicketNotFound when
// no such ticket exists.
func (s *SQLStore) updateOne(ctx context.Context, id, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, s.q(query), append(args, id)...)
	if err != nil {
		return err
	}
	// Some engines count only rows whose value changed, so check by ID.
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	ok, err := s.ticketExists(ctx, s.db, id)
	if err != nil {
		return err
	}
	if !ok {
		return notFound(id)
	}
	return nil
}

// MarkReceipt implements ReceiptStore.
func (s *SQLStore) MarkReceipt(ctx context.Context, ticketID string, side Side, read bool, at time.Time) (bool, error) {
	delivered, seen := receiptCols[0], receiptCols[1]
	if side == SideStaff {
		delivered, seen = receiptCols[2], receiptCols[3]
	}
	n := at.UnixNano()
	set, guard, args := delivered+" = ?", delivered+" < ?", []any{n, ticketID, n}
	if read {
		// Never move delivered back while moving read on.
		set = seen + " = ?, " + delivered + " = CASE WHEN " + delivered + " < ? THEN ? ELSE " + delivered + " END"
		guard, args = seen+" < ?", []any{n, n, n, ticketID, n}
	}
	res, err := s.db.ExecContext(ctx, s.q("UPDATE "+s.tickets+" SET "+set+" WHERE id = ? AND "+guard), args...)
	if err != nil {
		return false, err
	}
	changed, err := res.RowsAffected()
	return changed > 0, err
}

// UpdateTicketStatus sets the status; resolving or closing also stamps ResolvedAt.
func (s *SQLStore) UpdateTicketStatus(ctx context.Context, id string, status string) error {
	now := time.Now().Unix()
	if status == StatusResolved || status == StatusClosed {
		return s.updateOne(ctx, id, "UPDATE "+s.tickets+" SET status = ?, updated_at = ?, resolved_at = ? WHERE id = ?", status, now, now)
	}
	return s.updateOne(ctx, id, "UPDATE "+s.tickets+" SET status = ?, updated_at = ? WHERE id = ?", status, now)
}

// UpdateTicketMode sets the mode.
func (s *SQLStore) UpdateTicketMode(ctx context.Context, id string, mode string) error {
	return s.updateOne(ctx, id, "UPDATE "+s.tickets+" SET mode = ?, updated_at = ? WHERE id = ?", mode, time.Now().Unix())
}

// EscalateTicket hands the ticket to targetPanel: escalated status, live mode.
func (s *SQLStore) EscalateTicket(ctx context.Context, id string, targetPanel string, reason string) error {
	now := time.Now().Unix()
	return s.updateOne(ctx, id, "UPDATE "+s.tickets+` SET status = ?, mode = ?, target_panel = ?, escalated_at = ?,
		escalated_reason = ?, updated_at = ? WHERE id = ?`, StatusEscalated, ModeLive, targetPanel, now, reason, now)
}

// putRecording inserts or replaces a recording. Audio is kept in the row only
// when it is not on disk.
func (s *SQLStore) putRecording(ctx context.Context, x execer, ticketID string, rec *VoiceRecording) error {
	if rec.ID == "" {
		return errors.New("support: recording has no ID")
	}
	var audio any
	if rec.Path == "" {
		data := rec.AudioData
		if len(data) == 0 && rec.AudioBase64 != "" {
			var err error
			if data, err = base64.StdEncoding.DecodeString(rec.AudioBase64); err != nil {
				return fmt.Errorf("support: recording audio: %w", err)
			}
		}
		if len(data) > 0 {
			audio = data
		}
	}
	_, err := x.ExecContext(ctx, s.d.Upsert(s.recordings, "id", "ticket_id", "mime_type", "duration_seconds", "language",
		"path", "url", "original_text", "translated_english", "audio", "created_at"),
		rec.ID, ticketID, rec.MimeType, rec.DurationSeconds, rec.Language, rec.Path, rec.URL, rec.OriginalText,
		rec.TranslatedEnglish, audio, unix(rec.CreatedAt))
	return err
}

// AddRecording stores a recording against a ticket.
func (s *SQLStore) AddRecording(ctx context.Context, ticketID string, rec *VoiceRecording) error {
	return s.putRecording(ctx, s.db, ticketID, rec)
}

// GetRecording returns a recording and the ticket that owns it.
func (s *SQLStore) GetRecording(ctx context.Context, id string) (string, *VoiceRecording, error) {
	var rec VoiceRecording
	var ticketID string
	var created int64
	err := s.db.QueryRowContext(ctx, s.q(`SELECT ticket_id, mime_type, duration_seconds, language, path, url,
		original_text, translated_english, audio, created_at FROM `+s.recordings+` WHERE id = ?`), id).
		Scan(&ticketID, &rec.MimeType, &rec.DurationSeconds, &rec.Language, &rec.Path, &rec.URL,
			&rec.OriginalText, &rec.TranslatedEnglish, &rec.AudioData, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("%w: %s", errRecordingNotFound, id)
	}
	if err != nil {
		return "", nil, err
	}
	rec.ID, rec.CreatedAt = id, fromUnix(created)
	if len(rec.AudioData) > 0 {
		rec.AudioBase64 = base64.StdEncoding.EncodeToString(rec.AudioData)
	}
	return ticketID, &rec, nil
}

// AddIntake stores an intake, filling ID, Status and CreatedAt when empty.
func (s *SQLStore) AddIntake(ctx context.Context, in *Intake) error {
	if in.ID == "" {
		in.ID = GenerateIntakeID()
	}
	if in.Status == "" {
		in.Status = IntakeStatusNew
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Unix(0, s.nano())
	}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO `+s.intakes+` (id, ticket_id, tenant_id, kind, summary, details,
		level, original, app_name, app_version, status, reason, recording_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		in.ID, in.TicketID, in.TenantID, in.Kind, in.Summary, in.Details, in.Level, in.Original, in.AppName,
		in.AppVersion, in.Status, in.Reason, in.RecordingID, in.CreatedAt.UnixNano())
	return err
}

// ListIntakes returns the matching intakes, oldest first.
func (s *SQLStore) ListIntakes(ctx context.Context, f IntakeFilter) ([]*Intake, error) {
	var where []string
	var args []any
	for _, c := range []struct{ col, v string }{
		{"ticket_id", f.TicketID}, {"tenant_id", f.TenantID}, {"kind", f.Kind}, {"status", f.Status},
	} {
		if c.v != "" {
			where = append(where, c.col+" = ?")
			args = append(args, c.v)
		}
	}
	if !f.Since.IsZero() {
		where = append(where, "created_at >= ?")
		args = append(args, f.Since.UnixNano())
	}
	query := `SELECT id, ticket_id, tenant_id, kind, summary, details, level, original, app_name, app_version,
		status, reason, recording_id, created_at FROM ` + s.intakes
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, s.q(query+" ORDER BY created_at, id"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Intake{}
	for rows.Next() {
		var in Intake
		var created int64
		if err := rows.Scan(&in.ID, &in.TicketID, &in.TenantID, &in.Kind, &in.Summary, &in.Details, &in.Level,
			&in.Original, &in.AppName, &in.AppVersion, &in.Status, &in.Reason, &in.RecordingID, &created); err != nil {
			return nil, err
		}
		in.CreatedAt = time.Unix(0, created)
		out = append(out, &in)
	}
	return out, rows.Err()
}

// CountUserMessages implements MessageCounter.
func (s *SQLStore) CountUserMessages(ctx context.Context, tenantID, userKey string, since time.Time) (int, error) {
	// A ticket is updated with each of its messages, so older ones need no look.
	query := "SELECT COUNT(*) FROM " + s.tickets + " t JOIN " + s.messages + ` m ON m.ticket_id = t.id
		WHERE t.tenant_id = ? AND t.updated_at >= ? AND m.sender_type = 'user' AND m.created_at >= ?`
	args := []any{tenantID, since.Unix(), since.UnixNano()}
	if userKey != "" {
		query += " AND t.user_key = ?"
		args = append(args, userKey)
	}
	n := 0
	err := s.db.QueryRowContext(ctx, s.q(query), args...).Scan(&n)
	return n, err
}

// DeleteBefore deletes the tickets nobody wrote on since before, with their
// messages, recordings and intakes, and returns how many. Audio kept on a disk
// stays there. Use it to keep conversations no longer than you say you do.
func (s *SQLStore) DeleteBefore(ctx context.Context, before time.Time) (int, error) {
	deleted := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		// The tickets go last: they say which rows belong to them.
		old := "(SELECT id FROM " + s.tickets + " WHERE updated_at < ?)"
		for _, table := range []string{s.messages, s.recordings, s.intakes} {
			if _, err := tx.ExecContext(ctx, s.q("DELETE FROM "+table+" WHERE ticket_id IN "+old), before.Unix()); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, s.q("DELETE FROM "+s.tickets+" WHERE updated_at < ?"), before.Unix())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		deleted = int(n)
		return err
	})
	return deleted, err
}
