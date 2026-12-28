package status

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "status.json")
	store := New(path)
	in := Report{
		ToolVersion: "test",
		LastRun: Run{
			StartedAt:  time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
			FinishedAt: time.Date(2026, 1, 2, 3, 9, 5, 0, time.UTC),
			Command:    "backup",
			Result:     "ok",
			SnapshotID: "20260102T030405Z",
			Targets:    []Target{{Name: "app", File: "postgres/app.dump", SizeBytes: 42}},
			Verify:     &Verify{Status: "ok", Passes: 5},
		},
	}
	if err := store.Write(in); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if out.LastRun.Result != "ok" || out.LastRun.SnapshotID != in.LastRun.SnapshotID {
		t.Errorf("run = %+v", out.LastRun)
	}
	if out.LastRun.Verify == nil || out.LastRun.Verify.Passes != 5 {
		t.Errorf("verify = %+v", out.LastRun.Verify)
	}
	if out.UpdatedAt.IsZero() {
		t.Error("updated_at was not set")
	}
}

func TestReadMissingIsZero(t *testing.T) {
	got, err := Read(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.LastRun.Command != "" {
		t.Errorf("expected a zero report, got %+v", got)
	}
}

func TestWritePreservesLastBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	store := New(path)
	backup := Run{Command: "backup", Result: "ok", SnapshotID: "20260102T030405Z", FinishedAt: time.Date(2026, 1, 2, 3, 9, 5, 0, time.UTC)}
	if err := store.Write(Report{ToolVersion: "test", LastRun: backup}); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(Report{ToolVersion: "test", LastRun: Run{Command: "verify", Result: "ok", SnapshotID: "20260102T030405Z"}}); err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastRun.Command != "verify" {
		t.Errorf("last run = %q", got.LastRun.Command)
	}
	if got.LastBackup == nil || got.LastBackup.Command != "backup" || got.LastBackup.SnapshotID != "20260102T030405Z" {
		t.Errorf("last backup = %+v", got.LastBackup)
	}
}

func TestCheckRequiresFreshVerifiedBackup(t *testing.T) {
	root := t.TempDir()
	statusPath := filepath.Join(root, "status.json")
	snaps := filepath.Join(root, "snaps")
	id := "20260102T030405Z"
	if err := os.MkdirAll(filepath.Join(snaps, id), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snaps, id, "manifest.json"), []byte(`{"verify":{"status":"ok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	finished := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	if err := New(statusPath).Write(Report{LastRun: Run{Command: "backup", Result: "ok", SnapshotID: id, FinishedAt: finished}}); err != nil {
		t.Fatal(err)
	}
	if err := Check(statusPath, snaps, 14*time.Hour, finished.Add(2*time.Hour)); err != nil {
		t.Fatalf("fresh backup rejected: %v", err)
	}
	if err := Check(statusPath, snaps, 14*time.Hour, finished.Add(15*time.Hour)); err == nil {
		t.Fatal("expected a stale backup to fail")
	}
}

func TestReadCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	if err := writeFile(path, "{not json"); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); err == nil {
		t.Fatal("expected an error for corrupt JSON")
	}
}

func writeFile(path, body string) error {
	return osWriteFile(path, []byte(body))
}

func osWriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o600)
}
