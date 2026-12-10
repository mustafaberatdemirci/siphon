package dl

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDownloadsInSeparateProcessesProtectPartial(t *testing.T) {
	var resumed atomic.Bool
	var otherRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		switch r.URL.Path {
		case "/original":
			if r.Header.Get("Range") == "" {
				w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				_, _ = w.Write(payload[:16000])
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			resumed.Store(true)
		case "/other":
			otherRequests.Add(1)
		}
		http.ServeContent(w, r, "response.bin", time.Time{}, bytes.NewReader(payload))
	}))
	t.Cleanup(srv.Close)
	out := tempDir(t)
	original := startDestinationWorker(t, out, srv.URL+"/original", "same.bin")
	other := startDestinationWorker(t, out, srv.URL+"/other", "same.bin")

	original.begin(t)
	checkpoint := filepath.Join(out, "same.bin"+stateSuffix)
	deadline := time.Now().Add(15 * time.Second)
	for loadState(checkpoint).Offset == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first worker never saved partial progress")
		}
		time.Sleep(20 * time.Millisecond)
	}
	other.begin(t)
	free := startDestinationWorker(t, out, srv.URL+"/free", "independent.bin")
	free.begin(t)
	free.wait(t, "")
	select {
	case <-other.done:
		t.Fatalf("the other worker exited while the original held its lock: %s", &other.output)
	default:
	}

	// A crash releases the lock. The peer planned its path before the
	// checkpoint existed and must recheck ownership before touching it.
	if err := original.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-original.done
	other.wait(t, "partial download from a different source")
	if otherRequests.Load() != 0 {
		t.Fatal("another source opened the first worker's transfer")
	}

	restarted := startDestinationWorker(t, out, srv.URL+"/original", "same.bin")
	restarted.begin(t)
	restarted.wait(t, "")
	got, err := os.ReadFile(filepath.Join(out, "same.bin"))
	if err != nil || !bytes.Equal(got, payload) || !resumed.Load() {
		t.Fatalf("restarted transfer did not resume correctly: %v", err)
	}
}

func TestDownloadPreservesAnOrdinaryPartFile(t *testing.T) {
	out := tempDir(t)
	part := filepath.Join(out, "movie"+partSuffix)
	const content = "an ordinary file ending in .part"
	if err := os.WriteFile(part, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Downloader{}
	it := testItem("http://127.0.0.1:1/movie", "movie")
	if _, err := d.Download(context.Background(), out, it); err == nil || !strings.Contains(err.Error(), "partial file cannot be identified") {
		t.Fatalf("download with an occupied companion path = %v", err)
	}
	if got, err := os.ReadFile(part); err != nil || string(got) != content {
		t.Fatalf("the existing file changed: %q, %v", got, err)
	}
}

func TestCheckpointReservesAnAbsentPartialPath(t *testing.T) {
	out := tempDir(t)
	srv := rangeServer(t, `"v1"`, nil)
	base := filepath.Join(out, "movie")
	original := testItem(srv.URL+"/data.bin", "movie")
	if err := saveState(base+stateSuffix, stateFor(original), nil); err != nil {
		t.Fatal(err)
	}
	d := &Downloader{Client: srv.Client()}
	other := testItem(srv.URL+"/data.bin", "movie.part")
	if _, err := d.Download(context.Background(), out, other); err == nil || !strings.Contains(err.Error(), "part of another download") {
		t.Fatalf("download over a reserved partial path = %v", err)
	}
	if _, err := os.Stat(base + partSuffix); !os.IsNotExist(err) {
		t.Fatalf("unexpected file in the reserved path: %v", err)
	}
}

func TestDownloadPreservesAnOrdinaryCheckpointNamedFile(t *testing.T) {
	out := tempDir(t)
	path := filepath.Join(out, "movie"+stateSuffix)
	const data = `{"offset":0,"title":"ordinary JSON file"}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Downloader{}
	it := testItem("http://127.0.0.1:1/movie", "movie")
	if _, err := d.Download(context.Background(), out, it); err == nil || !strings.Contains(err.Error(), "invalid partial download checkpoint") {
		t.Fatalf("download with an occupied checkpoint path = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != data {
		t.Fatalf("the existing JSON file changed: %q, %v", got, err)
	}
}

func TestDiscardPartialRequiresAnIdleOwnedDestination(t *testing.T) {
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
	release, err := lockDestination(context.Background(), final)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := DiscardPartial(final, it); !errors.Is(err, ErrDestinationInUse) {
		t.Fatalf("discard while locked = %v", err)
	}
	release()
	foreign := it
	foreign.SourcePage += "/another"
	if err := DiscardPartial(final, foreign); err == nil {
		t.Fatal("discard accepted another source's file")
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatal(err)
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

func TestDestinationWorker(t *testing.T) {
	out := os.Getenv("SIPHON_TEST_LOCK_DIR")
	if out == "" {
		t.Skip("subprocess fixture")
	}
	url := os.Getenv("SIPHON_TEST_LOCK_URL")
	it := testItem(url, os.Getenv("SIPHON_TEST_LOCK_NAME"))
	it.SourcePage = url
	d := &Downloader{}
	if _, err := d.Plan(out, it); err != nil {
		t.Fatal(err)
	}
	fmt.Println("planned")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := d.Download(ctx, out, it); err != nil {
		t.Fatal(err)
	}
}

type destinationWorker struct {
	cmd     *exec.Cmd
	start   io.WriteCloser
	done    chan struct{}
	output  bytes.Buffer
	waitErr error
}

func startDestinationWorker(t *testing.T, out, url, name string) *destinationWorker {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDestinationWorker$")
	cmd.Env = append(os.Environ(), "SIPHON_TEST_LOCK_DIR="+out, "SIPHON_TEST_LOCK_URL="+url, "SIPHON_TEST_LOCK_NAME="+name)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := &destinationWorker{cmd: cmd, start: stdin, done: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-w.done:
		default:
			_ = cmd.Process.Kill()
			<-w.done
		}
	})
	planned := make(chan struct{})
	go func() {
		r := bufio.NewReader(stdout)
		if line, _ := r.ReadString('\n'); strings.TrimSpace(line) == "planned" {
			close(planned)
		} else {
			w.output.WriteString(line)
		}
		_, _ = io.Copy(&w.output, r)
		w.waitErr = cmd.Wait()
		close(w.done)
	}()
	select {
	case <-planned:
	case <-w.done:
		t.Fatalf("worker quit before planning: %v\n%s", w.waitErr, &w.output)
	case <-time.After(15 * time.Second):
		t.Fatal("worker did not report its planned destination")
	}
	return w
}

func (w *destinationWorker) begin(t *testing.T) {
	t.Helper()
	if err := w.start.Close(); err != nil {
		t.Fatal(err)
	}
}

func (w *destinationWorker) wait(t *testing.T, wantError string) {
	t.Helper()
	select {
	case <-w.done:
	case <-time.After(20 * time.Second):
		t.Fatal("worker did not exit")
	}
	ok := w.waitErr == nil
	if wantError != "" {
		ok = w.waitErr != nil && strings.Contains(w.output.String(), wantError)
	}
	if !ok {
		t.Fatalf("worker exit = %v\n%s", w.waitErr, &w.output)
	}
}
