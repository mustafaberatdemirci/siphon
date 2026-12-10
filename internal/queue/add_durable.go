package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mustafaberatdemirci/siphon/internal/run"
	"github.com/mustafaberatdemirci/siphon/internal/site"
)

func newJob(siteName, outDir string, it site.Item) *Job {
	return &Job{
		ID:         jobID(outDir, it.SourcePage, it.Dir, it.Filename),
		Site:       siteName,
		SourcePage: it.SourcePage,
		OutDir:     outDir,
		Dir:        it.Dir,
		Filename:   it.Filename,
		Name:       it.Filename,
		Size:       it.Size,
		Index:      it.Index,
		State:      StateQueued,
		AddedAt:    time.Now(),
	}
}

// AddDurable accepts a browser handoff only after every resolved job can
// survive a restart. Resolution or persistence failure leaves the queue alone.
// The count includes jobs already queued or running for the same source.
func (e *Engine) AddDurable(ctx context.Context, rawURL, outDir string) (int, error) {
	if e.opt.StatePath == "" {
		return 0, errors.New("the queue has no state file")
	}
	r, idx := run.Pick(e.resolvers, rawURL)
	if r == nil {
		return 0, errors.New("no matching site for the download")
	}
	siteName := e.cfgs[idx].Name
	items := map[string]site.Item{}
	var jobs []*Job
	itemErrs, err := r.Resolve(ctx, rawURL, func(it site.Item) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		j := newJob(siteName, outDir, it)
		if _, seen := items[j.ID]; !seen {
			jobs = append(jobs, j)
			items[j.ID] = it
		}
		return nil
	})
	if err != nil {
		return 0, e.withNetworkNote(ctx, err, rawURL)
	}
	if len(itemErrs) > 0 {
		return 0, fmt.Errorf("could not resolve the whole download: %w", &itemErrs[0])
	}
	if len(jobs) == 0 {
		return 0, errors.New("the link resolved to no downloads")
	}
	accepted, err := e.commitDurable(ctx, jobs, items)
	if err != nil {
		return 0, err
	}
	for _, j := range accepted {
		e.changed(j)
	}
	e.kick()
	return len(accepted), nil
}

func (e *Engine) commitDurable(ctx context.Context, jobs []*Job, items map[string]site.Item) ([]Job, error) {
	// Same order as flush. Keep scheduling and edits out of the transaction
	// until the proposed queue replaces its last saved copy.
	e.flushMu.Lock()
	defer e.flushMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closing {
		return nil, errors.New("Siphon is closing")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next := make([]*Job, 0, len(e.jobs)+len(jobs))
	updates := map[string]*Job{}
	for _, current := range e.jobs {
		if _, wanted := items[current.ID]; !wanted {
			next = append(next, current)
			continue
		}
		if current.State.Finished() {
			return nil, errors.New("the download is already marked finished in Siphon")
		}
		copy := *current
		if copy.State.Resumable() {
			copy.State = StateQueued
			copy.Error = ""
			copy.RetryAt = time.Time{}
		}
		next = append(next, &copy)
		updates[copy.ID] = &copy
	}
	for _, j := range jobs {
		if e.byID[j.ID] == nil {
			next = append(next, j)
		}
	}
	if err := save(e.opt.StatePath, next); err != nil {
		return nil, fmt.Errorf("could not save the queue: %w", err)
	}
	accepted := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if existing := e.byID[j.ID]; existing != nil {
			*existing = *updates[j.ID]
			j = existing
		} else {
			e.jobs = append(e.jobs, j)
			e.byID[j.ID] = j
		}
		e.items[j.ID] = items[j.ID]
		accepted = append(accepted, *j)
	}
	return accepted, nil
}
