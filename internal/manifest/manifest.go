// Package manifest describes a snapshot and detects a changed or truncated one.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/commoddity/backitup/internal/safepath"
)

// FormatVersion is bumped when a field's meaning changes.
const FormatVersion = 1

// FileName is the manifest's name inside a snapshot directory.
const FileName = "manifest.json"

const maxManifestBytes = 8 << 20

// Status records the outcome of one snapshot or one verify run.
type Status string

// Snapshot outcomes.
const (
	StatusOK      Status = "ok"
	StatusFailed  Status = "failed"
	StatusSkipped Status = "skipped"
)

// Manifest is the snapshot's index.
type Manifest struct {
	FormatVersion int          `json:"format_version"`
	ToolVersion   string       `json:"tool_version"`
	CreatedAt     time.Time    `json:"created_at"`
	Host          string       `json:"host"`
	Project       string       `json:"project"`
	Bucket        string       `json:"bucket"`
	Targets       []Entry      `json:"targets"`
	SQLite        []SQLiteFile `json:"sqlite,omitempty"`
	Bundle        *Bundle      `json:"bundle,omitempty"`
	Verify        *Verify      `json:"verify,omitempty"`
}

// Entry is one database dump.
type Entry struct {
	Name       string           `json:"name"`
	Database   string           `json:"database"`
	File       string           `json:"file"`
	SizeBytes  int64            `json:"size_bytes"`
	SHA256     string           `json:"sha256"`
	ServerVer  string           `json:"server_version,omitempty"`
	PgDumpVer  string           `json:"pg_dump_version,omitempty"`
	Extensions string           `json:"extensions,omitempty"`
	RowCounts  map[string]int64 `json:"row_counts,omitempty"`
}

// SQLiteFile is one consistent SQLite copy stored in the snapshot.
type SQLiteFile struct {
	Name      string           `json:"name"`
	Volume    string           `json:"volume,omitempty"`
	Path      string           `json:"path,omitempty"`
	File      string           `json:"file"`
	Dest      string           `json:"dest"`
	Secret    bool             `json:"secret"`
	SizeBytes int64            `json:"size_bytes"`
	SHA256    string           `json:"sha256"`
	Mode      string           `json:"mode"`
	RowCounts map[string]int64 `json:"row_counts,omitempty"`
}

// Bundle is one file or directory copied into the snapshot.
type Bundle struct {
	Files []BundleFile `json:"files"`
}

// BundleFile is a copied path.
type BundleFile struct {
	Path      string `json:"path"`
	Secret    bool   `json:"secret"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Mode      string `json:"mode"`
}

// Verify records the disposable-restore proof.
type Verify struct {
	Status    Status         `json:"status"`
	CheckedAt time.Time      `json:"checked_at"`
	Image     string         `json:"image"`
	Container string         `json:"container"`
	Passes    int            `json:"passes"`
	Failures  int            `json:"failures"`
	Messages  []string       `json:"messages,omitempty"`
	Results   []TargetResult `json:"results,omitempty"`
	SQLite    []SQLiteResult `json:"sqlite,omitempty"`
}

// TargetResult is one target's restore proof.
type TargetResult struct {
	Name   string           `json:"name"`
	Status Status           `json:"status"`
	Rows   map[string]int64 `json:"rows,omitempty"`
	Detail string           `json:"detail,omitempty"`
}

// SQLiteResult is one SQLite copy's verify proof.
type SQLiteResult struct {
	Name   string           `json:"name"`
	Status Status           `json:"status"`
	Rows   map[string]int64 `json:"rows,omitempty"`
	Detail string           `json:"detail,omitempty"`
}

// Write stores the manifest atomically.
func Write(dir string, m Manifest) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	raw = append(raw, '\n')
	return writeAtomic(filepath.Join(dir, FileName), raw, 0o600)
}

// Read loads a manifest from a snapshot directory.
func Read(dir string) (Manifest, error) {
	var m Manifest
	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if err != nil {
		return m, fmt.Errorf("read manifest: %w", err)
	}
	if info.Size() > maxManifestBytes {
		return m, fmt.Errorf("manifest is larger than %d bytes", maxManifestBytes)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, fmt.Errorf("read manifest: %w", err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("parse manifest: %w", err)
	}
	if m.FormatVersion != FormatVersion {
		return m, fmt.Errorf("manifest format %d is not supported (want %d)", m.FormatVersion, FormatVersion)
	}
	return m, nil
}

// Checksum returns the SHA-256 of a regular file. Symlinks are refused.
func Checksum(path string) (string, int64, error) {
	if err := safepath.RefuseSymlink(path); err != nil {
		return "", 0, fmt.Errorf("checksum %s: %w", filepath.Base(path), err)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, fmt.Errorf("checksum %s: %w", filepath.Base(path), err)
	}
	defer f.Close()
	return hashFile(f, filepath.Base(path))
}

// ChecksumUnder returns the SHA-256 of a regular file confined to dir.
func ChecksumUnder(dir, rel string) (string, int64, error) {
	f, err := safepath.Open(dir, rel)
	if err != nil {
		return "", 0, fmt.Errorf("checksum %s: %w", rel, err)
	}
	defer f.Close()
	return hashFile(f, rel)
}

func hashFile(f *os.File, name string) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("checksum %s: %w", name, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// VerifyEntry checks that an entry's file still matches its recorded checksum.
func VerifyEntry(dir string, e Entry) error {
	sum, size, err := ChecksumUnder(dir, e.File)
	if err != nil {
		return err
	}
	if size != e.SizeBytes {
		return fmt.Errorf("%s: size %d does not match recorded %d", e.File, size, e.SizeBytes)
	}
	if sum != e.SHA256 {
		return fmt.Errorf("%s: checksum %s does not match recorded %s", e.File, sum, e.SHA256)
	}
	return nil
}

// VerifySQLite checks that every SQLite copy still matches its recorded checksum.
func VerifySQLite(dir string, files []SQLiteFile) error {
	for _, f := range files {
		sum, size, err := ChecksumUnder(dir, f.Dest)
		if err != nil {
			return err
		}
		if size != f.SizeBytes {
			return fmt.Errorf("%s: size %d does not match recorded %d", f.Dest, size, f.SizeBytes)
		}
		if sum != f.SHA256 {
			return fmt.Errorf("%s: checksum %s does not match recorded %s", f.Dest, sum, f.SHA256)
		}
	}
	return nil
}

// VerifyBundle checks that every bundled file still matches its checksum.
func VerifyBundle(dir string, b *Bundle) error {
	if b == nil {
		return nil
	}
	for _, f := range b.Files {
		sum, size, err := ChecksumUnder(dir, f.Path)
		if err != nil {
			return err
		}
		if size != f.SizeBytes || sum != f.SHA256 {
			return fmt.Errorf("%s: content changed since the manifest was written", f.Path)
		}
	}
	return nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", filepath.Base(path), err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	if err := os.Chmod(name, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return nil
}
