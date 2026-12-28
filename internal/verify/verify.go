// Package verify proves a snapshot restores into a throwaway container.
package verify

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/docker"
	"github.com/commoddity/backitup/internal/manifest"
	"github.com/commoddity/backitup/internal/safepath"
	"github.com/commoddity/backitup/internal/sqlite"
)

// Options controls one verify run.
type Options struct {
	KeepContainer bool
	ContainerName string
}

// Result is the proof's outcome.
type Result struct {
	Status    manifest.Status
	Passes    int
	Failures  int
	Messages  []string
	Targets   []manifest.TargetResult
	SQLite    []manifest.SQLiteResult
	Container string
}

// OK reports whether every check passed.
func (r Result) OK() bool { return r.Failures == 0 && r.Status == manifest.StatusOK }

// Run checks the snapshot's integrity, then restores every target into a fresh
// container and queries it. Restored databases are dropped before return.
// The container is removed unless KeepContainer is set.
func Run(ctx context.Context, cfg *config.Config, client *docker.Client, snapshotDir string, opts Options, log io.Writer) (Result, error) {
	res := Result{Status: manifest.StatusFailed}
	m, err := manifest.Read(snapshotDir)
	if err != nil {
		return res, err
	}
	if err := requireCompleteSnapshot(cfg, m); err != nil {
		return res, err
	}
	for _, e := range m.Targets {
		if err := manifest.VerifyEntry(snapshotDir, e); err != nil {
			return res, err
		}
	}
	if err := manifest.VerifyBundle(snapshotDir, m.Bundle); err != nil {
		return res, err
	}
	if err := manifest.VerifySQLite(snapshotDir, m.SQLite); err != nil {
		return res, err
	}
	fmt.Fprintf(log, "integrity ok for %d target(s)\n", len(m.Targets))

	if cfg.Verify.Image == "" {
		return res, fmt.Errorf("verify.image: required to prove a restore")
	}
	name := opts.ContainerName
	if name == "" {
		name = fmt.Sprintf("backitup-verify-%d", os.Getpid())
	}
	container, err := client.StartVerify(ctx, name)
	if err != nil {
		return res, err
	}
	res.Container = container.Name()
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		dropped := true
		for _, e := range m.Targets {
			db := cfg.Verify.Database + "_" + sanitize(e.Name)
			if err := container.DropDatabase(stopCtx, db); err != nil {
				fmt.Fprintf(log, "cleanup: %v\n", err)
				dropped = false
			}
		}
		if opts.KeepContainer && dropped {
			fmt.Fprintf(log, "keeping verify container %s after dropping restored databases\n", container.Name())
			return
		}
		if err := container.Stop(stopCtx); err != nil {
			fmt.Fprintf(log, "cleanup: %v\n", err)
		}
	}()

	fmt.Fprintf(log, "waiting for %s to be stably ready\n", container.Name())
	if err := container.WaitReady(ctx); err != nil {
		res.Messages = append(res.Messages, err.Error())
		res.Failures++
		return res, err
	}
	res.Passes++

	for _, e := range m.Targets {
		tr := verifyTarget(ctx, cfg, container, snapshotDir, e, log, &res)
		res.Targets = append(res.Targets, tr)
	}

	for _, e := range m.SQLite {
		sr := verifySQLite(cfg, snapshotDir, e, log, &res)
		res.SQLite = append(res.SQLite, sr)
	}

	if res.Failures > 0 {
		res.Status = manifest.StatusFailed
		return res, nil
	}
	res.Status = manifest.StatusOK
	return res, nil
}

func requireCompleteSnapshot(cfg *config.Config, m manifest.Manifest) error {
	if len(m.Targets) == 0 {
		return fmt.Errorf("snapshot has no database targets")
	}
	have := map[string]bool{}
	for _, e := range m.Targets {
		have[e.Name] = true
	}
	var missing []string
	for _, t := range cfg.Targets {
		if !have[t.Name] {
			missing = append(missing, t.Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("snapshot is missing configured target(s): %s", strings.Join(missing, ", "))
	}
	haveSQLite := map[string]bool{}
	for _, e := range m.SQLite {
		haveSQLite[e.Name] = true
	}
	var missingSQLite []string
	for _, t := range cfg.SQLite {
		if !haveSQLite[t.Name] {
			missingSQLite = append(missingSQLite, t.Name)
		}
	}
	if len(missingSQLite) > 0 {
		return fmt.Errorf("snapshot is missing configured sqlite target(s): %s", strings.Join(missingSQLite, ", "))
	}
	return nil
}

func verifyTarget(ctx context.Context, cfg *config.Config, container *docker.VerifyContainer, snapshotDir string, e manifest.Entry, log io.Writer, res *Result) manifest.TargetResult {
	tr := manifest.TargetResult{Name: e.Name, Status: manifest.StatusFailed, Rows: map[string]int64{}}
	t, ok := cfg.Target(e.Name)
	if !ok {
		tr.Detail = "target is no longer in the config"
		res.Failures++
		return tr
	}

	f, err := safepath.Open(snapshotDir, e.File)
	if err != nil {
		tr.Detail = err.Error()
		res.Failures++
		return tr
	}
	defer f.Close()

	db := cfg.Verify.Database + "_" + sanitize(e.Name)
	fmt.Fprintf(log, "restoring %s into %s\n", e.Name, db)
	if err := container.Restore(ctx, db, f); err != nil {
		tr.Detail = err.Error()
		res.Failures++
		return tr
	}
	res.Passes++

	for _, ext := range t.RequiredExtensions {
		got, err := container.Query(ctx, db, "SELECT count(*) FROM pg_extension WHERE extname = "+config.QuoteLiteral(ext)+";")
		if err != nil || got != "1" {
			tr.Detail = fmt.Sprintf("required extension %q missing", ext)
			res.Failures++
			return tr
		}
		res.Passes++
	}

	for _, table := range t.RequiredTables {
		got, err := container.Query(ctx, db, "SELECT to_regclass("+config.QuoteLiteral("public."+table)+") IS NOT NULL;")
		if err != nil || got != "t" {
			tr.Detail = fmt.Sprintf("required table %q missing", table)
			res.Failures++
			return tr
		}
		res.Passes++
	}

	countTable := func(table string) (int64, bool) {
		if n, ok := tr.Rows[table]; ok {
			return n, true
		}
		got, err := container.Query(ctx, db, "SELECT count(*) FROM "+config.QuoteIdent(table)+";")
		if err != nil {
			tr.Detail = fmt.Sprintf("count %s: %v", table, err)
			res.Failures++
			return 0, false
		}
		n, convErr := strconv.ParseInt(strings.TrimSpace(got), 10, 64)
		if convErr != nil {
			tr.Detail = fmt.Sprintf("count %s: unexpected %q", table, got)
			res.Failures++
			return 0, false
		}
		tr.Rows[table] = n
		return n, true
	}

	for table, min := range t.MinRows {
		n, ok := countTable(table)
		if !ok {
			return tr
		}
		if n < min {
			tr.Detail = fmt.Sprintf("table %s has %d rows, want at least %d", table, n, min)
			res.Failures++
			return tr
		}
		res.Passes++
	}

	tables := config.InventoryTables(t.RequiredTables, t.InventoryTables, t.MinRows)
	for _, table := range tables {
		n, ok := countTable(table)
		if !ok {
			return tr
		}
		dump, haveDump := e.RowCounts[table]
		if haveDump {
			tol := config.CountTolerance(table, t.CountTolerance, t.TableTolerance)
			fmt.Fprintf(log, "  %s.%s: dump %d restored %d\n", e.Name, table, dump, n)
			diff := n - dump
			if diff < 0 {
				diff = -diff
			}
			if diff > tol {
				tr.Detail = fmt.Sprintf("table %s restored %d rows, dump recorded %d", table, n, dump)
				res.Failures++
				return tr
			}
			res.Passes++
			continue
		}
		fmt.Fprintf(log, "  %s.%s: %d rows\n", e.Name, table, n)
	}

	for i, q := range t.SmokeSQL {
		if err := config.ValidSmokeSQL(q); err != nil {
			tr.Detail = fmt.Sprintf("smoke query %d: %v", i+1, err)
			res.Failures++
			return tr
		}
		if _, err := container.QueryReadOnly(ctx, db, q); err != nil {
			tr.Detail = fmt.Sprintf("smoke query %d: %v", i+1, err)
			res.Failures++
			return tr
		}
		res.Passes++
	}

	tr.Status = manifest.StatusOK
	return tr
}

func verifySQLite(cfg *config.Config, snapshotDir string, e manifest.SQLiteFile, log io.Writer, res *Result) manifest.SQLiteResult {
	sr := manifest.SQLiteResult{Name: e.Name, Status: manifest.StatusFailed, Rows: map[string]int64{}}
	t, ok := cfg.SQLiteTarget(e.Name)
	if !ok {
		sr.Detail = "sqlite target is no longer in the config"
		res.Failures++
		return sr
	}
	path, err := safepath.Join(snapshotDir, e.Dest)
	if err != nil {
		sr.Detail = err.Error()
		res.Failures++
		return sr
	}
	fmt.Fprintf(log, "checking sqlite %s\n", e.Name)
	got := sqlite.Verify(path, sqlite.Check{
		RequiredTables:  t.RequiredTables,
		InventoryTables: t.InventoryTables,
		MinRows:         t.MinRows,
		SmokeSQL:        t.SmokeSQL,
		DumpCounts:      e.RowCounts,
		CountTolerance:  t.CountTolerance,
		TableTolerance:  t.TableTolerance,
	})
	sr.Rows = got.Rows
	for _, line := range got.Logs {
		fmt.Fprintf(log, "  %s.%s\n", e.Name, line)
	}
	res.Passes += got.Passes
	if got.Failures > 0 {
		sr.Detail = got.Detail
		res.Failures += got.Failures
		return sr
	}
	sr.Status = manifest.StatusOK
	return sr
}

func sanitize(name string) string {
	repl := strings.NewReplacer("-", "_", ".", "_")
	return repl.Replace(strings.ToLower(name))
}
