package fsx

import "golang.org/x/sys/unix"

func renameNoReplace(oldpath, newpath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
	switch err {
	case unix.ENOSYS, unix.ENOTSUP, unix.EINVAL:
		return renameNoReplaceFallback(oldpath, newpath)
	default:
		return err
	}
}
