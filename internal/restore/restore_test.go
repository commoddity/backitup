package restore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/runner"
)

func snapshotWithTargets(t *testing.T) (dir string, cfg *config.Config) {
	t.Helper()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "postgres"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("dump")
	dumpPath := filepath.Join(dir, "postgres", "app.dump")
	if err := os.WriteFile(dumpPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := manifest.Checksum(dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	m := manifest.Manifest{
		FormatVersion: manifest.FormatVersion,
		CreatedAt:     time.Now().UTC(),
		Project:       "demo",
		Targets:       []manifest.Entry{{Name: "app", Database: "appdb", File: "postgres/app.dump", SHA256: sum, SizeBytes: size}},
	}
	if err := manifest.Write(dir, m); err != nil {
		t.Fatal(err)
	}
	cfg = &config.Config{
		Project: "demo",
		Compose: config.Compose{Dir: t.TempDir()},
		Targets: []config.Target{{Name: "app", Database: "appdb"}},
		Storage: config.Storage{SnapshotsDir: filepath.Join(t.TempDir(), "snaps")},
	}
	return dir, cfg
}

func TestPlanRestoreLiveTarget(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	plan, err := PlanRestore(cfg, dir, Options{})
	if err != nil {
		t.Fatalf("PlanRestore: %v", err)
	}
	if len(plan.Steps) != 1 {
		t.Fatalf("steps = %d", len(plan.Steps))
	}
	if plan.Steps[0].Target != "app" {
		t.Errorf("target = %q", plan.Steps[0].Target)
	}
}

func TestPlanRestoreScratchTarget(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	plan, err := PlanRestore(cfg, dir, Options{TargetDB: "scratch"})
	if err != nil {
		t.Fatalf("PlanRestore: %v", err)
	}
	if got := plan.Steps[0].Detail; !contains(got, "scratch") {
		t.Errorf("detail does not name the scratch database: %q", got)
	}
}

func TestPlanRestoreTargetFilter(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	if _, err := PlanRestore(cfg, dir, Options{Targets: []string{"other"}}); err == nil {
		t.Fatal("expected an error when nothing matches the filter")
	}
}

func TestPlanRestoreDetectsChangedDump(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	if err := os.WriteFile(filepath.Join(dir, "postgres", "app.dump"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanRestore(cfg, dir, Options{}); err == nil {
		t.Fatal("expected an error for a changed dump")
	}
}

func TestExecuteRefusesLiveWithoutTargetDB(t *testing.T) {
	dir, cfg := snapshotWithTargets(t)
	err := Execute(context.Background(), cfg, nil, dir, Options{}, os.Stdout)
	if err == nil {
		t.Fatal("expected a refusal without --target-db")
	}
}

func TestRestoreIntoRefusesLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Project: "demo",
		Compose: config.Compose{Dir: dir, File: "compose.yaml", EnvFile: filepath.Join(dir, ".env"), DBService: "db", PostgresUser: "u", PasswordEnv: "POSTGRES_PASSWORD"},
		Targets: []config.Target{{Name: "app", Database: "appdb"}},
	}
	client := docker.New(&noopRunner{}, cfg)
	if err := client.RestoreInto(context.Background(), "appdb", strings.NewReader("")); err == nil {
		t.Fatal("expected the live database name to be refused")
	}
	if err := client.RestoreInto(context.Background(), "AppDb", strings.NewReader("")); err == nil {
		t.Fatal("expected a case-insensitive live database refusal")
	}
	if err := client.RestoreInto(context.Background(), "postgres", strings.NewReader("")); err == nil {
		t.Fatal("expected the postgres database to be refused")
	}
	if err := client.RestoreInto(context.Background(), "scratch_db", strings.NewReader("")); err != nil {
		t.Fatalf("scratch database refused: %v", err)
	}
}

type noopRunner struct{}

func (noopRunner) Run(ctx context.Context, cmd runner.Command) error { return nil }
func (noopRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	return nil, nil
}

func TestSelected(t *testing.T) {
	tests := []struct {
		names  []string
		target string
		want   bool
	}{
		{nil, "app", true},
		{[]string{"app"}, "app", true},
		{[]string{"other"}, "app", false},
	}
	for _, tt := range tests {
		if got := selected(tt.names, tt.target); got != tt.want {
			t.Errorf("selected(%v, %q) = %v", tt.names, tt.target, got)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
