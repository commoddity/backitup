// Package restore plans and performs restores from a snapshot.
package restore

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/safepath"
)

// Options controls one restore.
type Options struct {
	Targets     []string
	SQLite      []string
	Bundle      bool
	TargetDB    string
	SQLiteDest  string
	ApplyConfig bool
	BundleDest  string
}

// Step is one planned action.
type Step struct {
	Target string
	Action string
	Detail string
}

// Plan is what a restore would do.
type Plan struct {
	SnapshotDir string
	Steps       []Step
	Warnings    []string
}

// PlanRestore reads the snapshot and describes every action without touching
// anything.
func PlanRestore(cfg *config.Config, snapshotDir string, opts Options) (Plan, error) {
	var plan Plan
	plan.SnapshotDir = snapshotDir
	m, err := manifest.Read(snapshotDir)
	if err != nil {
		return plan, err
	}
	selectedEntries := selectedTargets(m, opts.Targets)
	for _, e := range selectedEntries {
		if err := manifest.VerifyEntry(snapshotDir, e); err != nil {
			return plan, err
		}
		db := destinationDB(opts.TargetDB, e, len(selectedEntries))
		if db == "" {
			db = e.Database
		}
		plan.Steps = append(plan.Steps, Step{
			Target: e.Name,
			Action: "pg_restore",
			Detail: fmt.Sprintf("%s into database %q on the %q stack", e.File, db, cfg.Project),
		})
	}
	for _, e := range selectedSQLite(m, opts.SQLite, opts.Targets) {
		if err := manifest.VerifySQLite(snapshotDir, []manifest.SQLiteFile{e}); err != nil {
			return plan, err
		}
		dest := opts.SQLiteDest
		if dest == "" {
			dest = filepath.Join(filepath.Dir(cfg.Storage.SnapshotsDir), "restore-sqlite", filepath.Base(snapshotDir))
		}
		plan.Steps = append(plan.Steps, Step{
			Target: e.Name,
			Action: "restore sqlite",
			Detail: fmt.Sprintf("%s into %s", e.Dest, filepath.Join(dest, filepath.Base(e.Dest))),
		})
	}
	if opts.Bundle && m.Bundle != nil {
		if err := manifest.VerifyBundle(snapshotDir, m.Bundle); err != nil {
			return plan, err
		}
		dest := opts.BundleDest
		if dest == "" {
			dest = filepath.Join(filepath.Dir(cfg.Storage.SnapshotsDir), "restore-config", filepath.Base(snapshotDir))
		}
		action := "extract bundle"
		if opts.ApplyConfig {
			action = "extract bundle over the live stack directory"
			plan.Warnings = append(plan.Warnings, "the bundle overwrites live files, including secrets")
		}
		plan.Steps = append(plan.Steps, Step{Target: "bundle", Action: action, Detail: dest})
	}
	if len(plan.Steps) == 0 {
		return plan, fmt.Errorf("nothing selected to restore")
	}
	return plan, nil
}

// Execute performs a planned restore. Every target is restored into a scratch
// database derived from opts.TargetDB; the tool never writes into a database
// that a configured target names, so a live restore is always a scratch
// database followed by an explicit operator swap.
func Execute(ctx context.Context, cfg *config.Config, client *docker.Client, snapshotDir string, opts Options, log io.Writer) error {
	plan, err := PlanRestore(cfg, snapshotDir, opts)
	if err != nil {
		return err
	}
	m, err := manifest.Read(snapshotDir)
	if err != nil {
		return err
	}
	selectedEntries := selectedTargets(m, opts.Targets)
	sqliteEntries := selectedSQLite(m, opts.SQLite, opts.Targets)
	if len(selectedEntries) > 0 && opts.TargetDB == "" {
		return fmt.Errorf("refusing to restore into live databases: pass --target-db NAME to restore into a scratch database")
	}
	if len(sqliteEntries) > 0 && opts.SQLiteDest == "" {
		return fmt.Errorf("refusing to restore sqlite onto a live volume: pass --sqlite-dest DIR to restore into a scratch directory")
	}
	if len(selectedEntries) == 0 && len(sqliteEntries) == 0 && !(opts.Bundle && m.Bundle != nil) {
		return fmt.Errorf("nothing selected to restore")
	}
	if err := client.CheckProject(ctx); err != nil {
		return err
	}

	for _, e := range selectedEntries {
		db := destinationDB(opts.TargetDB, e, len(selectedEntries))
		if cfg.IsLiveDatabase(db) {
			return fmt.Errorf("refusing to restore into live database %q", db)
		}
		f, err := safepath.Open(snapshotDir, e.File)
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "restoring %s into %s\n", e.Name, db)
		err = client.RestoreInto(ctx, db, f)
		f.Close()
		if err != nil {
			return err
		}
	}

	if len(sqliteEntries) > 0 {
		if err := refuseLiveSQLiteDest(ctx, cfg, client, opts.SQLiteDest, sqliteEntries); err != nil {
			return err
		}
		fmt.Fprintf(log, "restoring sqlite into %s\n", opts.SQLiteDest)
		if err := extractSQLite(snapshotDir, sqliteEntries, opts.SQLiteDest); err != nil {
			return err
		}
	}

	if opts.Bundle && m.Bundle != nil {
		dest := opts.BundleDest
		if dest == "" {
			dest = filepath.Join(filepath.Dir(cfg.Storage.SnapshotsDir), "restore-config", filepath.Base(snapshotDir))
		}
		if opts.ApplyConfig {
			dest = cfg.Compose.Dir
		}
		fmt.Fprintf(log, "extracting bundle into %s\n", dest)
		if err := extractBundle(snapshotDir, m.Bundle, dest); err != nil {
			return err
		}
	}

	for _, s := range plan.Steps {
		fmt.Fprintf(log, "planned: %s %s (%s)\n", s.Target, s.Action, s.Detail)
	}
	return nil
}

func selectedSQLite(m manifest.Manifest, sqliteNames, targetNames []string) []manifest.SQLiteFile {
	if len(sqliteNames) == 0 && len(targetNames) > 0 {
		return nil
	}
	var out []manifest.SQLiteFile
	for _, e := range m.SQLite {
		if selected(sqliteNames, e.Name) {
			out = append(out, e)
		}
	}
	return out
}

func refuseLiveSQLiteDest(ctx context.Context, cfg *config.Config, client *docker.Client, dest string, entries []manifest.SQLiteFile) error {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	clean := filepath.Clean(abs)
	for _, t := range cfg.SQLite {
		if t.Path != "" {
			live, err := safepath.Join(cfg.Compose.Dir, t.Path)
			if err != nil {
				continue
			}
			info, err := os.Lstat(live)
			if err == nil && !info.IsDir() {
				live = filepath.Dir(live)
			}
			if pathWithin(clean, live) || pathWithin(live, clean) {
				return fmt.Errorf("refusing to restore sqlite into live path %q", live)
			}
		}
		if t.Volume != "" && client != nil {
			vol, err := client.InspectVolume(ctx, t.Volume)
			if err != nil {
				return err
			}
			if vol.Mountpoint != "" && (pathWithin(clean, vol.Mountpoint) || pathWithin(vol.Mountpoint, clean)) {
				return fmt.Errorf("refusing to restore sqlite into live volume %q", t.Volume)
			}
		}
	}
	for _, e := range entries {
		for _, t := range cfg.SQLite {
			if t.Name == e.Name && t.Volume != "" && filepath.Base(clean) == t.Volume {
				return fmt.Errorf("refusing to restore sqlite into live volume %q", t.Volume)
			}
		}
	}
	return nil
}

func pathWithin(path, base string) bool {
	path = filepath.Clean(path)
	base = filepath.Clean(base)
	if path == base {
		return true
	}
	return strings.HasPrefix(path, base+string(os.PathSeparator))
}

func extractSQLite(snapshotDir string, files []manifest.SQLiteFile, dest string) error {
	if err := os.MkdirAll(dest, 0o750); err != nil {
		return err
	}
	for _, f := range files {
		in, err := safepath.Open(snapshotDir, f.Dest)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o640)
		if f.Secret {
			mode = 0o600
		}
		fh, err := safepath.Create(dest, filepath.Base(f.Dest), mode)
		if err != nil {
			in.Close()
			return err
		}
		out := fh.Name()
		if _, err := io.Copy(fh, in); err != nil {
			fh.Close()
			in.Close()
			return err
		}
		in.Close()
		if err := fh.Close(); err != nil {
			return err
		}
		if err := os.Chmod(out, mode); err != nil {
			return err
		}
	}
	return nil
}

func selectedTargets(m manifest.Manifest, names []string) []manifest.Entry {
	var out []manifest.Entry
	for _, e := range m.Targets {
		if selected(names, e.Name) {
			out = append(out, e)
		}
	}
	return out
}

func destinationDB(targetDB string, e manifest.Entry, selectedCount int) string {
	if targetDB == "" {
		return e.Database
	}
	if selectedCount <= 1 {
		return targetDB
	}
	return targetDB + "_" + sanitize(e.Name)
}

func sanitize(name string) string {
	repl := strings.NewReplacer("-", "_", ".", "_")
	return repl.Replace(strings.ToLower(name))
}

func selected(names []string, target string) bool {
	if len(names) == 0 {
		return true
	}
	for _, n := range names {
		if n == target {
			return true
		}
	}
	return false
}

func extractBundle(snapshotDir string, b *manifest.Bundle, dest string) error {
	for _, f := range b.Files {
		in, err := safepath.Open(snapshotDir, f.Path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("config", f.Path)
		if err != nil {
			in.Close()
			return err
		}
		mode := os.FileMode(0o640)
		if f.Secret {
			mode = 0o600
		}
		fh, err := safepath.Create(dest, rel, mode)
		if err != nil {
			in.Close()
			return err
		}
		out := fh.Name()
		if _, err := io.Copy(fh, in); err != nil {
			fh.Close()
			in.Close()
			return err
		}
		in.Close()
		if err := fh.Close(); err != nil {
			return err
		}
		if err := os.Chmod(out, mode); err != nil {
			return err
		}
	}
	return nil
}
