// Package backupcmd holds Artisan commands for pkg/backup:
//
//	backup:run    [-label "before v1.2.0"] [-local] [-database-only]
//	backup:list   [-max-age 26h]
//	backup:check
//
// The app fills in the settings, from its environment or flags of its own.
package backupcmd

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artisan"
	"github.com/hmmdlthf/golaravel/pkg/backup"
	"github.com/hmmdlthf/golaravel/pkg/storage/storagecmd"
)

// Config configures the commands.
type Config struct {
	Backup *backup.Backup
	// CheckQuery must return a number above zero in a restored backup.
	CheckQuery string
	Out        io.Writer // os.Stdout when nil
}

func (c Config) out() io.Writer {
	if c.Out != nil {
		return c.Out
	}
	return os.Stdout
}

// Commands returns backup:run, backup:list and backup:check.
func Commands(c Config) []*artisan.Command {
	return []*artisan.Command{
		{Name: "backup:run", Description: "Back up the database and files", Run: c.Run},
		{Name: "backup:list", Description: "List the backups on this server", Run: c.List},
		{Name: "backup:check", Description: "Restore the newest backup into a test database", Run: c.Check},
	}
}

// Run runs backup:run.
func (c Config) Run(args []string) error {
	fs := flag.NewFlagSet("backup:run", flag.ContinueOnError)
	label := fs.String("label", "", "added to the file names")
	local := fs.Bool("local", false, "keep it on this server only (before a migration, when a bucket that is down must not stop it)")
	databaseOnly := fs.Bool("database-only", false, "without the folders of files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	b := *c.Backup
	if *local {
		b.Offsite = nil
	}
	if *databaseOnly {
		b.Files = nil
	}
	res, err := b.Run(context.Background(), *label)
	if res != nil {
		fmt.Fprintf(c.out(), "database: %s (%s)\n", res.Database, storagecmd.HumanBytes(res.DatabaseSize))
		if res.Files != "" {
			fmt.Fprintf(c.out(), "files: %s (%s)\n", res.Files, storagecmd.HumanBytes(res.FilesSize))
		}
	}
	if err != nil {
		return err
	}
	if res.Offsite {
		fmt.Fprintln(c.out(), "copied off the server")
	} else if !*local {
		fmt.Fprintln(c.out(), "WARNING: only on this server; set up a copy somewhere else")
	}
	if res.Removed > 0 {
		fmt.Fprintf(c.out(), "%d old files removed\n", res.Removed)
	}
	return nil
}

// List runs backup:list. With -max-age it fails when the newest backup is
// older, so a monitor can call it.
func (c Config) List(args []string) error {
	fs := flag.NewFlagSet("backup:list", flag.ContinueOnError)
	maxAge := fs.Duration("max-age", 0, "fail when the newest backup is older than this (26h)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	list, err := c.Backup.List()
	if err != nil {
		return err
	}
	for _, e := range list {
		fmt.Fprintf(c.out(), "%s  %10s  %s\n", e.Time.Format("2006-01-02 15:04 MST"), storagecmd.HumanBytes(e.Size), e.Path)
	}
	if len(list) == 0 {
		return backup.ErrNone
	}
	if age := time.Since(list[0].Time); *maxAge > 0 && age > *maxAge {
		return fmt.Errorf("backup: the newest backup is %s old", age.Round(time.Minute))
	}
	return nil
}

// Check runs backup:check.
func (c Config) Check(args []string) error {
	if err := flag.NewFlagSet("backup:check", flag.ContinueOnError).Parse(args); err != nil {
		return err
	}
	e, n, err := c.Backup.Check(context.Background(), c.CheckQuery)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out(), "%s restores (%s: %s)\n", e.Name, c.CheckQuery, n)
	return nil
}
