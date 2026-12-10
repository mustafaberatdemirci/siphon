package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

func TestRenameMovesTheFile(t *testing.T) {
	dir := testutil.TempDir(t)
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.WriteFile(a, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Rename(a, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(b); string(got) != "x" {
		t.Errorf("b holds %q", got)
	}
}

func TestRenameNoReplaceKeepsAnOccupiedPath(t *testing.T) {
	dir := filepath.Join(testutil.TempDir(t), strings.Repeat("a", 150), strings.Repeat("b", 150))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src, taken, vacant := filepath.Join(dir, "source"), filepath.Join(dir, "taken"), filepath.Join(dir, "vacant")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taken, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RenameNoReplace(src, taken); !errors.Is(err, os.ErrExist) {
		t.Fatalf("rename over a file: %v, want os.ErrExist", err)
	}
	if got, err := os.ReadFile(taken); err != nil || string(got) != "old" {
		t.Fatalf("existing file = %q, err = %v", got, err)
	}
	if err := RenameNoReplace(src, vacant); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(vacant); err != nil || string(got) != "new" {
		t.Fatalf("published file = %q, err = %v", got, err)
	}
	if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file is still in place: %v", err)
	}

	fromDir, takenDir := filepath.Join(dir, "source-dir"), filepath.Join(dir, "taken-dir")
	for _, path := range []string{fromDir, takenDir} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := RenameNoReplace(fromDir, takenDir); !errors.Is(err, os.ErrExist) {
		t.Fatalf("rename over an empty directory: %v, want os.ErrExist", err)
	}
	if _, err := os.Stat(fromDir); err != nil {
		t.Fatalf("staged directory was moved: %v", err)
	}
}

// A missing file is no reason to wait.
func TestRenameGivesUpAtOnceOnOtherErrors(t *testing.T) {
	start := time.Now()
	err := Rename(filepath.Join(testutil.TempDir(t), "missing"), filepath.Join(testutil.TempDir(t), "x"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("waited %v for a file that isn't there", d)
	}
}

// What an antivirus does: it holds the target open for a moment. A plain
// rename fails; Rename waits for it to let go.
func TestRenameWaitsForAnotherProgram(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("an open file stops a rename only on Windows")
	}
	dir := testutil.TempDir(t)
	src, dst := filepath.Join(dir, "x.part"), filepath.Join(dir, "x.bin")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(dst) // Go opens without FILE_SHARE_DELETE
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src, dst); err == nil {
		held.Close()
		t.Skip("this system renames over an open file; nothing to wait for")
	} else if !transient(err) {
		held.Close()
		t.Fatalf("the refusal isn't recognized: %v", err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		held.Close()
	}()
	if err := Rename(src, dst); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Errorf("dst holds %q", got)
	}
}
