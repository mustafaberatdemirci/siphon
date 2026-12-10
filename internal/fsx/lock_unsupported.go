//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package fsx

import (
	"errors"
	"os"
)

// unsupportedLockErrors is empty: tryLockHandle says errors.ErrUnsupported.
var unsupportedLockErrors []error

func tryLockHandle(*os.File) (func(), error) {
	return nil, errors.ErrUnsupported
}
