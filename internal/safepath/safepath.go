// Package safepath confines relative paths to a base directory.
package safepath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Join returns base/rel after rejecting absolute paths, empty paths, and any
// relative path that would escape base.
func Join(base, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("empty path")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute path %q is not allowed", rel)
	}
	cleanRel := filepath.Clean(rel)
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes %s", rel, base)
	}
	baseClean := filepath.Clean(base)
	joined := filepath.Join(baseClean, cleanRel)
	if joined != baseClean && !strings.HasPrefix(joined, baseClean+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes %s", rel, base)
	}
	return joined, nil
}

// RelUnder returns the slash-separated path of target relative to base, or an
// error if target is outside base.
func RelUnder(base, target string) (string, error) {
	baseClean := filepath.Clean(base)
	targetClean := filepath.Clean(target)
	rel, err := filepath.Rel(baseClean, targetClean)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes %s", target, base)
	}
	return rel, nil
}

// RefuseSymlink returns an error if path is a symlink.
func RefuseSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink %s", path)
	}
	return nil
}
