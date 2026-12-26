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

// Write replaces the status file.
func (s *Store) Write(r Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	return r, nil
}
