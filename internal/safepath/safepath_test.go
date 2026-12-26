package safepath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJoinKeepsSafeRelativePaths(t *testing.T) {
	got, err := Join("/snap/one", "postgres/app.dump")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/snap/one/postgres/app.dump" {
		t.Errorf("Join = %q", got)
	}
}

func TestJoinRejectsEscapes(t *testing.T) {
	for _, rel := range []string{"", "../etc/passwd", "postgres/../../outside.dump", "/etc/passwd"} {
		if _, err := Join("/snap/one", rel); err == nil {
			t.Errorf("Join(%q) succeeded", rel)
		}
	}
}

func TestRelUnder(t *testing.T) {
	rel, err := RelUnder("/stack", "/stack/config/app.env")
	if err != nil {
		t.Fatal(err)
	}
	if rel != "config/app.env" {
		t.Errorf("rel = %q", rel)
	}
	if _, err := RelUnder("/stack", "/etc/passwd"); err == nil {
		t.Fatal("expected an escape error")
	}
}

func TestRefuseSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := RefuseSymlink(target); err != nil {
		t.Fatalf("regular file refused: %v", err)
	}
	if err := RefuseSymlink(link); err == nil {
		t.Fatal("expected symlink refusal")
	}
}
