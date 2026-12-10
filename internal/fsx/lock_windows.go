package fsx

import (
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

// unsupportedLockErrors are what LockFileEx returns on a file system or
// network redirector without byte-range locks.
var unsupportedLockErrors = []error{windows.ERROR_NOT_SUPPORTED, windows.ERROR_INVALID_FUNCTION, windows.ERROR_CALL_NOT_IMPLEMENTED}

func tryLockHandle(f *os.File) (unlock func(), err error) {
	h := windows.Handle(f.Fd())
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	err = windows.LockFileEx(h, flags, 0, 1, 0, new(windows.Overlapped))
	runtime.KeepAlive(f)
	switch err {
	case nil:
		return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, new(windows.Overlapped)) }, nil
	case windows.ERROR_LOCK_VIOLATION, windows.ERROR_IO_PENDING:
		return nil, nil
	default:
		return nil, err
	}
}
