package fsx

import (
	"errors"
	"os"
	"testing"
)

// A file system without locks is told apart from a held lock or a file that
// can't be opened, also when the error comes wrapped as TryLockFile wraps it.
func TestLockUnsupported(t *testing.T) {
	wrap := func(err error) error { return &os.PathError{Op: "lock", Path: "x.lock", Err: err} }
	unsupported := append([]error{errors.ErrUnsupported}, unsupportedLockErrors...)
	for _, err := range unsupported {
		if !LockUnsupported(wrap(err)) || !LockUnsupported(err) {
			t.Errorf("%v: not taken as a file system without locks", err)
		}
	}
	for _, err := range []error{nil, os.ErrPermission, wrap(os.ErrPermission), os.ErrNotExist, errors.New("lock held")} {
		if LockUnsupported(err) {
			t.Errorf("%v: taken as a file system without locks", err)
		}
	}
}
