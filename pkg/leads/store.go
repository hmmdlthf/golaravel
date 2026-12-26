package leads

import (
	"database/sql"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// What leads are kept in, each a JSON record.
type (
	Record = records.Record
	Store  = records.Store
	// MemoryStore is a Store for tests.
	MemoryStore = records.MemoryStore
	// SQLStore keeps the leads in one table, <prefix>leads, on SQLite, MySQL
	// or Postgres.
	SQLStore = records.SQLStore
)

const kindLead = "lead"

// ErrConflict is returned when someone else changed the lead first.
var ErrConflict = records.ErrConflict

// NewSQLStore uses db; prefix (optional) is prepended to the table's name.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"leads")
}
