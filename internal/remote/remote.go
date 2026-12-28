// Package remote reads a database from a host reached over SSH.
package remote

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/runner"
)

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Client reads from one remote host over SSH.
type Client struct {
	Runner runner.Runner
	Cfg    *config.Config
}

// New returns a client for the configured remote host.
func New(r runner.Runner, cfg *config.Config) *Client {
	return &Client{Runner: r, Cfg: cfg}
}

func (c *Client) sshArgs(command string) []string {
	r := c.Cfg.Remote
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=10",
		"-o", "IdentitiesOnly=yes",
	}
	if r.Identity != "" {
		args = append(args, "-i", r.Identity)
	}
	if r.SSHPort != 0 {
		args = append(args, "-p", fmt.Sprint(r.SSHPort))
	}
	return append(args, r.Host, command)
}

func (c *Client) sshArgsNoTTY(command string) []string {
	args := c.sshArgs(command)
	out := append([]string{"-T"}, args[:len(args)-1]...)
	return append(out, command)
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (c *Client) envPassword(ctx context.Context) (string, error) {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"set -a; . %s; set +a; printf '%%s' \"${%s}\"",
		quote(r.Dir+"/"+r.EnvFile), r.PasswordEnv,
	)
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "ssh",
		Args: c.sshArgs(command),
	})
	if err != nil {
		return "", fmt.Errorf("remote password: %w", err)
	}
	password := strings.TrimSpace(string(out))
	if password == "" {
		return "", fmt.Errorf("remote password: %s is empty or unset in %s", r.PasswordEnv, r.EnvFile)
	}
	return password, nil
}

// Password reads the database password from the remote environment file.
func (c *Client) Password() (string, error) {
	return c.envPassword(context.Background())
}

// CheckProject refuses to run unless the remote database service is running.
func (c *Client) CheckProject(ctx context.Context) error {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"cd %s && docker compose -f compose.yaml ps --services --status running",
		quote(r.Dir),
	)
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "ssh",
		Args: c.sshArgs(command),
	})
	if err != nil {
		return fmt.Errorf("remote project %q: %w", r.Host, err)
	}
	for _, service := range strings.Fields(string(out)) {
		if service == r.DBService {
			return nil
		}
	}
	return fmt.Errorf("remote project %q: service %q is not running (found %q)",
		r.Host, r.DBService, strings.TrimSpace(string(out)))
}

// PgDump streams a custom-format dump of database into w.
func (c *Client) PgDump(ctx context.Context, database string, password string, w io.Writer) error {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"cd %s && docker compose -f compose.yaml exec -T -e PGPASSWORD %s pg_dump -U %s -d %s -Fc",
		quote(r.Dir), quote(r.DBService), quote(r.PostgresUser), quote(database),
	)
	cmd := runner.Command{
		Name:   "ssh",
		Args:   c.sshArgsNoTTY(command),
		Stdout: w,
		Env:    runner.Environ("PGPASSWORD=" + password),
	}
	if err := c.Runner.Run(ctx, cmd); err != nil {
		return fmt.Errorf("remote pg_dump %s: %w", database, err)
	}
	return nil
}

// PgDumpVersion reports the client version used for a dump.
func (c *Client) PgDumpVersion(ctx context.Context) (string, error) {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"cd %s && docker compose -f compose.yaml exec -T %s pg_dump --version",
		quote(r.Dir), quote(r.DBService),
	)
	out, err := c.Runner.Output(ctx, runner.Command{Name: "ssh", Args: c.sshArgs(command)})
	if err != nil {
		return "", fmt.Errorf("remote pg_dump version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ServerVersion reports the remote Postgres version.
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"cd %s && docker compose -f compose.yaml exec -T %s postgres --version",
		quote(r.Dir), quote(r.DBService),
	)
	out, err := c.Runner.Output(ctx, runner.Command{Name: "ssh", Args: c.sshArgs(command)})
	if err != nil {
		return "", fmt.Errorf("remote server version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Extensions lists the extensions installed in database.
func (c *Client) Extensions(ctx context.Context, database string) (string, error) {
	return c.psql(ctx, database, "SELECT extname FROM pg_extension ORDER BY extname")
}

// TableCount returns the row count of one table.
func (c *Client) TableCount(ctx context.Context, database, table string) (int64, error) {
	if !identRE.MatchString(table) {
		return 0, fmt.Errorf("table count: %q is not a simple identifier", table)
	}
	out, err := c.psql(ctx, database, "SELECT count(*) FROM "+table)
	if err != nil {
		return 0, err
	}
	var n int64
	if _, err := fmt.Sscan(strings.TrimSpace(out), &n); err != nil {
		return 0, fmt.Errorf("table count %s: %w", table, err)
	}
	return n, nil
}

func (c *Client) psql(ctx context.Context, database, query string) (string, error) {
	r := c.Cfg.Remote
	command := fmt.Sprintf(
		"cd %s && docker compose -f compose.yaml exec -T %s psql -U %s -d %s -tAc %s",
		quote(r.Dir), quote(r.DBService), quote(r.PostgresUser), quote(database), quote(query),
	)
	out, err := c.Runner.Output(ctx, runner.Command{Name: "ssh", Args: c.sshArgs(command)})
	if err != nil {
		return "", fmt.Errorf("remote psql %s: %w", database, err)
	}
	return string(out), nil
}
