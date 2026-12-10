//go:build !windows

package fsx

import (
	"errors"
	"os"
	"sync"
)

// transient: elsewhere an open file doesn't stop a rename.
func transient(error) bool { return false }

var renameMu sync.Mutex

func renameNoReplaceFallback(oldpath, newpath string) error {
	renameMu.Lock()
	defer renameMu.Unlock()
	if _, err := os.Lstat(newpath); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(oldpath, newpath)
}
