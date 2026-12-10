package fsx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// RealPath is path as the file system resolves it: every symbolic link on the
// way followed, and on Windows junctions and other mount points too, which
// filepath.EvalSymlinks has left alone since Go 1.23. The path must exist.
func RealPath(path string) (string, error) {
	return realPath(path)
}

// Inside reports whether path, with every link on the way followed, is root
// or a folder under it. The part of either that doesn't exist yet can hold
// no link and is taken as it is written; a link that leads nowhere is an
// error. A link created after the check is not caught: callers check the
// folder a request names, not every later write into it.
func Inside(root, path string) (bool, error) {
	realRoot, err := resolveExisting(root)
	if err != nil {
		return false, err
	}
	real, err := resolveExisting(path)
	if err != nil {
		return false, err
	}
	// On Windows Rel compares without regard to case, as the file system does.
	rel, err := filepath.Rel(realRoot, real)
	if err != nil {
		return false, nil
	}
	return rel == "." || filepath.IsLocal(rel), nil
}

// resolveExisting resolves the longest part of path that exists and puts
// the rest back after it.
func resolveExisting(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	existing, rest := abs, ""
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", err
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
	real, err := realPath(existing)
	if err != nil {
		return "", err
	}
	return filepath.Join(real, rest), nil
}
