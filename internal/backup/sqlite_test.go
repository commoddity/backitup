package backup

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"

	_ "modernc.org/sqlite"
)

func writeSQLite(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users DEFAULT VALUES`); err != nil {
		t.Fatal(err)
	}
}

func TestRunCopiesSQLiteBindPath(t *testing.T) {
	cfg := testConfig(t)
	src := filepath.Join(cfg.Compose.Dir, "data", "auth.db")
	writeSQLite(t, src)
	cfg.SQLite = []config.SQLiteTarget{{
		Name: "auth", Path: "data", File: "auth.db", Dest: "sqlite/auth.db",
		RequiredTables: []string{"users"}, MinRows: map[string]int64{"users": 1},
	}}
	fr := &fakeRunner{dumps: map[string]string{"appdb": "custom-dump-bytes"}}
	res, err := Run(context.Background(), cfg, docker.New(fr, cfg), Options{ToolVersion: "test"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Manifest.SQLite) != 1 {
		t.Fatalf("sqlite entries = %d", len(res.Manifest.SQLite))
	}
	entry := res.Manifest.SQLite[0]
	if entry.SHA256 == "" || entry.RowCounts["users"] != 1 {
		t.Errorf("sqlite entry = %+v", entry)
	}
	info, err := os.Stat(filepath.Join(res.Dir, entry.Dest))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("secret sqlite mode = %v", info.Mode().Perm())
	}
}

func TestRunRefusesSQLiteSymlink(t *testing.T) {
	cfg := testConfig(t)
	real := filepath.Join(cfg.Compose.Dir, "data", "real.db")
	writeSQLite(t, real)
	link := filepath.Join(cfg.Compose.Dir, "data", "auth.db")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cfg.SQLite = []config.SQLiteTarget{{
		Name: "auth", Path: "data", File: "auth.db", Dest: "sqlite/auth.db",
	}}
	fr := &fakeRunner{dumps: map[string]string{"appdb": "dump"}}
	if _, err := Run(context.Background(), cfg, docker.New(fr, cfg), Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a sqlite symlink to be refused")
	}
}

func TestRunRecordsDumpRowCounts(t *testing.T) {
	cfg := testConfig(t)
	cfg.Targets[0].RequiredTables = []string{"users"}
	fr := &fakeRunner{dumps: map[string]string{"appdb": "custom-dump-bytes"}}
	var log bytes.Buffer
	res, err := Run(context.Background(), cfg, docker.New(fr, cfg), Options{}, &log)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Manifest.Targets[0].RowCounts["users"] != 3 {
		t.Errorf("row counts = %+v", res.Manifest.Targets[0].RowCounts)
	}
	if !bytes.Contains(log.Bytes(), []byte("app.users: 3 rows")) {
		t.Errorf("log = %q", log.String())
	}
}
