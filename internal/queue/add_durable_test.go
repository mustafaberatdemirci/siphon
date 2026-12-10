package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

func TestAddDurablePersistsBeforeReturning(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), "queue.json")
	h := newHarness(t, newFakeSite(t, "a.bin"), path, 1)
	n, err := h.e.AddDurable(context.Background(), "file://a.bin", h.out)
	if err != nil || n != 1 {
		t.Fatalf("accept = %d, %v", n, err)
	}
	jobs, err := load(path)
	if err != nil || len(jobs) != 1 || jobs[0].Filename != "a.bin" {
		t.Fatalf("saved jobs = %v, err = %v", jobs, err)
	}
	n, err = h.e.AddDurable(context.Background(), "file://a.bin", h.out)
	if err != nil || n != 1 || len(h.e.Jobs()) != 1 {
		t.Fatalf("repeat = %d, %v, with %d jobs", n, err, len(h.e.Jobs()))
	}
}

func TestAddDurableFailureLeavesQueueAlone(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "queue.json")
	h := newHarness(t, newFakeSite(t, "a.bin", "b.bin"), path, 1)
	if _, err := h.e.AddDurable(context.Background(), "file://a.bin", h.out); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := h.e.AddDurable(ctx, "file://b.bin", h.out); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled accept = %d, %v", n, err)
	}
	if jobs := h.e.Jobs(); len(jobs) != 1 || jobs[0].Filename != "a.bin" {
		t.Fatalf("canceled operation changed queue: %v", jobs)
	}

	blocked := filepath.Join(dir, "blocked")
	failed := newHarness(t, newFakeSite(t, "b.bin"), filepath.Join(blocked, "queue.json"), 1)
	if err := os.WriteFile(blocked, []byte("a regular file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := failed.e.AddDurable(context.Background(), "file://b.bin", failed.out); n != 0 || err == nil {
		t.Fatalf("commit with failed save = %d, %v", n, err)
	}
	if jobs := failed.e.Jobs(); len(jobs) != 0 {
		t.Fatalf("failed operation changed queue: %v", jobs)
	}
}
