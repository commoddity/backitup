package runner

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestRedactArgsHidesPasswords(t *testing.T) {
	got := RedactArgs([]string{"exec", "-e", "PGPASSWORD=s3cret", "db"})
	if strings.Contains(got, "s3cret") {
		t.Fatalf("password leaked in %q", got)
	}
	if !strings.Contains(got, "PGPASSWORD=***") {
		t.Fatalf("redacted args = %q", got)
	}
}

func TestEnvironKeepsParentEnvironment(t *testing.T) {
	t.Setenv("BACKITUP_TEST_ENV", "1")
	env := Environ("PGPASSWORD=pw")
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "BACKITUP_TEST_ENV=1") {
		t.Fatal("parent environment was dropped")
	}
	if !strings.Contains(joined, "PGPASSWORD=pw") {
		t.Fatal("password was not added to the environment")
	}
}

func TestOutputRedactsFailingCommand(t *testing.T) {
	_, err := Exec{}.Output(context.Background(), Command{
		Name: "false",
		Args: []string{"PGPASSWORD=s3cret"},
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("password leaked in error: %v", err)
	}
}

func TestOutputCapturesStdout(t *testing.T) {
	out, err := Exec{}.Output(context.Background(), Command{
		Name: "printf",
		Args: []string{"hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "hello" {
		t.Errorf("stdout = %q", out)
	}
}

func TestRunUsesProvidedEnv(t *testing.T) {
	out, err := Exec{}.Output(context.Background(), Command{
		Name: "sh",
		Args: []string{"-c", "printf %s \"$BACKITUP_RUNNER_ENV\""},
		Env:  append(os.Environ(), "BACKITUP_RUNNER_ENV=ok"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "ok" {
		t.Errorf("env value = %q", out)
	}
}
