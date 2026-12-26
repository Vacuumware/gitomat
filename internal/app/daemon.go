package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/workflow"
)

const defaultPollInterval = time.Second

// DaemonOptions configures StartDaemon. Runners maps the runner names used in
// workflows to implementations. A zero PollInterval means one second; it
// paces both the scheduler and the stop check of running steps. RunCache, if
// set, is the cache the daemon shares with other readers of the same state
// directory, such as the web handler; otherwise the daemon keeps its own.
type DaemonOptions struct {
	Runners      map[string]runner.Runner
	PollInterval time.Duration
	Log          io.Writer
	RunCache     *RunCache
}

// Daemon is the only component that executes steps. It holds daemon.lock
// from StartDaemon until Close.
type Daemon struct {
	st     *store.Store
	getenv func(string) string
	opts   DaemonOptions
	lock   *store.Lock
	// slots caps the runs executing at once, and so their concurrent change
	// steps and evaluators, since a run executes one step at a time.
	slots chan struct{}
	wake  chan struct{}
	// runs spares each poll from re-reading the runs that did not change.
	runs *RunCache

	mu sync.Mutex
	// active holds the runs a goroutine of this daemon is executing.
	active   map[string]bool
	problems map[string]string
	notifier *notifier
	// draining stops all further claims; Run returns once active is empty.
	draining bool
	closed   bool

	// scheduled, if set, runs in Run between a poll's schedule and its drain
	// check, so tests can end a run in exactly that window.
	scheduled func()
}

// StartDaemon acquires daemon.lock and reconciles every project, marking runs
// a previous daemon left running as interrupted. Call Run to execute runs and
// Close to release the lock.
func StartDaemon(ctx context.Context, st *store.Store, getenv func(string) string, opts DaemonOptions) (*Daemon, error) {
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	if opts.RunCache == nil {
		opts.RunCache = NewRunCache()
	}
	cfg, settings, err := LoadSettings(st, getenv)
	if err != nil {
		return nil, err
	}
	if err := st.EnsureRoot(); err != nil {
		return nil, Errorf(CodeIO, "create state directory: %v", err)
	}
	lock, err := acquireDaemonLock(st)
	if err != nil {
		return nil, err
	}
	// A marker left by a crashed daemon must not make this one look draining.
	if err := removeDrainMarker(st); err != nil {
		lock.Release()
		return nil, err
	}
	d := &Daemon{
		st: st, getenv: getenv, opts: opts, lock: lock,
		slots:    make(chan struct{}, settings.MaxConcurrentSteps),
		wake:     make(chan struct{}, 1),
		runs:     opts.RunCache,
		active:   map[string]bool{},
		problems: map[string]string{},
	}
	d.notifier = newNotifier(d.logf)
	d.reconcileAll(ctx, cfg, true)
	return d, nil
}

// LoadSettings returns the config and its effective settings. A missing
// config.yaml means defaults and no projects.
func LoadSettings(st *store.Store, getenv func(string) string) (*store.Config, store.Settings, error) {
	cfg, err := st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		cfg, err = &store.Config{SchemaVersion: 1}, nil
	}
	if err != nil {
		return nil, store.Settings{}, configError(err)
	}
	settings, err := cfg.Settings(getenv)
	if err != nil {
		return nil, store.Settings{}, configError(err)
	}
	return cfg, settings, nil
}

// acquireDaemonLock retries briefly because CLI commands take the lock for an
// instant to find out whether a daemon is alive.
func acquireDaemonLock(st *store.Store) (*store.Lock, error) {
	for attempt := 0; ; attempt++ {
		l, err := store.TryLock(st.DaemonLockPath())
		switch {
		case err == nil:
			return l, nil
		case !errors.Is(err, store.ErrLocked):
			return nil, Errorf(CodeIO, "%v", err)
		case attempt == 5:
			return nil, Errorf(CodeDaemonRunning, "another gm up is already running on %s", st.Root)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Close removes the drain marker and then releases daemon.lock, so the
// marker never outlives the daemon it describes. Run must have returned.
// Close is idempotent.
func (d *Daemon) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	err := removeDrainMarker(d.st)
	return errors.Join(err, d.lock.Release())
}

func removeDrainMarker(st *store.Store) error {
	if err := os.Remove(st.DaemonDrainPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Errorf(CodeIO, "remove drain marker: %v", err)
	}
	return nil
}

// PollInterval is the effective interval between polls.
func (d *Daemon) PollInterval() time.Duration { return d.opts.PollInterval }

// Run polls the state directory and executes waiting runs until ctx is
// cancelled or, after Drain, no run is executing any more. It reports which:
// drained is false when ctx was cancelled. On cancellation it kills running
// steps; their runs are marked interrupted by the next StartDaemon. Either
// way it waits for its steps and for the notifications in flight to exit.
func (d *Daemon) Run(ctx context.Context) (drained bool) {
	defer d.notifier.wait()
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(d.opts.PollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		d.schedule(ctx, &wg)
		if d.scheduled != nil {
			d.scheduled()
		}
		// A cancellation that arrived during schedule wins over a drain that
		// completed in the same pass: the caller must not finish a drain it
		// was told to abandon.
		if ctx.Err() == nil && d.drained() {
			return true
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-d.wake:
		}
	}
	return false
}

// Drain makes the daemon claim no further runs and Run return once the runs
// it is executing have ended. No claim begins after Drain returns. It writes
// the drain marker for gm status. Draining cannot be undone, and a second call
// does nothing.
func (d *Daemon) Drain() {
	d.mu.Lock()
	if d.draining || d.closed {
		d.mu.Unlock()
		return
	}
	d.draining = true
	n := len(d.active)
	err := os.WriteFile(d.st.DaemonDrainPath(), nil, 0o644)
	d.mu.Unlock()
	if err != nil {
		d.report("drain marker", err)
	}
	d.logf("draining: %s\n", ExecutingRunsText(n))
	d.Wake()
}

// ExecutingRunsText counts executing runs in words, such as "1 executing run".
func ExecutingRunsText(n int) string {
	if n == 1 {
		return "1 executing run"
	}
	return fmt.Sprintf("%d executing runs", n)
}

func (d *Daemon) isDraining() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.draining
}

func (d *Daemon) drained() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.draining && len(d.active) == 0
}

// FinalPass reconciles every project and sends the notifications that calls
// for, like a poll that claims nothing, and waits for them. Called after a
// drained Run, once no request of this process can change a run any more, it
// notifies the runs that ended after the last poll had read them. It returns
// the error of an invalid config.yaml so that the caller can retry.
func (d *Daemon) FinalPass(ctx context.Context) error {
	cfg, _, err := LoadSettings(d.st, d.getenv)
	d.report("config", err)
	if err != nil {
		return err
	}
	d.reconcileAll(ctx, cfg, false)
	d.notifier.wait()
	return ctx.Err()
}

// Wake makes Run poll the state directory now instead of at the next tick.
func (d *Daemon) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// schedule reconciles every project and claims waiting runs in FIFO order
// while step slots are free and the daemon is not draining. A claimed run
// starts out holding its slot.
func (d *Daemon) schedule(ctx context.Context, wg *sync.WaitGroup) {
	cfg, _, err := LoadSettings(d.st, d.getenv)
	if err != nil {
		d.report("config", err)
		return
	}
	d.report("config", nil)
	for _, r := range d.reconcileAll(ctx, cfg, false) {
		if d.isDraining() {
			return
		}
		select {
		case d.slots <- struct{}{}:
		default:
			return
		}
		if d.isDraining() {
			<-d.slots
			return
		}
		e, err := d.claim(ctx, r.project, r.id)
		d.report("claim "+r.handle(), err)
		if e == nil {
			<-d.slots
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.execute(ctx)
			d.setActive(r, false)
			d.Wake()
		}()
	}
}

// reconcileAll reconciles every project, sends the notifications its runs
// call for, and returns the schedulable runs of all of them, oldest first.
func (d *Daemon) reconcileAll(ctx context.Context, cfg *store.Config, startup bool) []*run {
	var queued []*run
	d.runs.retainProjects(slices.Collect(maps.Keys(cfg.Projects)))
	for name := range cfg.Projects {
		l, err := d.st.LockProject(name)
		d.report("lock "+name, err)
		if err != nil {
			continue
		}
		runs, q, failed := d.reconcileProject(ctx, name, startup)
		l.Release()
		if ctx.Err() != nil {
			return nil
		}
		d.notifier.observe(name, runs, failed, cfg.Notify)
		queued = append(queued, q...)
	}
	slices.SortFunc(queued, func(a, b *run) int {
		if c := a.queued().TS.Compare(b.queued().TS); c != 0 {
			return c
		}
		return strings.Compare(a.project+"/"+a.id, b.project+"/"+b.id)
	})
	return queued
}

// reconcileProject reconciles one project, reports its problems, and returns
// its readable runs, of those its schedulable runs, and its problems by run ID
// ("" for the whole project). A waiting run whose parent could not be read or
// repaired is not schedulable, because the parent may not be superseded yet.
// The caller holds project.lock.
func (d *Daemon) reconcileProject(ctx context.Context, project string, startup bool) (runs, queued []*run, failed map[string]error) {
	runs, problems := reconcile(ctx, d.st, d.getenv, project, reconcileOptions{
		startup:    startup,
		childAlive: func(runID string) bool { return d.isActive(project, runID) },
		cache:      d.runs,
	})
	if ctx.Err() != nil {
		return nil, nil, nil
	}
	failed = map[string]error{}
	for _, p := range problems {
		failed[p.runID] = p.err
	}
	d.report("reconcile "+project, failed[""])
	for id, err := range failed {
		if id != "" {
			d.report("run "+runHandle(project, id), err)
		}
	}
	for _, r := range runs {
		if failed[r.id] == nil {
			d.report("run "+r.handle(), nil)
		}
		parentID := r.queued().ParentRunID
		if r.state.Status == runstate.Waiting && !d.isActive(project, r.id) && (parentID == "" || failed[parentID] == nil) {
			queued = append(queued, r)
		}
	}
	return runs, queued, failed
}

// claim reserves a waiting run under project.lock → run.lock. The
// project is reconciled again because it may have changed since the run was
// listed. claim returns nil if the run is no longer schedulable (e.g. it was
// stopped) or its frozen workflow is invalid, which ends the run in state
// error. Any other error leaves the run waiting, so the next poll tries again.
func (d *Daemon) claim(ctx context.Context, project, runID string) (*execution, error) {
	l, err := d.st.LockProject(project)
	if err != nil {
		return nil, err
	}
	defer l.Release()
	_, queued, _ := d.reconcileProject(ctx, project, false)
	i := slices.IndexFunc(queued, func(r *run) bool { return r.id == runID })
	if i < 0 {
		return nil, nil
	}
	r := queued[i]
	var e *execution
	err = withRunLock(r, func() error {
		next, err := newExecution(d, r)
		var invalid *invalidWorkflowError
		if errors.As(err, &invalid) {
			return r.append(runstate.Event{
				Event: runstate.RunEnded, Reason: runstate.WorkflowInvalid,
				Detail: map[string]any{"message": invalid.Error(), "outcome": runstate.Error},
			})
		}
		if err != nil {
			return err
		}
		d.setActive(r, true)
		e = next
		return nil
	})
	return e, err
}

// invalidWorkflowError means a run can never execute its frozen workflow.
type invalidWorkflowError struct{ error }

func newExecution(d *Daemon, r *run) (*execution, error) {
	q := r.queued()
	data, err := os.ReadFile(d.st.WorkflowSnapshotPath(r.project, r.id))
	if err != nil {
		return nil, err
	}
	wf, err := workflow.Parse(detailString(q, "workflow")+".md", data)
	if err != nil {
		return nil, &invalidWorkflowError{err}
	}
	ticket, err := os.ReadFile(d.st.TicketSnapshotPath(r.project, r.id))
	if err != nil {
		return nil, err
	}
	_, settings, err := LoadSettings(d.st, d.getenv)
	if err != nil {
		return nil, err
	}
	if r.state.StepIndex > len(wf.Steps) {
		return nil, &invalidWorkflowError{fmt.Errorf("cursor outside workflow %s", wf.Name)}
	}
	return &execution{
		d: d, project: r.project, runID: r.id, queued: q,
		wf: wf.Resolve(defaults(settings)), ticket: string(ticket),
		wt: d.st.WorktreePath(r.project, r.id), state: r.state, events: r.events, grace: settings.KillGrace,
	}, nil
}

func defaults(s store.Settings) workflow.Defaults {
	return workflow.Defaults{Runner: s.Runner, Model: s.Model, StepTimeout: s.StepTimeout}
}

func (d *Daemon) setActive(r *run, active bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if active {
		d.active[r.project+"/"+r.id] = true
	} else {
		delete(d.active, r.project+"/"+r.id)
	}
}

func (d *Daemon) isActive(project, runID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active[project+"/"+runID]
}

// report logs a problem once until it changes or clears (nil), so a condition
// that persists across polls does not flood the log.
func (d *Daemon) report(key string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil {
		delete(d.problems, key)
		return
	}
	if msg := err.Error(); d.problems[key] != msg {
		d.problems[key] = msg
		fmt.Fprintf(d.opts.Log, "gm: %s: %s\n", key, msg)
	}
}

// logf writes to the daemon log, which notification goroutines share.
func (d *Daemon) logf(format string, args ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fmt.Fprintf(d.opts.Log, format, args...)
}
