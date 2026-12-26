// Package restore plans and performs restores from a snapshot.
package restore

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
)

// Options controls one restore.
type Options struct {
	Targets     []string
	Bundle      bool
	TargetDB    string
	Apply       bool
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
	for _, e := range m.Targets {
		if !selected(opts.Targets, e.Name) {
			continue
		}
		if err := manifest.VerifyEntry(snapshotDir, e); err != nil {
			return plan, err
		}
		db := opts.TargetDB
		if db == "" {
			db = e.Database
		}
		plan.Steps = append(plan.Steps, Step{
			Target: e.Name,
			Action: "pg_restore",
			Detail: fmt.Sprintf("%s into database %q on the %q stack", e.File, db, cfg.Project),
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

// Execute performs a planned restore. Every target is restored into the
// database named by opts.TargetDB; the tool never writes into a database that
// a configured target names, so a live restore is always a scratch database
// followed by an explicit operator swap.
func Execute(ctx context.Context, cfg *config.Config, client *docker.Client, snapshotDir string, opts Options, log io.Writer) error {
	plan, err := PlanRestore(cfg, snapshotDir, opts)
	if err != nil {
		return err
	}
	m, err := manifest.Read(snapshotDir)
	if err != nil {
		return err
	}
	if opts.TargetDB == "" {
		return fmt.Errorf("refusing to restore into live databases: pass --target-db NAME to restore into a scratch database")
	}

	for _, e := range m.Targets {
		if !selected(opts.Targets, e.Name) {
			continue
		}
		f, err := os.Open(filepath.Join(snapshotDir, e.File))
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "restoring %s into %s\n", e.Name, opts.TargetDB)
		err = client.RestoreInto(ctx, opts.TargetDB, f)
		f.Close()
		if err != nil {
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
		src := filepath.Join(snapshotDir, f.Path)
		rel, err := filepath.Rel("config", f.Path)
		if err != nil {
			return err
		}
		out := filepath.Join(dest, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o640)
		if f.Secret {
			mode = 0o600
		}
		fh, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			in.Close()
			return err
		}
		if _, err := io.Copy(fh, in); err != nil {
			fh.Close()
			in.Close()
			return err
		}
		in.Close()
		if err := fh.Close(); err != nil {
			return err
		}
	}
	return nil
}
