package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/runner"
)

type fakeRunner struct {
	readyScript []bool
	calls       []string
	failWith    error
}

func (f *fakeRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := f.Output(ctx, cmd)
	return err
}

func (f *fakeRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	if f.failWith != nil {
		return nil, f.failWith
	}
	f.calls = append(f.calls, cmd.Name+" "+strings.Join(cmd.Args, " "))
	if len(cmd.Args) > 0 && cmd.Args[0] == "exec" {
		for _, a := range cmd.Args {
			if a == "pg_isready" {
				if len(f.readyScript) == 0 {
					return nil, errors.New("script exhausted")
				}
				ok := f.readyScript[0]
				f.readyScript = f.readyScript[1:]
				if ok {
					return []byte("accepting connections"), nil
				}
				return nil, errors.New("no response")
			}
		}
	}
	return nil, nil
}

func testConfig(consecutive, attempts int) *config.Config {
	return &config.Config{
		Project: "demo",
		Compose: config.Compose{Dir: ".", File: "compose.yaml", EnvFile: ".env", DBService: "db", PostgresUser: "u"},
		Verify:  config.Verify{Image: "img", Database: "verify", User: "verify", Password: "verify", ReadinessAttempts: attempts, ReadinessConsecutive: consecutive},
	}
}

func TestWaitReadyRequiresConsecutiveSuccesses(t *testing.T) {
	tests := []struct {
		name        string
		script      []bool
		consecutive int
		attempts    int
		wantErr     bool
		wantCalls   int
	}{
		{
			name:        "a single success does not prove a restarted postmaster is up",
			script:      []bool{true, false, true, true, true},
			consecutive: 3,
			attempts:    10,
			wantErr:     false,
			wantCalls:   5,
		},
		{
			name:        "three clean successes stop early",
			script:      []bool{true, true, true},
			consecutive: 3,
			attempts:    10,
			wantErr:     false,
			wantCalls:   3,
		},
		{
			name:        "never ready exhausts the attempts",
			script:      []bool{false, false},
			consecutive: 3,
			attempts:    2,
			wantErr:     true,
			wantCalls:   2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fr := &fakeRunner{readyScript: tt.script}
			c := New(fr, testConfig(tt.consecutive, tt.attempts))
			c.Sleep = func(time.Duration) {}
			v := &VerifyContainer{client: c, name: "backitup-verify-test"}
			err := v.WaitReady(context.Background())
			if tt.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(fr.calls) != tt.wantCalls {
				t.Errorf("pg_isready calls = %d want %d (%v)", len(fr.calls), tt.wantCalls, fr.calls)
			}
		})
	}
}

func TestCheckProjectRequiresDBService(t *testing.T) {
	tests := []struct {
		name    string
		output  string
		wantErr bool
	}{
		{name: "db running", output: "db\napi\n", wantErr: false},
		{name: "db missing", output: "api\nweb\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New(&scriptRunner{output: tt.output}, testConfig(3, 3))
			err := c.CheckProject(context.Background())
			if tt.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

type scriptRunner struct{ output string }

func (s *scriptRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := s.Output(ctx, cmd)
	return err
}

func (s *scriptRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	return []byte(s.output), nil
}

func TestInspectVolumeRejectsForeignProject(t *testing.T) {
	c := New(&scriptRunner{output: `{"Name":"auth-data","Mountpoint":"/var/lib/docker/volumes/auth-data/_data","Labels":{"com.docker.compose.project":"other"}}`}, testConfig(3, 3))
	if _, err := c.InspectVolume(context.Background(), "auth-data"); err == nil {
		t.Fatal("expected a foreign project volume to be refused")
	}
}

func TestVolumeFileReadableRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.db")
	if err := os.WriteFile(real, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "auth.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := VolumeFileReadable(dir, "auth.db"); err == nil {
		t.Fatal("expected a volume symlink to be refused")
	}
}

func TestVerifyContainerNameIsUsedInCommands(t *testing.T) {
	fr := &fakeRunner{readyScript: []bool{true, true, true}}
	c := New(fr, testConfig(3, 10))
	c.Sleep = func(time.Duration) {}
	v := &VerifyContainer{client: c, name: "backitup-verify-42"}
	if err := v.WaitReady(context.Background()); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	for _, call := range fr.calls {
		if !strings.Contains(call, "backitup-verify-42") {
			t.Errorf("call does not name the container: %s", call)
		}
	}
}
