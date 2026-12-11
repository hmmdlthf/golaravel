# Database Migrations & Seeding

GoLaravel pairs **Ent ORM** with **Atlas** (from Ariga / Linux Foundation) to provide compile-time type-safety, versioned deterministic migrations, schema diffing, and hierarchical database seeders.

---

## 1. Overview & Architecture

- **Ent ORM (`app/schema/`)**: Pure Go schema definitions with zero runtime reflection.
- **Atlas Migrations (`database/migrations/`)**: Deterministic `.sql` migration files versioned by timestamp (`YYYYMMDDHHMMSS_<name>.sql`) and validated by cryptographic hash (`atlas.sum`).
- **Seeding Engine (`database/seeders/`)**: Type-safe hierarchical seeders executed sequentially with sub-millisecond execution times and timing logs.

---

## 2. Atlas Configuration (`atlas.hcl`)

GoLaravel projects define their Atlas migration configuration in `atlas.hcl`:

```hcl
env "local" {
  src = "ent://app/schema"
  dev = "sqlite://file?mode=memory&cache=shared"
  migration {
    dir = "file://database/migrations"
  }
}
```

For PostgreSQL or MySQL:

```hcl
env "local" {
  src = "ent://app/schema"
  dev = "docker://postgres/16/dev?search_path=public"
  migration {
    dir = "file://database/migrations"
  }
}
```

---

## 3. Migration Commands

### A. Generating Schema Diffs (`artisan migrate:diff`)

When you add or modify fields or edges in your Ent schemas (`app/schema/*.go`), compute the diff against the database state and generate an automatic versioned SQL migration:

```bash
artisan migrate:diff add_user_avatar
```

This inspects the Ent schema, runs the diff calculation against the dev database, and writes `database/migrations/<timestamp>_add_user_avatar.sql` and updates `atlas.sum`.

### B. Applying Migrations (`artisan migrate`)

`artisan migrate` applies pending files with GoLaravel's **native runner**, so servers don't need the `atlas` binary. The runner is built on Atlas's own Go library: its `migrate.Executor` decides what's pending and executes files, and its drivers split statements, check the database is clean and take the lock. GoLaravel adds the revision-table store, one transaction per file, and loading from an `fs.FS`. Atlas is still used to write migrations from Ent schemas (`migrate:diff`). A migration written by hand needs no atlas binary: `artisan make:migration <name>` creates the file and `artisan migrate:hash` rewrites `atlas.sum` after you edit it (`database.HashMigrations(dir)` in code).

```bash
# Uses DATABASE_URL / DB_URL from the environment, or sqlite://database.sqlite
artisan migrate

# Specify database URL and directory explicitly:
artisan migrate --url="postgres://user:pass@localhost:5432/myapp?sslmode=disable" --dir=database/migrations

# List what would run, without running it:
artisan migrate --dry-run
```

What the runner guarantees:

- **Integrity.** The directory is checked against `atlas.sum` exactly as Atlas does. If a file was edited, added without re-hashing or removed, the run is refused and the file is named.
- **Atlas's revision table.** History lives where `atlas migrate apply` keeps it, so the two tools agree in both directions (see *Revision table* below).
- **One transaction per file.** A file's statements and its revision row commit together. If a statement fails, the run stops with the file, the statement number and the statement text, and nothing from that file is committed. A file that starts with `-- atlas:txmode none` (for example, for `CREATE INDEX CONCURRENTLY`) runs outside a transaction. If such a file fails partway, the next run resumes after the last applied statement, as Atlas does.
- **Lock.** On PostgreSQL the whole run holds Atlas's own advisory lock (`pg_try_advisory_lock(2686470616)`). Two app instances starting together, or the runner and the atlas CLI, never migrate at the same time. The second one waits (`LockTimeout`, 10 minutes by default) and then finds nothing to do.
- **No re-runs.** A recorded version never runs again. A file that is older than the latest applied version and was never applied (an *out-of-order* file) is refused, as Atlas does by default.
- **First run on a non-empty database.** The run is refused when the database already has tables but no history. Run `migrate:baseline` first, or pass `--allow-dirty`.

Supported databases: **PostgreSQL** and **SQLite**. The standalone `artisan` binary registers the pgx and go-sqlite3 drivers; an app binary uses the drivers it imports (pgx or lib/pq for Postgres). For other URLs, such as `mysql://`, `migrate` and `migrate:status` fall back to the atlas CLI.

### C. Migration Status (`artisan migrate:status`)

```bash
artisan migrate:status
```

```text
Migration status: PENDING
  Current version: 20261225000100
  Baseline:        20261129000100
  Files: 62, pending: 1

  BASELINE   20261110000100_extensions_and_schemas.sql
  ...
  APPLIED    20261225000100_payment_tenancy_columns.sql  2026-11-30 17:39:44
  PENDING    20261226000100_add_loyalty.sql
```

Applied versions with no file in the directory show as `MISSING`. Unapplied files older than the current version show as `OUT OF ORDER`.

### D. Baselining an Existing Database (`artisan migrate:baseline <version>`)

Use this for a database whose schema was created without a revision table, for example by running the `.sql` files with `psql`. Baseline marks every version up to and including `<version>` as applied without running them. Later files are then applied by `artisan migrate`:

```bash
artisan migrate:baseline 20261129000100 --url="$DATABASE_URL"
artisan migrate --url="$DATABASE_URL"
```

Like `atlas migrate apply --baseline`, it records a single baseline revision (type 1). Baseline refuses a version that isn't in the directory, and a database that already has history.

### E. Migrating From Your Own Binary

Embed the directory and migrate at startup or from a subcommand. The functions take any `*sql.DB` and `fs.FS`:

```go
//go:embed migrations/*.sql migrations/atlas.sum
var migrationsFS embed.FS

dir, _ := fs.Sub(migrationsFS, "migrations")
res, err := database.Migrate(ctx, db, dir)             // apply pending
st, err := database.MigrationStatus(ctx, db, dir)      // applied / pending / missing
err = database.Baseline(ctx, db, dir, "20261129000100") // mark existing schema
```

`database.MigrateOptions` (optional last argument) sets `Dialect` (detected from the driver), `RevisionSchema`, `LockTimeout`, `AllowDirty` and a `Log` callback. A failed statement returns a `*database.MigrationError` with `File`, `Version`, `Index` and `Statement`. The sentinel errors are `ErrChecksum`, `ErrDirtyDatabase`, `ErrOutOfOrder`, `ErrPartialRevision`, `ErrBaseline`, `ErrMigrateLocked` and `ErrMigrateDialect`.

### Revision table

| | PostgreSQL | SQLite |
|---|---|---|
| Table | `atlas_schema_revisions.atlas_schema_revisions` (its own schema; `--revisions-schema` / `RevisionSchema` overrides it, and a `search_path` in the URL selects that schema, like Atlas) | `atlas_schema_revisions` |

Columns, as Atlas creates them: `version` varchar primary key, `description` varchar, `type` bigint (1 baseline, 2 executed, 4 resolved), `applied` / `total` bigint (statements), `executed_at` timestamptz, `execution_time` bigint (ns), `error` / `error_stmt` text, `hash` varchar (the file's `atlas.sum` hash), `partial_hashes` jsonb, `operator_version` varchar (`GoLaravel migrate` for rows the runner writes).

### F. Rolling Back Migrations (`artisan migrate:rollback`)

Rollback is not supported natively. This command calls `atlas migrate down`, which needs the atlas CLI and a dev database. In production, roll forward with a new migration instead.

### G. Creating Custom Migrations (`artisan make:migration`)

For custom raw SQL operations, stored procedures, or triggers:

```bash
artisan make:migration create_fulltext_indices
```

This creates an empty timestamped `.sql` file in `database/migrations/` and updates `atlas.sum`.

---

## 4. Database Seeding Engine

### A. Creating Seeders (`artisan make:seeder`)

Generate a new seeder class in `database/seeders/`:

```bash
artisan make:seeder UserSeeder
```

Generated file (`database/seeders/user_seeder.go`):

```go
package seeders

import (
	"context"
	"log/slog"

	"github.com/myproject/app"
	"github.com/golaravel/golaravel/pkg/hash"
)

type UserSeeder struct{}

func NewUserSeeder() *UserSeeder {
	return &UserSeeder{}
}

func (s *UserSeeder) Seed(ctx context.Context, client any) error {
	c := client.(*app.Client)
	slog.Info("Seeding initial users...")

	hashedPassword, _ := hash.Make("password123")
	_, err := c.User.Create().
		SetName("Administrator").
		SetEmail("admin@example.com").
		SetPassword(hashedPassword).
		SetRole("admin").
		Save(ctx)
	return err
}
```

### B. Hierarchical Orchestration (`DatabaseSeeder`)

Organize seeders sequentially inside `database/seeders/database_seeder.go`:

```go
package seeders

import (
	"context"
	"github.com/golaravel/golaravel/pkg/database"
)

type DatabaseSeeder struct{}

func NewDatabaseSeeder() *DatabaseSeeder {
	return &DatabaseSeeder{}
}

func (s *DatabaseSeeder) Seed(ctx context.Context, client any) error {
	runner := database.NewRunner(client)
	return runner.Call(ctx,
		NewUserSeeder(),
		NewInvoiceSeeder(),
		NewSettingSeeder(),
	)
}
```

### C. Running Seeders (`artisan db:seed`)

Execute the seeders against the database:

```bash
artisan db:seed
```

Output:
```text
==> Executing database seeders...
  Seeding: DatabaseSeeder...
  Seeding: UserSeeder...
  Seeded:  UserSeeder (46.896ms)
  Seeding: InvoiceSeeder...
  Seeded:  InvoiceSeeder (181µs)
  Seeded:  DatabaseSeeder (47.138ms)
INFO Database seeded successfully.
```

### D. In-App Programmatic Seeding

You can also run seeders programmatically in tests or during application bootstrap:

```go
runner := database.NewRunner(client)
if err := runner.Call(ctx, seeders.NewDatabaseSeeder()); err != nil {
    log.Fatalf("seeding failed: %v", err)
}
```
