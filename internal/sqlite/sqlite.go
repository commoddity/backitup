// Package sqlite takes consistent SQLite copies and checks a restored file.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/commoddity/backitup/internal/config"
	"github.com/commoddity/backitup/internal/safepath"

	_ "modernc.org/sqlite"
)

// Backup writes a consistent copy of src to dest using VACUUM INTO.
// dest must not already exist. The source is opened read-only so a live WAL
// database is not checkpointed by the backup process.
func Backup(src, dest string) error {
	if err := safepath.RefuseSymlink(src); err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular file %s", src)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return fmt.Errorf("create sqlite dest dir: %w", err)
	}
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("sqlite dest %s already exists", dest)
	} else if !os.IsNotExist(err) {
		return err
	}

	db, err := openForBackup(src)
	if err != nil {
		return err
	}
	defer db.Close()

	escaped := strings.ReplaceAll(dest, "'", "''")
	if _, err := db.Exec("VACUUM INTO '" + escaped + "'"); err != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("vacuum into %s: %w", filepath.Base(dest), err)
	}
	return nil
}

// Check is the configured proof applied to a copied SQLite file.
type Check struct {
	RequiredTables  []string
	InventoryTables []string
	MinRows         map[string]int64
	SmokeSQL        []string
	DumpCounts      map[string]int64
	CountTolerance  int64
	TableTolerance  map[string]int64
}

// Result is one SQLite file's proof.
type Result struct {
	Rows     map[string]int64
	Passes   int
	Failures int
	Detail   string
	Logs     []string
}

// Verify opens path read-only and runs the configured checks.
func Verify(path string, check Check) Result {
	res := Result{Rows: map[string]int64{}}
	if err := safepath.RefuseSymlink(path); err != nil {
		res.Failures++
		res.Detail = err.Error()
		return res
	}
	db, err := openReadOnly(path)
	if err != nil {
		res.Failures++
		res.Detail = err.Error()
		return res
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		res.Failures++
		res.Detail = fmt.Sprintf("open sqlite: %v", err)
		return res
	}
	res.Passes++

	for _, table := range check.RequiredTables {
		var name string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil {
			res.Failures++
			res.Detail = fmt.Sprintf("required table %q missing", table)
			return res
		}
		res.Passes++
	}

	tables := config.InventoryTables(check.RequiredTables, check.InventoryTables, check.MinRows)
	for _, table := range tables {
		n, err := countRows(db, table)
		if err != nil {
			res.Failures++
			res.Detail = fmt.Sprintf("count %s: %v", table, err)
			return res
		}
		res.Rows[table] = n
		if min, ok := check.MinRows[table]; ok && n < min {
			res.Failures++
			res.Detail = fmt.Sprintf("table %s has %d rows, want at least %d", table, n, min)
			return res
		}
		if _, ok := check.MinRows[table]; ok {
			res.Passes++
		}
		if dump, ok := check.DumpCounts[table]; ok {
			tol := config.CountTolerance(table, check.CountTolerance, check.TableTolerance)
			res.Logs = append(res.Logs, fmt.Sprintf("%s: dump %d restored %d", table, dump, n))
			if abs64(n-dump) > tol {
				res.Failures++
				res.Detail = fmt.Sprintf("table %s restored %d rows, dump recorded %d", table, n, dump)
				return res
			}
			res.Passes++
		} else if _, ok := check.MinRows[table]; !ok {
			res.Logs = append(res.Logs, fmt.Sprintf("%s: %d rows", table, n))
		}
	}

	for i, q := range check.SmokeSQL {
		if err := config.ValidSmokeSQL(q); err != nil {
			res.Failures++
			res.Detail = fmt.Sprintf("smoke query %d: %v", i+1, err)
			return res
		}
		if err := queryReadOnly(db, q); err != nil {
			res.Failures++
			res.Detail = fmt.Sprintf("smoke query %d: %v", i+1, err)
			return res
		}
		res.Passes++
	}
	return res
}

// Count returns the row count of table in a SQLite file.
func Count(path, table string) (int64, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return countRows(db, table)
}

func openReadOnly(path string) (*sql.DB, error) {
	return openSQLite(path, "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
}

func openForBackup(path string) (*sql.DB, error) {
	// VACUUM INTO writes a new file, so the source connection must not be
	// query-only. mode=ro still keeps the live database unchanged.
	return openSQLite(path, "mode=ro&_pragma=busy_timeout(5000)")
}

func openSQLite(path, query string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	f.Close()
	dsn := "file:" + filepath.ToSlash(abs) + "?" + query
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	return db, nil
}

func countRows(db *sql.DB, table string) (int64, error) {
	if !identOK(table) {
		return 0, fmt.Errorf("invalid table name %q", table)
	}
	var n int64
	if err := db.QueryRow("SELECT count(*) FROM " + config.QuoteIdent(table)).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func queryReadOnly(db *sql.DB, query string) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

func identOK(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
				return false
			}
			continue
		}
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// ParseCount parses a Postgres count(*) result.
func ParseCount(got string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(got), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unexpected count %q", got)
	}
	return n, nil
}
