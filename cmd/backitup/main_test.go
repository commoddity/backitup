package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/status"
	"github.com/commoddity/backitup/internal/verify"
)

func TestRunHelpAndVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"version"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "backitup") {
		t.Errorf("version output = %q", stdout.String())
	}
	stdout.Reset()
	if err := run([]string{"help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout.String(), "--apply]") {
		t.Error("usage still advertises --apply")
	}
}

func TestRunRequiresACommand(t *testing.T) {
	if err := run(nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error")
	}
	if err := run([]string{"nope"}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an unknown-command error")
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" app, other ")
	if len(got) != 2 || got[0] != "app" || got[1] != "other" {
		t.Errorf("splitList = %v", got)
	}
	if splitList("  ") != nil {
		t.Error("empty list should be nil")
	}
}

func TestLatestSnapshotIgnoresNonStampDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"20260102T030405Z", "zzzz", "notes"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	got, err := latestSnapshot(&config.Config{Storage: config.Storage{SnapshotsDir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "20260102T030405Z" {
		t.Errorf("latest = %s", got)
	}
}

func TestRecordVerifyAndCollectSnapshots(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "20260102T030405Z")
	if err := os.Mkdir(snap, 0o750); err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{FormatVersion: manifest.FormatVersion, CreatedAt: time.Now().UTC(), Project: "demo"}
	if err := manifest.Write(snap, m); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Verify:  config.Verify{Image: "img"},
		Storage: config.Storage{SnapshotsDir: dir},
	}
	if err := recordVerify(cfg, snap, verify.Result{Status: manifest.StatusOK, Passes: 2}); err != nil {
		t.Fatal(err)
	}
	snaps, err := collectSnapshots(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 1 || !snaps[0].Verified {
		t.Fatalf("snapshots = %+v", snaps)
	}
}

func TestStatusAndList(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "backitup.yaml")
	body := "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: app\n    database: appdb\nstorage:\n  snapshots_dir: snaps\n  status_file: status.json\n  log_file: backup.log\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st := status.New(filepath.Join(root, "status.json"))
	if err := st.Write(status.Report{ToolVersion: "test", LastRun: status.Run{Command: "backup", Result: "unverified", SnapshotID: "20260102T030405Z"}}); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := runStatus([]string{"--config", cfgPath}, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "unverified") {
		t.Errorf("status = %q", stdout.String())
	}

	snap := filepath.Join(root, "snaps", "20260102T030405Z")
	if err := os.MkdirAll(snap, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Write(snap, manifest.Manifest{FormatVersion: manifest.FormatVersion, CreatedAt: time.Now().UTC(), Targets: []manifest.Entry{{Name: "app"}}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run([]string{"list", "--config", cfgPath}, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "20260102T030405Z") {
		t.Errorf("list = %q", stdout.String())
	}
}

func TestLogWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "backup.log")
	var stdout bytes.Buffer
	lw, err := NewLogWriter(path, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lw.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if err := lw.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "hello") || !strings.Contains(stdout.String(), "hello") {
		t.Errorf("log=%q stdout=%q", raw, stdout.String())
	}
}
