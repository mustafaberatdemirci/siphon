package server

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// folderLink makes link lead to the folder target: a junction on Windows,
// which needs no privilege, a symbolic link elsewhere.
func folderLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// A folder the page names may not lead out of the download folder through a
// link already in it, though its name stays inside; a link to a folder inside
// is fine.
func TestAddRefusesALinkOutOfTheDownloadFolder(t *testing.T) {
	_, _, ts, out := newTest(t)
	outside := filepath.Join(filepath.Dir(out), "elsewhere")
	inside := filepath.Join(out, "Albums")
	for _, d := range []string{outside, inside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	folderLink(t, outside, filepath.Join(out, "escape"))
	folderLink(t, inside, filepath.Join(out, "shortcut"))
	for folder, want := range map[string]int{
		"escape":        http.StatusBadRequest,
		"escape/2026":   http.StatusBadRequest,
		"shortcut":      http.StatusAccepted,
		"shortcut/2026": http.StatusAccepted,
		"Albums/2026":   http.StatusAccepted,
		"not/made/yet":  http.StatusAccepted,
	} {
		resp, body := do(t, ts, "POST", "/api/add", testToken, `{"links":["https://x/1"],"folder":`+jsonString(folder)+`}`)
		if resp.StatusCode != want {
			t.Errorf("folder %q: %d %v, want %d", folder, resp.StatusCode, body, want)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("something was written outside the download folder: %v", entries)
	}
}
