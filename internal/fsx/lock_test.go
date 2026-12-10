package fsx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

func TestFileLockRelease(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), "target.lock")
	releaseFirst, locked, err := TryLockFile(path)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil || !locked {
		t.Fatalf("acquire lock: locked = %v, err = %v", locked, err)
	}
	defer releaseFirst()
	if release, locked, err := TryLockFile(path); locked || err != nil {
		if locked {
			release()
		}
		t.Fatalf("already locked: locked = %v, err = %v", locked, err)
	}
	releaseFirst()
	releaseNext, locked, err := TryLockFile(path)
	if err != nil || !locked {
		t.Fatalf("reacquire lock: locked = %v, err = %v", locked, err)
	}
	defer releaseNext()
	releaseFirst()
	if release, locked, err := TryLockFile(path); locked || err != nil {
		if locked {
			release()
		}
		t.Fatalf("old release affected new holder: locked = %v, err = %v", locked, err)
	}
}

func TestPersistentLockAcrossProcesses(t *testing.T) {
	const helperPath = "SIPHON_FSX_TEST_LOCK_CHILD_PATH"
	if path := os.Getenv(helperPath); path != "" {
		release, err := LockFile(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("locked")
		_, _ = io.Copy(io.Discard, os.Stdin)
		runtime.KeepAlive(release)
		return
	}

	path := filepath.Join(testutil.TempDir(t), "target.lock")
	release, err := LockFile(t.Context(), path)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	release()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPersistentLockAcrossProcesses$")
	cmd.Env = append(os.Environ(), helperPath+"="+path)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if ready, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || ready != "locked\n" {
		t.Fatalf("child lock handshake: %q, %v", ready, err)
	}

	wait, stop := context.WithTimeout(ctx, 3*lockRetryDelay)
	if release, err := LockFile(wait, path); !errors.Is(err, context.DeadlineExceeded) {
		if release != nil {
			release()
		}
		stop()
		t.Fatalf("acquire held lock: %v, want context deadline", err)
	}
	stop()

	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	unlock, err := LockFile(ctx, path)
	if err != nil {
		t.Fatalf("acquire after child exit: %v", err)
	}
	defer unlock()
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("acquisition replaced the persistent lock file")
	}
}
