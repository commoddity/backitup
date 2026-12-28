package restore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/runner"
)

func snapshotWithSQLite(t *testing.T) (dir string, cfg *config.Config) {
	t.Helper()
	dir, cfg = snapshotWithTargets(t)
	if err := os.MkdirAll(filepath.Join(dir, "sqlite"), 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sqlite", "auth.db")
	if err := os.WriteFile(path, []byte("sqlite-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.SQLite = []manifest.SQLiteFile{{
		Name: "auth", Volume: "auth-data", File: "auth.db", Dest: "sqlite/auth.db",
		Secret: true, SizeBytes: size, SHA256: sum,
	}}
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	cfg.SQLite = []config.SQLiteTarget{{Name: "auth", Volume: "auth-data", File: "auth.db", Dest: "sqlite/auth.db"}}
	cfg.Compose.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg.Compose.Dir, ".env"), []byte("POSTGRES_PASSWORD=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Compose.EnvFile = filepath.Join(cfg.Compose.Dir, ".env")
	cfg.Compose.PasswordEnv = "POSTGRES_PASSWORD"
	cfg.Compose.File = filepath.Join(cfg.Compose.Dir, "compose.yaml")
	cfg.Compose.DBService = "db"
	cfg.Compose.PostgresUser = "u"
	cfg.Storage.SnapshotsDir = filepath.Join(t.TempDir(), "snaps")
	return dir, cfg
}

func TestPlanRestoreIncludesSQLite(t *testing.T) {
	dir, cfg := snapshotWithSQLite(t)
	plan, err := PlanRestore(cfg, dir, Options{TargetDB: "scratch", SQLiteDest: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range plan.Steps {
		if s.Action == "restore sqlite" {
			found = true
		}
	}
	if !found {
		t.Fatalf("plan = %+v", plan.Steps)
	}
}

func TestExecuteRefusesSQLiteWithoutScratchDest(t *testing.T) {
	dir, cfg := snapshotWithSQLite(t)
	err := Execute(context.Background(), cfg, nil, dir, Options{TargetDB: "scratch"}, os.Stdout)
	if err == nil {
		t.Fatal("expected a refusal without --sqlite-dest")
	}
}

func TestExecuteRefusesLiveVolumeDest(t *testing.T) {
	dir, cfg := snapshotWithSQLite(t)
	live := t.TempDir()
	fr := &volumeRunner{mount: live}
	client := docker.New(fr, cfg)
	err := Execute(context.Background(), cfg, client, dir, Options{TargetDB: "scratch", SQLiteDest: live}, os.Stdout)
	if err == nil {
		t.Fatal("expected restore into the live volume to be refused")
	}
	if !strings.Contains(err.Error(), "live volume") {
		t.Errorf("error = %v", err)
	}
}

func TestExecuteRefusesLiveBindPath(t *testing.T) {
	dir, cfg := snapshotWithSQLite(t)
	liveDir := filepath.Join(cfg.Compose.Dir, "data")
	if err := os.MkdirAll(liveDir, 0o750); err != nil {
		t.Fatal(err)
	}
	cfg.SQLite[0].Volume = ""
	cfg.SQLite[0].Path = "data"
	err := Execute(context.Background(), cfg, docker.New(&volumeRunner{mount: t.TempDir()}, cfg), dir, Options{TargetDB: "scratch", SQLiteDest: liveDir}, os.Stdout)
	if err == nil {
		t.Fatal("expected restore into the live bind path to be refused")
	}
}

func TestExecuteRestoresSQLiteToScratch(t *testing.T) {
	dir, cfg := snapshotWithSQLite(t)
	dest := t.TempDir()
	fr := &volumeRunner{mount: t.TempDir()}
	client := docker.New(fr, cfg)
	if err := Execute(context.Background(), cfg, client, dir, Options{TargetDB: "scratch", SQLiteDest: dest}, os.Stdout); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "sqlite-bytes" {
		t.Errorf("restored = %q", got)
	}
	info, err := os.Stat(filepath.Join(dest, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("secret mode = %v", info.Mode().Perm())
	}
}

type volumeRunner struct {
	mount string
}

func (r *volumeRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := r.Output(ctx, cmd)
	return err
}

func (r *volumeRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	joined := strings.Join(cmd.Args, " ")
	if strings.Contains(joined, "ps --services") {
		return []byte("db\n"), nil
	}
	if strings.Contains(joined, "volume inspect") {
		return []byte(`{"Name":"auth-data","Mountpoint":"` + r.mount + `","Labels":{"com.docker.compose.project":"demo"}}`), nil
	}
	return nil, nil
}
