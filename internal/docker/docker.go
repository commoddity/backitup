// Package docker drives the Docker CLI for dumps and throwaway containers.
package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/runner"
)

// Client runs Docker commands against one Compose project.
type Client struct {
	Runner  runner.Runner
	Cfg     *config.Config
	Sleep   func(time.Duration)
	Attempt int
}

// New returns a client for the configured project.
func New(r runner.Runner, cfg *config.Config) *Client {
	return &Client{Runner: r, Cfg: cfg, Sleep: time.Sleep}
}

func (c *Client) composeArgs(extra ...string) []string {
	args := []string{
		"compose",
		"--project-name", c.Cfg.Project,
		"--env-file", c.Cfg.Compose.EnvFile,
		"-f", c.Cfg.Compose.File,
	}
	return append(args, extra...)
}

func pgEnv(password string) []string {
	return runner.Environ("PGPASSWORD=" + password)
}

func (c *Client) livePassword() (string, error) {
	return c.Cfg.PostgresPassword()
}

// CheckProject refuses to run unless the configured Compose project exists and
// its database service is running.
func (c *Client) CheckProject(ctx context.Context) error {
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("ps", "--services", "--status", "running"),
		Dir:  c.Cfg.Compose.Dir,
	})
	if err != nil {
		return fmt.Errorf("compose project %q: %w", c.Cfg.Project, err)
	}
	running := strings.Fields(string(out))
	for _, s := range running {
		if s == c.Cfg.Compose.DBService {
			return nil
		}
	}
	return fmt.Errorf("compose project %q: service %q is not running (found %v)", c.Cfg.Project, c.Cfg.Compose.DBService, running)
}

// PgDump streams a custom-format dump of database into w. The password is
// passed through the process environment, never the host argument list.
func (c *Client) PgDump(ctx context.Context, database string, password string, w io.Writer) error {
	args := []string{"pg_dump", "-U", c.Cfg.Compose.PostgresUser, "-d", database, "-Fc"}
	var cmd runner.Command
	if c.Cfg.Compose.PgDumpPath != "" {
		cmd = runner.Command{
			Name:   c.Cfg.Compose.PgDumpPath,
			Args:   []string{"-h", "127.0.0.1", "-U", c.Cfg.Compose.PostgresUser, "-d", database, "-Fc"},
			Stdout: w,
			Env:    pgEnv(password),
		}
	} else {
		cmd = runner.Command{
			Name:   "docker",
			Args:   c.composeArgs(append([]string{"exec", "-T", "-e", "PGPASSWORD", c.Cfg.Compose.DBService}, args...)...),
			Dir:    c.Cfg.Compose.Dir,
			Stdout: w,
			Env:    pgEnv(password),
		}
	}
	if err := c.Runner.Run(ctx, cmd); err != nil {
		return fmt.Errorf("pg_dump %s: %w", database, err)
	}
	return nil
}

// PgDumpVersion reports the client version used for a dump.
func (c *Client) PgDumpVersion(ctx context.Context) (string, error) {
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("exec", "-T", c.Cfg.Compose.DBService, "pg_dump", "--version"),
		Dir:  c.Cfg.Compose.Dir,
	})
	if err != nil {
		return "", fmt.Errorf("pg_dump version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ServerVersion reports the live server's version string.
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	return c.psql(ctx, "postgres", "SHOW server_version;")
}

// Extensions lists installed extensions for a live database.
func (c *Client) Extensions(ctx context.Context, database string) (string, error) {
	return c.psql(ctx, database, "SELECT string_agg(extname || ' ' || extversion, ', ' ORDER BY extname) FROM pg_extension;")
}

// TableCount returns the live row count of a table.
func (c *Client) TableCount(ctx context.Context, database, table string) (int64, error) {
	got, err := c.psql(ctx, database, "SELECT count(*) FROM "+config.QuoteIdent(table)+";")
	if err != nil {
		return 0, fmt.Errorf("count %s.%s: %w", database, table, err)
	}
	var n int64
	if _, err := fmt.Sscan(got, &n); err != nil {
		return 0, fmt.Errorf("count %s.%s: unexpected %q", database, table, got)
	}
	return n, nil
}

// Volume is a Docker named volume the tool may read.
type Volume struct {
	Name       string
	Mountpoint string
	Project    string
}

// InspectVolume loads a named volume and refuses one that belongs to another
// Compose project when the volume carries a project label.
func (c *Client) InspectVolume(ctx context.Context, name string) (Volume, error) {
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "docker",
		Args: []string{"volume", "inspect", name, "--format", "{{json .}}"},
	})
	if err != nil {
		return Volume{}, fmt.Errorf("volume %s: %w", name, err)
	}
	var raw struct {
		Name       string            `json:"Name"`
		Mountpoint string            `json:"Mountpoint"`
		Labels     map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return Volume{}, fmt.Errorf("volume %s: parse inspect: %w", name, err)
	}
	if raw.Name == "" {
		raw.Name = name
	}
	project := ""
	if raw.Labels != nil {
		project = raw.Labels["com.docker.compose.project"]
	}
	if project != "" && project != c.Cfg.Project {
		return Volume{}, fmt.Errorf("volume %s belongs to project %q, not %q", name, project, c.Cfg.Project)
	}
	return Volume{Name: raw.Name, Mountpoint: raw.Mountpoint, Project: project}, nil
}

// VolumeFileReadable reports whether the backup process can read file inside
// the volume mountpoint without a helper container.
func VolumeFileReadable(mountpoint, file string) (string, error) {
	if mountpoint == "" {
		return "", fmt.Errorf("volume mountpoint is empty")
	}
	src := filepath.Join(mountpoint, file)
	rel, err := filepath.Rel(filepath.Clean(mountpoint), filepath.Clean(src))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("volume file %q escapes the mountpoint", file)
	}
	info, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing symlink %s", src)
	}
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	f.Close()
	return src, nil
}

// VacuumVolumeSQLite runs VACUUM INTO inside a helper container that mounts
// the named volume read-only. The helper publishes no port and has no network.
func (c *Client) VacuumVolumeSQLite(ctx context.Context, volume, file, destDir, destName string) error {
	if c.Cfg.SQLiteHelperImage == "" || !strings.Contains(c.Cfg.SQLiteHelperImage, "@sha256:") {
		return fmt.Errorf("sqlite_helper_image: required to copy volume %s when the mountpoint is not readable", volume)
	}
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return err
	}
	uid := os.Getuid()
	gid := os.Getgid()
	src := "/src/" + filepath.ToSlash(file)
	dst := "/dst/" + destName
	query := "VACUUM INTO '" + strings.ReplaceAll(dst, "'", "''") + "'"
	args := []string{
		"run", "--rm",
		"--network", "none",
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"--label", "backitup=sqlite",
		"--label", "backitup.project=" + c.Cfg.Project,
		"-v", volume + ":/src:ro",
		"-v", destDir + ":/dst",
		c.Cfg.SQLiteHelperImage,
		"sqlite3", src, query,
	}
	if err := c.Runner.Run(ctx, runner.Command{Name: "docker", Args: args}); err != nil {
		return fmt.Errorf("vacuum volume %s: %w", volume, err)
	}
	return nil
}

func (c *Client) psql(ctx context.Context, database, query string) (string, error) {
	password, err := c.livePassword()
	if err != nil {
		return "", err
	}
	out, err := c.Runner.Output(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("exec", "-T", "-e", "PGPASSWORD", c.Cfg.Compose.DBService, "psql", "-U", c.Cfg.Compose.PostgresUser, "-d", database, "-Atc", query),
		Dir:  c.Cfg.Compose.Dir,
		Env:  pgEnv(password),
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// VerifyContainer is a disposable Postgres container for restore proofs.
type VerifyContainer struct {
	client *Client
	name   string
}

// Name returns the container name, for logs and cleanup.
func (v *VerifyContainer) Name() string { return v.name }

// Start creates a fresh container from the configured verify image. The
// container publishes no port, mounts no volume, and has no network, so it
// cannot reach live data.
func (c *Client) StartVerify(ctx context.Context, name string) (*VerifyContainer, error) {
	if name == "" {
		return nil, fmt.Errorf("verify container: name required")
	}
	if c.Cfg.Verify.Image == "" || !strings.Contains(c.Cfg.Verify.Image, "@sha256:") {
		return nil, fmt.Errorf("verify.image: must be pinned by sha256 digest")
	}
	args := []string{
		"run", "-d", "--rm",
		"--network", "none",
		"--name", name,
		"--label", "backitup=verify",
		"--label", "backitup.project=" + c.Cfg.Project,
		"-e", "POSTGRES_USER",
		"-e", "POSTGRES_PASSWORD",
		"-e", "POSTGRES_DB",
	}
	env := runner.Environ(
		"POSTGRES_USER="+c.Cfg.Verify.User,
		"POSTGRES_PASSWORD="+c.Cfg.Verify.Password,
		"POSTGRES_DB="+c.Cfg.Verify.Database,
	)
	if c.Cfg.Verify.ShmSize != "" {
		args = append(args, "--shm-size", c.Cfg.Verify.ShmSize)
	}
	if c.Cfg.Verify.MaintenanceWorkMem != "" {
		args = append(args, "-e", "PGOPTIONS")
		env = append(env, "PGOPTIONS=-c maintenance_work_mem="+c.Cfg.Verify.MaintenanceWorkMem)
	}
	args = append(args, c.Cfg.Verify.Image)
	if err := c.Runner.Run(ctx, runner.Command{Name: "docker", Args: args, Env: env}); err != nil {
		return nil, fmt.Errorf("start verify container: %w", err)
	}
	return &VerifyContainer{client: c, name: name}, nil
}

func (v *VerifyContainer) verifyEnv() []string {
	return pgEnv(v.client.Cfg.Verify.Password)
}

// WaitReady blocks until the container answers pg_isready for the configured
// number of consecutive checks. A fresh container's initdb window can answer
// once and then restart, so one success does not prove readiness.
func (v *VerifyContainer) WaitReady(ctx context.Context) error {
	c := v.client
	consecutive := 0
	var lastErr error
	for attempt := 0; attempt < c.Cfg.Verify.ReadinessAttempts; attempt++ {
		_, err := c.Runner.Output(ctx, runner.Command{
			Name: "docker",
			Args: []string{"exec", "-e", "PGPASSWORD", v.name,
				"pg_isready", "-U", c.Cfg.Verify.User, "-d", c.Cfg.Verify.Database},
			Env: v.verifyEnv(),
		})
		if err != nil {
			consecutive = 0
			lastErr = err
		} else {
			consecutive++
			if consecutive >= c.Cfg.Verify.ReadinessConsecutive {
				return nil
			}
		}
		c.Sleep(time.Second)
	}
	return fmt.Errorf("verify container %s: not ready after %d attempts (%d consecutive required): %v",
		v.name, c.Cfg.Verify.ReadinessAttempts, c.Cfg.Verify.ReadinessConsecutive, lastErr)
}

// Restore loads a custom-format dump into a database on the container. The
// database is created from template0 so image-seeded schemas in template1 do
// not collide with the dump's own CREATE SCHEMA statements.
func (v *VerifyContainer) Restore(ctx context.Context, database string, r io.Reader) error {
	c := v.client
	if err := c.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: []string{"exec", "-e", "PGPASSWORD", v.name,
			"createdb", "-U", c.Cfg.Verify.User, "-T", "template0", database},
		Env: v.verifyEnv(),
	}); err != nil {
		return fmt.Errorf("create verify database %s: %w", database, err)
	}
	if err := c.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: []string{"exec", "-i", "-e", "PGPASSWORD", v.name,
			"pg_restore", "-U", c.Cfg.Verify.User, "-d", database, "--no-owner", "--exit-on-error"},
		Stdin: r,
		Env:   v.verifyEnv(),
	}); err != nil {
		return fmt.Errorf("restore into %s: %w", database, err)
	}
	return nil
}

// Query runs one query and returns its unaligned output.
func (v *VerifyContainer) Query(ctx context.Context, database, query string) (string, error) {
	return v.query(ctx, []string{"exec", "-e", "PGPASSWORD", v.name,
		"psql", "-U", v.client.Cfg.Verify.User, "-d", database, "-Atc", query}, v.verifyEnv())
}

// QueryReadOnly runs one query in a read-only transaction so a smoke check
// cannot change the restored copy.
func (v *VerifyContainer) QueryReadOnly(ctx context.Context, database, query string) (string, error) {
	env := append(v.verifyEnv(), "PGOPTIONS=-c default_transaction_read_only=on")
	return v.query(ctx, []string{"exec", "-e", "PGPASSWORD", "-e", "PGOPTIONS", v.name,
		"psql", "-U", v.client.Cfg.Verify.User, "-d", database, "-Atc", query}, env)
}

func (v *VerifyContainer) query(ctx context.Context, args, env []string) (string, error) {
	out, err := v.client.Runner.Output(ctx, runner.Command{
		Name: "docker",
		Args: args,
		Env:  env,
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// DropDatabase removes a database from the verify container if it exists.
func (v *VerifyContainer) DropDatabase(ctx context.Context, database string) error {
	if err := v.client.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: []string{"exec", "-e", "PGPASSWORD", v.name,
			"dropdb", "-U", v.client.Cfg.Verify.User, "--if-exists", database},
		Env: v.verifyEnv(),
	}); err != nil {
		return fmt.Errorf("drop verify database %s: %w", database, err)
	}
	return nil
}

// Stop removes the container.
func (v *VerifyContainer) Stop(ctx context.Context) error {
	if err := v.client.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: []string{"rm", "-f", v.name},
	}); err != nil {
		return fmt.Errorf("remove verify container %s: %w", v.name, err)
	}
	return nil
}

// RestoreInto loads a custom-format dump into a database on the live stack.
func (c *Client) RestoreInto(ctx context.Context, database string, r io.Reader) error {
	if c.Cfg.IsLiveDatabase(database) {
		return fmt.Errorf("refusing to restore into live database %q: restore into a scratch database with --target-db", database)
	}
	password, err := c.livePassword()
	if err != nil {
		return err
	}
	if err := c.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("exec", "-T", "-e", "PGPASSWORD", c.Cfg.Compose.DBService,
			"dropdb", "-U", c.Cfg.Compose.PostgresUser, "--if-exists", database),
		Dir: c.Cfg.Compose.Dir,
		Env: pgEnv(password),
	}); err != nil {
		return fmt.Errorf("replace database %s: %w", database, err)
	}
	if err := c.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("exec", "-T", "-e", "PGPASSWORD", c.Cfg.Compose.DBService,
			"createdb", "-U", c.Cfg.Compose.PostgresUser, "-T", "template0", database),
		Dir: c.Cfg.Compose.Dir,
		Env: pgEnv(password),
	}); err != nil {
		return fmt.Errorf("create database %s: %w", database, err)
	}
	if err := c.Runner.Run(ctx, runner.Command{
		Name: "docker",
		Args: c.composeArgs("exec", "-T", "-e", "PGPASSWORD", c.Cfg.Compose.DBService,
			"pg_restore", "-U", c.Cfg.Compose.PostgresUser, "-d", database, "--no-owner", "--exit-on-error"),
		Dir:   c.Cfg.Compose.Dir,
		Stdin: r,
		Env:   pgEnv(password),
	}); err != nil {
		return fmt.Errorf("restore into %s: %w", database, err)
	}
	return nil
}

// RunContainer starts a short-lived container and returns its combined output.
func (c *Client) RunContainer(ctx context.Context, args ...string) (string, error) {
	out, err := c.Runner.Output(ctx, runner.Command{Name: "docker", Args: args})
	if err != nil {
		return string(out), err
	}
	return string(out), nil
}

// Password returns the database password from the local environment file.
func (c *Client) Password() (string, error) {
	return c.Cfg.PostgresPassword()
}
