package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mustafaberatdemirci/siphon/internal/dl"
	"github.com/mustafaberatdemirci/siphon/internal/extract"
	"github.com/mustafaberatdemirci/siphon/internal/site"
)

// extractArchive is extract.Extract; tests replace it.
var extractArchive = extract.Extract

// archivePart is what a run knows of one archive file among a link's items:
// a whole archive, or one part of a set.
type archivePart struct {
	index  int    // the item's place in the link, for a steady order
	dir    string // the folder it is in, or would be
	name   string // its file name
	set    string // the set it belongs to; "" for a whole archive
	number int    // its place in the set
	path   string // where it is; "" if it never got there
	fresh  bool   // this run downloaded it
	ok     bool   // it is there and verified: downloaded, or the ledger's file
}

// archivePartOf is the archive file an item's outcome left, if the item is
// an archive. A part downloaded before and verified through the ledger
// (skipped) counts as there: a set is whole with it.
func archivePartOf(outDir string, it site.Item, o Outcome) (archivePart, bool) {
	p := archivePart{index: it.Index}
	switch o.Kind {
	case OutcomeDone:
		p.path, p.fresh, p.ok = o.Result.Path, true, true
	case OutcomeSkipped:
		p.path, p.ok = filepath.Join(outDir, o.Entry.Path), true
	case OutcomeFailed:
		p.dir, p.name = filepath.Join(outDir, dl.DirPath(it.Dir)), it.Filename
	default:
		return archivePart{}, false
	}
	if p.path != "" {
		p.dir, p.name = filepath.Dir(p.path), filepath.Base(p.path)
	}
	kind, part := extract.Of(p.name)
	if kind == extract.None {
		return archivePart{}, false
	}
	p.set, p.number = part.Set, part.Number
	return p, true
}

// sameItem merges two outcomes of one item in one round (a link may list an
// item twice): it is there if either attempt left it there.
func sameItem(old, p archivePart) archivePart {
	if old.ok && !p.ok {
		return old
	}
	p.fresh = p.fresh || old.fresh
	return p
}

// nextRound merges what a later quota round found of the items into what the
// earlier rounds did: downloaded in any round stays downloaded, and whether
// the file is there is the last round's word. An item a round didn't list
// keeps what it had.
func nextRound(all, round map[string]archivePart) map[string]archivePart {
	if len(round) == 0 {
		return all
	}
	if all == nil {
		all = make(map[string]archivePart, len(round))
	}
	for k, p := range round {
		if old, seen := all[k]; seen {
			p.fresh = p.fresh || old.fresh
			if p.path == "" {
				p.path = old.path
			}
		}
		all[k] = p
	}
	return all
}

// planUnpack decides what a link's run unpacks, and says why a set it
// downloaded is not. A whole archive is unpacked if this run downloaded it.
// A set is unpacked if this run downloaded one of its parts and every part
// the link listed is there, the first among them; a run that downloaded none
// of a set unpacks nothing, as a rerun that skips everything should.
func planUnpack(parts map[string]archivePart) (archives []extract.Archive, notes []string) {
	list := make([]archivePart, 0, len(parts))
	for _, p := range parts {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].index != list[j].index {
			return list[i].index < list[j].index
		}
		return list[i].name < list[j].name
	})
	type setKey struct{ dir, set string }
	sets := map[setKey][]archivePart{}
	var order []setKey
	for _, p := range list {
		if p.set == "" {
			if p.ok && p.fresh {
				archives = append(archives, extract.Archive{First: p.path, Parts: []string{p.path}})
			}
			continue
		}
		k := setKey{filepath.Clean(p.dir), p.set}
		if _, seen := sets[k]; !seen {
			order = append(order, k)
		}
		sets[k] = append(sets[k], p)
	}
	for _, k := range order {
		set := sets[k]
		sort.SliceStable(set, func(i, j int) bool { return set[i].number < set[j].number })
		fresh := false
		var first string
		var paths, missing []string
		for _, p := range set {
			fresh = fresh || p.fresh
			if !p.ok {
				missing = append(missing, p.name)
				continue
			}
			paths = append(paths, p.path)
			if p.number == 1 {
				first = p.path
			}
		}
		if !fresh {
			continue
		}
		name := set[0].name
		switch {
		case len(missing) > 0:
			notes = append(notes, fmt.Sprintf("%s wasn't unpacked: %s didn't download", name, strings.Join(missing, ", ")))
		case first == "":
			notes = append(notes, fmt.Sprintf("%s wasn't unpacked: its first part isn't among this link's files", name))
		default:
			archives = append(archives, extract.Archive{First: first, Parts: paths})
		}
	}
	return archives, notes
}

// unpackAll unpacks the archives among a link's files that planUnpack picks.
func unpackAll(ctx context.Context, parts map[string]archivePart, rc runCtx) {
	archives, notes := planUnpack(parts)
	for _, n := range notes {
		rc.ev.errorf("%s", n)
	}
	for _, a := range archives {
		if ctx.Err() != nil {
			return
		}
		name := filepath.Base(a.First)
		dest, err := extractArchive(ctx, a.First, extract.Options{SevenZip: rc.sevenZip, Source: rc.url})
		switch {
		case errors.Is(err, context.Canceled):
			return
		case errors.Is(err, extract.ErrNeeds7Zip):
			rc.ev.errorf("%s wasn't unpacked: 7z, rar and archives in parts need 7-Zip installed", name)
			continue
		case err != nil:
			rc.ev.errorf("could not unpack %s: %v", name, err)
			continue
		}
		rc.ev.infof("unpacked %s into %s", name, dest)
		if rc.opt.UnpackDelete {
			for _, p := range a.Parts {
				if err := os.Remove(p); err != nil {
					rc.ev.errorf("could not delete %s after unpacking it: %v", p, err)
				}
			}
		}
	}
}
