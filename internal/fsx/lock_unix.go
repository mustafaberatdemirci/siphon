//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package fsx

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// unsupportedLockErrors are what flock returns on a file system without
// locks: ENOLCK from NFS without a lock daemon, the others from FUSE mounts.
var unsupportedLockErrors = []error{unix.ENOLCK, unix.ENOSYS, unix.ENOTSUP, unix.EOPNOTSUPP}

func tryLockHandle(f *os.File) (unlock func(), err error) {
	fd := int(f.Fd())
	for {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		runtime.KeepAlive(f)
		switch err {
		case nil:
			return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, nil
		case unix.EWOULDBLOCK:
			return nil, nil
		case unix.EINTR:
			continue
		default:
			return nil, err
		}
	}
}
