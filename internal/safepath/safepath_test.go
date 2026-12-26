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

func TestOpenRefusesSymlinkAndParentSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "postgres"), 0o750); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "postgres", "app.dump")
	if err := os.WriteFile(real, []byte("dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Open(dir, "postgres/app.dump")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.dump")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, real); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "postgres/app.dump"); err == nil {
		t.Fatal("expected a dump symlink to be refused")
	}

	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "postgres")); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "app.dump"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(dir, "postgres")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "postgres/app.dump"); err == nil {
		t.Fatal("expected a parent symlink to be refused")
	}
}

func TestCreateRefusesDestinationSymlink(t *testing.T) {
	dest := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.env")
	if err := os.WriteFile(outside, []byte("OLD=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dest, ".env")); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dest, ".env", 0o600); err == nil {
		t.Fatal("expected a destination symlink to be refused")
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "OLD=1\n" {
		t.Fatalf("outside file changed: %q", got)
	}
}
