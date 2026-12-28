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
	hostRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]*$`)
	digestRE   = regexp.MustCompile(`@sha256:[A-Fa-f0-9]{64}$`)
	shmRE      = regexp.MustCompile(`^[0-9]+[bBkKmMgG]?$`)
	workMemRE  = regexp.MustCompile(`^[0-9]+[kKmMgG]?[bB]?$`)
	stampRE    = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	volumeRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	mutatingRE = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|MERGE|UPSERT|DROP|ALTER|CREATE|TRUNCATE|GRANT|REVOKE|COPY|CALL|DO|EXECUTE|VACUUM|REINDEX|CLUSTER|COMMENT|LOCK|NOTIFY|LISTEN|UNLISTEN|LOAD|REFRESH|PREPARE|DEALLOCATE|DECLARE|FETCH|MOVE|CLOSE|CHECKPOINT|SET|RESET|DISCARD)\b`)
)

// Config is the root document.
type Config struct {
	Project           string         `yaml:"project"`
	Compose           Compose        `yaml:"compose"`
	Targets           []Target       `yaml:"targets"`
	SQLite            []SQLiteTarget `yaml:"sqlite"`
	SQLiteHelperImage string         `yaml:"sqlite_helper_image"`
	Bundle            Bundle         `yaml:"bundle"`
	Verify            Verify         `yaml:"verify"`
	Remote            Remote         `yaml:"remote"`
	Storage           Storage        `yaml:"storage"`
	Retention         Retention      `yaml:"retention"`
	Alert             Alert          `yaml:"alert"`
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
	InventoryTables    []string         `yaml:"inventory_tables"`
	SmokeSQL           []string         `yaml:"smoke_sql"`
	MinRows            map[string]int64 `yaml:"min_rows"`
	CountTolerance     int64            `yaml:"count_tolerance"`
	TableTolerance     map[string]int64 `yaml:"table_tolerance"`
}

// SQLiteTarget is one SQLite database copied from a named volume or a bind path.
type SQLiteTarget struct {
	Name            string           `yaml:"name"`
	Volume          string           `yaml:"volume"`
	Path            string           `yaml:"path"`
	File            string           `yaml:"file"`
	Dest            string           `yaml:"dest"`
	Secret          *bool            `yaml:"secret"`
	RequiredTables  []string         `yaml:"required_tables"`
	InventoryTables []string         `yaml:"inventory_tables"`
	SmokeSQL        []string         `yaml:"smoke_sql"`
	MinRows         map[string]int64 `yaml:"min_rows"`
	CountTolerance  int64            `yaml:"count_tolerance"`
	TableTolerance  map[string]int64 `yaml:"table_tolerance"`
}

// IsSecret reports whether the copied SQLite file must land mode 0600.
// SQLite copies default to secret because they commonly hold credentials.
func (t SQLiteTarget) IsSecret() bool {
	if t.Secret == nil {
		return true
	}
	return *t.Secret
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

// Remote describes a production host reached over SSH. When set, the tool runs
// on this machine, streams each database's dump down from the remote host, and
// verifies locally; the remote host needs no copy of this binary.
type Remote struct {
	Host         string `yaml:"host"`
	Dir          string `yaml:"dir"`
	Identity     string `yaml:"identity"`
	EnvFile      string `yaml:"env_file"`
	DBService    string `yaml:"db_service"`
	PostgresUser string `yaml:"postgres_user"`
	PasswordEnv  string `yaml:"password_env"`
	SSHPort      int    `yaml:"ssh_port"`
}

// Enabled reports whether this config reads from a remote host.
func (r Remote) Enabled() bool { return strings.TrimSpace(r.Host) != "" }

// Alert names a command to run when a run fails.
type Alert struct {
	OnFailure string `yaml:"on_failure"`
}

// Storage locates the tool's output.
type Storage struct {
	SnapshotsDir string `yaml:"snapshots_dir"`
	StatusFile   string `yaml:"status_file"`
	LogFile      string `yaml:"log_file"`
	Archive      *bool  `yaml:"archive"`
}

// Retention sets how many snapshots survive a prune.
type Retention struct {
	DailyKeep    int `yaml:"daily_keep"`
	WeeklyKeep   int `yaml:"weekly_keep"`
	IntradayKeep int `yaml:"intraday_keep"`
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
	for i := range c.SQLite {
		if c.SQLite[i].Dest == "" && c.SQLite[i].Name != "" {
			c.SQLite[i].Dest = filepath.Join("sqlite", c.SQLite[i].Name+".db")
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

	if c.Remote.Enabled() {
		c.Remote.Dir = defaultString(c.Remote.Dir, "/srv/tributary")
		c.Remote.EnvFile = defaultString(c.Remote.EnvFile, ".env")
		c.Remote.DBService = defaultString(c.Remote.DBService, "db")
		c.Remote.PostgresUser = defaultString(c.Remote.PostgresUser, "tributary")
		c.Remote.PasswordEnv = defaultString(c.Remote.PasswordEnv, "POSTGRES_PASSWORD")
		if c.Remote.Identity != "" {
			if strings.HasPrefix(c.Remote.Identity, "~/") {
				if home, err := os.UserHomeDir(); err == nil {
					c.Remote.Identity = filepath.Join(home, c.Remote.Identity[2:])
				}
			} else {
				c.Remote.Identity = resolve(base, c.Remote.Identity)
			}
		}
	}
	if c.Alert.OnFailure != "" {
		c.Alert.OnFailure = resolve(base, c.Alert.OnFailure)
	}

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
	if c.Remote.Enabled() {
		if !hostRE.MatchString(c.Remote.Host) {
			problems = append(problems, "remote.host: must be a plain SSH host or alias")
		}
		if !strings.HasPrefix(c.Remote.Dir, "/") {
			problems = append(problems, "remote.dir: must be an absolute path on the remote host")
		}
		if !projectRE.MatchString(c.Remote.DBService) {
			problems = append(problems, "remote.db_service: must be a simple service name")
		}
		if !identRE.MatchString(c.Remote.PostgresUser) {
			problems = append(problems, "remote.postgres_user: must be a simple identifier")
		}
	} else if c.Compose.Dir == "" {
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
		for _, table := range t.InventoryTables {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("targets[%d].inventory_tables: %q is not a simple identifier", i, table))
			}
		}
		for table := range t.MinRows {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("targets[%d].min_rows: %q is not a simple identifier", i, table))
			}
		}
		if t.CountTolerance < 0 {
			problems = append(problems, fmt.Sprintf("targets[%d].count_tolerance: must not be negative", i))
		}
		for table, tol := range t.TableTolerance {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("targets[%d].table_tolerance: %q is not a simple identifier", i, table))
			}
			if tol < 0 {
				problems = append(problems, fmt.Sprintf("targets[%d].table_tolerance[%s]: must not be negative", i, table))
			}
		}
		for j, q := range t.SmokeSQL {
			if err := ValidSmokeSQL(q); err != nil {
				problems = append(problems, fmt.Sprintf("targets[%d].smoke_sql[%d]: %v", i, j, err))
			}
		}
	}
	problems = append(problems, c.validateSQLite()...)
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
	if c.Storage.Archive != nil {
		problems = append(problems, "storage.archive: not supported; remove the field. Off-host copy is an external job")
	}
	if c.SQLiteHelperImage != "" && !digestRE.MatchString(c.SQLiteHelperImage) {
		problems = append(problems, "sqlite_helper_image: must be pinned by sha256 digest")
	}
	if c.Retention.DailyKeep < 1 {
		problems = append(problems, "retention.daily_keep: must be at least 1")
	}
	if c.Retention.WeeklyKeep < 0 {
		problems = append(problems, "retention.weekly_keep: must not be negative")
	}
	if c.Retention.IntradayKeep < 0 {
		problems = append(problems, "retention.intraday_keep: must not be negative")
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

// SQLiteTarget returns the named SQLite target.
func (c *Config) SQLiteTarget(name string) (SQLiteTarget, bool) {
	for _, t := range c.SQLite {
		if t.Name == name {
			return t, true
		}
	}
	return SQLiteTarget{}, false
}

// InventoryTables returns the tables whose dump-time row counts are recorded.
func InventoryTables(required, extra []string, minRows map[string]int64) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range required {
		add(name)
	}
	for _, name := range extra {
		add(name)
	}
	for name := range minRows {
		add(name)
	}
	return out
}

// CountTolerance returns the allowed absolute difference for table.
func CountTolerance(table string, targetTol int64, perTable map[string]int64) int64 {
	if perTable != nil {
		if tol, ok := perTable[table]; ok {
			return tol
		}
	}
	return targetTol
}

func (c *Config) validateSQLite() []string {
	var problems []string
	seen := map[string]bool{}
	seenDest := map[string]bool{}
	for i, t := range c.SQLite {
		prefix := fmt.Sprintf("sqlite[%d]", i)
		if strings.TrimSpace(t.Name) == "" {
			problems = append(problems, prefix+".name: required")
		} else if !fileRE.MatchString(t.Name) {
			problems = append(problems, prefix+".name: must be a simple name")
		}
		if seen[t.Name] {
			problems = append(problems, fmt.Sprintf("%s.name: duplicate %q", prefix, t.Name))
		}
		seen[t.Name] = true
		hasVolume := strings.TrimSpace(t.Volume) != ""
		hasPath := strings.TrimSpace(t.Path) != ""
		if hasVolume == hasPath {
			problems = append(problems, prefix+": set exactly one of volume or path")
		}
		if hasVolume && !volumeRE.MatchString(t.Volume) {
			problems = append(problems, prefix+".volume: must be a simple Docker volume name")
		}
		if hasPath {
			if err := validBundlePath(t.Path); err != nil {
				problems = append(problems, prefix+".path: "+err.Error())
			}
		}
		if strings.TrimSpace(t.File) == "" {
			problems = append(problems, prefix+".file: required")
		} else if err := validBundlePath(t.File); err != nil {
			problems = append(problems, prefix+".file: "+err.Error())
		}
		if t.Dest != "" {
			if err := validBundlePath(t.Dest); err != nil {
				problems = append(problems, prefix+".dest: "+err.Error())
			}
			if seenDest[t.Dest] {
				problems = append(problems, fmt.Sprintf("%s.dest: duplicate %q", prefix, t.Dest))
			}
			seenDest[t.Dest] = true
		}
		for _, table := range t.RequiredTables {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("%s.required_tables: %q is not a simple identifier", prefix, table))
			}
		}
		for _, table := range t.InventoryTables {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("%s.inventory_tables: %q is not a simple identifier", prefix, table))
			}
		}
		for table := range t.MinRows {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("%s.min_rows: %q is not a simple identifier", prefix, table))
			}
		}
		if t.CountTolerance < 0 {
			problems = append(problems, prefix+".count_tolerance: must not be negative")
		}
		for table, tol := range t.TableTolerance {
			if !identRE.MatchString(table) {
				problems = append(problems, fmt.Sprintf("%s.table_tolerance: %q is not a simple identifier", prefix, table))
			}
			if tol < 0 {
				problems = append(problems, fmt.Sprintf("%s.table_tolerance[%s]: must not be negative", prefix, table))
			}
		}
		for j, q := range t.SmokeSQL {
			if err := ValidSmokeSQL(q); err != nil {
				problems = append(problems, fmt.Sprintf("%s.smoke_sql[%d]: %v", prefix, j, err))
			}
		}
	}
	return problems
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
