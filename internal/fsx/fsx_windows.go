package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	errorAccessDenied     syscall.Errno = 5
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

// transient: the error another program's open handle gives.
func transient(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == errorAccessDenied || errno == errorSharingViolation || errno == errorLockViolation
}

func renameNoReplace(oldpath, newpath string) error {
	oldPtr, err := movePath(oldpath)
	if err != nil {
		return err
	}
	newPtr, err := movePath(newpath)
	if err != nil {
		return err
	}
	err = windows.MoveFileEx(oldPtr, newPtr, 0)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		// Some destination types report access denied instead of already exists.
		if _, statErr := os.Lstat(newpath); statErr == nil {
			return os.ErrExist
		}
	}
	return err
}

// MoveFileEx needs the extended prefix for long paths. Normalize to an
// absolute path first, since the prefix turns off Windows path cleanup.
func movePath(name string) (*uint16, error) {
	if name == "" {
		return nil, os.ErrNotExist
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	if len(abs) >= 248 && !strings.HasPrefix(abs, `\\?\`) && !strings.HasPrefix(abs, `\\.\`) {
		if unc, ok := strings.CutPrefix(abs, `\\`); ok {
			abs = `\\?\UNC\` + unc
		} else {
			abs = `\\?\` + abs
		}
	}
	return windows.UTF16PtrFromString(abs)
}
