// Command backitup backs up, verifies and restores Postgres databases in a
// Docker Compose stack.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/commoddity/backitup/internal/backup"
	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/remote"
	"github.com/commoddity/backitup/internal/restore"
	"github.com/commoddity/backitup/internal/retention"
	"github.com/commoddity/backitup/internal/runner"
	"github.com/commoddity/backitup/internal/status"
	"github.com/commoddity/backitup/internal/verify"
)

// Version is set at build time.
var Version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "backitup: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errors.New("a command is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "backup":
		return runBackup(ctx, args[1:], stdout, stderr)
	case "verify":
		return runVerify(ctx, args[1:], stdout, stderr)
	case "restore":
		return runRestore(ctx, args[1:], stdout, stderr)
	case "prune":
		return runPrune(ctx, args[1:], stdout, stderr)
	case "list":
		return runList(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout)
	case "version":
		fmt.Fprintf(stdout, "backitup %s\n", Version)
		return nil
	case "help", "-h", "--help":
		usage(stdout)
		return nil
	default:
		usage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `backitup backs up, verifies and restores Postgres databases in a Compose stack.

Usage:
  backitup backup  --config PATH [--targets a,b] [--skip-verify] [--skip-bundle] [--skip-prune]
  backitup verify  --config PATH [SNAPSHOT|--snapshot DIR] [--keep-container]
  backitup restore --config PATH --snapshot DIR [--targets a,b] [--sqlite a,b] [--bundle]
                   [--target-db NAME] [--sqlite-dest DIR] [--apply-config] [--bundle-dest DIR]
  backitup prune   --config PATH [--dry-run]
  backitup list    --config PATH
  backitup status  --config PATH [--check] [--max-age 14h]
  backitup version
`)
}

type common struct {
	configPath string
	cfg        *config.Config
	client     *docker.Client
	source     backup.Source
	log        *LogWriter
}

func load(ctx context.Context, configPath string, stdout, stderr io.Writer) (*common, error) {
	if strings.TrimSpace(configPath) == "" {
		return nil, errors.New("--config is required")
	}
	cfg, _, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	lw, err := NewLogWriter(cfg.Storage.LogFile, stdout)
	if err != nil {
		return nil, err
	}
	local := docker.New(runner.Exec{}, cfg)
	var source backup.Source = local
	if cfg.Remote.Enabled() {
		source = remote.New(runner.Exec{}, cfg)
	}
	return &common{
		configPath: configPath,
		cfg:        cfg,
		client:     local,
		source:     source,
		log:        lw,
	}, nil
}

func runBackup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to the config file")
	targets := fs.String("targets", "", "comma-separated target names (default: all)")
	skipVerify := fs.Bool("skip-verify", false, "write the snapshot without a restore proof")
	skipBundle := fs.Bool("skip-bundle", false, "omit the configured file bundle")
	skipPrune := fs.Bool("skip-prune", false, "keep every snapshot after this run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := load(ctx, *configPath, stdout, stderr)
	if err != nil {
		return err
	}
	defer c.log.Close()

	started := time.Now().UTC()
	st := status.New(c.cfg.Storage.StatusFile)
	run := status.Run{StartedAt: started, Command: "backup", Result: "failed"}

	result, err := backup.Run(ctx, c.cfg, c.source, backup.Options{
		Targets:     splitList(*targets),
		SkipBundle:  *skipBundle,
		ToolVersion: Version,
	}, c.log)
	if err != nil {
		run.FinishedAt = time.Now().UTC()
		run.Message = err.Error()
		_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
		alertOnFailure(c.cfg, "backup: "+err.Error(), c.log)
		return err
	}
	run.SnapshotID = filepath.Base(result.Dir)
	for _, e := range result.Manifest.Targets {
		run.Targets = append(run.Targets, status.Target{Name: e.Name, File: e.File, SizeBytes: e.SizeBytes, SHA256: e.SHA256})
	}

	if !*skipVerify {
		fmt.Fprintln(c.log, "verifying snapshot")
		vr, err := verify.Run(ctx, c.cfg, c.client, result.Dir, verify.Options{}, c.log)
		if err != nil {
			run.FinishedAt = time.Now().UTC()
			run.Message = "verify: " + err.Error()
			_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
			alertOnFailure(c.cfg, "verify: "+err.Error(), c.log)
			return err
		}
		run.Verify = &status.Verify{Status: string(vr.Status), Passes: vr.Passes, Failures: vr.Failures, Messages: vr.Messages}
		if err := recordVerify(c.cfg, result.Dir, vr); err != nil {
			run.FinishedAt = time.Now().UTC()
			run.Message = "record verify: " + err.Error()
			_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
			return err
		}
		if !vr.OK() {
			run.FinishedAt = time.Now().UTC()
			run.Message = "verify failed"
			_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
			alertOnFailure(c.cfg, fmt.Sprintf("verify failed: %d check(s)", vr.Failures), c.log)
			return fmt.Errorf("verify failed: %d check(s) failed", vr.Failures)
		}
	}

	if !*skipPrune {
		if err := pruneSnapshots(c.cfg, false, c.log); err != nil {
			run.FinishedAt = time.Now().UTC()
			run.Message = "prune: " + err.Error()
			_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
			return err
		}
	}

	run.FinishedAt = time.Now().UTC()
	if *skipVerify {
		run.Result = "unverified"
		run.Message = "verify skipped"
		if err := st.Write(status.Report{ToolVersion: Version, LastRun: run}); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "snapshot %s unverified\n", run.SnapshotID)
		return nil
	}
	run.Result = "ok"
	if err := st.Write(status.Report{ToolVersion: Version, LastRun: run}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "snapshot %s ok\n", run.SnapshotID)
	return nil
}

func runVerify(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to the config file")
	snapshot := fs.String("snapshot", "", "snapshot directory")
	keep := fs.Bool("keep-container", false, "leave the throwaway container after dropping restored databases")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := load(ctx, *configPath, stdout, stderr)
	if err != nil {
		return err
	}
	defer c.log.Close()

	dir := *snapshot
	if dir == "" && fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if dir == "" {
		latest, err := latestSnapshot(c.cfg)
		if err != nil {
			return err
		}
		dir = latest
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.cfg.Storage.SnapshotsDir, dir)
	}

	started := time.Now().UTC()
	st := status.New(c.cfg.Storage.StatusFile)
	run := status.Run{StartedAt: started, Command: "verify", Result: "failed", SnapshotID: filepath.Base(dir)}

	vr, err := verify.Run(ctx, c.cfg, c.client, dir, verify.Options{KeepContainer: *keep}, c.log)
	run.FinishedAt = time.Now().UTC()
	if err != nil {
		run.Message = err.Error()
		_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
		return err
	}
	run.Verify = &status.Verify{Status: string(vr.Status), Passes: vr.Passes, Failures: vr.Failures, Messages: vr.Messages}
	if err := recordVerify(c.cfg, dir, vr); err != nil {
		run.Message = err.Error()
		_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
		return err
	}
	if !vr.OK() {
		run.Message = "verify failed"
		_ = st.Write(status.Report{ToolVersion: Version, LastRun: run})
		return fmt.Errorf("verify failed: %d check(s) failed", vr.Failures)
	}
	run.Result = "ok"
	if err := st.Write(status.Report{ToolVersion: Version, LastRun: run}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "verify ok: %d checks passed\n", vr.Passes)
	return nil
}

func runRestore(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to the config file")
	snapshot := fs.String("snapshot", "", "snapshot directory")
	targets := fs.String("targets", "", "comma-separated target names (default: all)")
	sqliteNames := fs.String("sqlite", "", "comma-separated sqlite target names (default: all, unless --targets is set)")
	bundle := fs.Bool("bundle", false, "restore the file bundle")
	targetDB := fs.String("target-db", "", "restore into this scratch database; with multiple targets each database is NAME_target")
	sqliteDest := fs.String("sqlite-dest", "", "directory for restored sqlite files")
	applyConfig := fs.Bool("apply-config", false, "write the bundle over the live stack directory")
	bundleDest := fs.String("bundle-dest", "", "directory for the extracted bundle")
	dryRun := fs.Bool("dry-run", false, "print the plan and stop")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := load(ctx, *configPath, stdout, stderr)
	if err != nil {
		return err
	}
	defer c.log.Close()

	if *snapshot == "" {
		return errors.New("--snapshot is required")
	}
	dir := *snapshot
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.cfg.Storage.SnapshotsDir, dir)
	}
	opts := restore.Options{
		Targets:     splitList(*targets),
		SQLite:      splitList(*sqliteNames),
		Bundle:      *bundle,
		TargetDB:    *targetDB,
		SQLiteDest:  *sqliteDest,
		ApplyConfig: *applyConfig,
		BundleDest:  *bundleDest,
	}
	plan, err := restore.PlanRestore(c.cfg, dir, opts)
	if err != nil {
		return err
	}
	for _, s := range plan.Steps {
		fmt.Fprintf(stdout, "%s: %s (%s)\n", s.Target, s.Action, s.Detail)
	}
	for _, w := range plan.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if *dryRun {
		return nil
	}
	return restore.Execute(ctx, c.cfg, c.client, dir, opts, c.log)
}

func runPrune(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to the config file")
	dryRun := fs.Bool("dry-run", false, "list what would be deleted")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := load(ctx, *configPath, stdout, stderr)
	if err != nil {
		return err
	}
	defer c.log.Close()
	return pruneSnapshots(c.cfg, *dryRun, c.log)
}

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to the config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := load(ctx, *configPath, stdout, stderr)
	if err != nil {
		return err
	}
	defer c.log.Close()
	entries, err := os.ReadDir(c.cfg.Storage.SnapshotsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := manifest.Read(filepath.Join(c.cfg.Storage.SnapshotsDir, e.Name()))
		if err != nil {
			fmt.Fprintf(stdout, "%s  (unreadable manifest)\n", e.Name())
			continue
		}
		verified := "unverified"
		if m.Verify != nil {
			verified = string(m.Verify.Status)
		}
		fmt.Fprintf(stdout, "%s  %s  %d target(s)  %d sqlite\n", e.Name(), verified, len(m.Targets), len(m.SQLite))
	}
	return nil
}

func runStatus(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "path to the config file")
	check := fs.Bool("check", false, "exit 0 only when the last backup is fresh and verified")
	maxAge := fs.Duration("max-age", 14*time.Hour, "maximum age of the last backup for --check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, _, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if *check {
		if err := status.Check(cfg.Storage.StatusFile, cfg.Storage.SnapshotsDir, *maxAge, time.Now().UTC()); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "ok")
		return nil
	}
	r, err := status.Read(cfg.Storage.StatusFile)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "updated: %s\n", r.UpdatedAt.Format(time.RFC3339))
	if r.LastBackup != nil {
		fmt.Fprintf(stdout, "last backup: %s at %s\n", r.LastBackup.Result, r.LastBackup.FinishedAt.Format(time.RFC3339))
		if r.LastBackup.SnapshotID != "" {
			fmt.Fprintf(stdout, "backup snapshot: %s\n", r.LastBackup.SnapshotID)
		}
		if r.LastBackup.Verify != nil {
			fmt.Fprintf(stdout, "backup verify: %s (%d passed, %d failed)\n", r.LastBackup.Verify.Status, r.LastBackup.Verify.Passes, r.LastBackup.Verify.Failures)
		}
	}
	fmt.Fprintf(stdout, "last run: %s %s at %s\n", r.LastRun.Command, r.LastRun.Result, r.LastRun.FinishedAt.Format(time.RFC3339))
	if r.LastRun.SnapshotID != "" {
		fmt.Fprintf(stdout, "snapshot: %s\n", r.LastRun.SnapshotID)
	}
	if r.LastRun.Verify != nil {
		fmt.Fprintf(stdout, "verify: %s (%d passed, %d failed)\n", r.LastRun.Verify.Status, r.LastRun.Verify.Passes, r.LastRun.Verify.Failures)
	}
	if r.LastRun.Message != "" {
		fmt.Fprintf(stdout, "message: %s\n", r.LastRun.Message)
	}
	return nil
}

func pruneSnapshots(cfg *config.Config, dryRun bool, log io.Writer) error {
	snaps, err := collectSnapshots(cfg)
	if err != nil {
		return err
	}
	policy := retention.Policy{DailyKeep: cfg.Retention.DailyKeep, WeeklyKeep: cfg.Retention.WeeklyKeep, IntradayKeep: cfg.Retention.IntradayKeep}
	decisions := retention.Plan(snaps, policy, time.Now().UTC())
	var doomed []string
	for _, d := range decisions {
		if dryRun {
			verb := "keep"
			if !d.Keep {
				verb = "prune"
			}
			fmt.Fprintf(log, "%s %s (%s)\n", verb, d.Snapshot.ID, d.Reason)
		}
		if !d.Keep {
			doomed = append(doomed, d.Snapshot.ID)
		}
	}
	for _, id := range doomed {
		if dryRun {
			continue
		}
		if !config.ValidSnapshotID(id) {
			return fmt.Errorf("prune %s: not a snapshot id", id)
		}
		if err := os.RemoveAll(filepath.Join(cfg.Storage.SnapshotsDir, id)); err != nil {
			return fmt.Errorf("prune %s: %w", id, err)
		}
		fmt.Fprintf(log, "pruned %s\n", id)
	}
	if len(doomed) == 0 {
		fmt.Fprintln(log, "nothing to prune")
	}
	return nil
}

func collectSnapshots(cfg *config.Config) ([]retention.Snapshot, error) {
	entries, err := os.ReadDir(cfg.Storage.SnapshotsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var snaps []retention.Snapshot
	for _, e := range entries {
		if !e.IsDir() || !config.ValidSnapshotID(e.Name()) {
			continue
		}
		dir := filepath.Join(cfg.Storage.SnapshotsDir, e.Name())
		m, err := manifest.Read(dir)
		if err != nil {
			continue
		}
		snaps = append(snaps, retention.Snapshot{
			ID:        e.Name(),
			CreatedAt: m.CreatedAt,
			Verified:  m.Verify != nil && m.Verify.Status == manifest.StatusOK,
		})
	}
	return snaps, nil
}

func recordVerify(cfg *config.Config, dir string, vr verify.Result) error {
	m, err := manifest.Read(dir)
	if err != nil {
		return err
	}
	m.Verify = &manifest.Verify{
		Status:    vr.Status,
		CheckedAt: time.Now().UTC(),
		Image:     cfg.Verify.Image,
		Container: vr.Container,
		Passes:    vr.Passes,
		Failures:  vr.Failures,
		Messages:  vr.Messages,
		Results:   vr.Targets,
		SQLite:    vr.SQLite,
	}
	return manifest.Write(dir, m)
}

func latestSnapshot(cfg *config.Config) (string, error) {
	entries, err := os.ReadDir(cfg.Storage.SnapshotsDir)
	if err != nil {
		return "", fmt.Errorf("read snapshots dir: %w", err)
	}
	var latest string
	for _, e := range entries {
		if e.IsDir() && config.ValidSnapshotID(e.Name()) && e.Name() > latest {
			latest = e.Name()
		}
	}
	if latest == "" {
		return "", errors.New("no snapshots found")
	}
	return filepath.Join(cfg.Storage.SnapshotsDir, latest), nil
}

func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// alertOnFailure runs the configured command when a run fails.
func alertOnFailure(cfg *config.Config, detail string, log io.Writer) {
	command := strings.TrimSpace(cfg.Alert.OnFailure)
	if command == "" {
		return
	}
	cmd := runner.Command{
		Name:   "/bin/sh",
		Args:   []string{"-c", command},
		Env:    runner.Environ("BACKITUP_RESULT=failed", "BACKITUP_DETAIL="+detail),
		Stdout: log,
		Stderr: log,
	}
	if err := (runner.Exec{}).Run(context.Background(), cmd); err != nil {
		fmt.Fprintf(log, "alert: command failed: %v\n", err)
	}
}
