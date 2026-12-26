package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyEntryRejectsEscapingPath(t *testing.T) {
	dir := t.TempDir()
	if err := VerifyEntry(dir, Entry{File: "../outside.dump", SHA256: "00", SizeBytes: 1}); err == nil {
		t.Fatal("expected an escaping dump path to be refused")
	}
}

func TestVerifyBundleRejectsEscapingPath(t *testing.T) {
	dir := t.TempDir()
	b := &Bundle{Files: []BundleFile{{Path: "config/../../etc/passwd", SHA256: "00", SizeBytes: 1}}}
	if err := VerifyBundle(dir, b); err == nil {
		t.Fatal("expected an escaping bundle path to be refused")
	}
}

func TestReadRejectsOversizedManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxManifestBytes + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := Read(dir); err == nil {
		t.Fatal("expected an oversized manifest to be refused")
	}
}
