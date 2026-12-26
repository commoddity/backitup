package manifest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{
		FormatVersion: FormatVersion,
		ToolVersion:   "test",
		CreatedAt:     time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Project:       "demo",
		Bucket:        "daily",
		Targets:       []Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}},
	}
	if err := Write(dir, m); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !got.CreatedAt.Equal(m.CreatedAt) {
		t.Errorf("created_at = %v", got.CreatedAt)
	}
	if len(got.Targets) != 1 || got.Targets[0].Name != "app" {
		t.Errorf("targets = %+v", got.Targets)
	}
}

func TestReadRejectsUnknownFormat(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, FileName, `{"format_version": 999}`)
	if _, err := Read(dir); err == nil {
		t.Fatal("expected an error for an unsupported format")
	}
}

func TestReadMissingManifest(t *testing.T) {
	if _, err := Read(t.TempDir()); err == nil {
		t.Fatal("expected an error for a missing manifest")
	}
}

func TestVerifyEntryDetectsChange(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "postgres/app.dump", "dump-bytes")
	sum, size, err := Checksum(filepath.Join(dir, "postgres/app.dump"))
	if err != nil {
		t.Fatal(err)
	}
	entry := Entry{File: "postgres/app.dump", SHA256: sum, SizeBytes: size}
	if err := VerifyEntry(dir, entry); err != nil {
		t.Fatalf("unchanged file rejected: %v", err)
	}

	writeFile(t, dir, "postgres/app.dump", "dump-bytez")
	if err := VerifyEntry(dir, entry); err == nil {
		t.Fatal("expected an error after the file changed")
	}

	writeFile(t, dir, "postgres/app.dump", "short")
	if err := VerifyEntry(dir, entry); err == nil {
		t.Fatal("expected an error after the file shrank")
	}
}

func TestVerifyBundleDetectsChange(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "config/app.env", "A=1")
	sum, size, err := Checksum(filepath.Join(dir, "config/app.env"))
	if err != nil {
		t.Fatal(err)
	}
	b := &Bundle{Files: []BundleFile{{Path: "config/app.env", SHA256: sum, SizeBytes: size}}}
	if err := VerifyBundle(dir, b); err != nil {
		t.Fatalf("unchanged bundle rejected: %v", err)
	}
	writeFile(t, dir, "config/app.env", "A=2")
	if err := VerifyBundle(dir, b); err == nil {
		t.Fatal("expected an error after the bundled file changed")
	}
}

func TestVerifyBundleNil(t *testing.T) {
	if err := VerifyBundle(t.TempDir(), nil); err != nil {
		t.Fatalf("nil bundle should pass: %v", err)
	}
}
