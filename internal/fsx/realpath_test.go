package fsx

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

// symlink makes link point at target, or skips the test where links need a
// privilege the test doesn't have (Windows without Developer Mode).
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("can't make a symbolic link here: %v", err)
	}
}

// junction makes a Windows junction at link pointing at target. Unlike a
// symbolic link it needs no privilege.
func junction(t *testing.T, target, link string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
}

// dirs is a download root with a folder inside and a folder outside it.
func dirs(t *testing.T) (root, inside, outside string) {
	t.Helper()
	base := testutil.TempDir(t)
	root = filepath.Join(base, "root")
	inside = filepath.Join(root, "inside")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, inside, outside
}

func checkInside(t *testing.T, root string, want map[string]bool) {
	t.Helper()
	for p, w := range want {
		got, err := Inside(root, p)
		if err != nil {
			t.Errorf("Inside(%s): %v", p, err)
		} else if got != w {
			t.Errorf("Inside(%s) = %v, want %v", p, got, w)
		}
	}
}

func TestInsidePlainFolders(t *testing.T) {
	root, inside, outside := dirs(t)
	checkInside(t, root, map[string]bool{
		root:                                 true,
		inside:                               true,
		filepath.Join(inside, "new", "deep"): true, // not made yet
		filepath.Join(root, "new"):           true,
		outside:                              false,
		filepath.Join(outside, "new"):        false,
		filepath.Join(root, "..", "outside"): false,
		filepath.Dir(root):                   false,
	})
}

// A symbolic link inside the root that leads out of it doesn't make a folder
// inside, nor does anything under it; one that leads to a folder inside does.
func TestInsideFollowsSymbolicLinks(t *testing.T) {
	root, inside, outside := dirs(t)
	symlink(t, outside, filepath.Join(root, "out"))
	symlink(t, inside, filepath.Join(root, "in"))
	checkInside(t, root, map[string]bool{
		filepath.Join(root, "out"):        false,
		filepath.Join(root, "out", "new"): false,
		filepath.Join(root, "in"):         true,
		filepath.Join(root, "in", "new"):  true,
	})
	// The root itself reached through a link is still the root.
	alias := filepath.Join(filepath.Dir(root), "alias")
	symlink(t, root, alias)
	checkInside(t, alias, map[string]bool{
		filepath.Join(alias, "inside"): true,
		filepath.Join(alias, "out"):    false,
	})
	if _, err := Inside(root, filepath.Join(root, "dangling")); err != nil {
		t.Fatalf("a missing folder is not an error: %v", err)
	}
	symlink(t, filepath.Join(outside, "gone"), filepath.Join(root, "broken"))
	if ok, err := Inside(root, filepath.Join(root, "broken", "x")); ok || err == nil {
		t.Errorf("a link that leads nowhere: %v, %v; want an error", ok, err)
	}
}

// Windows junctions need no privilege, so anyone who can write into the
// download folder can make one; filepath.EvalSymlinks doesn't follow them.
func TestInsideFollowsJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows'")
	}
	root, inside, outside := dirs(t)
	junction(t, outside, filepath.Join(root, "out"))
	junction(t, inside, filepath.Join(root, "in"))
	checkInside(t, root, map[string]bool{
		filepath.Join(root, "out"):        false,
		filepath.Join(root, "out", "new"): false,
		filepath.Join(root, "in"):         true,
		filepath.Join(root, "in", "new"):  true,
	})
	real, err := RealPath(filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := RealPath(outside)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(real, want) || strings.HasPrefix(real, `\\?\`) {
		t.Errorf("RealPath of the junction = %q, want %q", real, want)
	}
	// The same check in other letters' case: Windows' names ignore it.
	checkInside(t, strings.ToUpper(root), map[string]bool{strings.ToLower(filepath.Join(root, "in", "new")): true})
}
