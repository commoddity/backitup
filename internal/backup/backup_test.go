package backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/runner"
)

type fakeRunner struct {
	services string
	dumps    map[string]string
	calls    []string
}

func (f *fakeRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := f.Output(ctx, cmd)
	return err
}

func (f *fakeRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	joined := strings.Join(cmd.Args, " ")
	f.calls = append(f.calls, cmd.Name+" "+joined)
	switch {
	case strings.Contains(joined, "ps --services"):
		if f.services != "" {
			return []byte(f.services), nil
		}
		return []byte("db\napi\n"), nil
	case strings.Contains(joined, "pg_dump --version"):
		return []byte("pg_dump (PostgreSQL) 18.7\n"), nil
	case strings.Contains(joined, "SHOW server_version"):
		return []byte("18.7\n"), nil
	case strings.Contains(joined, "pg_extension"):
		return []byte("pg_search 0.27.1, vector 0.8.6\n"), nil
	case strings.Contains(joined, "count(*)"):
		return []byte("3\n"), nil
	}
	for db, body := range f.dumps {
		if strings.Contains(joined, "-d "+db) && strings.Contains(joined, "pg_dump") {
			if cmd.Stdout != nil {
				cmd.Stdout.Write([]byte(body))
			}
			return nil, nil
		}
	}
	return nil, nil
}

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Project:   "demo",
		Compose:   config.Compose{Dir: dir, File: filepath.Join(dir, "compose.yaml"), EnvFile: filepath.Join(dir, ".env"), DBService: "db", PostgresUser: "u", PasswordEnv: "POSTGRES_PASSWORD"},
		Targets:   []config.Target{{Name: "app", Database: "appdb", File: "app.dump"}},
		Bundle:    config.Bundle{Enabled: true, Paths: []string{"compose.yaml"}, Secrets: []string{".env"}},
		Storage:   config.Storage{SnapshotsDir: filepath.Join(dir, "snaps")},
		Retention: config.Retention{DailyKeep: 7, WeeklyKeep: 4},
	}
}

func TestRunWritesSnapshotAndBundle(t *testing.T) {
	cfg := testConfig(t)
	fr := &fakeRunner{dumps: map[string]string{"appdb": "custom-dump-bytes"}}
	client := docker.New(fr, cfg)
	var log bytes.Buffer

	res, err := Run(context.Background(), cfg, client, Options{ToolVersion: "test"}, &log)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Manifest.Targets) != 1 {
		t.Fatalf("targets = %d", len(res.Manifest.Targets))
	}
	entry := res.Manifest.Targets[0]
	if entry.SHA256 == "" || entry.SizeBytes == 0 {
		t.Errorf("entry not checksummed: %+v", entry)
	}
	dump, err := os.ReadFile(filepath.Join(res.Dir, entry.File))
	if err != nil {
		t.Fatalf("read dump: %v", err)
	}
	if string(dump) != "custom-dump-bytes" {
		t.Errorf("dump body = %q", dump)
	}
	if res.Manifest.Bundle == nil {
		t.Fatal("bundle missing")
	}
	secrets := 0
	for _, f := range res.Manifest.Bundle.Files {
		if f.Secret {
			secrets++
			info, err := os.Stat(filepath.Join(res.Dir, f.Path))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("secret mode = %v", info.Mode().Perm())
			}
		}
	}
	if secrets != 1 {
		t.Errorf("secret files = %d", secrets)
	}
	if _, err := manifest.Read(res.Dir); err != nil {
		t.Fatalf("manifest unreadable: %v", err)
	}
}

func TestRunRejectsWrongProject(t *testing.T) {
	cfg := testConfig(t)
	cfg.Project = "demo"
	fr := &fakeRunner{dumps: map[string]string{"appdb": "x"}, calls: nil}
	client := docker.New(fr, cfg)
	fr.services = "other\n"
	if _, err := Run(context.Background(), cfg, client, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a refusal when the db service is not running")
	}
}

func TestRunSelectsTargets(t *testing.T) {
	cfg := testConfig(t)
	cfg.Targets = append(cfg.Targets, config.Target{Name: "other", Database: "otherdb", File: "other.dump"})
	fr := &fakeRunner{dumps: map[string]string{"appdb": "a", "otherdb": "b"}}
	client := docker.New(fr, cfg)

	res, err := Run(context.Background(), cfg, client, Options{Targets: []string{"other"}}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Manifest.Targets) != 1 || res.Manifest.Targets[0].Name != "other" {
		t.Errorf("targets = %+v", res.Manifest.Targets)
	}

	if _, err := Run(context.Background(), cfg, client, Options{Targets: []string{"nope"}}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error for an unknown target")
	}
}

func TestRunSkipBundle(t *testing.T) {
	cfg := testConfig(t)
	fr := &fakeRunner{dumps: map[string]string{"appdb": "a"}}
	client := docker.New(fr, cfg)
	res, err := Run(context.Background(), cfg, client, Options{SkipBundle: true}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Manifest.Bundle != nil {
		t.Error("bundle written despite --skip-bundle")
	}
}
