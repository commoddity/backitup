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
