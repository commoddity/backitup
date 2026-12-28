# Changelog

## Unreleased

### Added

- SQLite snapshot targets (`sqlite:`) copy a consistent database from a Compose named volume or a bind path under `compose.dir` using `VACUUM INTO`. Verify opens the copied file and runs required-table, `min_rows`, smoke SQL, and row-count checks. Restore writes SQLite files only to `--sqlite-dest`.
- Dump-time row counts for `required_tables`, `inventory_tables`, and `min_rows` tables are stored in `manifest.json`. Verify fails when a restored count differs from the dump-time count, unless `count_tolerance` or `table_tolerance` is set. `min_rows` remains a floor.
- `retention.intraday_keep` keeps the newest N verified snapshots regardless of calendar day. A snapshot survives if any enabled rule keeps it.
- `status.json` now records `last_backup` separately from `last_run`. `backitup status --check` exits 0 only when the last backup succeeded, its snapshot is verified, and it is newer than `--max-age` (default 14h). `--check` reads status and the snapshot manifest only.
- `remote:` reads a database from a Compose project on a host reached over SSH. `pg_dump` and the row-count queries run there, the dump streams into the local snapshot, and verify runs here, so the remote host needs no backitup binary and never runs a verify container.
- `alert.on_failure` runs a command when a backup or verify fails, with `BACKITUP_RESULT` and `BACKITUP_DETAIL` in its environment.

### Changed

- `prune --dry-run` prints the keep or prune decision and the rule for every snapshot.
- Backup and verify logs record table row counts only.

### Removed

- `storage.archive` is rejected. The tool never uploads snapshots. Remove the field from existing configs. Off-host copy remains an external job.

### Compatibility

- A 0.1.1 config loads unchanged except that `storage.archive` must be deleted.
- Default retention is still `daily_keep: 7` and `weekly_keep: 4`. `intraday_keep` defaults to unset, so twice-daily backups still keep only the newest verified snapshot of each UTC day until an operator sets `intraday_keep`.
- Snapshots written by 0.1.1 have no `row_counts`. Verify still applies `min_rows` and smoke SQL to those snapshots and skips the dump-time equality check when counts are absent.
