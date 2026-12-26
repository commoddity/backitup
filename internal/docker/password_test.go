package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/runner"
)

type captureRunner struct {
	calls []runner.Command
}

func (c *captureRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := c.Output(ctx, cmd)
	return err
}

func (c *captureRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	c.calls = append(c.calls, cmd)
	return []byte("ok\n"), nil
}

func passwordConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=live-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Project: "demo",
		Compose: config.Compose{
			Dir: dir, File: filepath.Join(dir, "compose.yaml"), EnvFile: filepath.Join(dir, ".env"),
			DBService: "db", PostgresUser: "u", PasswordEnv: "POSTGRES_PASSWORD",
		},
		Verify: config.Verify{
			Image:    "postgres:18.7@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Database: "verify", User: "verify", Password: "verify-secret",
		},
	}
}

func TestPgDumpKeepsPasswordOffArgv(t *testing.T) {
	cfg := passwordConfig(t)
	cr := &captureRunner{}
	client := New(cr, cfg)
	if err := client.PgDump(context.Background(), "appdb", "live-secret", os.Stdout); err != nil {
		t.Fatal(err)
	}
	if len(cr.calls) != 1 {
		t.Fatalf("calls = %d", len(cr.calls))
	}
	joined := strings.Join(cr.calls[0].Args, " ")
	if strings.Contains(joined, "live-secret") {
		t.Fatalf("password appeared on argv: %s", joined)
	}
	if !strings.Contains(joined, "-e PGPASSWORD") {
		t.Fatalf("expected -e PGPASSWORD without a value: %s", joined)
	}
	if !envHas(cr.calls[0].Env, "PGPASSWORD=live-secret") {
		t.Fatal("password missing from process environment")
	}
}

func TestHostPgDumpKeepsParentEnvironment(t *testing.T) {
	cfg := passwordConfig(t)
	cfg.Compose.PgDumpPath = "/usr/bin/pg_dump"
	cr := &captureRunner{}
	client := New(cr, cfg)
	t.Setenv("BACKITUP_DOCKER_TEST", "1")
	if err := client.PgDump(context.Background(), "appdb", "live-secret", os.Stdout); err != nil {
		t.Fatal(err)
	}
	if !envHas(cr.calls[0].Env, "PGPASSWORD=live-secret") {
		t.Fatal("password missing from host pg_dump environment")
	}
	if !envHas(cr.calls[0].Env, "BACKITUP_DOCKER_TEST=1") {
		t.Fatal("host pg_dump environment dropped the parent environment")
	}
}

func TestStartVerifyIsolatesNetworkAndHidesPassword(t *testing.T) {
	cfg := passwordConfig(t)
	cr := &captureRunner{}
	client := New(cr, cfg)
	if _, err := client.StartVerify(context.Background(), "backitup-verify-test"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cr.calls[0].Args, " ")
	if !strings.Contains(joined, "--network none") {
		t.Fatalf("verify container args = %s", joined)
	}
	if strings.Contains(joined, "verify-secret") {
		t.Fatalf("verify password appeared on argv: %s", joined)
	}
	if !envHas(cr.calls[0].Env, "POSTGRES_PASSWORD=verify-secret") {
		t.Fatal("verify password missing from environment")
	}
}

func TestRestoreIntoReplacesScratchDatabase(t *testing.T) {
	cfg := passwordConfig(t)
	cfg.Targets = []config.Target{{Name: "app", Database: "appdb"}}
	cr := &captureRunner{}
	client := New(cr, cfg)
	if err := client.RestoreInto(context.Background(), "scratch_db", strings.NewReader("dump")); err != nil {
		t.Fatal(err)
	}
	if len(cr.calls) != 3 {
		t.Fatalf("calls = %d", len(cr.calls))
	}
	drop := strings.Join(cr.calls[0].Args, " ")
	create := strings.Join(cr.calls[1].Args, " ")
	if !strings.Contains(drop, "dropdb") || !strings.Contains(drop, "--if-exists") || !strings.Contains(drop, "scratch_db") {
		t.Fatalf("first call = %s", drop)
	}
	if !strings.Contains(create, "createdb") || !strings.Contains(create, "scratch_db") {
		t.Fatalf("second call = %s", create)
	}
}

func TestQueryReadOnlySetsTransaction(t *testing.T) {
	cfg := passwordConfig(t)
	cr := &captureRunner{}
	client := New(cr, cfg)
	v := &VerifyContainer{client: client, name: "backitup-verify-test"}
	if _, err := v.QueryReadOnly(context.Background(), "verify_app", "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cr.calls[0].Args, " ")
	if !strings.Contains(joined, "-e PGOPTIONS") {
		t.Fatalf("args = %s", joined)
	}
	if !envHas(cr.calls[0].Env, "PGOPTIONS=-c default_transaction_read_only=on") {
		t.Fatal("read-only PGOPTIONS missing")
	}
}

func envHas(env []string, want string) bool {
	for _, e := range env {
		if e == want {
			return true
		}
	}
	return false
}
