package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/dl"
	snet "github.com/mustafaberatdemirci/siphon/internal/net"
	"github.com/mustafaberatdemirci/siphon/internal/site"
	"github.com/mustafaberatdemirci/siphon/internal/store"
)

// Worker holds the download components for a single site together: the
// downloader, the per-host concurrency limit and the retry policy.
//
// Why a separate type: there are two callers. The command line does a batch
// run (resolve a URL, download its items, done); the window drives a
// persistent queue (items start, pause and resume one by one). Both MUST
// download a single item the SAME way: ledger check, host limit, policy,
// ledger write. If this logic lived in two places it would drift apart over time.
type Worker struct {
	Resolver site.Resolver
	Cfg      site.SiteConfig
	Down     *dl.Downloader
	Limiter  *snet.HostLimiter
	Policy   snet.Policy
}

// NewWorker builds a worker, wiring the resolver's optional interfaces into the downloader.
//
// The downloads go through the site's own client when it has one (its DNS
// and proxy, see SetupWith), client otherwise.
func NewWorker(r site.Resolver, cfg site.SiteConfig, client *http.Client, ev Events) *Worker {
	if cfg.HTTPClient != nil {
		client = cfg.HTTPClient
	}
	down := &dl.Downloader{
		Client:      client,
		Logf:        ev.Debugf,
		Infof:       ev.Infof,
		Reresolve:   r.ResolveOne,
		UserAgent:   cfg.UserAgent,
		Progress:    ev.Progress,
		Connections: ev.Connections,
	}
	// If the resolver can interpret 403 in a site-specific way, wire it into
	// the downloader; otherwise every 403 counts as "signed URL expired" and
	// the rate limit deepens.
	if c, ok := r.(site.StatusClassifier); ok {
		down.Classify = c.ClassifyStatus
	}
	// If the URL must be prepared just before the request (a time-limited
	// signature on bunkr), it is wired into the downloader.
	if p, ok := r.(site.URLPreparer); ok {
		down.PrepareURL = p.PrepareURL
	}
	// If the body must be decoded before it is written to disk (mega: AES-CTR).
	if dec, ok := r.(site.StreamDecoder); ok {
		down.Decode = dec.DecodeStream
	}
	// If every range can be decoded on its own (mega: AES-CTR), a decoded file
	// can be fetched over several connections too.
	if rd, ok := r.(site.RangeDecoder); ok {
		down.DecodeRange = rd.DecodeRange
		down.NewVerifier = rd.NewVerifier
	}
	// bunkr can return a maintenance placeholder with 200; the status code
	// isn't a sufficient signal.
	if v, ok := r.(site.ResponseValidator); ok {
		down.Validate = v.ValidateResponse
	}

	// mega's storage servers take byte ranges in the URL.
	if ru, ok := r.(site.RangeURLer); ok {
		down.RangeURL = ru.RangeURL
	}

	// The limits are PER HOST: an album can spread across several CDN hosts
	// and a single global counter would throttle in the wrong place.
	//
	// Files and connections are counted separately. A file takes a file slot
	// (max_concurrent) and comes with its own connection; its extra
	// connections come from the host's remaining budget (max_connections
	// minus the file slots), taken without waiting. Before, both came out of
	// one pool: a file that took every slot for its segments kept the next
	// file waiting at 0% until it finished.
	limiter := snet.NewHostLimiter(cfg.MaxConcurrent)
	// A pool of hosts with a limit of its own (host_limits) is one key: its
	// hosts share the slots.
	for pattern, n := range cfg.HostLimits {
		limiter.SetLimit(pattern, n)
	}
	down.Segments = cfg.MaxSegments
	if extra := cfg.MaxConnections - cfg.MaxConcurrent; extra > 0 {
		extras := snet.NewHostLimiter(extra)
		down.AcquireExtra = func(rawURL string, want int) (int, func()) {
			if _, pooled := poolOf(cfg, rawURL); pooled {
				// The pool's number is all the connections it gives.
				return 0, func() {}
			}
			return extras.TryAcquire(snet.HostOf(rawURL), want)
		}
	} else {
		down.AcquireExtra = func(string, int) (int, func()) { return 0, func() {} }
	}

	return &Worker{
		Resolver: r,
		Cfg:      cfg,
		Down:     down,
		Limiter:  limiter,
		Policy: snet.Policy{
			MaxAttempts: cfg.MaxRetries,
			MaxElapsed:  cfg.MaxElapsed,
			Backoff:     snet.Backoff{Base: cfg.BaseDelay, Max: cfg.MaxDelay},
			Logf:        ev.Debugf,
		},
	}
}

// OutcomeKind is how a single item ended.
type OutcomeKind int

const (
	OutcomeDone     OutcomeKind = iota // downloaded and recorded
	OutcomeSkipped                     // the ledger already had it, the file is in place
	OutcomeFailed                      // permanent failure
	OutcomeStopped                     // captcha: the run must stop
	OutcomeCanceled                    // context cancellation (the user stopped it)
	// OutcomeBusy: the item's host has no file slot free right now and the
	// caller asked not to wait (DownloadItemIfFree). Nothing was done.
	OutcomeBusy
)

// Outcome is the result of DownloadItem.
type Outcome struct {
	Kind   OutcomeKind
	Result dl.Result   // on Done
	Entry  store.Entry // on Skipped
	Err    error       // on Failed/Stopped/Canceled
	// Degraded: the file was downloaded but its ledger entry couldn't be
	// written. The download is valid, idempotence is broken; the next run
	// downloads it again.
	Degraded bool
}

// DownloadItem handles a single item from start to finish: ledger check,
// host limit, download under the policy, ledger write. It reports events
// through ev.
//
// ledger may be nil (a caller that keeps no ledger); then the skip check and
// the ledger write are not done.
func (w *Worker) DownloadItem(ctx context.Context, outDir string, ledger *store.Ledger, it site.Item, ev Events) Outcome {
	return w.downloadItem(ctx, outDir, ledger, it, ev, true)
}

// DownloadItemIfFree is DownloadItem for a caller with other work to do: if
// the item's host (or its pool, host_limits) has no file slot free it
// returns OutcomeBusy at once instead of waiting for one. The queue uses it:
// a job waiting inside the worker would show as downloading at 0% and keep
// a slot of the queue from a file of another host.
func (w *Worker) DownloadItemIfFree(ctx context.Context, outDir string, ledger *store.Ledger, it site.Item, ev Events) Outcome {
	return w.downloadItem(ctx, outDir, ledger, it, ev, false)
}

// SlotKey is what an item's file slot is counted under: its pool's pattern
// when host_limits names one for its host, the host otherwise.
func (w *Worker) SlotKey(rawURL string) string {
	if pattern, ok := poolOf(w.Cfg, rawURL); ok {
		return pattern
	}
	return snet.HostOf(rawURL)
}

// SlotLimit is how many files may download at once under a slot key.
func (w *Worker) SlotLimit(key string) int {
	return w.Limiter.LimitOf(key)
}

// poolOf returns the host_limits pattern rawURL's host falls under. With
// several matching, the first in alphabetical order, so it is always the
// same one.
func poolOf(cfg site.SiteConfig, rawURL string) (string, bool) {
	if len(cfg.HostLimits) == 0 {
		return "", false
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	patterns := make([]string, 0, len(cfg.HostLimits))
	for p := range cfg.HostLimits {
		patterns = append(patterns, p)
	}
	sort.Strings(patterns)
	for _, p := range patterns {
		if site.MatchHost(u.Hostname(), []string{p}) {
			return p, true
		}
	}
	return "", false
}

func (w *Worker) downloadItem(ctx context.Context, outDir string, ledger *store.Ledger, it site.Item, ev Events, wait bool) Outcome {
	if ledger != nil {
		if e, ok := ledger.Lookup(it.Dir, it.SourcePage, ledgerName(it)); ok {
			if refresh, err := w.verifyLedgerFile(ctx, outDir, it, e); err == nil {
				if refresh != nil {
					// Recorded again with what was found, so the next run
					// takes the file without reading it.
					if lerr := ledger.Add(*refresh); lerr != nil {
						ev.debugf("  could not update the ledger entry of %q: %v", e.Path, lerr)
					} else {
						e = *refresh
					}
				}
				if ev.ItemSkipped != nil {
					ev.ItemSkipped(it, e)
				}
				ev.debugf("[%d] %s already in the ledger, skipping", it.Index+1, e.Filename)
				return Outcome{Kind: OutcomeSkipped, Entry: e}
			} else if ctx.Err() != nil {
				return Outcome{Kind: OutcomeCanceled, Err: ctx.Err()}
			} else {
				ev.debugf("  could not verify ledger file %q: %v", e.Path, err)
			}
		}
	}

	var release func()
	if key := w.SlotKey(it.URL); wait {
		r, aerr := w.Limiter.Acquire(ctx, key)
		if aerr != nil {
			return Outcome{Kind: OutcomeCanceled, Err: aerr}
		}
		release = r
	} else {
		got, r := w.Limiter.TryAcquire(key, 1)
		if got == 0 {
			return Outcome{Kind: OutcomeBusy}
		}
		release = r
	}
	defer release()

	if ev.ItemStarted != nil {
		ev.ItemStarted(it)
	}

	var res dl.Result
	// best is the most of the file any attempt has had on disk. An attempt
	// that failed beyond it doesn't spend the retry budget: a file that
	// keeps coming is not given up because its connection drops now and
	// then. An attempt that started over and ended below the mark does.
	best := int64(-1)
	derr := w.Policy.Do(ctx, func(int) error {
		var e error
		if w.SelfDownloads(it) {
			res, e = w.downloadSelf(ctx, outDir, it)
		} else {
			res, e = w.Down.Download(ctx, outDir, it)
		}
		if reached, ok := dl.Reached(e); ok && reached > best {
			best = reached
			return snet.Progressed(e)
		}
		return e
	})

	switch {
	case derr == nil:
		out := Outcome{Kind: OutcomeDone, Result: res}
		if ledger != nil {
			// The path is recorded RELATIVE: so the ledger stays valid when
			// the output folder is moved.
			rel, relErr := filepath.Rel(outDir, res.Path)
			if relErr != nil {
				rel = filepath.Base(res.Path)
			}
			entry := store.Entry{
				SourcePage: it.SourcePage,
				Dir:        it.Dir,
				Filename:   ledgerName(it),
				Path:       rel,
				Size:       res.Size,
				SHA256:     res.SHA256,
			}
			// Taken after Download returned: the Mark of the Web, which
			// Windows counts as a write, is on the file by then.
			if fi, serr := os.Lstat(res.Path); serr == nil && fi.Mode().IsRegular() {
				entry.ModTime = fi.ModTime().UnixNano()
			}
			if lerr := ledger.Add(entry); lerr != nil {
				ev.errorf("  %s downloaded but its ledger entry could not be written: %v", rel, lerr)
				out.Degraded = true
			}
		}
		if ev.ItemDone != nil {
			ev.ItemDone(it, res)
		}
		ev.infof("[%d] %s OK", it.Index+1, filepath.Base(res.Path))
		return out

	case errors.Is(derr, snet.ErrStop):
		// Captcha. Waiting doesn't solve it and continuing makes things
		// worse; stop the run.
		ev.errorf("STOPPED: %v", derr)
		return Outcome{Kind: OutcomeStopped, Err: derr}

	case errors.Is(derr, context.Canceled):
		return Outcome{Kind: OutcomeCanceled, Err: derr}

	default:
		// A dead item inside an album doesn't bring the album down.
		ev.errorf("  %s: %v", it.Filename, derr)
		if ev.ItemFailed != nil {
			ev.ItemFailed(it, derr)
		}
		return Outcome{Kind: OutcomeFailed, Err: derr}
	}
}

// verifyLedgerFile checks that the file a ledger entry names is still the
// one downloaded. refresh, when not nil, is the entry to record again: what
// was verified now, so the next run needs no reading.
//
// Same size and modification time as recorded: taken as unchanged without
// reading it (rsync's and make's assumption). Otherwise the file is hashed
// against the site's hash or the recorded one. An entry with no hash at all
// (the version before this one recorded files it found already there that
// way) is taken on its size, as that version did.
func (w *Worker) verifyLedgerFile(ctx context.Context, outDir string, it site.Item, e store.Entry) (refresh *store.Entry, err error) {
	path := filepath.Join(outDir, e.Path)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if w.SelfDownloads(it) && (fi.Mode().IsRegular() || fi.IsDir()) {
		// External tools may report an entire gallery directory.
		return nil, nil
	}
	if !fi.Mode().IsRegular() || (it.Size > 0 && fi.Size() != it.Size) || (e.Size >= 0 && fi.Size() != e.Size) {
		return nil, errors.New("file type or size changed")
	}
	mtime := fi.ModTime().UnixNano()
	// A site hash other than the recorded one means the site has another
	// file now: that is decided by hashing, as before.
	sameHash := it.SHA256 == "" || strings.EqualFold(it.SHA256, e.SHA256)
	if e.ModTime != 0 && e.ModTime == mtime && sameHash {
		return nil, nil
	}
	want := it.SHA256
	if want == "" {
		want = e.SHA256
	}
	if want != "" {
		if err := dl.VerifySHA256(ctx, path, want); err != nil {
			return nil, err
		}
	}
	fresh := e
	fresh.ModTime = mtime
	if want != "" {
		fresh.SHA256 = strings.ToLower(want) // the file's hash: it was just verified
	}
	return &fresh, nil
}

// SelfDownloads reports whether the item is downloaded by the resolver
// itself (an external tool) rather than by the downloader. The queue then
// doesn't plan a file name for it: the tool picks its own.
func (w *Worker) SelfDownloads(it site.Item) bool {
	sd, ok := w.Resolver.(site.SelfDownloader)
	return ok && sd.Handles(it)
}

// downloadSelf lets the resolver's tool download the item into its folder,
// with progress going the same way as the downloader's (at most every
// 250 ms: yt-dlp reports far more often).
func (w *Worker) downloadSelf(ctx context.Context, outDir string, it site.Item) (dl.Result, error) {
	dir := filepath.Join(outDir, dl.DirPath(it.Dir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return dl.Result{}, fmt.Errorf("could not create folder: %w", err)
	}
	var last time.Time
	progress := func(done, total int64) {
		if w.Down.Progress == nil || time.Since(last) < 250*time.Millisecond {
			return
		}
		last = time.Now()
		w.Down.Progress(it, done, total)
	}
	path, size, err := w.Resolver.(site.SelfDownloader).DownloadSelf(ctx, dir, it, progress)
	if err != nil {
		return dl.Result{}, err
	}
	if w.Down.Progress != nil {
		w.Down.Progress(it, size, size)
	}
	// A video is one file; a gallery is a folder of files the tool chose
	// and is left to it.
	if fi, serr := os.Stat(path); serr == nil && !fi.IsDir() {
		dl.MarkDownloaded(path, it.SourcePage)
	}
	return dl.Result{Path: path, Size: size}, nil
}

// ledgerName is the name an item is keyed by in the ledger: the resolver's.
func ledgerName(it site.Item) string {
	if it.LedgerName != "" {
		return it.LedgerName
	}
	return it.Filename
}
