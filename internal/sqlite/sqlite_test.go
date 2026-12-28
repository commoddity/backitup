package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func writeDB(t *testing.T, path string, rows int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		if _, err := db.Exec(`INSERT INTO users (name) VALUES ('n')`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupCapturesWALRows(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "live.db")
	writeDB(t, src, 3)
	dest := filepath.Join(dir, "copy.db")
	if err := Backup(src, dest); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	n, err := Count(dest, "users")
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("copied rows = %d", n)
	}
	if _, err := os.Stat(dest + "-wal"); err == nil {
		t.Error("VACUUM INTO left a WAL sidecar")
	}
}

func TestBackupRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.db")
	writeDB(t, real, 1)
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := Backup(link, filepath.Join(dir, "copy.db")); err == nil {
		t.Fatal("expected a symlink source to be refused")
	}
}

func TestVerifyChecksTablesCountsAndSmokeSQL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.db")
	writeDB(t, path, 2)
	got := Verify(path, Check{
		RequiredTables: []string{"users"},
		MinRows:        map[string]int64{"users": 1},
		SmokeSQL:       []string{"SELECT count(*) FROM users"},
		DumpCounts:     map[string]int64{"users": 2},
	})
	if got.Failures != 0 {
		t.Fatalf("verify failed: %+v", got)
	}
	if got.Rows["users"] != 2 {
		t.Errorf("rows = %d", got.Rows["users"])
	}
}

func TestVerifyFailsOnCountMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.db")
	writeDB(t, path, 2)
	got := Verify(path, Check{
		RequiredTables: []string{"users"},
		DumpCounts:     map[string]int64{"users": 9},
	})
	if got.Failures == 0 {
		t.Fatal("expected a row-count mismatch to fail")
	}
}

func TestVerifyAllowsConfiguredTolerance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.db")
	writeDB(t, path, 2)
	got := Verify(path, Check{
		RequiredTables: []string{"users"},
		DumpCounts:     map[string]int64{"users": 3},
		CountTolerance: 1,
	})
	if got.Failures != 0 {
		t.Fatalf("tolerance should accept a difference of 1: %+v", got)
	}
}
