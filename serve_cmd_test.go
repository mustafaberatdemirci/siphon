package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/mustafaberatdemirci/siphon/internal/instance"
	"github.com/mustafaberatdemirci/siphon/internal/run"
	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

// A serve started on a data folder another serve holds exits before it reads
// or writes anything there: no token is made, and a queue file it can't read
// is not set aside (the running serve owns it).
func TestServeLeavesADataFolderInUseAlone(t *testing.T) {
	data, out := testutil.TempDir(t), testutil.TempDir(t)
	queueFile := filepath.Join(data, "queue.json")
	garbage := []byte("{not a queue")
	if err := os.WriteFile(queueFile, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	release, running := instance.Claim(data, instance.Handlers{})
	if running {
		t.Fatal("the test couldn't hold the data folder")
	}
	defer release()
	t.Setenv("SIPHON_TOKEN", "")

	if code := runServe([]string{"-data", data, "-out", out, "-addr", "127.0.0.1:0"}); code != run.ExitUsage {
		t.Fatalf("exit code %d, want %d", code, run.ExitUsage)
	}
	if got, err := os.ReadFile(queueFile); err != nil || !bytes.Equal(got, garbage) {
		t.Errorf("queue.json changed: %q, %v", got, err)
	}
	entries, err := os.ReadDir(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch e.Name() {
		case "queue.json", "instance.lock", "instance.port":
		default:
			t.Errorf("the refused serve wrote %s", e.Name())
		}
	}
}

// A serve that fails after taking the data folder lets it go: the next one
// starts.
func TestServeReleasesTheDataFolderWhenItFails(t *testing.T) {
	for _, args := range [][]string{
		{"-addr", "127.0.0.1:not-a-port"},
		{"-addr", "127.0.0.1:not-a-port", "-c", "missing-sites.toml"},
	} {
		data, out := testutil.TempDir(t), testutil.TempDir(t)
		t.Setenv("SIPHON_TOKEN", "test-token")
		if code := runServe(append([]string{"-data", data, "-out", out}, args...)); code != run.ExitUsage {
			t.Fatalf("%v: exit code %d, want %d", args, code, run.ExitUsage)
		}
		release, running := instance.Claim(data, instance.Handlers{})
		release()
		if running {
			t.Errorf("%v: the failed serve kept the data folder", args)
		}
	}
}
