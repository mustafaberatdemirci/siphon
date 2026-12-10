package fsx

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"
)

const lockRetryDelay = 50 * time.Millisecond

// LockFile waits for an exclusive advisory lock on path. Canceling ctx
// stops the wait. Once acquired, the caller must release the lock even if
// ctx is canceled later.
func LockFile(ctx context.Context, path string) (release func(), err error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		release, locked, err := TryLockFile(path)
		if err != nil {
			return nil, err
		}
		if locked {
			if err := ctx.Err(); err != nil {
				release()
				return nil, err
			}
			return release, nil
		}
		timer := time.NewTimer(lockRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// TryLockFile creates or opens path and attempts to lock it immediately.
// Contention returns (nil, false, nil). The lock is released on process exit
// or by the returned idempotent function, which unlocks and closes the handle.
// The file persists, and callers must leave its path in place so all processes
// continue locking the same file. Release closes the handle even if explicitly
// unlocking fails, and ignores both errors.
func TryLockFile(path string) (release func(), locked bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	unlock, err := tryLockHandle(f)
	if unlock == nil {
		_ = f.Close()
		if err != nil {
			return nil, false, &os.PathError{Op: "lock", Path: path, Err: err}
		}
		return nil, false, nil
	}
	return sync.OnceFunc(func() {
		unlock()
		_ = f.Close()
	}), true, nil
}

// LockUnsupported reports whether err says the file system takes no locks at
// all (an NFS mount without a lock daemon, some FUSE and SMB mounts), rather
// than that another process holds the lock or the file can't be opened.
func LockUnsupported(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return true
	}
	for _, code := range unsupportedLockErrors {
		if errors.Is(err, code) {
			return true
		}
	}
	return false
}
