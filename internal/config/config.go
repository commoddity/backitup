// Package config loads and validates the backitup YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Defaults applied when a field is omitted.
const (
	DefaultReadinessAttempts    = 90
	DefaultReadinessConsecutive = 3
	DefaultVerifyDatabase       = "verify"
	DefaultDailyKeep            = 7
	DefaultWeeklyKeep           = 4
	DefaultPostgresUser         = "postgres"
)

var (
	identRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fileRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	projectRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	digestRE   = regexp.MustCompile(`@sha256:[A-Fa-f0-9]{64}$`)
	shmRE      = regexp.MustCompile(`^[0-9]+[bBkKmMgG]?$`)
	workMemRE  = regexp.MustCompile(`^[0-9]+[kKmMgG]?[bB]?$`)
	stampRE    = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	mutatingRE = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|MERGE|UPSERT|DROP|ALTER|CREATE|TRUNCATE|GRANT|REVOKE|COPY|CALL|DO|EXECUTE|VACUUM|REINDEX|CLUSTER|COMMENT|LOCK|NOTIFY|LISTEN|UNLISTEN|LOAD|REFRESH|PREPARE|DEALLOCATE|DECLARE|FETCH|MOVE|CLOSE|CHECKPOINT|SET|RESET|DISCARD)\b`)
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
	c.Compose.PostgresUser = defaultString(c.Compose.PostgresUser, DefaultPostgresUser)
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
	} else if !projectRE.MatchString(c.Project) {
		problems = append(problems, "project: must be a simple Compose project name")
	}
	if c.Compose.Dir == "" {
		problems = append(problems, "compose.dir: required")
	}
	if !projectRE.MatchString(c.Compose.DBService) {
		problems = append(problems, "compose.db_service: must be a simple service name")
	}
	if !identRE.MatchString(c.Compose.PostgresUser) {
		problems = append(problems, "compose.postgres_user: must be a simple identifier")
	}
	if len(c.Targets) == 0 {
		problems = append(problems, "targets: at least one database target is required")
	}
	seen := map[string]bool{}
	seenDB := map[string]bool{}
	seenFile := map[string]bool{}
	for i, t := range c.Targets {
		if strings.TrimSpace(t.Name) == "" {
			problems = append(problems, fmt.Sprintf("targets[%d].name: required", i))
		} else if !fileRE.MatchString(t.Name) {
			problems = append(problems, fmt.Sprintf("targets[%d].name: must be a simple name", i))
		}
		if seen[t.Name] {
			problems = append(problems, fmt.Sprintf("targets[%d].name: duplicate %q", i, t.Name))
		}
		seen[t.Name] = true
		if strings.TrimSpace(t.Database) == "" {
			problems = append(problems, fmt.Sprintf("targets[%d].database: required", i))
		} else if !identRE.MatchString(t.Database) {
			problems = append(problems, fmt.Sprintf("targets[%d].database: must be a simple identifier", i))
		}
		dbKey := strings.ToLower(t.Database)
		if seenDB[dbKey] {
			problems = append(problems, fmt.Sprintf("targets[%d].database: duplicate %q", i, t.Database))
		}
		seenDB[dbKey] = true
		if t.File != "" && !fileRE.MatchString(t.File) {
			problems = append(problems, fmt.Sprintf("targets[%d].file: must be a file name without directories", i))
		}
		if seenFile[t.File] {
			problems = append(problems, fmt.Sprintf("targets[%d].file: duplicate %q", i, t.File))
		}
		seenFile[t.File] = true
		for _, ext := range t.RequiredExtensions {
			if !identRE.MatchString(ext) {
				problems = append(problems, fmt.Sprintf("targets[%d].required_extensions: %q is not a simple identifier", i, ext))
			}
		}
		for _, table := range t.RequiredTables {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("targets[%d].required_tables: %q is not a simple identifier", i, table))
			}
		}
		for table := range t.MinRows {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("targets[%d].min_rows: %q is not a simple identifier", i, table))
			}
		}
		for j, q := range t.SmokeSQL {
			if err := ValidSmokeSQL(q); err != nil {
				problems = append(problems, fmt.Sprintf("targets[%d].smoke_sql[%d]: %v", i, j, err))
			}
		}
	}
	if c.Bundle.Enabled && len(c.Bundle.Paths) == 0 && len(c.Bundle.Secrets) == 0 {
		problems = append(problems, "bundle: enabled but no paths or secrets listed")
	}
	for _, p := range append(append([]string{}, c.Bundle.Paths...), c.Bundle.Secrets...) {
		if err := validBundlePath(p); err != nil {
			problems = append(problems, "bundle: "+err.Error())
		}
	}
	if c.Verify.Image != "" && !digestRE.MatchString(c.Verify.Image) {
		problems = append(problems, "verify.image: must be pinned by sha256 digest")
	}
	if !identRE.MatchString(c.Verify.Database) {
		problems = append(problems, "verify.database: must be a simple identifier")
	}
	if !identRE.MatchString(c.Verify.User) {
		problems = append(problems, "verify.user: must be a simple identifier")
	}
	if c.Verify.ShmSize != "" && !shmRE.MatchString(c.Verify.ShmSize) {
		problems = append(problems, "verify.shm_size: must be a size such as 64m")
	}
	if c.Verify.MaintenanceWorkMem != "" && !workMemRE.MatchString(c.Verify.MaintenanceWorkMem) {
		problems = append(problems, "verify.maintenance_work_mem: must be a size such as 64MB")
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

// IsLiveDatabase reports whether name is a database this tool must not overwrite.
func (c *Config) IsLiveDatabase(name string) bool {
	switch strings.ToLower(name) {
	case "postgres", "template0", "template1":
		return true
	}
	for _, t := range c.Targets {
		if strings.EqualFold(t.Database, name) {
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

// QuoteIdent returns a safely quoted Postgres identifier.
func QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// QuoteLiteral returns a safely quoted Postgres string literal.
func QuoteLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}

// ValidSmokeSQL rejects smoke queries that are not a single read-only statement.
func ValidSmokeSQL(query string) error {
	q := strings.TrimSpace(query)
	if q == "" {
		return errors.New("empty query")
	}
	q = strings.TrimSuffix(q, ";")
	if strings.Contains(q, ";") {
		return errors.New("must be a single statement")
	}
	upper := strings.ToUpper(strings.TrimSpace(q))
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") {
		return errors.New("must be a SELECT or WITH query")
	}
	if strings.Contains(upper, " INTO ") {
		return errors.New("must not use SELECT INTO")
	}
	if mutatingRE.MatchString(q) {
		return errors.New("must be a read-only query")
	}
	for _, r := range q {
		if r == 0 || (!unicode.IsPrint(r) && !unicode.IsSpace(r)) {
			return errors.New("contains a non-printable character")
		}
	}
	return nil
}

// ValidSnapshotID reports whether name is a UTC snapshot stamp.
func ValidSnapshotID(name string) bool {
	return stampRE.MatchString(name)
}

func validBundlePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("empty path")
	}
	if filepath.IsAbs(path) {
		return fmt.Errorf("absolute path %q is not allowed", path)
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("path %q escapes the compose directory", path)
	}
	return nil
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
