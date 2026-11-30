package artisan

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// errNoNativeDriver means the URL's database has no registered database/sql
// driver in this binary (or isn't supported natively), so the command falls
// back to the atlas CLI where that is equivalent.
var errNoNativeDriver = errors.New("no native driver")

// openMigrateDB opens an Atlas-style database URL with a database/sql driver
// registered in this binary: postgres:// and postgresql:// with pgx or
// lib/pq, sqlite:// with mattn/go-sqlite3 or modernc.org/sqlite. The
// standalone artisan binary registers pgx and go-sqlite3; an app's own
// binary uses whatever drivers it imports.
func openMigrateDB(raw string) (*sql.DB, database.MigrateOptions, error) {
	var opts database.MigrateOptions
	u, err := url.Parse(raw)
	if err != nil {
		return nil, opts, fmt.Errorf("invalid database URL: %w", err)
	}
	drivers := sql.Drivers()
	pick := func(names ...string) string {
		for _, n := range names {
			if slices.Contains(drivers, n) {
				return n
			}
		}
		return ""
	}
	var driver, dsn string
	switch u.Scheme {
	case "postgres", "postgresql":
		driver, dsn = pick("pgx", "postgres"), raw
		opts.Dialect = database.Postgres
		// A schema-bound Atlas URL keeps its revision table in that schema.
		if sp := u.Query().Get("search_path"); sp != "" && !strings.Contains(sp, ",") {
			opts.RevisionSchema = sp
		}
	case "sqlite", "sqlite3":
		driver = pick("sqlite3", "sqlite")
		dsn = "file:" + u.Host + u.Path
		if u.RawQuery != "" {
			dsn += "?" + u.RawQuery
		}
		opts.Dialect = database.SQLite
	}
	if driver == "" {
		return nil, opts, errNoNativeDriver
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, opts, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, opts, fmt.Errorf("connect: %w", err)
	}
	return db, opts, nil
}

func flagValue(args []string, name string) string {
	for _, a := range args {
		if strings.HasPrefix(a, name+"=") {
			return strings.TrimPrefix(a, name+"=")
		}
	}
	return ""
}

// migrateSetup opens the database and the migration directory for the
// native commands.
func migrateSetup(args []string) (database.MigratorConfig, *sql.DB, database.MigrateOptions, error) {
	cfg := resolveMigratorConfig(args)
	db, opts, err := openMigrateDB(cfg.URL)
	if err != nil {
		return cfg, nil, opts, err
	}
	if s := flagValue(args, "--revisions-schema"); s != "" {
		opts.RevisionSchema = s
	}
	opts.AllowDirty = hasFlag(args, "--allow-dirty")
	opts.Log = func(format string, a ...any) {
		fmt.Printf("  \033[90m-\033[0m "+format+"\n", a...)
	}
	return cfg, db, opts, nil
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func runMigrate(args []string) error {
	ctx, cancel := signalContext()
	defer cancel()
	cfg, db, opts, err := migrateSetup(args)
	if errors.Is(err, errNoNativeDriver) {
		return runMigrateAtlas(ctx, cfg, args)
	}
	if err != nil {
		return err
	}
	defer db.Close()
	fsys := os.DirFS(cfg.Dir)

	if hasFlag(args, "--dry-run") {
		st, err := database.MigrationStatus(ctx, db, fsys, opts)
		if err != nil {
			return err
		}
		if len(st.Pending) == 0 {
			fmt.Println("\033[32mINFO\033[0m Nothing to migrate.")
		}
		for _, f := range st.Pending {
			fmt.Printf("\033[33mPENDING\033[0m %s (%d statements)\n", f.Name, len(f.Stmts))
		}
		return nil
	}

	fmt.Printf("\033[34m==>\033[0m Migrating %s from %s...\n", redactURL(cfg.URL), cfg.Dir)
	res, err := database.Migrate(ctx, db, fsys, opts)
	if res != nil && len(res.Applied) > 0 {
		fmt.Printf("\033[32mINFO\033[0m Applied %d migration(s), now at %s.\n", len(res.Applied), res.Current)
	}
	if err != nil {
		return err
	}
	if len(res.Applied) == 0 {
		fmt.Printf("\033[32mINFO\033[0m Nothing to migrate (at %s).\n", orNone(res.Current))
	}
	return nil
}

func runMigrateAtlas(ctx context.Context, cfg database.MigratorConfig, args []string) error {
	fmt.Printf("\033[33mWARN\033[0m No native driver for %s in this binary; using the atlas CLI.\n", redactURL(cfg.URL))
	out, err := database.NewMigrator(cfg).Apply(ctx, hasFlag(args, "--dry-run"))
	if err != nil {
		return err
	}
	if out != "" {
		fmt.Println(out)
	}
	return nil
}

func runMigrateStatus(args []string) error {
	ctx, cancel := signalContext()
	defer cancel()
	cfg, db, opts, err := migrateSetup(args)
	if errors.Is(err, errNoNativeDriver) {
		out, err := database.NewMigrator(cfg).Status(ctx)
		if err != nil {
			return err
		}
		fmt.Println(out)
		return nil
	}
	if err != nil {
		return err
	}
	defer db.Close()
	st, err := database.MigrationStatus(ctx, db, os.DirFS(cfg.Dir), opts)
	if err != nil {
		return err
	}
	printMigrationState(st)
	return nil
}

func printMigrationState(st *database.MigrationState) {
	state := "\033[32mOK\033[0m"
	switch {
	case st.Partial != nil || len(st.OutOfOrder) > 0 || len(st.Missing) > 0:
		state = "\033[31mATTENTION\033[0m"
	case len(st.Pending) > 0:
		state = "\033[33mPENDING\033[0m"
	}
	fmt.Printf("Migration status: %s\n", state)
	fmt.Printf("  Current version: %s\n", orNone(st.Current))
	if st.Baseline != "" {
		fmt.Printf("  Baseline:        %s\n", st.Baseline)
	}
	fmt.Printf("  Files: %d, pending: %d\n\n", len(st.Files), len(st.Pending))

	recorded := map[string]database.MigrationRevision{}
	for _, r := range st.Revisions {
		recorded[r.Version] = r
	}
	pending := map[string]bool{}
	for _, f := range st.Pending {
		pending[f.Version] = true
	}
	for _, f := range st.Files {
		r, ok := recorded[f.Version]
		switch {
		case st.Partial != nil && st.Partial.Version == f.Version:
			fmt.Printf("  \033[31mPARTIAL\033[0m    %s (%d/%d statements: %s)\n", f.Name, r.Applied, r.Total, r.Error)
		case ok && r.Type&database.RevisionBaseline != 0:
			fmt.Printf("  \033[36mBASELINE\033[0m   %s\n", f.Name)
		case ok:
			fmt.Printf("  \033[32mAPPLIED\033[0m    %s  %s\n", f.Name, r.ExecutedAt.Local().Format(time.DateTime))
		case pending[f.Version]:
			fmt.Printf("  \033[33mPENDING\033[0m    %s\n", f.Name)
		case slices.ContainsFunc(st.OutOfOrder, func(o database.MigrationFile) bool { return o.Version == f.Version }):
			fmt.Printf("  \033[31mOUT OF ORDER\033[0m %s (older than %s, never applied)\n", f.Name, st.Current)
		default: // before the baseline
			fmt.Printf("  \033[36mBASELINE\033[0m   %s\n", f.Name)
		}
	}
	for _, m := range st.Missing {
		fmt.Printf("  \033[31mMISSING\033[0m    %s_%s (applied, but no file in the directory)\n", m.Version, m.Description)
	}
}

func runMigrateBaseline(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "--") {
		return fmt.Errorf("missing version. Usage: artisan migrate:baseline <version>")
	}
	version := args[0]
	ctx, cancel := signalContext()
	defer cancel()
	cfg, db, opts, err := migrateSetup(args[1:])
	if errors.Is(err, errNoNativeDriver) {
		return fmt.Errorf("migrate:baseline needs a postgres or sqlite driver for %s (atlas: use `atlas migrate apply --baseline %s`, which also applies later files)", redactURL(cfg.URL), version)
	}
	if err != nil {
		return err
	}
	defer db.Close()
	if err := database.Baseline(ctx, db, os.DirFS(cfg.Dir), version, opts); err != nil {
		return err
	}
	fmt.Printf("\033[32mINFO\033[0m Marked every migration up to %s as applied (baseline). Run `artisan migrate` for later ones.\n", version)
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// redactURL hides the password of a database URL.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	return u.Redacted()
}
