package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/test"

	"github.com/mustafaberatdemirci/siphon/internal/queue"
	"github.com/mustafaberatdemirci/siphon/internal/site"
	"github.com/mustafaberatdemirci/siphon/internal/testutil"
)

// newCaptureQueue is the Download tab over an engine with a queue file, which
// a browser download needs before it is confirmed, saving into a test folder.
func newCaptureQueue(t *testing.T, names ...string) (*queueTab, *queue.Engine, string) {
	t.Helper()
	autoRefresh = false
	t.Cleanup(func() { autoRefresh = true })
	a := test.NewTempApp(t)
	vm := newViewModel()
	eng, err := queue.New(queue.Options{
		StatePath: filepath.Join(testutil.TempDir(t), "queue.json"),
		Resolvers: []site.Resolver{listResolver{names: names}},
		Configs:   []site.SiteConfig{site.SiteConfig{Name: "list"}.WithDefaults()},
		OnChange:  vm.Apply,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := test.NewTempWindow(t, container.NewStack())
	q, view := newQueueTab(w, a.Preferences(), eng, vm, nil)
	w.SetContent(view)
	w.Resize(fyne.NewSize(1000, 700))
	out := testutil.TempDir(t)
	a.Preferences().SetString(prefOutDir, out)
	return q, eng, out
}

// answerCapture answers the browser download's question with ok as soon as
// it is asked; the dialog itself is still made and shown. It returns how many
// overlays were open when the question came.
func answerCapture(t *testing.T, q *queueTab, ok bool) *int {
	t.Helper()
	open := -1
	saved := newCaptureDialog
	newCaptureDialog = func(title, confirm, dismiss string, content fyne.CanvasObject, answer func(bool), parent fyne.Window) *dialog.ConfirmDialog {
		open = len(q.win.Canvas().Overlays().List())
		d := saved(title, confirm, dismiss, content, answer, parent)
		answer(ok)
		return d
	}
	t.Cleanup(func() { newCaptureDialog = saved })
	return &open
}

// A browser download is asked about even while another dialog is open: the
// clipboard watch opens the Add dialog by itself, and the download used to be
// turned down then before the user saw anything.
func TestCaptureAsksOverAnOpenDialog(t *testing.T) {
	q, eng, out := newCaptureQueue(t, "a.bin", "b.bin")
	q.receiveLinks([]string{"https://list.test/other"}) // the Add dialog, as the clipboard watch opens it
	asked := answerCapture(t, q, true)
	n, err := q.captureDownload(context.Background(), "https://list.test/album")
	if err != nil || n != 2 {
		t.Fatalf("capture = %d, %v; want 2 jobs saved", n, err)
	}
	if *asked != 1 {
		t.Errorf("asked with %d overlays open, want the Add dialog's 1", *asked)
	}
	if got := len(q.win.Canvas().Overlays().List()); got != 2 {
		t.Errorf("%d overlays: the question wasn't shown over the Add dialog", got)
	}
	saved := 0
	for _, j := range eng.Jobs() {
		if j.OutDir == out {
			saved++
		}
	}
	if saved != 2 {
		t.Errorf("%d jobs saved into %s, want 2", saved, out)
	}
}

// The user's no says so, so the browser can tell it apart from a failure.
func TestCaptureCanceledByTheUser(t *testing.T) {
	q, eng, _ := newCaptureQueue(t, "a.bin")
	answerCapture(t, q, false)
	before := len(eng.Jobs())
	n, err := q.captureDownload(context.Background(), "https://list.test/album")
	if n != 0 || !errors.Is(err, errCaptureCanceled) {
		t.Fatalf("capture = %d, %v; want the cancel", n, err)
	}
	if len(eng.Jobs()) != before {
		t.Error("a canceled download was queued")
	}
}
