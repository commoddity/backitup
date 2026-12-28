// Package status records the last run's outcome for humans and monitors.
package status

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Report is the whole status document.
type Report struct {
	ToolVersion string    `json:"tool_version"`
	UpdatedAt   time.Time `json:"updated_at"`
	LastBackup  *Run      `json:"last_backup,omitempty"`
	LastRun     Run       `json:"last_run"`
}

// Run is one backup or verify attempt.
type Run struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Command    string    `json:"command"`
	Result     string    `json:"result"`
	SnapshotID string    `json:"snapshot_id,omitempty"`
	Targets    []Target  `json:"targets,omitempty"`
	Verify     *Verify   `json:"verify,omitempty"`
	Message    string    `json:"message,omitempty"`
}

// Target is one database's result.
type Target struct {
	Name      string `json:"name"`
	File      string `json:"file"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

// Verify is the restore proof's result.
type Verify struct {
	Status   string   `json:"status"`
	Passes   int      `json:"passes"`
	Failures int      `json:"failures"`
	Messages []string `json:"messages,omitempty"`
}

// Store writes the status file atomically.
type Store struct {
	path string
	mu   sync.Mutex
}

// New returns a store writing to path.
func New(path string) *Store {
	return &Store{path: path}
}

// Write replaces the status file. last_backup is preserved unless this write
// is itself a backup, so a later verify, restore, or prune cannot hide the
// last backup from a health check.
func (s *Store) Write(r Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, err := Read(s.path); err == nil {
		if r.LastBackup == nil {
			r.LastBackup = existing.LastBackup
		}
		if r.LastBackup == nil && existing.LastRun.Command == "backup" {
			backup := existing.LastRun
			r.LastBackup = &backup
		}
	}
	if r.LastRun.Command == "backup" {
		backup := r.LastRun
		r.LastBackup = &backup
	}
	r.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal status: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o750); err != nil {
		return fmt.Errorf("create status dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".status.*")
	if err != nil {
		return fmt.Errorf("create temp status: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("write status: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync status: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close status: %w", err)
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return fmt.Errorf("chmod status: %w", err)
	}
	if err := os.Rename(name, s.path); err != nil {
		return fmt.Errorf("replace status: %w", err)
	}
	return nil
}

// Read loads the status file; a missing file yields a zero report.
func Read(path string) (Report, error) {
	var r Report
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("read status: %w", err)
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("parse status: %w", err)
	}
	if r.LastBackup == nil && r.LastRun.Command == "backup" {
		backup := r.LastRun
		r.LastBackup = &backup
	}
	return r, nil
}

// Check reports whether the last backup is fresh and verified. It reads only
// the status file and the snapshot manifest.
func Check(statusPath, snapshotsDir string, maxAge time.Duration, now time.Time) error {
	r, err := Read(statusPath)
	if err != nil {
		return err
	}
	if r.LastBackup == nil {
		return fmt.Errorf("no backup recorded")
	}
	b := r.LastBackup
	if b.Result != "ok" {
		if b.Result == "" {
			return fmt.Errorf("last backup did not succeed")
		}
		return fmt.Errorf("last backup result is %s", b.Result)
	}
	if b.SnapshotID == "" {
		return fmt.Errorf("last backup has no snapshot id")
	}
	finished := b.FinishedAt
	if finished.IsZero() {
		finished = b.StartedAt
	}
	if maxAge > 0 && now.Sub(finished) > maxAge {
		return fmt.Errorf("last backup is older than %s", maxAge)
	}
	dir := filepath.Join(snapshotsDir, b.SnapshotID)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("last backup snapshot %s is missing", b.SnapshotID)
	}
	var m struct {
		Verify *struct {
			Status string `json:"status"`
		} `json:"verify"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("last backup snapshot %s has an unreadable manifest", b.SnapshotID)
	}
	if m.Verify == nil || m.Verify.Status != "ok" {
		return fmt.Errorf("last backup snapshot %s is not verified", b.SnapshotID)
	}
	return nil
}
