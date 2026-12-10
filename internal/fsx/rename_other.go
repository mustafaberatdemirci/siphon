//go:build !windows && !linux && !darwin

package fsx

func renameNoReplace(oldpath, newpath string) error {
	return renameNoReplaceFallback(oldpath, newpath)
}
