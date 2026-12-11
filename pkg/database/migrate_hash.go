package database

import (
	"fmt"
	"os"

	"ariga.io/atlas/sql/migrate"
)

// HashMigrations writes atlas.sum for the migration directory dir, the same
// file `atlas migrate hash` writes, without the atlas binary. Run it after
// adding or editing a migration file by hand; Migrate refuses a directory
// whose atlas.sum doesn't match.
func HashMigrations(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("migrate: %s is not a directory", dir)
	}
	d, err := migrate.NewLocalDir(dir)
	if err != nil {
		return fmt.Errorf("migrate: open %s: %w", dir, err)
	}
	sum, err := d.Checksum()
	if err != nil {
		return fmt.Errorf("migrate: hash %s: %w", dir, err)
	}
	if err := migrate.WriteSumFile(d, sum); err != nil {
		return fmt.Errorf("migrate: write atlas.sum: %w", err)
	}
	return nil
}
