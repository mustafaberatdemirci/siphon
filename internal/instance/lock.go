package instance

import "github.com/mustafaberatdemirci/siphon/internal/fsx"

func tryLock(path string) (release func(), got bool, err error) {
	return fsx.TryLockFile(path)
}
