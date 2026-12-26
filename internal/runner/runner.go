// Package runner runs external commands and streams their output.
package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Command is one external invocation.
type Command struct {
	Name   string
	Args   []string
	Dir    string
	Env    []string
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

// Runner executes commands. Tests substitute a fake.
type Runner interface {
	Run(ctx context.Context, cmd Command) error
	Output(ctx context.Context, cmd Command) ([]byte, error)
}

// Exec is the production Runner.
type Exec struct{}

// Environ returns the current process environment plus extra KEY=value pairs.
func Environ(extra ...string) []string {
	return append(os.Environ(), extra...)
}

// RedactArgs joins args for error messages and hides password values.
func RedactArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = redactArg(a)
	}
	return strings.Join(out, " ")
}

func redactArg(a string) string {
	for _, key := range []string{"PGPASSWORD=", "POSTGRES_PASSWORD=", "PASSWORD="} {
		if strings.HasPrefix(a, key) {
			return key + "***"
		}
		if i := strings.Index(a, key); i >= 0 {
			return a[:i+len(key)] + "***"
		}
	}
	return a
}

// Run executes the command and returns an error that includes its stderr.
func (e Exec) Run(ctx context.Context, c Command) error {
	_, err := e.Output(ctx, c)
	return err
}

// Output executes the command and returns its standard output. Standard error
// is folded into the returned error so a caller never loses the cause.
func (e Exec) Output(ctx context.Context, c Command) ([]byte, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	if c.Env != nil {
		cmd.Env = c.Env
	}
	cmd.Stdin = c.Stdin
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, orDiscard(c.Stdout))
	cmd.Stderr = io.MultiWriter(&stderr, orDiscard(c.Stderr))
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		redacted := RedactArgs(c.Args)
		if msg == "" {
			return stdout.Bytes(), fmt.Errorf("%s %s: %w", c.Name, redacted, err)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", c.Name, redacted, err, msg)
	}
	return stdout.Bytes(), nil
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
