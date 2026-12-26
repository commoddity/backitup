// Package main: this file fans one run's messages out to a log file and to the
// caller's stdout.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// LogWriter writes timestamped lines to the log file and mirrors them to the
// console.
type LogWriter struct {
	mu   sync.Mutex
	file *os.File
	out  io.Writer
}

// NewLogWriter opens path for appending and mirrors every line to stdout.
func NewLogWriter(path string, stdout io.Writer) (*LogWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	return &LogWriter{file: f, out: stdout}, nil
}

// Write records one line in the log and on stdout.
func (l *LogWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	stamp := time.Now().UTC().Format(time.RFC3339)
	line := fmt.Sprintf("%s %s", stamp, p)
	if _, err := io.WriteString(l.file, line); err != nil {
		return 0, err
	}
	return io.WriteString(l.out, line)
}

// Close releases the log file.
func (l *LogWriter) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
