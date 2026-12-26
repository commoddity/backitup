// Package safepath confines relative paths to a base directory.
package safepath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// CheckUnder walks from base to path and refuses any symlink on that chain.
// Missing trailing components are allowed so a destination can be created.
func CheckUnder(base, path string) error {
	rel, err := RelUnder(base, path)
	if err != nil {
		return err
	}
	if err := RefuseSymlink(filepath.Clean(base)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if rel == "." {
		return nil
	}
	cur := filepath.Clean(base)
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink %s", cur)
		}
	}
	return nil
}

// Open opens a regular file under base. The relative path is confined, and
// every component from base to the file is refused if it is a symlink.
func Open(base, rel string) (*os.File, error) {
	path, err := Join(base, rel)
	if err != nil {
		return nil, err
	}
	if err := CheckUnder(base, path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("refusing non-regular file %s", path)
	}
	return f, nil
}

// Create writes a regular file under base. Existing destination symlinks and
// symlink parents are refused so extract cannot write through a link.
func Create(base, rel string, mode os.FileMode) (*os.File, error) {
	path, err := Join(base, rel)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	if err := CheckUnder(base, path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return nil, err
	}
	return f, nil
}
