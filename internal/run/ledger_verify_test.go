package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/site"
	"github.com/mustafaberatdemirci/siphon/internal/store"
)

const ledgerContent = "recorded file content"

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// recordedFile writes name under out with ledgerContent and returns the item
// and the ledger entry that recorded it, mtime included. The item's address
// answers 404, so an item that isn't skipped fails at once.
func recordedFile(t *testing.T, out, name string) (site.Item, store.Entry) {
	t.Helper()
	path := filepath.Join(out, name)
	if err := os.WriteFile(path, []byte(ledgerContent), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	it := site.Item{URL: srv.URL + "/" + name, SourcePage: "https://fake.test/p/" + name, Filename: name, Size: -1}
	e := store.Entry{
		SourcePage: it.SourcePage, Filename: name, Path: name,
		Size: int64(len(ledgerContent)), SHA256: sha256Hex(ledgerContent), ModTime: fi.ModTime().UnixNano(),
	}
	return it, e
}

// verifyRun records e in out's ledger and runs it through the worker. The
// ledger is returned reopened, as the next run would read it.
func verifyRun(t *testing.T, out string, it site.Item, e store.Entry) (Outcome, *store.Ledger) {
	t.Helper()
	ledger, err := store.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Add(e); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(&fakeResolver{}, site.SiteConfig{Name: "fake"}.WithDefaults(), http.DefaultClient, Events{})
	w.Policy.MaxAttempts = 1
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	o := w.DownloadItem(ctx, out, ledger, it, Events{})
	_ = ledger.Close()
	again, err := store.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	return o, again
}

// A recorded file with its recorded size and modification time is skipped
// without being read: the entry's hash is wrong on purpose, and reading the
// file would have failed it.
func TestLedgerSkipsAnUnchangedFileWithoutReadingIt(t *testing.T) {
	out := tempDir(t)
	it, e := recordedFile(t, out, "a.bin")
	e.SHA256 = sha256Hex("something else")
	if o, _ := verifyRun(t, out, it, e); o.Kind != OutcomeSkipped {
		t.Fatalf("outcome %v (%v), want skipped", o.Kind, o.Err)
	}
}

// A file whose time changed is hashed; when it still matches it is skipped,
// and its entry gets the new time so the next run doesn't read it again.
func TestLedgerRehashesATouchedFileAndRecordsItsTime(t *testing.T) {
	out := tempDir(t)
	it, e := recordedFile(t, out, "a.bin")
	touched := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(out, "a.bin"), touched, touched); err != nil {
		t.Fatal(err)
	}
	o, ledger := verifyRun(t, out, it, e)
	if o.Kind != OutcomeSkipped {
		t.Fatalf("outcome %v (%v), want skipped", o.Kind, o.Err)
	}
	got, ok := ledger.Lookup(it.Dir, it.SourcePage, it.Filename)
	if !ok || got.ModTime != touched.UnixNano() || got.SHA256 != e.SHA256 {
		t.Errorf("entry after the check: %+v, want mtime %d", got, touched.UnixNano())
	}
}

// A file that changed under the same size is not taken as downloaded.
func TestLedgerRefusesAChangedFileOfTheSameSize(t *testing.T) {
	out := tempDir(t)
	it, e := recordedFile(t, out, "a.bin")
	changed := []byte(ledgerContent)
	changed[0] ^= 1
	if err := os.WriteFile(filepath.Join(out, "a.bin"), changed, 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(out, "a.bin"), later, later); err != nil {
		t.Fatal(err)
	}
	if o, _ := verifyRun(t, out, it, e); o.Kind == OutcomeSkipped {
		t.Fatal("a changed file was skipped")
	}
}

// An entry with no hash and no time, as the version before recorded files it
// found already there, is taken on its size as that version did (it used to
// fail as "no checksum recorded"), and gets the file's time.
func TestLedgerTakesAnOldEntryWithoutHashOnItsSize(t *testing.T) {
	out := tempDir(t)
	it, e := recordedFile(t, out, "a.bin")
	mtime := e.ModTime
	e.SHA256, e.ModTime = "", 0
	o, ledger := verifyRun(t, out, it, e)
	if o.Kind != OutcomeSkipped {
		t.Fatalf("outcome %v (%v), want skipped", o.Kind, o.Err)
	}
	if got, _ := ledger.Lookup(it.Dir, it.SourcePage, it.Filename); got.ModTime != mtime {
		t.Errorf("entry after the check: %+v, want mtime %d", got, mtime)
	}
}

// When the site's hash is not the recorded one, the unchanged time doesn't
// settle it: the file is hashed against the site's, as before.
func TestLedgerHashesWhenTheSiteHashChanged(t *testing.T) {
	out := tempDir(t)
	it, e := recordedFile(t, out, "a.bin")
	it.SHA256 = sha256Hex("the site's new file")
	if o, _ := verifyRun(t, out, it, e); o.Kind == OutcomeSkipped {
		t.Fatal("skipped although the site's hash doesn't match the file")
	}
}

// A finished download records the file's modification time.
func TestDownloadRecordsTheFileTime(t *testing.T) {
	out := tempDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(ledgerContent))
	}))
	defer srv.Close()
	ledger, err := store.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	it := site.Item{URL: srv.URL + "/a.bin", SourcePage: "https://fake.test/p/a", Filename: "a.bin", Size: -1}
	w := NewWorker(&fakeResolver{}, site.SiteConfig{Name: "fake"}.WithDefaults(), srv.Client(), Events{})
	if o := w.DownloadItem(context.Background(), out, ledger, it, Events{}); o.Kind != OutcomeDone {
		t.Fatalf("outcome %v (%v)", o.Kind, o.Err)
	}
	fi, err := os.Stat(filepath.Join(out, "a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := ledger.Lookup("", it.SourcePage, "a.bin"); e.ModTime != fi.ModTime().UnixNano() {
		t.Errorf("recorded mtime %d, the file's %d", e.ModTime, fi.ModTime().UnixNano())
	}
}
