package verify

import (
	"bytes"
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

const digestImage = "postgres:18.7@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type fakeRunner struct {
	calls []string
	env   [][]string
}

func (f *fakeRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := f.Output(ctx, cmd)
	return err
}

func (f *fakeRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	joined := strings.Join(cmd.Args, " ")
	f.calls = append(f.calls, cmd.Name+" "+joined)
	f.env = append(f.env, cmd.Env)
	switch {
	case strings.Contains(joined, "pg_isready"):
		return []byte("accepting connections"), nil
	case strings.Contains(joined, "pg_extension"):
		return []byte("1\n"), nil
	case strings.Contains(joined, "to_regclass"):
		return []byte("t\n"), nil
	case strings.Contains(joined, "count(*)"):
		return []byte("3\n"), nil
	}
	return nil, nil
}

func envHas(env [][]string, want string) bool {
	for _, row := range env {
		for _, e := range row {
			if e == want {
				return true
			}
		}
	}
	return false
}

func writeSnapshot(t *testing.T, targets []manifest.Entry) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "postgres"), 0o750); err != nil {
		t.Fatal(err)
	}
	for i := range targets {
		path := filepath.Join(dir, targets[i].File)
		if err := os.WriteFile(path, []byte("dump-"+targets[i].Name), 0o600); err != nil {
			t.Fatal(err)
		}
		sum, size, err := manifest.Checksum(path)
		if err != nil {
			t.Fatal(err)
		}
		targets[i].SHA256 = sum
		targets[i].SizeBytes = size
	}
	m := manifest.Manifest{
		FormatVersion: manifest.FormatVersion,
		CreatedAt:     time.Now().UTC(),
		Project:       "demo",
		Targets:       targets,
	}
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testConfig() *config.Config {
	return &config.Config{
		Project: "demo",
		Targets: []config.Target{{
			Name:               "app",
			Database:           "appdb",
			File:               "app.dump",
			RequiredExtensions: []string{"pg_trgm"},
			RequiredTables:     []string{"users"},
			MinRows:            map[string]int64{"users": 1},
			SmokeSQL:           []string{"SELECT count(*) FROM users;"},
		}},
		Verify: config.Verify{
			Image:                digestImage,
			Database:             "verify",
			User:                 "verify",
			Password:             "verify-secret",
			ReadinessAttempts:    3,
			ReadinessConsecutive: 1,
		},
	}
}

func TestRunProvesACompleteSnapshot(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	cfg := testConfig()
	fr := &fakeRunner{}
	client := docker.New(fr, cfg)
	client.Sleep = func(time.Duration) {}

	res, err := Run(context.Background(), cfg, client, dir, Options{ContainerName: "backitup-verify-test"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.OK() {
		t.Fatalf("verify failed: %+v", res)
	}
	joined := strings.Join(fr.calls, "\n")
	if !strings.Contains(joined, "--network none") {
		t.Errorf("verify container was not network-isolated:\n%s", joined)
	}
	if strings.Contains(joined, "verify-secret") {
		t.Errorf("verify password appeared on argv:\n%s", joined)
	}
	if !strings.Contains(joined, "dropdb") || !strings.Contains(joined, "verify_app") {
		t.Errorf("restored database was not dropped:\n%s", joined)
	}
	if !strings.Contains(joined, "rm -f backitup-verify-test") {
		t.Errorf("container was not removed:\n%s", joined)
	}
	if !strings.Contains(joined, "default_transaction_read_only=on") && !envHas(fr.env, "PGOPTIONS=-c default_transaction_read_only=on") {
		t.Errorf("smoke SQL was not run read-only:\n%s", joined)
	}
}

func TestRunRejectsPartialAndEmptySnapshots(t *testing.T) {
	cfg := testConfig()
	cfg.Targets = append(cfg.Targets, config.Target{Name: "other", Database: "otherdb", File: "other.dump"})
	client := docker.New(&fakeRunner{}, cfg)

	partial := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	if _, err := Run(context.Background(), cfg, client, partial, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a partial snapshot to be rejected")
	}

	empty := t.TempDir()
	if err := manifest.Write(empty, manifest.Manifest{FormatVersion: manifest.FormatVersion, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), testConfig(), client, empty, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an empty snapshot to be rejected")
	}
}

func TestRunRequiresDigestPinnedImage(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	cfg := testConfig()
	cfg.Verify.Image = "postgres:18"
	client := docker.New(&fakeRunner{}, cfg)
	if _, err := Run(context.Background(), cfg, client, dir, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an undigested image to be rejected")
	}
}

func TestKeepContainerDropsRestoredData(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	cfg := testConfig()
	fr := &fakeRunner{}
	client := docker.New(fr, cfg)
	client.Sleep = func(time.Duration) {}
	var log bytes.Buffer
	res, err := Run(context.Background(), cfg, client, dir, Options{KeepContainer: true, ContainerName: "keep-me"}, &log)
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK() {
		t.Fatalf("verify failed: %+v", res)
	}
	joined := strings.Join(fr.calls, "\n")
	if strings.Contains(joined, "rm -f keep-me") {
		t.Fatalf("container was removed despite keep-container:\n%s", joined)
	}
	if !strings.Contains(joined, "dropdb") || !strings.Contains(joined, "verify_app") {
		t.Fatalf("keep-container left restored data:\n%s", joined)
	}
	if !strings.Contains(log.String(), "dropping restored databases") {
		t.Fatalf("log = %q", log.String())
	}
}

func TestRunRejectsDumpSymlink(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	dump := filepath.Join(dir, "postgres", "app.dump")
	if err := os.Remove(dump); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.dump")
	if err := os.WriteFile(outside, []byte("dump-app"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dump); err != nil {
		t.Fatal(err)
	}
	client := docker.New(&fakeRunner{}, testConfig())
	if _, err := Run(context.Background(), testConfig(), client, dir, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a dump symlink to be refused")
	}
}

func TestRunFailsWhenRestoredCountsDifferFromDump(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{
		Name: "app", Database: "appdb", File: "postgres/app.dump",
		RowCounts: map[string]int64{"users": 9},
	}})
	cfg := testConfig()
	fr := &fakeRunner{}
	client := docker.New(fr, cfg)
	client.Sleep = func(time.Duration) {}
	var log bytes.Buffer
	res, err := Run(context.Background(), cfg, client, dir, Options{ContainerName: "backitup-verify-mismatch"}, &log)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.OK() {
		t.Fatal("expected a restored count mismatch to fail verify")
	}
	if !strings.Contains(log.String(), "dump 9 restored 3") {
		t.Errorf("log = %q", log.String())
	}
}

func TestRunPassesWhenRestoredCountsMatchDump(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{
		Name: "app", Database: "appdb", File: "postgres/app.dump",
		RowCounts: map[string]int64{"users": 3},
	}})
	cfg := testConfig()
	fr := &fakeRunner{}
	client := docker.New(fr, cfg)
	client.Sleep = func(time.Duration) {}
	res, err := Run(context.Background(), cfg, client, dir, Options{ContainerName: "backitup-verify-match"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.OK() {
		t.Fatalf("matching counts failed: %+v", res)
	}
}

func TestOKRequiresSuccessfulStatus(t *testing.T) {
	if (Result{Failures: 0, Status: manifest.StatusFailed}).OK() {
		t.Fatal("failed status reported ok")
	}
	if !(Result{Failures: 0, Status: manifest.StatusOK}).OK() {
		t.Fatal("successful status reported not ok")
	}
}
