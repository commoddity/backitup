// Package backup writes a snapshot of configured databases and files.
package backup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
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
func Run(ctx context.Context, cfg *config.Config, client *docker.Client, opts Options, log io.Writer) (Result, error) {
	var res Result
	selected, err := selectTargets(cfg, opts.Targets)
	if err != nil {
		return res, err
	}
	password, err := cfg.PostgresPassword()
	if err != nil {
		return res, err
	}
	if err := client.CheckProject(ctx); err != nil {
		return res, err
	}

	if err := os.MkdirAll(cfg.Storage.SnapshotsDir, 0o755); err != nil {
		return res, fmt.Errorf("create snapshots dir: %w", err)
	}
	now := time.Now().UTC()
	stamp := now.Format("20060102T150405Z")
	dir := filepath.Join(cfg.Storage.SnapshotsDir, stamp)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return res, fmt.Errorf("create snapshot dir: %w", err)
	}
	res.Dir = dir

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
	fmt.Fprintf(log, "manifest written to %s\n", filepath.Join(dir, manifest.FileName))
	return res, nil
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

func dumpTarget(ctx context.Context, cfg *config.Config, client *docker.Client, t config.Target, dir, password, pgDumpVer, serverVer string, log io.Writer) (manifest.Entry, error) {
	entry := manifest.Entry{
		Name:      t.Name,
		Database:  t.Database,
		File:      filepath.Join("postgres", t.File),
		PgDumpVer: pgDumpVer,
		ServerVer: serverVer,
	}
	dest := filepath.Join(dir, entry.File)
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
	fmt.Fprintf(log, "  %s: %d bytes, sha256 %s\n", entry.File, size, sum)
	return entry, nil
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
	src := rel
	if !filepath.IsAbs(src) {
		src = filepath.Join(baseDir, rel)
	}
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("bundle %s: %w", rel, err)
	}
	if info.IsDir() {
		return filepath.Walk(src, func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if fi.IsDir() {
				return nil
			}
			relInside, err := filepath.Rel(baseDir, path)
			if err != nil {
				return err
			}
			return copyFile(path, relInside, destRoot, secret, bundle)
		})
	}
	return copyFile(src, rel, destRoot, secret, bundle)
}

func copyFile(src, rel, destRoot string, secret bool, bundle *manifest.Bundle) error {
	dest := filepath.Join(destRoot, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return fmt.Errorf("create bundle dir: %w", err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", rel, err)
	}
	defer in.Close()
	mode := os.FileMode(0o640)
	if secret {
		mode = 0o600
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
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
