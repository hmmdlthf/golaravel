# Backups

`pkg/backup` copies a PostgreSQL database, and folders of uploaded files, to a folder on the server and to a place off
it. It runs PostgreSQL's own tools (`pg_dump`, `pg_restore`, `psql`), which must be installed and at least as new as
the server.

```go
s3, err := storage.NewS3Driver(storage.S3Config{
	Bucket: "shop-backups", Endpoint: "https://...", AccessKey: "...", SecretKey: "...",
	HTTPClient: &http.Client{Timeout: 2 * time.Hour}, // the default of a minute is too short for a large database
})
b := &backup.Backup{
	Name:     "shop",
	Database: "host=/var/run/postgresql dbname=shop",
	Files:    []string{"/var/lib/shop/storage"},
	Dir:      "/var/backups/shop",
	Offsite:  s3, // any storage.Driver
}
res, err := b.Run(ctx, "before v1.2.0") // the label is optional
```

This makes two files, `shop-20261225T020000Z-before-v1.2.0.dump` and `....files.tar.gz`.

- **A backup counts only once it was read back.** It is written under a `.partial` name, synced, listed with
  `pg_restore --list` and only then given its own name. A failed backup leaves nothing behind.
- **The copy off the server is checked** by its size. If copying fails, `Run` returns an error and the local backup
  stays.
- **Old backups are removed**: after 7 days here (`KeepDays`) and 30 days there (`KeepOffsiteDays`), but never the
  newest three (`KeepAtLeast`) of each kind. Other files in the folder are never touched. Removing off the server needs
  a driver that can list files (`storage.Lister`), as S3 can.
- The folder and files can be read by their owner only. **The copies aren't encrypted by this package**: use a private
  bucket with encryption at rest, and a key that can reach only that bucket.

A password in `Database` can be seen in the server's process list. Use the local socket or `~/.pgpass`. To run the tools
as the database's owner from a job that runs as root, set `Command: []string{"runuser", "-u", "postgres", "--"}`.

## Commands

```go
for _, c := range backupcmd.Commands(backupcmd.Config{Backup: b, CheckQuery: "SELECT COUNT(*) FROM users"}) {
	registry.Register(c)
}
```

| Command | What it does |
| --- | --- |
| `backup:run [-label "before v1.2.0"]` | Makes a backup. Run it daily. |
| `backup:run -local -database-only -label "before v1.2.0"` | The quick kind to make before a migration: no files, no copy off the server. |
| `backup:list [-max-age 26h]` | Lists the local backups. With `-max-age` it fails when the newest is older: run it from a monitor. |
| `backup:check` | Restores the newest backup into a database of its own, runs `CheckQuery` there, and drops it. Run it weekly. |

`backup:check` needs a role that may create databases, and free disk space for a second copy of the database.

## Restoring

Stop the app, restore into a new database, look at it, then rename:

```bash
createdb shop_restored
pg_restore --exit-on-error --dbname=shop_restored shop-20261225T020000Z.dump
psql -c 'ALTER DATABASE shop RENAME TO shop_broken' -c 'ALTER DATABASE shop_restored RENAME TO shop'
tar -xzf shop-20261225T020000Z.files.tar.gz -C /var/lib/shop
```

A dump holds one database. Roles and their passwords belong to the PostgreSQL server: on a new server, create them
first.
