package fsx

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// GetFinalPathNameByHandle's flags (x/sys/windows doesn't name them): the
// normalized name, with a drive letter. Both are 0, Windows' default.
const (
	fileNameNormalized = 0x0
	volumeNameDOS      = 0x0
)

// realPath asks Windows for the final path of the file or folder open at
// path. Opening it follows symbolic links, junctions and mount points; the
// answer is normalized (long names, the case on disk).
func realPath(path string) (string, error) {
	f, err := os.Open(path) // a folder too: Go opens it with FILE_FLAG_BACKUP_SEMANTICS
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameDOS)
		if err != nil {
			return "", &os.PathError{Op: "realpath", Path: path, Err: err}
		}
		if int(n) < len(buf) {
			return trimFinalPathPrefix(windows.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n+1) // too small: n is the size needed
	}
}

// trimFinalPathPrefix turns \\?\C:\dir into C:\dir and \\?\UNC\host\share
// into \\host\share, the forms the rest of Siphon's paths have.
func trimFinalPathPrefix(p string) string {
	if rest, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + rest
	}
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok {
		return rest
	}
	return p
}
