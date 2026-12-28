// Package backup writes a snapshot of configured databases and files.
package backup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/safepath"
	"github.com/commoddity/backitup/internal/sqlite"
)

// Options controls one backup run.
type Options struct {
	Targets     []string
	SkipBundle  bool
	ToolVersion string
}

// Result is what a completed backup produced.
type Result struct {
	Dir      string
	Manifest manifest.Manifest
	Warnings []string
}

// Run writes the dumps and bundle into a fresh snapshot directory.
func Run(ctx context.Context, cfg *config.Config, client Source, opts Options, log io.Writer) (Result, error) {
	var res Result
	selected, err := selectTargets(cfg, opts.Targets)
	if err != nil {
		return res, err
	}
	password, err := client.Password()
	if err != nil {
		return res, err
	}
	if err := client.CheckProject(ctx); err != nil {
		return res, err
	}

	if err := os.MkdirAll(cfg.Storage.SnapshotsDir, 0o750); err != nil {
		return res, fmt.Errorf("create snapshots dir: %w", err)
	}
	unlock, err := lockSnapshots(cfg.Storage.SnapshotsDir)
	if err != nil {
		return res, err
	}
	defer unlock()

	now := time.Now().UTC()
	stamp := now.Format("20060102T150405Z")
	dir := filepath.Join(cfg.Storage.SnapshotsDir, stamp)
	if err := os.Mkdir(dir, 0o750); err != nil {
		if os.IsExist(err) {
			return res, fmt.Errorf("snapshot %s already exists", stamp)
		}
		return res, fmt.Errorf("create snapshot dir: %w", err)
	}
	res.Dir = dir
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()

	pgDumpVer, err := client.PgDumpVersion(ctx)
	if err != nil {
		return res, err
	}
	serverVer, err := client.ServerVersion(ctx)
	if err != nil {
		return res, err
	}

	m := manifest.Manifest{
		FormatVersion: manifest.FormatVersion,
		ToolVersion:   opts.ToolVersion,
		CreatedAt:     now,
		Project:       cfg.Project,
		Bucket:        "daily",
	}
	if host, err := os.Hostname(); err == nil {
		m.Host = host
	}

	fmt.Fprintf(log, "snapshot %s\n", stamp)
	for _, t := range selected {
		entry, err := dumpTarget(ctx, cfg, client, t, dir, password, pgDumpVer, serverVer, log)
		if err != nil {
			return res, err
		}
		m.Targets = append(m.Targets, entry)
	}

	if len(cfg.SQLite) > 0 {
		local, ok := client.(*docker.Client)
		if !ok {
			return res, fmt.Errorf("sqlite targets need a local Compose project; none are supported in remote mode")
		}
		for _, t := range cfg.SQLite {
			entry, err := copySQLite(ctx, cfg, local, t, dir, log)
			if err != nil {
				return res, err
			}
			m.SQLite = append(m.SQLite, entry)
		}
	}

	if cfg.Bundle.Enabled && !opts.SkipBundle {
		bundle, warnings, err := writeBundle(cfg, dir)
		if err != nil {
			return res, err
		}
		m.Bundle = bundle
		res.Warnings = append(res.Warnings, warnings...)
	}

	if err := manifest.Write(dir, m); err != nil {
		return res, err
	}
	res.Manifest = m
	ok = true
	fmt.Fprintf(log, "manifest written to %s\n", filepath.Join(dir, manifest.FileName))
	return res, nil
}

func lockSnapshots(dir string) (func(), error) {
	path := filepath.Join(dir, ".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open backup lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another backup is running")
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func selectTargets(cfg *config.Config, names []string) ([]config.Target, error) {
	if len(names) == 0 {
		return cfg.Targets, nil
	}
	var selected []config.Target
	for _, n := range names {
		t, ok := cfg.Target(n)
		if !ok {
			return nil, fmt.Errorf("unknown target %q", n)
		}
		selected = append(selected, t)
	}
	return selected, nil
}

func dumpTarget(ctx context.Context, cfg *config.Config, client Source, t config.Target, dir, password, pgDumpVer, serverVer string, log io.Writer) (manifest.Entry, error) {
	entry := manifest.Entry{
		Name:      t.Name,
		Database:  t.Database,
		File:      filepath.Join("postgres", t.File),
		PgDumpVer: pgDumpVer,
		ServerVer: serverVer,
	}
	dest, err := safepath.Join(dir, entry.File)
	if err != nil {
		return entry, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return entry, fmt.Errorf("create %s: %w", filepath.Dir(entry.File), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+t.File+".*")
	if err != nil {
		return entry, fmt.Errorf("create temp dump: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	fmt.Fprintf(log, "dumping %s (%s)\n", t.Name, t.Database)
	if err := client.PgDump(ctx, t.Database, password, tmp); err != nil {
		tmp.Close()
		return entry, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return entry, fmt.Errorf("sync dump: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return entry, fmt.Errorf("close dump: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return entry, fmt.Errorf("chmod dump: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return entry, fmt.Errorf("place dump: %w", err)
	}

	sum, size, err := manifest.Checksum(dest)
	if err != nil {
		return entry, err
	}
	if size == 0 {
		return entry, fmt.Errorf("dump %s is empty", t.Name)
	}
	entry.SHA256 = sum
	entry.SizeBytes = size

	if ext, err := client.Extensions(ctx, t.Database); err == nil {
		entry.Extensions = ext
	}
	counts, err := dumpRowCounts(ctx, client, t, log)
	if err != nil {
		return entry, err
	}
	entry.RowCounts = counts
	fmt.Fprintf(log, "  %s: %d bytes, sha256 %s\n", entry.File, size, sum)
	return entry, nil
}

func dumpRowCounts(ctx context.Context, client Source, t config.Target, log io.Writer) (map[string]int64, error) {
	tables := config.InventoryTables(t.RequiredTables, t.InventoryTables, t.MinRows)
	if len(tables) == 0 {
		return nil, nil
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		n, err := client.TableCount(ctx, t.Database, table)
		if err != nil {
			return nil, err
		}
		counts[table] = n
		fmt.Fprintf(log, "  %s.%s: %d rows\n", t.Name, table, n)
	}
	return counts, nil
}

func copySQLite(ctx context.Context, cfg *config.Config, client *docker.Client, t config.SQLiteTarget, dir string, log io.Writer) (manifest.SQLiteFile, error) {
	entry := manifest.SQLiteFile{
		Name:   t.Name,
		Volume: t.Volume,
		Path:   t.Path,
		File:   t.File,
		Dest:   t.Dest,
		Secret: t.IsSecret(),
	}
	dest, err := safepath.Join(dir, t.Dest)
	if err != nil {
		return entry, fmt.Errorf("sqlite %s: %w", t.Name, err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return entry, fmt.Errorf("create sqlite dir: %w", err)
	}

	fmt.Fprintf(log, "copying sqlite %s\n", t.Name)
	src, err := resolveSQLiteSource(ctx, cfg, client, t)
	if err != nil {
		return entry, err
	}
	tmpDir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(tmpDir, "."+filepath.Base(t.Dest)+".*")
	if err != nil {
		return entry, fmt.Errorf("create temp sqlite: %w", err)
	}
	tmpName := tmp.Name()
	tmp.Close()
	_ = os.Remove(tmpName)
	defer os.Remove(tmpName)

	if src.hostPath != "" {
		if err := sqlite.Backup(src.hostPath, tmpName); err != nil {
			return entry, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
	} else {
		if err := client.VacuumVolumeSQLite(ctx, t.Volume, t.File, tmpDir, filepath.Base(tmpName)); err != nil {
			return entry, err
		}
	}

	mode := os.FileMode(0o640)
	if t.IsSecret() {
		mode = 0o600
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return entry, fmt.Errorf("chmod sqlite %s: %w", t.Name, err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return entry, fmt.Errorf("place sqlite %s: %w", t.Name, err)
	}

	sum, size, err := manifest.Checksum(dest)
	if err != nil {
		return entry, err
	}
	if size == 0 {
		return entry, fmt.Errorf("sqlite %s is empty", t.Name)
	}
	entry.SHA256 = sum
	entry.SizeBytes = size
	entry.Mode = mode.String()

	counts, err := sqliteRowCounts(dest, t, log)
	if err != nil {
		return entry, err
	}
	entry.RowCounts = counts
	fmt.Fprintf(log, "  %s: %d bytes, sha256 %s\n", entry.Dest, size, sum)
	return entry, nil
}

type sqliteSource struct {
	hostPath string
}

func resolveSQLiteSource(ctx context.Context, cfg *config.Config, client *docker.Client, t config.SQLiteTarget) (sqliteSource, error) {
	if t.Path != "" {
		base, err := safepath.Join(cfg.Compose.Dir, t.Path)
		if err != nil {
			return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
		if err := safepath.RefuseSymlink(base); err != nil {
			return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
		info, err := os.Lstat(base)
		if err != nil {
			return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
		src := base
		if info.IsDir() {
			joined, err := safepath.Join(base, t.File)
			if err != nil {
				return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
			}
			src = joined
		}
		if err := safepath.CheckUnder(cfg.Compose.Dir, src); err != nil {
			return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
		if err := safepath.RefuseSymlink(src); err != nil {
			return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
		}
		return sqliteSource{hostPath: src}, nil
	}

	vol, err := client.InspectVolume(ctx, t.Volume)
	if err != nil {
		return sqliteSource{}, err
	}
	src, err := docker.VolumeFileReadable(vol.Mountpoint, t.File)
	if err == nil {
		return sqliteSource{hostPath: src}, nil
	}
	if os.IsPermission(err) {
		return sqliteSource{}, nil
	}
	return sqliteSource{}, fmt.Errorf("sqlite %s: %w", t.Name, err)
}

func sqliteRowCounts(path string, t config.SQLiteTarget, log io.Writer) (map[string]int64, error) {
	tables := config.InventoryTables(t.RequiredTables, t.InventoryTables, t.MinRows)
	if len(tables) == 0 {
		return nil, nil
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		n, err := sqlite.Count(path, table)
		if err != nil {
			return nil, fmt.Errorf("sqlite %s count %s: %w", t.Name, table, err)
		}
		counts[table] = n
		fmt.Fprintf(log, "  %s.%s: %d rows\n", t.Name, table, n)
	}
	return counts, nil
}

func writeBundle(cfg *config.Config, dir string) (*manifest.Bundle, []string, error) {
	bundle := &manifest.Bundle{}
	var warnings []string
	target := filepath.Join(dir, "config")

	for _, p := range cfg.Bundle.Paths {
		if err := copyPath(cfg.Compose.Dir, p, target, false, bundle); err != nil {
			return nil, warnings, err
		}
	}
	for _, p := range cfg.Bundle.Secrets {
		if err := copyPath(cfg.Compose.Dir, p, target, true, bundle); err != nil {
			return nil, warnings, err
		}
	}
	return bundle, warnings, nil
}

func copyPath(baseDir, rel, destRoot string, secret bool, bundle *manifest.Bundle) error {
	src, err := safepath.Join(baseDir, rel)
	if err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	if err := safepath.RefuseSymlink(src); err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	if info.IsDir() {
		return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("bundle %s: refusing symlink %s", rel, path)
			}
			if d.IsDir() {
				return nil
			}
			relInside, err := safepath.RelUnder(baseDir, path)
			if err != nil {
				return err
			}
			return copyFile(path, relInside, destRoot, secret, bundle)
		})
	}
	return copyFile(src, rel, destRoot, secret, bundle)
}

func copyFile(src, rel, destRoot string, secret bool, bundle *manifest.Bundle) error {
	if err := safepath.RefuseSymlink(src); err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	dest, err := safepath.Join(destRoot, rel)
	if err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return fmt.Errorf("create bundle dir: %w", err)
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", rel, err)
	}
	defer in.Close()
	mode := os.FileMode(0o640)
	if secret {
		mode = 0o600
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return fmt.Errorf("create %s: %w", rel, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy %s: %w", rel, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", rel, err)
	}
	if err := os.Chmod(dest, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", rel, err)
	}
	sum, size, err := manifest.Checksum(dest)
	if err != nil {
		return err
	}
	bundle.Files = append(bundle.Files, manifest.BundleFile{
		Path:      filepath.Join("config", rel),
		Secret:    secret,
		SizeBytes: size,
		SHA256:    sum,
		Mode:      mode.String(),
	})
	return nil
}

// Source is the database operations a backup needs, satisfied by a local
// Compose project or a host reached over SSH.
type Source interface {
	Password() (string, error)
	CheckProject(ctx context.Context) error
	PgDump(ctx context.Context, database string, password string, w io.Writer) error
	PgDumpVersion(ctx context.Context) (string, error)
	ServerVersion(ctx context.Context) (string, error)
	Extensions(ctx context.Context, database string) (string, error)
	TableCount(ctx context.Context, database, table string) (int64, error)
}
