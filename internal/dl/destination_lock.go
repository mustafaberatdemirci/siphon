package dl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mustafaberatdemirci/siphon/internal/fsx"
	"github.com/mustafaberatdemirci/siphon/internal/site"
	"golang.org/x/text/unicode/norm"
)

// LockDirName keeps the lock files beside the downloads they protect, so
// different output roots, symlink aliases and processes agree on the lock.
const LockDirName = ".siphon-locks"

// ErrDestinationInUse means another process is using the partial files.
var ErrDestinationInUse = errors.New("another Siphon process is using this destination")

// lockFile and tryLockFile are fsx's; tests replace them.
var (
	lockFile    = fsx.LockFile
	tryLockFile = fsx.TryLockFile
)

// Related names share a lock. A legitimate file named "movie.part" could
// otherwise collide with the partial file of a transfer named "movie".
func destinationLockPath(final string) (string, error) {
	dir, err := lockDirectory(final)
	if err != nil {
		return "", err
	}
	name := norm.NFC.String(strings.ToUpper(filepath.Base(final)))
	for {
		base, _, ok := partialBase(name)
		if !ok {
			break
		}
		name = base
	}
	key := sha256.Sum256([]byte(name))
	return filepath.Join(dir, hex.EncodeToString(key[:])+".lock"), nil
}

func lockDirectory(final string) (string, error) {
	dir := filepath.Join(filepath.Dir(final), LockDirName)
	if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("download lock folder is not a directory: %s", dir)
	}
	return dir, nil
}

func lockDestination(ctx context.Context, final string) (func(), error) {
	path, err := destinationLockPath(final)
	if err != nil {
		return nil, err
	}
	return lockFile(ctx, path)
}

func partialBase(name string) (base, suffix string, ok bool) {
	lower := strings.ToLower(name)
	for _, s := range [...]string{stateSuffix, stateTempSuffix, partSuffix} {
		if strings.HasSuffix(lower, s) {
			return name[:len(name)-len(s)], s, true
		}
	}
	return "", "", false
}

// partialOwner verifies the files in a locked destination before a download
// opens or clears them. An unrecognizable companion file may be an ordinary
// download with a name ending in .part rather than a resumable transfer.
func partialOwner(final string) (State, error) {
	checkpoint := final + stateSuffix
	st, err := readCheckpoint(checkpoint)
	if err != nil && !os.IsNotExist(err) {
		return State{}, err
	}
	hasState := err == nil
	part := final + partSuffix
	fi, err := os.Lstat(part)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return State{}, err
	case !hasState || !fi.Mode().IsRegular():
		return State{}, fmt.Errorf("partial file cannot be identified: %s; move it and retry", part)
	}
	return st, nil
}

func readCheckpoint(path string) (State, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return State{}, err
	}
	if !fi.Mode().IsRegular() {
		return State{}, fmt.Errorf("partial checkpoint is not a regular file: %s", path)
	}
	st, err := readStateFile(path)
	if err != nil {
		return State{}, fmt.Errorf("unreadable partial checkpoint %s; move it and retry: %w", path, err)
	}
	return st, nil
}

// existingPartial checks whether a file with this name is actually part of a
// different download. Call while holding the lock for the name family.
func existingPartial(final string) bool {
	base, _, ok := partialBase(final)
	if !ok {
		return false
	}
	_, err := readCheckpoint(base + stateSuffix)
	return err == nil
}

// DiscardPartial removes a job's partial files if they are idle and can be
// matched to it. A caller's saved final path alone does not establish that
// the files still belong to the same job.
func DiscardPartial(final string, it site.Item) error {
	if _, err := os.Lstat(final + stateSuffix); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	path, err := destinationLockPath(final)
	if err != nil {
		return err
	}
	release, locked, err := tryLockFile(path)
	switch {
	case fsx.LockUnsupported(err):
		// A folder that takes no locks: only the ownership check below.
		release = func() {}
	case err != nil:
		return err
	case !locked:
		return ErrDestinationInUse
	}
	defer release()
	st, err := partialOwner(final)
	if err != nil {
		return err
	}
	if st.ItemKey != itemKey(it) {
		return fmt.Errorf("partial download ownership could not be verified: %s", final)
	}
	if err := resetPartial(final+partSuffix, final+stateSuffix); err != nil {
		return err
	}
	legacyTemp := stateTmpPath(final + stateSuffix)
	if tmp, err := readCheckpoint(legacyTemp); err == nil && tmp.ItemKey == st.ItemKey {
		if err := os.Remove(legacyTemp); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
