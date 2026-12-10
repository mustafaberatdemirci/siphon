package dl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// noFileLocks makes every destination lock fail as on a file system without
// locks, until the test ends. Tests using it must not run in parallel.
func noFileLocks(t *testing.T) {
	t.Helper()
	unsupported := func(path string) error {
		return &os.PathError{Op: "lock", Path: path, Err: errors.ErrUnsupported}
	}
	savedLock, savedTry := lockFile, tryLockFile
	lockFile = func(_ context.Context, path string) (func(), error) { return nil, unsupported(path) }
	tryLockFile = func(path string) (func(), bool, error) { return nil, false, unsupported(path) }
	t.Cleanup(func() { lockFile, tryLockFile = savedLock, savedTry })
}

// On a folder that takes no file locks (NFS without a lock daemon, some FUSE
// and SMB mounts) downloads go on as before the locks, and the user is told
// once per folder.
func TestDownloadWithoutFileLocks(t *testing.T) {
	noFileLocks(t)
	srv := rangeServer(t, `"v1"`, nil)
	out := tempDir(t)
	var mu sync.Mutex
	var notes []string
	d := &Downloader{Client: srv.Client(), Infof: func(f string, a ...any) {
		mu.Lock()
		notes = append(notes, fmt.Sprintf(f, a...))
		mu.Unlock()
	}}
	for _, name := range []string{"a.bin", "b.bin"} {
		res, err := d.Download(context.Background(), out, testItem(srv.URL+"/data.bin", name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := os.ReadFile(res.Path); err != nil || string(got) != string(payload) {
			t.Fatalf("%s: wrong content, %v", name, err)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "doesn't support file locks") {
		t.Errorf("notes: %q, want one about the missing file locks", notes)
	}
}

// Any other lock failure still stops the download.
func TestDownloadStopsOnOtherLockErrors(t *testing.T) {
	saved := lockFile
	lockFile = func(_ context.Context, path string) (func(), error) {
		return nil, &os.PathError{Op: "lock", Path: path, Err: os.ErrPermission}
	}
	t.Cleanup(func() { lockFile = saved })
	srv := rangeServer(t, `"v1"`, nil)
	out := tempDir(t)
	d := &Downloader{Client: srv.Client()}
	_, err := d.Download(context.Background(), out, testItem(srv.URL+"/data.bin", "a.bin"))
	if err == nil || !strings.Contains(err.Error(), "lock download destination") {
		t.Fatalf("download = %v, want the lock error", err)
	}
	if _, err := os.Stat(filepath.Join(out, "a.bin")); !os.IsNotExist(err) {
		t.Errorf("the file was written without the lock: %v", err)
	}
}

// Without locks a job's own partial files can still be discarded, and another
// source's still can't.
func TestDiscardPartialWithoutFileLocks(t *testing.T) {
	noFileLocks(t)
	out := tempDir(t)
	final := filepath.Join(out, "file.bin")
	part := final + partSuffix
	it := testItem("http://127.0.0.1:1/file.bin", "file.bin")
	if err := saveState(final+stateSuffix, stateFor(it), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, []byte("partial data"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreign := it
	foreign.SourcePage += "/another"
	if err := DiscardPartial(final, foreign); err == nil {
		t.Fatal("discard accepted another source's file")
	}
	if err := DiscardPartial(final, it); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{part, final + stateSuffix} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("partial file remained at %s: %v", path, err)
		}
	}
}
