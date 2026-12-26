package payroll

import (
	"database/sql"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// What payroll keeps, each a JSON record: people, advances, payslips and
// payments of contributions.
type (
	Record = records.Record
	Store  = records.Store
	// MemoryStore is a Store for tests.
	MemoryStore = records.MemoryStore
	// SQLStore keeps the records in one table, <prefix>payroll_records, on
	// SQLite, MySQL or Postgres.
	SQLStore = records.SQLStore
)

// ErrConflict is returned when someone else changed the record first.
var ErrConflict = records.ErrConflict

// NewSQLStore uses db; prefix (optional) is prepended to the table's name.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"payroll_records")
}
