// Package config loads and validates the backitup YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Defaults applied when a field is omitted.
const (
	DefaultReadinessAttempts    = 90
	DefaultReadinessConsecutive = 3
	DefaultVerifyDatabase       = "verify"
	DefaultDailyKeep            = 7
	DefaultWeeklyKeep           = 4
)

// Config is the root document.
type Config struct {
	Project   string    `yaml:"project"`
	Compose   Compose   `yaml:"compose"`
	Targets   []Target  `yaml:"targets"`
	Bundle    Bundle    `yaml:"bundle"`
	Verify    Verify    `yaml:"verify"`
	Storage   Storage   `yaml:"storage"`
	Retention Retention `yaml:"retention"`
}

// Compose locates the running stack.
type Compose struct {
	Dir          string `yaml:"dir"`
	File         string `yaml:"file"`
	EnvFile      string `yaml:"env_file"`
	DBService    string `yaml:"db_service"`
	PostgresUser string `yaml:"postgres_user"`
	PasswordEnv  string `yaml:"password_env"`
	PgDumpPath   string `yaml:"pg_dump_path"`
}

// Target is one database to dump and verify.
type Target struct {
	Name               string           `yaml:"name"`
	Database           string           `yaml:"database"`
	File               string           `yaml:"file"`
	RequiredExtensions []string         `yaml:"required_extensions"`
	RequiredTables     []string         `yaml:"required_tables"`
	SmokeSQL           []string         `yaml:"smoke_sql"`
	MinRows            map[string]int64 `yaml:"min_rows"`
}

// Bundle is a set of files copied into the snapshot.
type Bundle struct {
	Enabled bool     `yaml:"enabled"`
	Paths   []string `yaml:"paths"`
	Secrets []string `yaml:"secrets"`
}

// Verify configures the throwaway restore container.
type Verify struct {
	Image                string `yaml:"image"`
	Database             string `yaml:"database"`
	User                 string `yaml:"user"`
	Password             string `yaml:"password"`
	ReadinessAttempts    int    `yaml:"readiness_attempts"`
	ReadinessConsecutive int    `yaml:"readiness_consecutive"`
	ShmSize              string `yaml:"shm_size"`
	MaintenanceWorkMem   string `yaml:"maintenance_work_mem"`
}

// Storage locates the tool's output.
type Storage struct {
	SnapshotsDir string `yaml:"snapshots_dir"`
	StatusFile   string `yaml:"status_file"`
	LogFile      string `yaml:"log_file"`
	Archive      bool   `yaml:"archive"`
}

// Retention sets how many snapshots survive a prune.
type Retention struct {
	DailyKeep  int `yaml:"daily_keep"`
	WeeklyKeep int `yaml:"weekly_keep"`
}

// Load reads a YAML config, applies defaults and resolves paths against the
// config file's directory. It returns the config and the absolute config path.
func Load(path string) (*Config, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("config path: %w", err)
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, "", fmt.Errorf("parse config: %w", err)
	}
	cfg.applyDefaults(filepath.Dir(abs))
	if err := cfg.Validate(); err != nil {
		return nil, "", err
	}
	return &cfg, abs, nil
}

func (c *Config) applyDefaults(base string) {
	c.Compose.Dir = resolve(base, c.Compose.Dir)
	c.Compose.File = resolve(c.Compose.Dir, defaultString(c.Compose.File, "compose.yaml"))
	c.Compose.EnvFile = resolve(c.Compose.Dir, defaultString(c.Compose.EnvFile, ".env"))
	c.Compose.DBService = defaultString(c.Compose.DBService, "db")
	c.Compose.PasswordEnv = defaultString(c.Compose.PasswordEnv, "POSTGRES_PASSWORD")

	for i := range c.Targets {
		if c.Targets[i].File == "" {
			c.Targets[i].File = c.Targets[i].Name + ".dump"
		}
	}

	c.Verify.Database = defaultString(c.Verify.Database, DefaultVerifyDatabase)
	c.Verify.User = defaultString(c.Verify.User, "verify")
	c.Verify.Password = defaultString(c.Verify.Password, "verify")
	if c.Verify.ReadinessAttempts == 0 {
		c.Verify.ReadinessAttempts = DefaultReadinessAttempts
	}
	if c.Verify.ReadinessConsecutive == 0 {
		c.Verify.ReadinessConsecutive = DefaultReadinessConsecutive
	}

	c.Storage.SnapshotsDir = resolve(base, defaultString(c.Storage.SnapshotsDir, "backup/data/snapshots"))
	c.Storage.StatusFile = resolve(base, defaultString(c.Storage.StatusFile, "backup/data/status.json"))
	c.Storage.LogFile = resolve(base, defaultString(c.Storage.LogFile, "backup/data/backup.log"))

	if c.Retention.DailyKeep == 0 {
		c.Retention.DailyKeep = DefaultDailyKeep
	}
	if c.Retention.WeeklyKeep == 0 {
		c.Retention.WeeklyKeep = DefaultWeeklyKeep
	}
}

// Validate rejects a config that would touch the wrong stack or restore
// something unprovable.
func (c *Config) Validate() error {
	var problems []string
	if strings.TrimSpace(c.Project) == "" {
		problems = append(problems, "project: required (the Compose project name this tool may touch)")
	}
	if c.Compose.Dir == "" {
		problems = append(problems, "compose.dir: required")
	}
	if len(c.Targets) == 0 {
		problems = append(problems, "targets: at least one database target is required")
	}
	seen := map[string]bool{}
	for i, t := range c.Targets {
		if strings.TrimSpace(t.Name) == "" {
			problems = append(problems, fmt.Sprintf("targets[%d].name: required", i))
		}
		if seen[t.Name] {
			problems = append(problems, fmt.Sprintf("targets[%d].name: duplicate %q", i, t.Name))
		}
		seen[t.Name] = true
		if strings.TrimSpace(t.Database) == "" {
			problems = append(problems, fmt.Sprintf("targets[%d].database: required", i))
		}
	}
	if c.Bundle.Enabled && len(c.Bundle.Paths) == 0 && len(c.Bundle.Secrets) == 0 {
		problems = append(problems, "bundle: enabled but no paths or secrets listed")
	}
	if c.Retention.DailyKeep < 1 {
		problems = append(problems, "retention.daily_keep: must be at least 1")
	}
	if c.Retention.WeeklyKeep < 0 {
		problems = append(problems, "retention.weekly_keep: must not be negative")
	}
	if c.Verify.ReadinessConsecutive < 1 {
		problems = append(problems, "verify.readiness_consecutive: must be at least 1")
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid config:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// Target returns the named target.
func (c *Config) Target(name string) (Target, bool) {
	for _, t := range c.Targets {
		if t.Name == name {
			return t, true
		}
	}
	return Target{}, false
}

// IsLiveDatabase reports whether name is a database a configured target dumps.
func (c *Config) IsLiveDatabase(name string) bool {
	for _, t := range c.Targets {
		if t.Database == name {
			return true
		}
	}
	return false
}

// Env reads the configured env file into a map. A missing file yields an empty
// map rather than an error.
func (c *Config) Env() (map[string]string, error) {
	raw, err := os.ReadFile(c.Compose.EnvFile)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return values, nil
}

// PostgresPassword returns the password for the configured Postgres user,
// preferring the env file over the process environment.
func (c *Config) PostgresPassword() (string, error) {
	values, err := c.Env()
	if err != nil {
		return "", err
	}
	if pw := values[c.Compose.PasswordEnv]; pw != "" {
		return pw, nil
	}
	if pw := os.Getenv(c.Compose.PasswordEnv); pw != "" {
		return pw, nil
	}
	return "", fmt.Errorf("postgres password: %s is unset in %s and the environment", c.Compose.PasswordEnv, c.Compose.EnvFile)
}

func resolve(base, path string) string {
	if path == "" {
		return base
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Clean(filepath.Join(base, path))
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
