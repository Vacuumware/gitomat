package app

import (
	"context"
	"errors"
	"fmt"
	"io"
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
// paces both the scheduler and the stop check of running steps.
type DaemonOptions struct {
	Runners      map[string]runner.Runner
	PollInterval time.Duration
	Log          io.Writer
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

	mu sync.Mutex
	// active holds the runs a goroutine of this daemon is executing.
	active   map[string]bool
	problems map[string]string
	notifier *notifier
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
	d := &Daemon{
		st: st, getenv: getenv, opts: opts, lock: lock,
		slots:    make(chan struct{}, settings.MaxConcurrentSteps),
		wake:     make(chan struct{}, 1),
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

// Close releases daemon.lock. Run must have returned.
func (d *Daemon) Close() error { return d.lock.Release() }

// Run polls the state directory and executes waiting runs until ctx is
// cancelled. It then kills running steps and waits for them and for the
// notifications in flight to exit; their runs are marked interrupted by the
// next StartDaemon.
func (d *Daemon) Run(ctx context.Context) {
	defer d.notifier.wait()
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(d.opts.PollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		d.schedule(ctx, &wg)
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-d.wake:
		}
	}
}

// Wake makes Run poll the state directory now instead of at the next tick.
func (d *Daemon) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// schedule reconciles every project and claims waiting runs in FIFO order
// while step slots are free. A claimed run starts out holding its slot.
func (d *Daemon) schedule(ctx context.Context, wg *sync.WaitGroup) {
	cfg, _, err := LoadSettings(d.st, d.getenv)
	if err != nil {
		d.report("config", err)
		return
	}
	d.report("config", nil)
	for _, r := range d.reconcileAll(ctx, cfg, false) {
		select {
		case d.slots <- struct{}{}:
		default:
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
