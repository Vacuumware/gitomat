package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// drainingDaemon is a daemon whose Run the test observes.
type drainingDaemon struct {
	*Daemon
	log    *syncBuffer
	cancel context.CancelFunc
	done   chan struct{}

	// runResult is what Run returned; read it after done is closed.
	runResult bool
}

// runDaemon starts a daemon and runs it in the background. setup, if set,
// configures the daemon before Run starts.
func (f *runFixture) runDaemon(runners map[string]runner.Runner, poll time.Duration, setup func(*Daemon)) *drainingDaemon {
	f.t.Helper()
	log := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	d, err := StartDaemon(ctx, f.st, f.getenv, DaemonOptions{Runners: runners, PollInterval: poll, Log: log})
	if err != nil {
		cancel()
		f.t.Fatal(err)
	}
	if setup != nil {
		setup(d)
	}
	dd := &drainingDaemon{Daemon: d, log: log, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(dd.done)
		dd.runResult = d.Run(ctx)
	}()
	f.t.Cleanup(func() {
		cancel()
		<-dd.done
		d.Close()
	})
	return dd
}

// wait waits for Run to return and reports whether it drained.
func (dd *drainingDaemon) wait(t *testing.T) bool {
	t.Helper()
	select {
	case <-dd.done:
		return dd.runResult
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return")
		return false
	}
}

func (dd *drainingDaemon) returned() bool {
	select {
	case <-dd.done:
		return true
	default:
		return false
	}
}

// blockingRunners returns runners whose change step blocks until release is
// closed, or until it is killed, and then writes a file.
func blockingRunners(t *testing.T, release <-chan struct{}) map[string]runner.Runner {
	return fakes(func(ctx context.Context, req runner.Request) (runner.Result, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return runner.Result{}, ctx.Err()
		}
		gittest.WriteFile(t, req.Worktree, "feature.txt", "x\n")
		return runner.Result{}, nil
	}, say(passVerdict))
}

func (f *runFixture) waitStatus(runID, status string) {
	f.t.Helper()
	eventually(f.t, runID+" to be "+status, func() bool { return f.load(runID).state.Status == status })
}

func (f *runFixture) markerExists() bool {
	_, err := os.Stat(f.st.DaemonDrainPath())
	return err == nil
}

// wantDaemonGone checks that the marker is gone and daemon.lock is free.
func (f *runFixture) wantDaemonGone() {
	f.t.Helper()
	if f.markerExists() {
		f.t.Error("drain marker outlived the daemon")
	}
	l, err := store.TryLock(f.st.DaemonLockPath())
	if err != nil {
		f.t.Fatalf("daemon.lock: %v", err)
	}
	l.Release()
}

func TestDrainFinishesExecutingRunAndRestartPicksUpQueue(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	out := f.notifyOn(runstate.Passed)
	a := f.runNew("ticket-001")
	release := make(chan struct{})
	dd := f.runDaemon(blockingRunners(t, release), 10*time.Millisecond, nil)
	f.waitStatus(a, runstate.Working)

	dd.Drain()
	dd.Drain()
	b := f.runNew(f.newTicket("Second"))
	c := f.runNew(f.newTicket("Third"))
	time.Sleep(100 * time.Millisecond)
	for _, id := range []string{b, c} {
		if s := f.load(id).state.Status; s != runstate.Waiting {
			t.Fatalf("%s = %s while draining", id, s)
		}
	}
	if dd.returned() {
		t.Fatal("Run returned with a run executing")
	}
	if !f.markerExists() {
		t.Fatal("no drain marker while draining")
	}
	if got, want := f.status("", false).Daemon, (DaemonStatus{Running: true, Draining: true, ExecutingRuns: 1}); got != want {
		t.Fatalf("daemon status = %+v, want %+v", got, want)
	}
	if log := dd.log.String(); strings.Count(log, "draining: ") != 1 || !strings.Contains(log, "draining: 1 executing run\n") {
		t.Fatalf("log = %q", log)
	}

	close(release)
	if !dd.wait(t) {
		t.Fatal("Run did not report a drain")
	}
	if s := f.load(a).state.Status; s != runstate.Passed {
		t.Fatalf("A = %s, want passed", s)
	}
	if err := dd.FinalPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := notifiedStates(t, out), []string{"demo/001-001 passed "}; !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
	}
	if err := dd.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantDaemonGone()

	// The next daemon keeps the queue through startup and claims it oldest
	// first.
	one := 1
	f.setConfig(func(cfg *store.Config) { cfg.Limits.MaxConcurrentSteps = &one })
	var mu sync.Mutex
	var order []string
	runners := fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		mu.Lock()
		order = append(order, filepath.Base(req.Worktree))
		mu.Unlock()
		gittest.WriteFile(t, req.Worktree, "feature.txt", "x\n")
		return runner.Result{}, nil
	}, say(passVerdict))
	f.runDaemon(runners, 10*time.Millisecond, func(*Daemon) {
		for _, id := range []string{b, c} {
			if s := f.load(id).state.Status; s != runstate.Waiting {
				t.Errorf("%s = %s after startup", id, s)
			}
		}
	})
	for _, id := range []string{b, c} {
		if r := f.waitSettled(id); r.state.Status != runstate.Passed {
			t.Fatalf("%s: %v", id, eventNames(r))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, []string{b, c}) {
		t.Fatalf("order = %v, want %v", order, []string{b, c})
	}
}

// endInExitPoll returns a daemon setup that, in the first poll after Drain,
// releases the executing run runID once the poll has read its project and
// waits for it to leave the active set before the poll's drain check. then,
// if set, runs right after.
func endInExitPoll(t *testing.T, runID string, release chan struct{}, then func()) func(*Daemon) {
	return func(d *Daemon) {
		d.scheduled = func() {
			if !d.isDraining() || !d.isActive("demo", runID) {
				return
			}
			close(release)
			for deadline := time.Now().Add(20 * time.Second); d.isActive("demo", runID); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Error(runID + " did not end")
					return
				}
			}
			if then != nil {
				then()
			}
		}
	}
}

// TestFinalPassNotifiesRunEndedDuringExitPoll ends the last executing run
// after a poll has read its project but before that poll's drain check.
func TestFinalPassNotifiesRunEndedDuringExitPoll(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	out := f.notifyOn(runstate.Passed)
	a := f.runNew("ticket-001")
	release := make(chan struct{})
	dd := f.runDaemon(blockingRunners(t, release), 10*time.Millisecond, endInExitPoll(t, a, release, nil))
	f.waitStatus(a, runstate.Working)
	dd.Drain()
	if !dd.wait(t) {
		t.Fatal("Run did not report a drain")
	}
	if s := f.load(a).state.Status; s != runstate.Passed {
		t.Fatalf("A = %s, want passed", s)
	}
	if got := notifiedStates(t, out); len(got) != 0 {
		t.Fatalf("notified %q before the final pass; the hook missed its window", got)
	}
	if err := dd.FinalPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := notifiedStates(t, out), []string{"demo/001-001 passed "}; !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
	}
	if err := dd.FinalPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := notifiedStates(t, out); len(got) != 1 {
		t.Fatalf("a second final pass notified again: %q", got)
	}
}

func TestFinalPassRetriesInvalidConfig(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	out := f.notifyOn(runstate.Passed)
	a := f.runNew("ticket-001")
	config, err := os.ReadFile(f.st.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	// The executing run reads config.yaml, so it breaks only after A ended.
	breakConfig := func() {
		if err := os.WriteFile(f.st.ConfigPath(), []byte("schema_version: [\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	release := make(chan struct{})
	dd := f.runDaemon(blockingRunners(t, release), 10*time.Millisecond, endInExitPoll(t, a, release, breakConfig))
	f.waitStatus(a, runstate.Working)
	dd.Drain()
	if !dd.wait(t) {
		t.Fatal("Run did not report a drain")
	}
	if err := dd.FinalPass(context.Background()); err == nil {
		t.Fatal("FinalPass succeeded with an invalid config")
	}
	if !f.markerExists() {
		t.Error("drain marker removed after a failed final pass")
	}
	if _, err := store.TryLock(f.st.DaemonLockPath()); !errors.Is(err, store.ErrLocked) {
		t.Errorf("daemon.lock after a failed final pass: %v", err)
	}
	if got := notifiedStates(t, out); len(got) != 0 {
		t.Fatalf("notified %q with an invalid config", got)
	}

	if err := os.WriteFile(f.st.ConfigPath(), config, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dd.FinalPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := notifiedStates(t, out), []string{"demo/001-001 passed "}; !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
	}
}

func TestIdleDrainReturnsWithoutClaiming(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	// The poll interval is far longer than the test, so only Drain's wake-up
	// can make Run return.
	dd := f.runDaemon(fakes(say(""), say(passVerdict)), time.Hour, func(d *Daemon) { d.Drain() })
	w := f.runNew("ticket-001")
	if !dd.wait(t) {
		t.Fatal("Run did not report a drain")
	}
	if s := f.load(w).state.Status; s != runstate.Waiting {
		t.Fatalf("waiting run = %s after an idle drain", s)
	}
	if log := dd.log.String(); !strings.Contains(log, "draining: 0 executing runs\n") {
		t.Fatalf("log = %q", log)
	}
	if err := dd.FinalPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := dd.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantDaemonGone()
}

func TestStopWorksWhileDraining(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	a := f.runNew("ticket-001")
	dd := f.runDaemon(blockingRunners(t, nil), 10*time.Millisecond, nil)
	f.waitStatus(a, runstate.Working)
	dd.Drain()
	if _, err := f.stop(a); err != nil {
		t.Fatal(err)
	}
	if !dd.wait(t) {
		t.Fatal("Run did not report a drain")
	}
	if s := f.load(a).state.Status; s != runstate.Cancelled {
		t.Fatalf("A = %s, want cancelled", s)
	}
}

func TestCancelWhileDrainingInterrupts(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	a := f.runNew("ticket-001")
	dd := f.runDaemon(blockingRunners(t, nil), 10*time.Millisecond, nil)
	f.waitStatus(a, runstate.Working)
	dd.Drain()
	dd.cancel()
	if dd.wait(t) {
		t.Fatal("Run reported a drain after cancellation")
	}
	if err := dd.Close(); err != nil {
		t.Fatal(err)
	}
	f.wantDaemonGone()
	f.idleDaemon(nil)
	wantFailed(t, f.load(a), runstate.Interrupted)
}

// TestCancelDuringExitPollIsNotADrain cancels Run in the poll in which the
// last executing run leaves the active set, before that poll's drain check.
func TestCancelDuringExitPollIsNotADrain(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	a := f.runNew("ticket-001")
	release := make(chan struct{})
	var dd *drainingDaemon
	dd = f.runDaemon(blockingRunners(t, release), 10*time.Millisecond, endInExitPoll(t, a, release, func() { dd.cancel() }))
	f.waitStatus(a, runstate.Working)
	dd.Drain()
	if dd.wait(t) {
		t.Fatal("Run reported a drain after cancellation")
	}
}

func TestStaleDrainMarker(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.idleDaemon(nil).Close()
	if err := os.WriteFile(f.st.DaemonDrainPath(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := f.status("", false).Daemon; got != (DaemonStatus{}) {
		t.Fatalf("daemon status = %+v with a stale marker", got)
	}
	f.idleDaemon(nil)
	if f.markerExists() {
		t.Fatal("StartDaemon kept a stale marker")
	}
	if got := f.status("", false).Daemon; got != (DaemonStatus{Running: true}) {
		t.Fatalf("daemon status = %+v", got)
	}
}

// addProject registers another repository with testWorkflow and one ticket.
func (f *runFixture) addProject(name string) {
	f.t.Helper()
	repo := gittest.NewRepo(f.t, name, "main")
	gittest.WriteFile(f.t, repo, ".gitomat/workflows/default.md", workflowWithCmd(`["true"]`))
	gittest.Git(f.t, repo, "add", ".gitomat")
	gittest.Git(f.t, repo, "commit", "--quiet", "-m", "Add workflow")
	if _, err := Init(context.Background(), f.st, f.getenv, InitRequest{Path: repo}); err != nil {
		f.t.Fatal(err)
	}
	if _, err := TicketNew(context.Background(), f.st, f.getenv, TicketNewRequest{
		Project: name, Title: "Other", Body: "Body.", Actor: "alice"}); err != nil {
		f.t.Fatal(err)
	}
}

func TestStatusCountsExecutingRunsOfAllProjects(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.addProject("other")
	working := func(project, runID string) {
		r, err := loadRun(f.st, project, runID)
		if err != nil {
			t.Fatal(err)
		}
		if err := appendAll(r, []runstate.Event{{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: r.state.HeadSHA}}); err != nil {
			t.Fatal(err)
		}
	}
	demo := f.runNew("ticket-001")
	f.runNew(f.newTicket("Queued"))
	other, err := RunNew(context.Background(), f.st, f.getenv, "other/ticket-001", "alice")
	if err != nil {
		t.Fatal(err)
	}
	// The daemon never polls, so the runs stay as written after its startup.
	d := f.idleDaemon(nil)
	working("demo", demo)
	working("other", other.RunID)
	if got := f.status("demo", false).Daemon; got != (DaemonStatus{Running: true}) {
		t.Fatalf("daemon status = %+v before the drain", got)
	}
	d.Drain()
	want := DaemonStatus{Running: true, Draining: true, ExecutingRuns: 2}
	for _, project := range []string{"", "demo"} {
		if got := f.status(project, false).Daemon; got != want {
			t.Errorf("status %q: daemon = %+v, want %+v", project, got, want)
		}
	}
}
