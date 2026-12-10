// Package fsx provides robust file publication and advisory file locks.
//
// Windows refuses to rename over a file that another program has open, and
// such programs come and go: an antivirus scanning a file it just saw
// closed, the search indexer, a backup tool. A file deleted a moment ago can
// also be "delete pending" until the last of them lets go. The refusal lasts
// milliseconds, but it failed a download whose last step is renaming the
// finished .part (measured with Kaspersky on: the scan on close), and lost a
// saved state now and then. Go's own tools retry the same way
// (cmd/go/internal/robustio).
package fsx

import (
	"os"
	"time"
)

// retryFor is how long a refused rename is retried.
const retryFor = 2 * time.Second

// Rename is os.Rename, retried for a while when Windows says another
// program has the file open.
func Rename(oldpath, newpath string) error {
	return retry(func() error { return os.Rename(oldpath, newpath) })
}

// RenameNoReplace moves a file or directory to a vacant path, returning an
// error matching os.ErrExist if the destination is occupied. The check and
// rename are atomic on systems that support exclusive renames. Elsewhere
// this function serializes the check and rename within the process.
func RenameNoReplace(oldpath, newpath string) error {
	err := retry(func() error { return renameNoReplace(oldpath, newpath) })
	if err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}

func retry(op func() error) error {
	var (
		err      error
		deadline time.Time
		wait     = 5 * time.Millisecond
	)
	for {
		err = op()
		if err == nil || !transient(err) {
			return err
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(retryFor)
		} else if time.Now().After(deadline) {
			return err
		}
		time.Sleep(wait)
		if wait < 200*time.Millisecond {
			wait *= 2
		}
	}
}
