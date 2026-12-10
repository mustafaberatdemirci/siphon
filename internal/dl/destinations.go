package dl

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mustafaberatdemirci/siphon/internal/site"
	"github.com/mustafaberatdemirci/siphon/internal/store"
)

// Destinations coordinates file names among the downloaders in a batch or
// queue. A claim keeps the name stable for planning, retries and pauses.
type Destinations struct {
	mu     sync.Mutex
	claims map[string]*destinationClaim
	// unlocked are the folders already reported as taking no file locks.
	unlocked map[string]bool
}

type destinationClaim struct {
	key   string
	owner string
	busy  chan struct{}
}

func itemKey(it site.Item) string {
	source, name := it.SourcePage, it.LedgerName
	if source == "" {
		source = it.URL
	}
	if name == "" {
		name = it.Filename
	}
	return store.Key(it.Dir, source, name)
}

func (d *Downloader) destination(outRoot string, it site.Item) (string, *destinationClaim, error) {
	const limit = MaxComponentUTF16 - len(stateSuffix)
	name := ComponentLimit(it.Filename, limit)
	if name == "" {
		return "", nil, fmt.Errorf("unusable file name: %q (%s)", it.Filename, it.SourcePage)
	}
	relative := DirPath(it.Dir)
	for _, component := range append(strings.Split(filepath.ToSlash(relative), "/"), name) {
		if strings.EqualFold(component, LockDirName) {
			return "", nil, fmt.Errorf("%w: %s is reserved for download locks", ErrProtectedName, LockDirName)
		}
	}
	dir := filepath.Join(outRoot, relative)
	return d.claims().claim(dir, name, itemKey(it), it.Index)
}

// claims is the batch's or queue's shared Destinations, else this
// downloader's own.
func (d *Downloader) claims() *Destinations {
	if d.Destinations != nil {
		return d.Destinations
	}
	return &d.destinations
}

// firstUnlocked reports whether dir is found to take no file locks for the
// first time, so the user is told once per folder, not once per file.
func (d *Destinations) firstUnlocked(dir string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := comparablePath(dir)
	if d.unlocked[key] {
		return false
	}
	if d.unlocked == nil {
		d.unlocked = make(map[string]bool)
	}
	d.unlocked[key] = true
	return true
}

func (d *Destinations) claim(dir, name, owner string, index int) (string, *destinationClaim, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.claims == nil {
		d.claims = make(map[string]*destinationClaim)
	}
	candidate := name
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := max(1, index+1); ; n++ {
		final := filepath.Join(dir, candidate)
		key := comparablePath(final)
		if c := d.claims[key]; c != nil && c.key == key && c.owner == owner {
			return final, c, nil
		}
		// The final name and all paths used to build it belong to one claim.
		// A source can itself name a file "name.part" or "name.part.state".
		keys := [...]string{key, key + partSuffix, key + stateSuffix, stateTmpPath(key + stateSuffix)}
		free := true
		for _, k := range keys {
			if d.claims[k] != nil {
				free = false
				break
			}
		}
		if free {
			if err := checkProtected(final); err != nil {
				return "", nil, err
			}
			if previous := loadState(final + stateSuffix).ItemKey; previous == "" || previous == owner {
				c := &destinationClaim{key: key, owner: owner, busy: make(chan struct{}, 1)}
				for _, k := range keys {
					d.claims[k] = c
				}
				return final, c, nil
			}
		}
		candidate = ComponentLimit(fmt.Sprintf("%s (%d)%s", stem, n, ext), MaxComponentUTF16-len(stateSuffix))
	}
}

// Plan reserves the final path before the queue records the job on disk.
func (d *Downloader) Plan(outRoot string, it site.Item) (string, error) {
	final, _, err := d.destination(outRoot, it)
	return final, err
}
