package verify

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"

	_ "modernc.org/sqlite"
)

func TestRunVerifiesSQLiteCopy(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	if err := os.MkdirAll(filepath.Join(dir, "sqlite"), 0o750); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "sqlite", "auth.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users DEFAULT VALUES`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	sum, size, err := manifest.Checksum(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SQLite = []manifest.SQLiteFile{{
		Name: "auth", Dest: "sqlite/auth.db", File: "auth.db", Secret: true,
		SizeBytes: size, SHA256: sum, RowCounts: map[string]int64{"users": 1},
	}}
	m.CreatedAt = time.Now().UTC()
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}

	cfg := testConfig()
	cfg.SQLite = []config.SQLiteTarget{{
		Name: "auth", Volume: "auth-data", File: "auth.db", Dest: "sqlite/auth.db",
		RequiredTables: []string{"users"}, MinRows: map[string]int64{"users": 1},
		SmokeSQL: []string{"SELECT count(*) FROM users"},
	}}
	client := docker.New(&fakeRunner{}, cfg)
	client.Sleep = func(time.Duration) {}
	res, err := Run(context.Background(), cfg, client, dir, Options{ContainerName: "backitup-verify-sqlite"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.OK() {
		t.Fatalf("sqlite verify failed: %+v", res)
	}
	if len(res.SQLite) != 1 || res.SQLite[0].Status != manifest.StatusOK {
		t.Fatalf("sqlite results = %+v", res.SQLite)
	}
}

func TestRunRejectsSQLiteSymlink(t *testing.T) {
	dir := writeSnapshot(t, []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump"}})
	if err := os.MkdirAll(filepath.Join(dir, "sqlite"), 0o750); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.db")
	if err := os.WriteFile(outside, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sqlite", "auth.db")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(outside)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SQLite = []manifest.SQLiteFile{{Name: "auth", Dest: "sqlite/auth.db", SizeBytes: size, SHA256: sum}}
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.SQLite = []config.SQLiteTarget{{Name: "auth", Volume: "auth-data", File: "auth.db"}}
	if _, err := Run(context.Background(), cfg, docker.New(&fakeRunner{}, cfg), dir, Options{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected a sqlite symlink to be refused")
	}
}
