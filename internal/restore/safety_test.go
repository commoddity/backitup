package restore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/runner"
)

func TestPlanRestoreUsesPerTargetScratchDatabases(t *testing.T) {
	dir, cfg := snapshotWithTwoTargets(t)
	plan, err := PlanRestore(cfg, dir, Options{TargetDB: "scratch"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("steps = %d", len(plan.Steps))
	}
	if !strings.Contains(plan.Steps[0].Detail, "scratch_app") || !strings.Contains(plan.Steps[1].Detail, "scratch_other") {
		t.Fatalf("plan = %+v", plan.Steps)
	}
}

func TestExecuteRestoresEachTargetAndChecksProject(t *testing.T) {
	dir, cfg := snapshotWithTwoTargets(t)
	fr := &restoreRunner{}
	client := docker.New(fr, cfg)
	if err := Execute(context.Background(), cfg, client, dir, Options{TargetDB: "scratch"}, os.Stdout); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(fr.calls, "\n")
	if !strings.Contains(joined, "ps --services") {
		t.Errorf("restore did not check the compose project:\n%s", joined)
	}
	if !strings.Contains(joined, "scratch_app") || !strings.Contains(joined, "scratch_other") {
		t.Errorf("restore destinations missing:\n%s", joined)
	}
	if !strings.Contains(joined, "dropdb") {
		t.Errorf("restore did not replace an existing scratch database:\n%s", joined)
	}
}

func TestExtractBundleRefusesEscapingManifestPath(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	m, err := manifest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Bundle = &manifest.Bundle{Files: []manifest.BundleFile{{
		Path: "config/../../etc/passwd", SizeBytes: 1, SHA256: "00",
	}}}
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := extractBundle(dir, m.Bundle, t.TempDir()); err == nil {
		t.Fatal("expected an escaping bundle path to be refused")
	}
	_ = cfg
}

func TestExtractBundleRefusesDestinationSymlink(t *testing.T) {
	dir, _ := snapshotWithTargets(t)
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o750); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "config", ".env")
	if err := os.WriteFile(secret, []byte("NEW=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(secret)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.env")
	if err := os.WriteFile(outside, []byte("OLD=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dest, ".env")); err != nil {
		t.Fatal(err)
	}
	b := &manifest.Bundle{Files: []manifest.BundleFile{{
		Path: "config/.env", Secret: true, SizeBytes: size, SHA256: sum,
	}}}
	if err := extractBundle(dir, b, dest); err == nil {
		t.Fatal("expected a destination symlink to be refused")
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "OLD=1\n" {
		t.Fatalf("extract wrote through the destination symlink: %q", got)
	}
}

func TestExtractBundleWritesSecretMode(t *testing.T) {
	dir, _ := snapshotWithTargets(t)
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o750); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "config", ".env")
	if err := os.WriteFile(secret, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(secret)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	existing := filepath.Join(dest, ".env")
	if err := os.WriteFile(existing, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := &manifest.Bundle{Files: []manifest.BundleFile{{
		Path: "config/.env", Secret: true, SizeBytes: size, SHA256: sum,
	}}}
	if err := extractBundle(dir, b, dest); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("secret mode = %v", info.Mode().Perm())
	}
}

func snapshotWithTwoTargets(t *testing.T) (string, *config.Config) {
	t.Helper()
	dir, cfg := snapshotWithTargets(t)
	if err := os.WriteFile(filepath.Join(cfg.Compose.Dir, ".env"), []byte("POSTGRES_PASSWORD=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Compose.EnvFile = filepath.Join(cfg.Compose.Dir, ".env")
	cfg.Compose.PasswordEnv = "POSTGRES_PASSWORD"
	cfg.Compose.File = filepath.Join(cfg.Compose.Dir, "compose.yaml")
	cfg.Compose.DBService = "db"
	cfg.Compose.PostgresUser = "u"
	cfg.Targets = append(cfg.Targets, config.Target{Name: "other", Database: "otherdb"})

	other := filepath.Join(dir, "postgres", "other.dump")
	if err := os.WriteFile(other, []byte("dump2"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(other)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.CreatedAt = time.Now().UTC()
	m.Targets = append(m.Targets, manifest.Entry{Name: "other", Database: "otherdb", File: "postgres/other.dump", SHA256: sum, SizeBytes: size})
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	return dir, cfg
}

type restoreRunner struct {
	calls []string
}

func (r *restoreRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := r.Output(ctx, cmd)
	return err
}

func (r *restoreRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	r.calls = append(r.calls, strings.Join(cmd.Args, " "))
	if strings.Contains(strings.Join(cmd.Args, " "), "ps --services") {
		return []byte("db\n"), nil
	}
	return nil, nil
}
