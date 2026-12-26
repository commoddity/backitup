package status

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteUsesPrivateMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	if err := New(path).Write(Report{ToolVersion: "test"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("status mode = %v", info.Mode().Perm())
	}
}
