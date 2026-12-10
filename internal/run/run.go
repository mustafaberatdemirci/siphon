// Package run holds the download pipeline: config loading, resolver
// dispatch, concurrency, retries, the ledger and exit-code accounting.
//
// Why a separate package: there are two interfaces (command line and
// window) and both MUST run the same pipeline. If the pipeline stayed in
// main.go, the window version would have to copy it; two copies drift apart
// and you end up with two programs behaving differently on the same link.
// This package exists solely to make that drift impossible.
//
// It contains nothing interface-specific: no fmt.Println here, no windows.
// What happens is reported outward through Events.
package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/mustafaberatdemirci/siphon/internal/config"
	"github.com/mustafaberatdemirci/siphon/internal/dl"
	"github.com/mustafaberatdemirci/siphon/internal/doh"
	"github.com/mustafaberatdemirci/siphon/internal/external"
	"github.com/mustafaberatdemirci/siphon/internal/hook"
	snet "github.com/mustafaberatdemirci/siphon/internal/net"
	"github.com/mustafaberatdemirci/siphon/internal/netcheck"
	"github.com/mustafaberatdemirci/siphon/internal/site"
	"github.com/mustafaberatdemirci/siphon/internal/store"
)

// DefaultMaxInFlight is the number of download goroutines kept alive at the
// same time. The real throttling is done by HostLimiter; this only exists so
// a 5000-item album doesn't open 5000 goroutines.
const DefaultMaxInFlight = 64

// Options is the input of a run.
type Options struct {
	URLs        []string
	OutDir      string
	ConfigPath  string
	ResolveOnly bool
	MaxInFlight int
	// OnQuota is the shell command to run when the site's per-IP quota runs
	// out (e.g. a script that switches VPN server). If empty the quota stops
	// the album. If set: the command runs, QuotaRetryDelay is waited, the same
	// URL is run again; the ledger skips what was downloaded. If the quota
	// hits again the command runs again; at most MaxQuotaRounds rounds.
	OnQuota         string
	QuotaRetryDelay time.Duration // 0 = 3 s (for the tunnel to settle)
	// CheckNetwork, if set, is asked after a link fails with a network error
	// whether the user's network blocks its site (netcheck.Check), once per
	// host; a blocked one is said so after the error.
	CheckNetwork func(ctx context.Context, host string) netcheck.Finding
	// Network is the DNS and proxy the sites use unless sites.toml gives
	// one its own (-dns, -proxy).
	Network Network
	// Unpack unpacks the archives downloaded for a link once its downloads
	// are over (-extract); UnpackDelete deletes each archive unpacked
	// (-extract-delete). Nothing is unpacked from a link that was stopped.
	Unpack       bool
	UnpackDelete bool
}

// MaxQuotaRounds is the per-URL upper bound of the quota command + probe +
// rerun loop. No endless "switch VPN, download another 5 GiB" loop; the user
// can rerun if they want.
const MaxQuotaRounds = 5

// Events reports what happens during a run.
// Every field may be nil; nil ones are silently skipped.
type Events struct {
	// Debugf is detail, Infof normal progress, Errorf errors.
	Debugf func(format string, a ...any)
	Infof  func(format string, a ...any)
	Errorf func(format string, a ...any)

	// ConfigLoaded reports which config was loaded.
	ConfigLoaded func(source string, sites int)
	// LedgerOpened reports the ledger's path and the number of items in it.
	LedgerOpened func(path string, items, skippedLines int)

	// ItemResolved is called for every item in --resolve-only mode.
	ItemResolved func(it site.Item)

	// ItemQueued is called as soon as an item is resolved, as it enters the
	// download queue.
	//
	// It MUST be separate from URLResolved: URLResolved fires when ALL items
	// of a URL are done, so the UI would only learn the total after the work
	// finished and the progress bar would stay at zero for the whole run.
	// That was exactly the bug the user reported.
	ItemQueued func(it site.Item)

	// ItemStarted fires when it leaves the download queue and really starts.
	ItemStarted func(it site.Item)
	// Progress is periodic while a transfer runs. total is -1 if unknown.
	Progress func(it site.Item, done, total int64)
	// Connections reports how many connections the file is being fetched
	// over right now (see dl.Downloader.Connections).
	Connections func(it site.Item, n int)
	// ItemDone fires when the file is verified and moved to its final name.
	ItemDone func(it site.Item, res dl.Result)
	// ItemFailed fires when an item fails permanently.
	ItemFailed func(it site.Item, err error)
	// ItemSkipped fires when the ledger says it is already downloaded.
	ItemSkipped func(it site.Item, e store.Entry)
}

func (e Events) debugf(f string, a ...any) {
	if e.Debugf != nil {
		e.Debugf(f, a...)
	}
}

func (e Events) infof(f string, a ...any) {
	if e.Infof != nil {
		e.Infof(f, a...)
	}
}

func (e Events) errorf(f string, a ...any) {
	if e.Errorf != nil {
		e.Errorf(f, a...)
	}
}

// Summary is the result of a run.
type Summary struct {
	URLs     int // URLs attempted
	Items    int // items resolved
	Done     int // files downloaded
	Failed   int // items that failed permanently
	Skipped  int // skipped because of the ledger
	Degraded int // downloaded but the ledger entry couldn't be written
	// SkippedURLs is the number of URLs skipped because no resolver matched.
	SkippedURLs int
	// ResolvedAny is true if at least one URL produced items.
	ResolvedAny bool
	// Halted is true if the run was interrupted by a signal or a captcha.
	Halted bool
	// ResolveErrors is the number of URL-level resolution errors.
	ResolveErrors int
	// ItemErrors is the number of item-level errors reported by the resolver.
	ItemErrors int
}

// Problems is the number of problems that affect the exit code.
func (s Summary) Problems() int {
	return s.Failed + s.Degraded + s.SkippedURLs + s.ResolveErrors + s.ItemErrors
}

// Exit code contract. 2 and 3 are deliberately separate: 2 means "something
// happened on the site side", 3 means "the input is wrong", and the two have
// completely different diagnosis paths.
const (
	ExitOK      = 0 // every URL resolved and every item downloaded
	ExitPartial = 1 // partial failure, a skipped URL, or interrupted by a signal
	ExitNoneOK  = 2 // no URL could be resolved
	ExitUsage   = 3 // invalid TOML, schema_version mismatch, unreadable input
)

// ExitCode turns the summary into an exit code.
func (s Summary) ExitCode() int {
	switch {
	case s.Halted:
		return ExitPartial
	case !s.ResolvedAny:
		return ExitNoneOK
	case s.Problems() > 0:
		return ExitPartial
	default:
		return ExitOK
	}
}

// ErrUsage is the error class that maps to exit code 3.
var ErrUsage = config.ErrUsage

// Setup loads the config and builds the resolvers.
//
// If canaries isn't empty the config's canary list is OVERRIDDEN (doctor -canary).
// record may be nil; doctor fills it with --record.
//
// client is for the resolvers' API and page requests; if nil a new client
// with timeouts is built. Why it is mandatory: without a client the resolvers
// fall back to http.DefaultClient, which has no response-header timeout; a
// server that doesn't answer locked resolution (and the UI's "Add") forever.
// Giving the same client as the downloader shares the connection pool.
func Setup(
	ev Events, cfgPath string,
	record func(siteName string) func(string, []byte),
	canaries []string,
	client *http.Client,
) ([]site.SiteConfig, []site.Resolver, error) {
	return SetupWith(SetupOptions{Events: ev, ConfigPath: cfgPath, Record: record, Canaries: canaries, Client: client})
}

// Network is how the sites' requests leave, unless sites.toml gives a site
// its own: the DNS that answers their names and the proxy that carries
// them. The window's Settings and the command line's flags set it.
type Network struct {
	// DNS is a doh.Endpoint setting: "" or "system", "cloudflare",
	// "google", "quad9", or an https:// DoH address.
	DNS string
	// Proxy is a proxy for the sites in ProxySites ("" for none).
	Proxy string
	// ProxySites are the names of the sites the proxy is for; empty means
	// every site.
	ProxySites []string
}

func (n Network) proxyFor(siteName string) string {
	if n.Proxy == "" {
		return ""
	}
	if len(n.ProxySites) == 0 {
		return n.Proxy
	}
	for _, s := range n.ProxySites {
		if strings.EqualFold(s, siteName) {
			return n.Proxy
		}
	}
	return ""
}

// SetupOptions are Setup's inputs, with the network the sites use.
type SetupOptions struct {
	Events     Events
	ConfigPath string
	Record     func(siteName string) func(string, []byte)
	Canaries   []string
	// Client is for the sites with no route of their own; nil makes one.
	Client  *http.Client
	Network Network
}

// SetupWith is Setup with the network the sites' requests use. A site with
// a DNS or a proxy of its own (in sites.toml, else Network) gets a client of
// its own; sites with the same route share one.
func SetupWith(o SetupOptions) ([]site.SiteConfig, []site.Resolver, error) {
	ev, client := o.Events, o.Client
	cfgs, src, err := config.Load(config.Embedded, o.ConfigPath)
	if err != nil {
		return nil, nil, err
	}
	if client == nil {
		client = snet.NewClient()
	}
	if ev.ConfigLoaded != nil {
		ev.ConfigLoaded(src.String(), len(cfgs))
	}
	defaultDNS, err := doh.Endpoint(o.Network.DNS)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if o.Network.Proxy != "" {
		if _, err := snet.ParseProxy(o.Network.Proxy); err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrUsage, err)
		}
	}
	routes := newRoutes()

	reg := site.NewRegistry()
	for name, factory := range map[string]site.Factory{
		site.PixeldrainName: site.NewPixeldrain,
		site.BunkrName:      site.NewBunkr,
		site.MegaName:       site.NewMega,
		site.MediafireName:  site.NewMediafire,
		site.GofileName:     site.NewGofile,
		site.CyberdropName:  site.NewCyberdrop,
		site.CyberfileName:  site.NewCyberfile,
		site.GdriveName:     site.NewGdrive,
		site.DropboxName:    site.NewDropbox,
		site.DirectName:     site.NewDirect,
	} {
		if rerr := reg.Register(name, factory); rerr != nil {
			return nil, nil, fmt.Errorf("registry: %w", rerr)
		}
	}

	state := StateDir()
	for i := range cfgs {
		cfgs[i].Logf = ev.Debugf
		if cfgs[i].DNSResolver == "" {
			cfgs[i].DNSResolver = defaultDNS
		}
		if cfgs[i].Proxy == "" {
			cfgs[i].Proxy = o.Network.proxyFor(cfgs[i].Name)
		}
		if cfgs[i].HTTPClient == nil {
			c, lookup, err := routes.client(cfgs[i].Proxy, cfgs[i].DNSResolver, client)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %s: %v", ErrUsage, cfgs[i].Name, err)
			}
			cfgs[i].HTTPClient, cfgs[i].LookupHost = c, lookup
		}
		if cfgs[i].Proxy != "" || cfgs[i].DNSResolver != "" {
			ev.debugf("%s: requests through %s", cfgs[i].Name, routeLabel(cfgs[i]))
		}
		if cfgs[i].StateDir == "" {
			cfgs[i].StateDir = state
		}
		if o.Record != nil {
			cfgs[i].Record = o.Record(cfgs[i].Name)
		}
		if len(o.Canaries) > 0 {
			cfgs[i].CanaryURLs = o.Canaries
		}
	}
	resolvers, err := reg.Build(cfgs)
	if err != nil {
		return nil, nil, err
	}

	// The plain-link fallback must stay off the real sites' hosts: a link
	// there that the site doesn't recognize (a mega link with a truncated
	// key, a bunkr CDN URL that needs signing, a mega storage URL) would be
	// saved as a web page or as encrypted bytes. It stays unmatched and is
	// reported as such.
	var owned []string
	for _, c := range cfgs {
		if c.Name == site.DirectName {
			continue
		}
		for _, d := range append(append([]string{}, c.Domains...), c.LegacyDomains...) {
			owned = append(owned, d, "*."+d)
		}
		owned = append(owned, c.MatchPatterns...)
		owned = append(owned, c.CDNPatterns...)
	}
	for _, r := range resolvers {
		if ex, ok := r.(site.HostExcluder); ok {
			ex.ExcludeHosts(owned)
		}
	}
	return cfgs, resolvers, nil
}

// routes makes one client per route (proxy and DNS) and one DoH resolver
// per DNS server, shared by the sites that have them in common.
type routes struct {
	clients   map[[2]string]*http.Client
	resolvers map[string]*doh.Resolver
}

func newRoutes() *routes {
	return &routes{clients: map[[2]string]*http.Client{}, resolvers: map[string]*doh.Resolver{}}
}

// client is the client for a route, and the name lookup that goes with it
// (nil for the system's DNS); shared is the client for the empty route.
func (r *routes) client(proxy, dns string, shared *http.Client) (*http.Client, func(context.Context, string) ([]string, error), error) {
	var res *doh.Resolver
	if dns != "" {
		if res = r.resolvers[dns]; res == nil {
			res = doh.New(dns, nil)
			r.resolvers[dns] = res
		}
	}
	var lookup func(context.Context, string) ([]string, error)
	if res != nil {
		lookup = res.LookupHost
	}
	if proxy == "" && dns == "" {
		return shared, nil, nil
	}
	key := [2]string{proxy, dns}
	if c := r.clients[key]; c != nil {
		return c, lookup, nil
	}
	c, err := snet.NewClientFor(proxy, res)
	if err != nil {
		return nil, nil, err
	}
	r.clients[key] = c
	return c, lookup, nil
}

// routeLabel says how a site's requests leave, for the log; a proxy's user
// and password are left out.
func routeLabel(c site.SiteConfig) string {
	var parts []string
	if c.Proxy != "" {
		parts = append(parts, "proxy "+site.ProxyLabel(c.Proxy))
	}
	if c.DNSResolver != "" {
		parts = append(parts, "DNS "+c.DNSResolver)
	}
	return strings.Join(parts, ", ")
}

// Run resolves and downloads the given URLs.
//
// The returned error is ONLY a usage/configuration error (exit 3).
// Everything on the site side goes into the Summary; this separation is the
// basis of the exit code contract.
func Run(ctx context.Context, opt Options, ev Events) (Summary, error) {
	var sum Summary

	if len(opt.URLs) == 0 {
		return sum, fmt.Errorf("%w: no input", ErrUsage)
	}
	if opt.OutDir == "" {
		opt.OutDir = "."
	}
	inFlight := opt.MaxInFlight
	if inFlight <= 0 {
		inFlight = DefaultMaxInFlight
	}
	checked := map[string]bool{} // hosts whose network was checked (explainNetwork)

	// The resolvers and the downloader share the same client (and connection pool).
	httpClient := snet.NewClient()
	cfgs, resolvers, err := SetupWith(SetupOptions{Events: ev, ConfigPath: opt.ConfigPath, Client: httpClient, Network: opt.Network})
	if err != nil {
		return sum, err
	}
	var sevenZip string
	if opt.Unpack && !opt.ResolveOnly {
		sevenZip = sevenZipFor(cfgs)
	}

	// The ledger is opened UNDER THE OUTPUT ROOT, not in the cwd or next to
	// the exe: otherwise a second run with a different output folder would say
	// "everything is downloaded" and return 0 even though the files aren't
	// there.
	//
	// In resolve-only mode it is NOT opened AT ALL: that mode writes nothing
	// to disk, and opening the ledger would mean creating the output folder.
	var ledger *store.Ledger
	if !opt.ResolveOnly {
		l, lerr := store.Open(opt.OutDir)
		if lerr != nil {
			return sum, lerr
		}
		defer l.Close()
		ledger = l
		if ev.LedgerOpened != nil {
			ev.LedgerOpened(l.Path(), l.Len(), l.Skipped())
		}
		if n := l.Skipped(); n > 0 {
			ev.errorf("skipped %d unreadable lines in the ledger: %s", n, l.Path())
		}
	}

	destinations := &dl.Destinations{}
	for _, u := range opt.URLs {
		sum.URLs++

		r, idx := Pick(resolvers, u)
		if r == nil {
			// No silent failure: a skipped URL affects the exit code.
			ev.errorf("no matching resolver, skipping: %s", u)
			sum.SkippedURLs++
			continue
		}
		cfg := cfgs[idx]
		rc := runCtx{
			url:          u,
			resolver:     r,
			cfg:          cfg,
			client:       httpClient,
			ledger:       ledger,
			opt:          opt,
			ev:           ev,
			inFlight:     inFlight,
			sevenZip:     sevenZip,
			destinations: destinations,
		}

		res := runURL(ctx, rc, &sum)

		if res.halted {
			sum.Halted = true
			break
		}
		if res.resolveErr != nil {
			ev.errorf("%s: %v", u, res.resolveErr)
			if note := explainNetwork(ctx, opt.CheckNetwork, checked, res.resolveErr, u); note != "" {
				ev.errorf("  %s", note)
			}
			if layer, ok := site.LayerOf(res.resolveErr); ok {
				ev.debugf("  broken layer: %s", layer)
			}
			sum.ResolveErrors++
			continue
		}
		sum.ItemErrors += res.itemErrs
		if res.skipped > 0 {
			ev.infof("%s: %d items (%d already downloaded, skipped)", u, res.count, res.skipped)
		} else {
			ev.infof("%s: %d items", u, res.count)
		}
	}
	return sum, nil
}

// runURL runs a URL and adds the totals to sum. If OnQuota is set it also
// drives the quota loop: the command, the probe, the same URL again (the
// ledger skips what was downloaded). The result of the last round is returned.
func runURL(ctx context.Context, rc runCtx, sum *Summary) oneResult {
	var (
		res      oneResult
		archives map[string]archivePart // over every round, for unpacking
	)
	defer func() {
		if rc.opt.Unpack && !res.halted {
			unpackAll(ctx, archives, rc)
		}
	}()
	var failures map[string]struct{}
	if rc.opt.OnQuota != "" {
		failures = make(map[string]struct{})
		defer func() { sum.Failed += len(failures) }()
	}
	for round := 0; ; round++ {
		res = runOne(ctx, rc)
		archives = nextRound(archives, res.archives)
		sum.Items += res.count
		sum.Done += res.done
		if failures == nil {
			sum.Failed += res.failed
		} else {
			// A later round must verify the same item before its earlier
			// failure can be forgotten. Resolution may omit an item on retry.
			for key, failed := range res.failedByItem {
				if failed {
					failures[key] = struct{}{}
				} else {
					delete(failures, key)
				}
			}
		}
		sum.Skipped += res.skipped
		sum.Degraded += res.degraded
		if res.count > 0 {
			sum.ResolvedAny = true
		}
		if !res.quota || rc.opt.OnQuota == "" || round+1 >= MaxQuotaRounds {
			return res
		}
		if !afterQuotaCommand(ctx, rc, round+1) {
			return res
		}
		rc.ev.infof("%s: retrying (%d/%d)", rc.url, round+2, MaxQuotaRounds)
	}
}

// afterQuotaCommand runs the quota command; if it returns true, rerunning is
// worth it. The allowance is not asked of the API (there's no reliable field,
// see site/mega.go); the rerun itself is the probe.
func afterQuotaCommand(ctx context.Context, rc runCtx, round int) bool {
	ev, opt := rc.ev, rc.opt
	ev.infof("quota exceeded, running the command (%d/%d): %s", round, MaxQuotaRounds, opt.OnQuota)
	start := time.Now()
	out, err := hook.Run(ctx, opt.OnQuota, 0)
	if err != nil {
		if out != "" {
			ev.errorf("quota command failed (%v): %s", err, out)
		} else {
			ev.errorf("quota command failed: %v", err)
		}
		return false
	}
	ev.infof("quota command finished (%s)", time.Since(start).Round(time.Second))
	delay := opt.QuotaRetryDelay
	if delay <= 0 {
		delay = 3 * time.Second
	}
	return snet.Sleep(ctx, delay) == nil
}

type runCtx struct {
	url          string
	resolver     site.Resolver
	cfg          site.SiteConfig
	client       *http.Client
	ledger       *store.Ledger
	opt          Options
	ev           Events
	inFlight     int
	sevenZip     string // 7-Zip's program when unpacking, or ""
	destinations *dl.Destinations
}

type oneResult struct {
	count      int
	done       int
	failed     int
	skipped    int
	degraded   int
	itemErrs   int
	halted     bool
	quota      bool // the reason for halted is the quota (for the OnQuota loop)
	resolveErr error
	// archives are the link's archive files and how they fared, keyed by
	// the ledger's key, when unpacking.
	archives map[string]archivePart
	// In a quota run, records the result of each attempted item. An entry
	// of false means it downloaded or the ledger verified its file.
	failedByItem map[string]bool
}

// runOne resolves a single URL and downloads its items.
func runOne(ctx context.Context, rc runCtx) oneResult {
	var out oneResult
	r, ev, opt := rc.resolver, rc.ev, rc.opt

	w := NewWorker(r, rc.cfg, rc.client, ev)
	w.Down.Destinations = rc.destinations

	g, gctx := errgroup.WithContext(ctx)
	// At most max_concurrent files of the site at once, like the window's
	// queue. Each file may open several connections; without this an album
	// spread over many hosts (mega) would open files × connections at once.
	limit := rc.inFlight
	if c := rc.cfg.MaxConcurrent; c > 0 && c < limit {
		limit = c
	}
	g.SetLimit(limit)

	var outcomeMu sync.Mutex
	var failedByItem map[string]bool
	if opt.OnQuota != "" {
		failedByItem = make(map[string]bool)
	}
	var archives map[string]archivePart
	if opt.Unpack {
		archives = make(map[string]archivePart)
	}
	var (
		count    int // Resolve calls from a single goroutine; no atomic needed
		done     atomic.Int64
		failed   atomic.Int64
		already  atomic.Int64
		degrade  atomic.Int64 // item downloaded but its ledger entry couldn't be written
		stopped  atomic.Bool
		quotaHit atomic.Bool
	)

	// Resolve gets the group context too: when a quota or captcha stops the
	// album, resolution must stop as well. On bunkr every item is a separate
	// API call; a context that is never canceled meant pointless requests for
	// the hundreds of files left.
	itemErrs, rerr := r.Resolve(gctx, rc.url, func(it site.Item) error {
		count++
		if opt.ResolveOnly {
			if ev.ItemResolved != nil {
				ev.ItemResolved(it)
			}
			return nil
		}
		// Reported as soon as it is queued: the UI should learn the total as a
		// stream, not wait for the end of the work.
		if ev.ItemQueued != nil {
			ev.ItemQueued(it)
		}
		g.Go(func() error {
			o := w.DownloadItem(gctx, opt.OutDir, rc.ledger, it, ev)
			if failedByItem != nil && (o.Kind == OutcomeDone || o.Kind == OutcomeSkipped || o.Kind == OutcomeFailed) {
				key := store.Key(it.Dir, it.SourcePage, ledgerName(it))
				outcomeMu.Lock()
				// A duplicate may have been yielded within a round. Any
				// verified result takes precedence over a failed attempt.
				if failed, seen := failedByItem[key]; !seen || failed {
					failedByItem[key] = o.Kind == OutcomeFailed
				}
				outcomeMu.Unlock()
			}
			if archives != nil {
				if p, ok := archivePartOf(opt.OutDir, it, o); ok {
					key := store.Key(it.Dir, it.SourcePage, ledgerName(it))
					outcomeMu.Lock()
					if old, seen := archives[key]; seen {
						p = sameItem(old, p)
					}
					archives[key] = p
					outcomeMu.Unlock()
				}
			}
			switch o.Kind {
			case OutcomeDone:
				done.Add(1)
				if o.Degraded {
					degrade.Add(1)
				}
			case OutcomeSkipped:
				already.Add(1)
			case OutcomeFailed:
				failed.Add(1)
				if _, quota := site.QuotaOf(o.Err); quota {
					// The quota is per IP and site wide: the hundreds of items
					// left would get the same 509 in turn. Stop the album; the
					// user reruns when the time passes or after changing IP,
					// and the ledger skips what was downloaded. (If -on-quota
					// was given, Run runs the command and retries itself.)
					ev.errorf("STOPPED: %v", o.Err)
					quotaHit.Store(true)
					stopped.Store(true)
					return o.Err
				}
			case OutcomeStopped:
				stopped.Store(true)
				return o.Err // gctx is canceled, the remaining work stops
			case OutcomeCanceled:
				return o.Err
			}
			return nil
		})
		return nil
	})

	// Resolve returned but downloads may still be running; wait in every case.
	gerr := g.Wait()

	out.count = count
	out.done = int(done.Load())
	out.failed = int(failed.Load())
	out.skipped = int(already.Load())
	out.degraded = int(degrade.Load())
	out.itemErrs = len(itemErrs)
	out.failedByItem = failedByItem

	for _, ie := range itemErrs {
		ev.errorf("item: %v", ie)
	}

	switch {
	case stopped.Load():
		out.halted = true
		out.quota = quotaHit.Load()
	case gerr != nil && errors.Is(gerr, context.Canceled):
		ev.errorf("interrupted: %s", rc.url)
		out.halted = true
	case rerr != nil:
		if errors.Is(rerr, context.Canceled) {
			ev.errorf("interrupted: %s", rc.url)
			out.halted = true
		} else {
			out.resolveErr = rerr
		}
	}
	out.archives = archives
	return out
}

// sevenZipFor is 7-Zip's program as the tools are found: the "direct"
// entry of sites.toml may name it.
func sevenZipFor(cfgs []site.SiteConfig) string {
	for _, c := range cfgs {
		if c.Name == site.DirectName {
			return external.Find(c.Extra).SevenZip
		}
	}
	return external.Find(nil).SevenZip
}

// Pick returns the first resolver that recognizes the URL and its config
// index; nil, -1 if none. Registry.Build preserves order, so the index maps
// one-to-one onto cfgs.
func Pick(rs []site.Resolver, u string) (site.Resolver, int) {
	// Real sites first; a fallback (plain file links) only gets what none of
	// them recognizes, wherever it sits in sites.toml. Otherwise a
	// pixeldrain link could end up downloaded as "a file" (its HTML page).
	for _, fallbacks := range []bool{false, true} {
		for i, r := range rs {
			if isFallback(r) == fallbacks && r.Match(u) {
				return r, i
			}
		}
	}
	return nil, -1
}

func isFallback(r site.Resolver) bool {
	f, ok := r.(site.Fallback)
	return ok && f.Fallback()
}

// Recognized reports whether one of the real sites takes the link, not the
// plain-file-link fallback (which takes nearly any link). The clipboard
// watch and the links collected from a whole page keep only these: every
// link of a page is not a download.
func Recognized(rs []site.Resolver, u string) bool {
	r, _ := Pick(rs, u)
	return r != nil && !isFallback(r)
}

// StateDir is <user config>/Siphon (%AppData%\Siphon on Windows), the
// folder of the GUI's queue file; resolvers keep their small state there
// (gofile's guest account). "" when there is no such folder.
func StateDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "Siphon")
}

// ToolPaths returns the tool paths set in the "direct" entry of sites.toml
// (yt_dlp, gallery_dl, ffmpeg, deno) for external.Find; nil if none are set
// or the config can't be read.
func ToolPaths(cfgPath string) map[string]string {
	cfgs, _, err := config.Load(config.Embedded, cfgPath)
	if err != nil {
		return nil
	}
	for _, c := range cfgs {
		if c.Name == site.DirectName {
			return c.Extra
		}
	}
	return nil
}

// explainNetwork: after a link's network error, the user's network checked
// on its host (once per host per run); the finding's line when it blocks the
// site, "" otherwise.
func explainNetwork(ctx context.Context, check func(context.Context, string) netcheck.Finding, checked map[string]bool, err error, link string) string {
	if check == nil || !snet.IsTransient(err) {
		return ""
	}
	host := netcheck.HostOfError(err, link)
	if host == "" || checked[host] {
		return ""
	}
	checked[host] = true
	if f := check(ctx, host); f.Blocked() {
		return f.Summary() + " (" + f.Evidence() + ")"
	}
	return ""
}
