package remote

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/runner"
)

type fakeRunner struct {
	output  string
	err     error
	last    runner.Command
	outputs []runner.Command
}

func (f *fakeRunner) Run(ctx context.Context, cmd runner.Command) error {
	_, err := f.Output(ctx, cmd)
	return err
}

func (f *fakeRunner) Output(ctx context.Context, cmd runner.Command) ([]byte, error) {
	f.last = cmd
	f.outputs = append(f.outputs, cmd)
	if f.err != nil {
		return nil, f.err
	}
	if cmd.Stdout != nil {
		if _, err := cmd.Stdout.Write([]byte(f.output)); err != nil {
			return nil, err
		}
	}
	return []byte(f.output), nil
}

func testConfig() *config.Config {
	return &config.Config{
		Project: "demo",
		Remote: config.Remote{
			Host:         "prod-host",
			Dir:          "/srv/app",
			Identity:     "/home/me/.ssh/key",
			EnvFile:      ".env",
			DBService:    "db",
			PostgresUser: "app",
			PasswordEnv:  "POSTGRES_PASSWORD",
			SSHPort:      2222,
		},
	}
}

func TestSSHArgsCarryConnectionOptions(t *testing.T) {
	fr := &fakeRunner{output: "ok\n"}
	client := New(fr, testConfig())
	if _, err := client.ServerVersion(context.Background()); err != nil {
		t.Fatalf("ServerVersion: %v", err)
	}
	args := strings.Join(fr.last.Args, " ")
	if fr.last.Name != "ssh" {
		t.Errorf("command = %q", fr.last.Name)
	}
	for _, want := range []string{
		"-o BatchMode=yes",
		"-i /home/me/.ssh/key",
		"-p 2222",
		"prod-host",
		"cd '/srv/app'",
		"docker compose -f compose.yaml exec -T 'db' postgres --version",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q: %s", want, args)
		}
	}
}

func TestPasswordReadsRemoteEnvFile(t *testing.T) {
	fr := &fakeRunner{output: "s3cret\n"}
	client := New(fr, testConfig())
	pw, err := client.Password()
	if err != nil {
		t.Fatalf("Password: %v", err)
	}
	if pw != "s3cret" {
		t.Errorf("password = %q", pw)
	}
	command := strings.Join(fr.last.Args, " ")
	if !strings.Contains(command, ". '/srv/app/.env'") {
		t.Errorf("env file not sourced: %s", command)
	}
	if !strings.Contains(command, "POSTGRES_PASSWORD") {
		t.Errorf("password env not read: %s", command)
	}
}

func TestPasswordRefusesEmptyValue(t *testing.T) {
	fr := &fakeRunner{output: "\n"}
	client := New(fr, testConfig())
	if _, err := client.Password(); err == nil {
		t.Fatal("expected an error for an empty remote password")
	}
}

func TestCheckProjectRequiresRunningService(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{name: "service running", output: "db\napi\n", want: true},
		{name: "service absent", output: "api\nweb\n", want: false},
		{name: "empty output", output: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fr := &fakeRunner{output: tt.output}
			err := New(fr, testConfig()).CheckProject(context.Background())
			if tt.want && err != nil {
				t.Fatalf("CheckProject: %v", err)
			}
			if !tt.want && err == nil {
				t.Fatal("expected a refusal when the db service is not running")
			}
		})
	}
}

func TestPgDumpStreamsIntoWriter(t *testing.T) {
	fr := &fakeRunner{output: "dump-bytes"}
	var out bytes.Buffer
	if err := New(fr, testConfig()).PgDump(context.Background(), "appdb", "pw", &out); err != nil {
		t.Fatalf("PgDump: %v", err)
	}
	if out.String() != "dump-bytes" {
		t.Errorf("dump body = %q", out.String())
	}
	args := strings.Join(fr.last.Args, " ")
	if !strings.Contains(args, "-Fc") || !strings.Contains(args, "'appdb'") {
		t.Errorf("dump command = %s", args)
	}
	if !strings.Contains(args, "-T") {
		t.Errorf("dump should not allocate a tty: %s", args)
	}
	if strings.Contains(args, "pw") {
		t.Errorf("password must not appear in the command: %s", args)
	}
}

func TestTableCountRefusesUnsafeIdentifier(t *testing.T) {
	fr := &fakeRunner{output: "3\n"}
	client := New(fr, testConfig())
	if _, err := client.TableCount(context.Background(), "appdb", "users; DROP TABLE users"); err == nil {
		t.Fatal("expected an unsafe identifier to be refused")
	}
	if len(fr.outputs) != 0 {
		t.Error("unsafe identifier should not reach ssh")
	}
	n, err := client.TableCount(context.Background(), "appdb", "users")
	if err != nil {
		t.Fatalf("TableCount: %v", err)
	}
	if n != 3 {
		t.Errorf("count = %d", n)
	}
}

func TestCommandFailureIsWrapped(t *testing.T) {
	fr := &fakeRunner{err: errors.New("exit 255")}
	client := New(fr, testConfig())
	if _, err := client.ServerVersion(context.Background()); err == nil {
		t.Fatal("expected the ssh failure to surface")
	}
}
