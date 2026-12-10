package fsx

import "golang.org/x/sys/unix"

func renameNoReplace(oldpath, newpath string) error {
	err := unix.RenamexNp(oldpath, newpath, unix.RENAME_EXCL)
	switch err {
	case unix.ENOTSUP, unix.EINVAL:
		return renameNoReplaceFallback(oldpath, newpath)
	default:
		return err
	}
}
