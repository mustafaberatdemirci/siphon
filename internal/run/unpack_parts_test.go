package run

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/extract"
	"github.com/mustafaberatdemirci/siphon/internal/site"
)

// stubExtract stands in for unpacking until the test ends and returns the
// first parts it was asked to unpack, in order.
func stubExtract(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var firsts []string
	saved := extractArchive
	extractArchive = func(_ context.Context, first string, _ extract.Options) (string, error) {
		mu.Lock()
		firsts = append(firsts, filepath.Base(first))
		mu.Unlock()
		return filepath.Join(filepath.Dir(first), "unpacked"), nil
	}
	t.Cleanup(func() { extractArchive = saved })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), firsts...)
	}
}

// archiveItems are the items of a link with these file names, served by base.
func archiveItems(base string, names ...string) []site.Item {
	items := make([]site.Item, len(names))
	for i, n := range names {
		items[i] = site.Item{URL: base + "/" + n, SourcePage: "https://fake.test/p/" + n, Filename: n, Size: -1, Index: i}
	}
	return items
}

// unpackRun runs a link's items once with unpacking on and returns the run's
// summary and the errors it reported.
func unpackRun(t *testing.T, out string, r site.Resolver, del bool, setup func(*runCtx)) (Summary, oneResult, []string) {
	t.Helper()
	var mu sync.Mutex
	var errs []string
	rc := newRunCtx(t, out, r, Events{Errorf: func(f string, a ...any) {
		mu.Lock()
		errs = append(errs, fmt.Sprintf(f, a...))
		mu.Unlock()
	}})
	rc.cfg.MaxRetries = 1
	rc.opt.Unpack, rc.opt.UnpackDelete = true, del
	if setup != nil {
		setup(&rc)
	}
	var sum Summary
	res := runURL(context.Background(), rc, &sum)
	mu.Lock()
	defer mu.Unlock()
	return sum, res, errs
}

func hasError(errs []string, want string) bool {
	for _, e := range errs {
		if strings.Contains(e, want) {
			return true
		}
	}
	return false
}

// A set whose part 1 came in an earlier run (the ledger verifies it, so it is
// skipped) and whose part 2 comes now is unpacked once part 2 is there; while
// part 2 is missing it isn't, and the run says which part.
func TestUnpackSetWithAPartFromAnEarlierRun(t *testing.T) {
	unpacked := stubExtract(t)
	var part2Missing atomic.Bool
	part2Missing.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Show.part2.rar" && part2Missing.Load() {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("data of " + r.URL.Path))
	}))
	defer srv.Close()
	out := tempDir(t)
	r := &fakeResolver{items: archiveItems(srv.URL, "Show.part1.rar", "Show.part2.rar")}

	sum, _, errs := unpackRun(t, out, r, true, nil)
	if sum.Done != 1 || len(unpacked()) != 0 {
		t.Fatalf("first run: %+v, unpacked %v; want part 1 only and nothing unpacked", sum, unpacked())
	}
	if !hasError(errs, "Show.part1.rar wasn't unpacked: Show.part2.rar didn't download") {
		t.Errorf("first run didn't say which part is missing: %q", errs)
	}

	part2Missing.Store(false)
	sum, _, errs = unpackRun(t, out, r, true, nil)
	if sum.Done != 1 || sum.Skipped != 1 {
		t.Fatalf("second run: %+v; want part 1 skipped, part 2 downloaded", sum)
	}
	if got := unpacked(); strings.Join(got, " ") != "Show.part1.rar" {
		t.Fatalf("unpacked %v, want the set once from its first part (errors %q)", got, errs)
	}
	// -extract-delete removes every part, the one from the earlier run too.
	for _, n := range []string{"Show.part1.rar", "Show.part2.rar"} {
		if _, err := os.Stat(filepath.Join(out, n)); !os.IsNotExist(err) {
			t.Errorf("%s is still there after unpacking: %v", n, err)
		}
	}
}

// A rerun that finds every part (and a whole archive) already downloaded
// unpacks nothing again and says nothing about it.
func TestUnpackNothingWhenEveryFileWasThere(t *testing.T) {
	unpacked := stubExtract(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data of " + r.URL.Path))
	}))
	defer srv.Close()
	out := tempDir(t)
	r := &fakeResolver{items: archiveItems(srv.URL, "Whole.zip", "Show.part1.rar", "Show.part2.rar")}
	if _, _, errs := unpackRun(t, out, r, false, nil); strings.Join(unpacked(), " ") != "Whole.zip Show.part1.rar" {
		t.Fatalf("first run unpacked %v (errors %q)", unpacked(), errs)
	}
	sum, _, errs := unpackRun(t, out, r, false, nil)
	if sum.Skipped != 3 || len(unpacked()) != 2 || len(errs) != 0 {
		t.Errorf("rerun: %+v, unpacked %v, errors %q; want everything skipped and nothing more", sum, unpacked(), errs)
	}
}

// With -on-quota, a part downloaded in the round the quota stopped and a part
// downloaded in the next round make the set whole: it is unpacked once, after
// the last round.
func TestUnpackSetAcrossQuotaRounds(t *testing.T) {
	unpacked := stubExtract(t)
	marker := filepath.Join(tempDir(t), "quota-open.txt")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Show.part2.rar" {
			if _, err := os.Stat(marker); err != nil {
				http.Error(w, "Bandwidth Limit Exceeded", 509)
				return
			}
		}
		_, _ = w.Write([]byte("data of " + r.URL.Path))
	}))
	defer srv.Close()
	r := &quotaResolver{fakeResolver{items: archiveItems(srv.URL, "Show.part1.rar", "Show.part2.rar")}}
	sum, res, errs := unpackRun(t, tempDir(t), r, false, func(rc *runCtx) {
		rc.inFlight = 1
		rc.opt.OnQuota = `echo switched> "` + marker + `"`
		rc.opt.QuotaRetryDelay = time.Millisecond
	})
	if res.halted || sum.Done != 2 || sum.Skipped != 1 {
		t.Fatalf("rounds: halted %v, %+v", res.halted, sum)
	}
	if got := unpacked(); strings.Join(got, " ") != "Show.part1.rar" {
		t.Errorf("unpacked %v, want the set once (errors %q)", got, errs)
	}
}

// A set the link lists without its first part is not unpacked, and the run
// says why.
func TestUnpackNeedsTheFirstPart(t *testing.T) {
	unpacked := stubExtract(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("data of " + r.URL.Path))
	}))
	defer srv.Close()
	r := &fakeResolver{items: archiveItems(srv.URL, "Show.part2.rar")}
	_, _, errs := unpackRun(t, tempDir(t), r, false, nil)
	if len(unpacked()) != 0 || !hasError(errs, "Show.part2.rar wasn't unpacked: its first part isn't among this link's files") {
		t.Errorf("unpacked %v, errors %q", unpacked(), errs)
	}
}
