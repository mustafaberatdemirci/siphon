package main

import (
	"strings"
	"sync"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/queue"
	"github.com/mustafaberatdemirci/siphon/internal/site"
)

// viewModel is the queue as it is shown on screen. The engine's events flow
// in here; the UI reads from here. One direction between them: the model
// doesn't know about the UI.
//
// Why separate: Fyne widgets are tedious objects to test. Decisions such as
// row texts, percentages, speed and summary live here in pure functions and
// are tested without a window.
type viewModel struct {
	mu    sync.Mutex
	order []string
	jobs  map[string]queue.Job
	speed map[string]*speedo
	rate  map[string]float64
	// moved is when a running job's bytes last grew; one whose bytes stop
	// coming loses its rate (Tick).
	moved map[string]time.Time
	dirty bool

	// notice is the result of an action ("Could not add: …", "Could not open
	// the folder: …"). It isn't written straight to the status line;
	// StatusLine combines it with the summary.
	notice   string
	noticeAt time.Time

	// hold is why the queue doesn't start downloads now (outside the
	// download hours); "" for none. It leads the status line while it lasts.
	hold string

	// batch is what finished since the queue last had nothing to do
	// (TakeFinishedBatch).
	batch finishedBatch
}

// finishedBatch counts downloads that ended while the queue was busy.
type finishedBatch struct {
	done, failed int
	bytes        int64
}

// noticeTTL: with a non-empty queue the notice gives way to the summary
// after this long. With an empty queue there's nothing else to show, so the
// notice stays.
const noticeTTL = 30 * time.Second

// staleAfter: a running job that got no bytes for this long shows no rate and
// no time left. Downloads report progress about every 250 ms while bytes come.
const staleAfter = 5 * time.Second

func newViewModel() *viewModel {
	return &viewModel{
		jobs:  map[string]queue.Job{},
		speed: map[string]*speedo{},
		rate:  map[string]float64{},
		moved: map[string]time.Time{},
	}
}

// Apply processes a single job update coming from the engine.
func (vm *viewModel) Apply(j queue.Job) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	vm.apply(j, time.Now())
}

func (vm *viewModel) apply(j queue.Job, now time.Time) {
	prev, known := vm.jobs[j.ID]
	if !known {
		vm.order = append(vm.order, j.ID)
	}
	vm.jobs[j.ID] = j
	// Only an end seen happening counts: jobs loaded from the queue file
	// arrive unknown, already finished.
	if known && prev.State != j.State {
		switch j.State {
		case queue.StateDone:
			vm.batch.done++
			vm.batch.bytes += j.Done
		case queue.StateFailed, queue.StateStopped:
			vm.batch.failed++
		}
	}
	switch j.State {
	case queue.StateRunning:
		sp := vm.speed[j.ID]
		if sp == nil {
			sp = &speedo{}
			vm.speed[j.ID] = sp
		}
		// An event that moved no bytes (the connection count changed) is not
		// a speed sample: taking it as one pulled the rate down by a third
		// whenever a connection joined or left.
		if known && prev.State == queue.StateRunning && prev.Done == j.Done {
			break
		}
		vm.rate[j.ID] = sp.update(j.Done, now)
		vm.moved[j.ID] = now
	default:
		// A stopped job has no speed; rather than writing "0 B/s" nothing is written.
		delete(vm.speed, j.ID)
		delete(vm.rate, j.ID)
		delete(vm.moved, j.ID)
	}
	vm.dirty = true
}

// Tick takes the rate away from running jobs whose bytes stopped coming. With
// no progress events nothing redraws their rows, and a stalled download kept
// showing its last rate and time left. The refresh loop calls it.
func (vm *viewModel) Tick(now time.Time) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	for id, r := range vm.rate {
		if r > 0 && now.Sub(vm.moved[id]) > staleAfter {
			vm.rate[id] = 0
			vm.speed[id] = &speedo{} // measured afresh when bytes come again
			vm.dirty = true
		}
	}
}

// Replace syncs the list with the engine's full copy. Removing and clearing
// produce no events, so it is called after them.
func (vm *viewModel) Replace(jobs []queue.Job) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	seen := map[string]bool{}
	vm.order = vm.order[:0]
	for _, j := range jobs {
		seen[j.ID] = true
		old, known := vm.jobs[j.ID]
		if known {
			vm.order = append(vm.order, j.ID) // apply adds IDs it hasn't seen yet
		}
		if known && old.State == queue.StateRunning && j.State == queue.StateRunning {
			// Keep the speed measurement; only refresh the data.
			vm.jobs[j.ID] = j
			continue
		}
		vm.apply(j, time.Now())
	}
	for id := range vm.jobs {
		if !seen[id] {
			delete(vm.jobs, id)
			delete(vm.speed, id)
			delete(vm.rate, id)
			delete(vm.moved, id)
		}
	}
	vm.dirty = true
}

// TakeDirty reads and resets the "changed" flag. The UI asks for it
// periodically and only draws when something changed; drawing per event
// meant hundreds of refreshes per second with 20 parallel downloads.
func (vm *viewModel) TakeDirty() bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	d := vm.dirty
	vm.dirty = false
	return d
}

// row is what a single row needs for drawing.
type row struct {
	Job  queue.Job
	Rate float64
}

func (vm *viewModel) Len() int {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return len(vm.order)
}

func (vm *viewModel) Row(i int) (row, bool) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if i < 0 || i >= len(vm.order) {
		return row{}, false
	}
	id := vm.order[i]
	return row{Job: vm.jobs[id], Rate: vm.rate[id]}, true
}

// QuotaBanner is the text of the warning banner above the list; "" if no job
// waits for quota. It is the one place that doesn't depend on notifications
// and catches the eye when the window opens.
func (vm *viewModel) QuotaBanner() string {
	return vm.quotaBanner(time.Now())
}

func (vm *viewModel) quotaBanner(now time.Time) string {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	var n int
	var siteName string
	var earliest time.Time
	for _, id := range vm.order {
		j := vm.jobs[id]
		if j.State != queue.StateWaiting {
			continue
		}
		n++
		siteName = j.Site
		if !j.RetryAt.IsZero() && (earliest.IsZero() || j.RetryAt.Before(earliest)) {
			earliest = j.RetryAt
		}
	}
	if n == 0 {
		return ""
	}
	when := ""
	if !earliest.IsZero() && earliest.After(now) {
		when = Tf("; if you don't, they'll be retried automatically at %s (in %s)",
			earliest.Local().Format("15:04"), site.FormatWait(earliest.Sub(now)))
	}
	return Tf("%s quota exceeded — %d files waiting. Switch your VPN location; downloads resume by themselves once it changes%s.",
		siteName, n, when)
}

func (vm *viewModel) Rows() []row {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	out := make([]row, 0, len(vm.order))
	for _, id := range vm.order {
		out = append(out, row{Job: vm.jobs[id], Rate: vm.rate[id]})
	}
	return out
}

// Notify puts an action's result on the status line and asks for a redraw.
//
// MEASURED: when an action wrote "Could not add: …" and changed the model,
// the refresh loop overwrote the line with the summary ("Queue is empty…")
// 150 ms later; the user never got to see why the mega folder wasn't added.
// The notice now lives in the model and is rewritten on every draw.
func (vm *viewModel) Notify(msg string) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	vm.notice = msg
	vm.noticeAt = time.Now()
	vm.dirty = true
}

// StatusLine is the whole bottom status line: the notice (if any and fresh) and the summary.
func (vm *viewModel) StatusLine() string {
	return vm.statusLine(time.Now())
}

func (vm *viewModel) statusLine(now time.Time) string {
	summary := vm.Summary()
	vm.mu.Lock()
	notice, at, empty, hold := vm.notice, vm.noticeAt, len(vm.order) == 0, vm.hold
	vm.mu.Unlock()
	if hold != "" {
		summary = hold + "  ·  " + summary
	}
	if notice == "" {
		return summary
	}
	if empty {
		return notice
	}
	if now.Sub(at) > noticeTTL {
		return summary
	}
	return notice + "  ·  " + summary
}

// Summary is the queue's summary: "2 active · 5 queued · 12 done · 24.3 MB/s".
func (vm *viewModel) Summary() string {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if len(vm.order) == 0 {
		return T("The queue is empty. Press Add links, or Ctrl+V to paste links.")
	}
	var active, queued, waiting, paused, done, failed int
	var total float64
	for _, id := range vm.order {
		j := vm.jobs[id]
		switch j.State {
		case queue.StateRunning:
			active++
			total += vm.rate[id]
		case queue.StateQueued:
			queued++
		case queue.StatePaused, queue.StateStopped:
			paused++
		case queue.StateWaiting:
			waiting++
		case queue.StateDone, queue.StateSkipped:
			done++
		case queue.StateFailed:
			failed++
		}
	}
	var parts []string
	if active > 0 {
		parts = append(parts, Tf("%d active", active))
	}
	if queued > 0 {
		parts = append(parts, Tf("%d queued", queued))
	}
	if waiting > 0 {
		parts = append(parts, Tf("%d waiting for quota", waiting))
	}
	if paused > 0 {
		parts = append(parts, Tf("%d paused", paused))
	}
	if failed > 0 {
		parts = append(parts, Tf("%d failed", failed))
	}
	if done > 0 {
		parts = append(parts, Tf("%d done", done))
	}
	if r := humanRate(total); r != "" {
		parts = append(parts, r)
	}
	return strings.Join(parts, "  ·  ")
}

// --- Row formatting (pure) ---

// waitingMeta is the row of a job waiting for quota: when it will be retried
// by itself and what the user can do. The time is written ABSOLUTE ("at
// 20:31"): the list is only drawn on changes, so a countdown would stay frozen.
func waitingMeta(j queue.Job, now time.Time) string {
	if j.RetryAt.IsZero() {
		return T("Quota exceeded  ·  resume to try now")
	}
	left := j.RetryAt.Sub(now)
	if left < time.Minute {
		return T("Quota exceeded  ·  retrying shortly")
	}
	return Tf("Quota exceeded  ·  resumes when the VPN changes or at %s (%s)  ·  resume to try now",
		j.RetryAt.Local().Format("15:04"), site.FormatWait(left))
}

// quotaHoldMessage is the body of the quota notification: what happened, what can be done.
func quotaHoldMessage(retryAt, now time.Time) string {
	if retryAt.IsZero() || retryAt.Before(now) {
		return T("If you switch VPN server, downloads resume by themselves.")
	}
	return Tf("If you switch VPN server, downloads resume by themselves; otherwise they'll be retried at %s (in %s).",
		retryAt.Local().Format("15:04"), site.FormatWait(retryAt.Sub(now)))
}

// segmentsNotice explains a new "Connections per file" choice: the number is a
// request, and sites whose ceiling is lower are named so the user isn't left
// wondering why a row shows fewer.
func segmentsNotice(n int, ceilings []queue.SiteCeiling) string {
	var capped []string
	for _, c := range ceilings {
		if c.Max < n {
			capped = append(capped, Tf("%d on %s", c.Max, c.Site))
		}
	}
	if len(capped) == 0 {
		return Tf("Connections per file: %d.", n)
	}
	return Tf("Connections per file: %d (site limits: %s). Each row shows what its download really gets.",
		n, strings.Join(capped, ", "))
}

// Unfinished counts the jobs "Cancel all" would take out of the queue, and
// the bytes already downloaded for them.
func (vm *viewModel) Unfinished() (n int, partial int64) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	for _, id := range vm.order {
		if j := vm.jobs[id]; !j.State.Finished() {
			n++
			partial += j.Done
		}
	}
	return n, partial
}

// rowProgress is the progress between 0 and 1; 0 if the size is unknown (the
// bar doesn't make things up).
func rowProgress(j queue.Job) float64 {
	switch j.State {
	case queue.StateDone, queue.StateSkipped:
		return 1
	}
	if j.Size <= 0 {
		return 0
	}
	p := float64(j.Done) / float64(j.Size)
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// rowAction is what can be done to a job: the toolbar's and the row menu's
// Resume and Pause act on the jobs whose action matches.
type rowAction int

const (
	actionNone rowAction = iota
	actionPause
	actionResume
)

func actionFor(s queue.State) rowAction {
	switch s {
	case queue.StateRunning, queue.StateQueued:
		return actionPause
	case queue.StatePaused, queue.StateFailed, queue.StateStopped, queue.StateWaiting:
		return actionResume
	}
	return actionNone
}

// TakeFinishedBatch returns what finished, once the queue has nothing left
// to do (no job running or queued) after downloads ended; the count starts
// over then. A job waiting for its quota doesn't keep the batch open: that
// can take hours.
func (vm *viewModel) TakeFinishedBatch() (finishedBatch, bool) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if vm.batch.done+vm.batch.failed == 0 {
		return finishedBatch{}, false
	}
	for _, j := range vm.jobs {
		if j.State == queue.StateRunning || j.State == queue.StateQueued {
			return finishedBatch{}, false
		}
	}
	b := vm.batch
	vm.batch = finishedBatch{}
	return b, true
}

// SetHold sets why the queue doesn't start downloads now; "" for none.
func (vm *viewModel) SetHold(msg string) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if vm.hold != msg {
		vm.hold = msg
		vm.dirty = true
	}
}

// Busy reports whether a download is running or queued.
func (vm *viewModel) Busy() bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	for _, j := range vm.jobs {
		if j.State == queue.StateRunning || j.State == queue.StateQueued {
			return true
		}
	}
	return false
}
