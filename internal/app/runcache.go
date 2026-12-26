package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/vacuumware/gitomat/internal/store"
)

// RunCache keeps the replayed state of runs across daemon polls and web
// requests, so that each re-reads only the runs whose events.jsonl or
// workflow.md changed. A file is taken as unchanged while its size and
// modification time are. A RunCache serves the runs of one state directory
// and is safe for concurrent use.
type RunCache struct {
	mu sync.Mutex
	// entries maps project → run ID → cached run.
	entries map[string]map[string]cachedRun
}

type runCacheKey struct{}

// WithRunCache returns ctx carrying c, which the run reads of this package
// called with that context then use. The cache rides on the context rather
// than on every read function's parameters because it never changes what a
// read returns, only how fast; the one-shot CLI simply goes without.
func WithRunCache(ctx context.Context, c *RunCache) context.Context {
	return context.WithValue(ctx, runCacheKey{}, c)
}

// runCacheOf returns the cache ctx carries, or nil, which reads from disk.
func runCacheOf(ctx context.Context) *RunCache {
	c, _ := ctx.Value(runCacheKey{}).(*RunCache)
	return c
}

// cachedRun is a run as of the stamped versions of its events.jsonl and
// workflow.md. Its derived fields are shared with every copy handed out, so
// they are computed at most once per version of those files.
type cachedRun struct {
	events, workflow fileStamp
	run              run
}

// derivedRun holds what is computed from a run's events and frozen workflow
// alone, each part once on first use. Copies of a run share it, which is safe
// because their events are equal; append gives the advanced run a new one.
type derivedRun struct {
	activityOnce sync.Once
	activity     time.Time
	progressOnce sync.Once
	progress     RunProgress
}

// derivedFields returns r's derived fields, starting them for a run that has
// none yet.
func (r *run) derivedFields() *derivedRun {
	if r.derived == nil {
		r.derived = &derivedRun{}
	}
	return r.derived
}

// fileStamp identifies a version of a file. The zero value stands for a
// missing file.
type fileStamp struct {
	exists  bool
	size    int64
	modTime time.Time
}

// NewRunCache returns an empty cache.
func NewRunCache() *RunCache {
	return &RunCache{entries: map[string]map[string]cachedRun{}}
}

func stampFile(path string) (fileStamp, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{exists: true, size: fi.Size(), modTime: fi.ModTime()}, nil
}

// load is loadRun served from the cache when both files are unchanged. A nil
// cache always reads from disk. Errors and runs without events are not
// cached. The files are stamped before they are read, so a write racing the
// read leaves a stamp that the next load sees as changed.
func (c *RunCache) load(st *store.Store, project, runID string) (*run, error) {
	if c == nil {
		return loadRun(st, project, runID)
	}
	events, err := stampFile(st.EventsPath(project, runID))
	if err != nil {
		return nil, runLogError(err)
	}
	wf, err := stampFile(st.WorkflowSnapshotPath(project, runID))
	if err != nil {
		return nil, runLogError(err)
	}

	c.mu.Lock()
	cached, ok := c.entries[project][runID]
	c.mu.Unlock()
	if ok && cached.events == events && cached.workflow == wf {
		return cached.run.clone(), nil
	}

	r, err := loadRun(st, project, runID)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil || r == nil {
		delete(c.entries[project], runID)
		return r, err
	}
	if c.entries[project] == nil {
		c.entries[project] = map[string]cachedRun{}
	}
	c.entries[project][runID] = cachedRun{events: events, workflow: wf, run: *r.clone()}
	return r, nil
}

// retainRuns drops the cached runs of project that are not in runIDs.
func (c *RunCache) retainRuns(project string, runIDs []string) {
	if c == nil {
		return
	}
	keep := make(map[string]bool, len(runIDs))
	for _, id := range runIDs {
		keep[id] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.entries[project] {
		if !keep[id] {
			delete(c.entries[project], id)
		}
	}
}

// retainProjects drops the cached runs of projects not in names.
func (c *RunCache) retainProjects(names []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for name := range c.entries {
		if !slices.Contains(names, name) {
			delete(c.entries, name)
		}
	}
}

// clone returns a copy of r that its holder may advance with append without
// affecting r. Event details and the maps of State are shared; neither is
// ever modified in place.
func (r *run) clone() *run {
	c := *r
	c.events = slices.Clip(slices.Clone(r.events))
	return &c
}
