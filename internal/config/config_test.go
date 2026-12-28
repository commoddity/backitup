package config

import (
	"os"
	"path/filepath"
	"testing"
)

const validYAML = `project: demo
compose:
  dir: .
targets:
  - name: app
    database: appdb
`

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "backitup.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadAppliesDefaults(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		verify func(t *testing.T, c *Config)
	}{
		{
			name: "minimal config",
			body: validYAML,
			verify: func(t *testing.T, c *Config) {
				if c.Compose.File != filepath.Join(c.Compose.Dir, "compose.yaml") {
					t.Errorf("compose file = %q", c.Compose.File)
				}
				if c.Compose.DBService != "db" {
					t.Errorf("db service = %q", c.Compose.DBService)
				}
				if c.Compose.PasswordEnv != "POSTGRES_PASSWORD" {
					t.Errorf("password env = %q", c.Compose.PasswordEnv)
				}
				if c.Targets[0].File != "app.dump" {
					t.Errorf("target file = %q", c.Targets[0].File)
				}
				if c.Retention.DailyKeep != DefaultDailyKeep || c.Retention.WeeklyKeep != DefaultWeeklyKeep {
					t.Errorf("retention = %+v", c.Retention)
				}
				if c.Verify.ReadinessConsecutive != DefaultReadinessConsecutive {
					t.Errorf("readiness consecutive = %d", c.Verify.ReadinessConsecutive)
				}
			},
		},
		{
			name: "explicit paths stay relative to the config",
			body: `project: demo
compose:
  dir: stack
targets:
  - name: app
    database: appdb
storage:
  snapshots_dir: out/snaps
`,
			verify: func(t *testing.T, c *Config) {
				want := filepath.Join(filepath.Dir(c.Compose.Dir), "out", "snaps")
				if c.Storage.SnapshotsDir != want {
					t.Errorf("snapshots dir = %q want %q", c.Storage.SnapshotsDir, want)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, path, err := Load(writeConfig(t, tt.body))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if path == "" {
				t.Fatal("empty config path")
			}
			tt.verify(t, cfg)
		})
	}
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "missing project", body: "compose:\n  dir: .\ntargets:\n  - name: a\n    database: a\n"},
		{name: "no targets", body: "project: demo\ncompose:\n  dir: .\n"},
		{name: "target without database", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n"},
		{name: "duplicate target", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\n  - name: a\n    database: b\n"},
		{name: "bundle enabled with nothing", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nbundle:\n  enabled: true\n"},
		{name: "unknown field", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nnope: 1\n"},
		{name: "dump path traversal", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\n    file: ../x.dump\n"},
		{name: "undigested verify image", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nverify:\n  image: postgres:18\n"},
		{name: "mutating smoke sql", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\n    smoke_sql:\n      - DELETE FROM users\n"},
		{name: "with delete smoke sql", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\n    smoke_sql:\n      - WITH x AS (DELETE FROM users RETURNING *) SELECT count(*) FROM x\n"},
		{name: "bundle path escape", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nbundle:\n  enabled: true\n  paths:\n    - ../secret\n"},
		{name: "storage archive", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nstorage:\n  archive: false\n"},
		{name: "sqlite path escape", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nsqlite:\n  - name: auth\n    path: ../outside\n    file: auth.db\n"},
		{name: "sqlite absolute path", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nsqlite:\n  - name: auth\n    path: /var/lib/auth\n    file: auth.db\n"},
		{name: "sqlite volume and path", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nsqlite:\n  - name: auth\n    volume: auth-data\n    path: data\n    file: auth.db\n"},
		{name: "sqlite file escape", body: "project: demo\ncompose:\n  dir: .\ntargets:\n  - name: a\n    database: a\nsqlite:\n  - name: auth\n    volume: auth-data\n    file: ../auth.db\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := Load(writeConfig(t, tt.body)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestEnvAndPassword(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "backitup.yaml")
	body := `project: demo
compose:
  dir: .
  password_env: DB_PASS
targets:
  - name: a
    database: a
`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	envBody := "# comment\nDB_PASS=\"s3cret\"\nOTHER=1\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(envBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	values, err := cfg.Env()
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	if values["DB_PASS"] != "s3cret" {
		t.Errorf("quoted value not trimmed: %q", values["DB_PASS"])
	}
	pw, err := cfg.PostgresPassword()
	if err != nil {
		t.Fatalf("PostgresPassword: %v", err)
	}
	if pw != "s3cret" {
		t.Errorf("password = %q", pw)
	}
}

func TestPostgresPasswordMissing(t *testing.T) {
	t.Setenv("POSTGRES_PASSWORD", "")
	cfg, _, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := cfg.PostgresPassword(); err == nil {
		t.Fatal("expected an error for an unset password")
	}
}

func TestIsLiveDatabase(t *testing.T) {
	cfg, _, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, name := range []string{"appdb", "APPDB", "postgres", "template1"} {
		if !cfg.IsLiveDatabase(name) {
			t.Errorf("%q should be treated as live", name)
		}
	}
	if cfg.IsLiveDatabase("scratch") {
		t.Error("scratch should not be treated as live")
	}
}

func TestSmokeSQLAndQuoting(t *testing.T) {
	if err := ValidSmokeSQL("SELECT count(*) FROM users;"); err != nil {
		t.Fatal(err)
	}
	if err := ValidSmokeSQL("DELETE FROM users"); err == nil {
		t.Fatal("expected mutating SQL to be rejected")
	}
	if err := ValidSmokeSQL("WITH x AS (DELETE FROM users RETURNING *) SELECT count(*) FROM x"); err == nil {
		t.Fatal("expected a mutating WITH query to be rejected")
	}
	if err := ValidSmokeSQL("WITH x AS (SELECT 1) SELECT * FROM x"); err != nil {
		t.Fatal(err)
	}
	if got := QuoteIdent(`users`); got != `"users"` {
		t.Errorf("QuoteIdent = %q", got)
	}
	if got := QuoteLiteral(`o'reilly`); got != `'o''reilly'` {
		t.Errorf("QuoteLiteral = %q", got)
	}
}

func TestLoadSQLiteDefaults(t *testing.T) {
	body := `project: demo
compose:
  dir: .
targets:
  - name: app
    database: appdb
sqlite:
  - name: auth
    volume: auth-data
    file: auth.db
    required_tables: [users]
`
	cfg, _, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SQLite[0].Dest != filepath.Join("sqlite", "auth.db") {
		t.Errorf("dest = %q", cfg.SQLite[0].Dest)
	}
	if !cfg.SQLite[0].IsSecret() {
		t.Error("sqlite copies should default to secret")
	}
}

func TestTargetLookup(t *testing.T) {
	cfg, _, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := cfg.Target("app"); !ok {
		t.Error("known target not found")
	}
	if _, ok := cfg.Target("missing"); ok {
		t.Error("unknown target reported as found")
	}
}
