package app

import (
	"context"
	"os"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// requestLanding records land_requested for a waiting run without moving the
// target branch, as a crash right after the event would. It returns the
// squash commit.
func (f *runFixture) requestLanding(runID string) string {
	f.t.Helper()
	r := f.load(runID)
	base := gittest.Git(f.t, f.repo, "rev-parse", "main")
	squash, err := gitx.SquashCommit(context.Background(), f.repo, r.state.CandidateSHA, base, "squash")
	if err != nil {
		f.t.Fatal(err)
	}
	f.appendEvents(runID, runstate.Event{
		Event: runstate.LandRequested, Actor: "alice", CommitSHA: r.state.CandidateSHA,
		Detail: map[string]any{"expected_branch_sha": base, "squash_sha": squash},
	})
	return squash
}

// queueRevision queues a revision of a waiting run without superseding it, as
// a crash right after the child's run_queued would. It returns the child ID.
func (f *runFixture) queueRevision(parentID string) string {
	f.t.Helper()
	parent := f.load(parentID)
	ticket, err := os.ReadFile(f.st.TicketSnapshotPath("demo", parentID))
	if err != nil {
		f.t.Fatal(err)
	}
	wf, err := os.ReadFile(f.st.WorkflowSnapshotPath("demo", parentID))
	if err != nil {
		f.t.Fatal(err)
	}
	head := parent.state.HeadSHA
	ref := ids.Ref{Project: "demo", ID: parent.ticketID()}
	childID, err := reserveRun(context.Background(), f.st, f.repo, ref, head, ticket, wf)
	if err != nil {
		f.t.Fatal(err)
	}
	child := &run{st: f.st, project: "demo", id: childID}
	if err := child.append(runstate.Event{
		Event: runstate.RunQueued, Actor: "carol", ParentRunID: parentID, ParentKind: "revise",
		BaseSHA: parent.queued().BaseSHA, HeadSHA: head,
		Detail: map[string]any{"workflow": "default", "start_step": "implement", "comment": "Rename the flag."},
	}); err != nil {
		f.t.Fatal(err)
	}
	return childID
}

func (f *runFixture) reconcile() []runProblem {
	f.t.Helper()
	l, err := f.st.LockProject("demo")
	if err != nil {
		f.t.Fatal(err)
	}
	defer l.Release()
	_, problems := reconcile(context.Background(), f.st, f.getenv, "demo", cliReconcile(f.st))
	return problems
}

func TestReconcileLanding(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		after func(f *runFixture, squash string)
		state string
	}{
		"not landed yet is retried": {func(*runFixture, string) {}, runstate.Merged},
		"already landed": {func(f *runFixture, squash string) {
			gittest.Git(f.t, f.repo, "merge", "--quiet", "--ff-only", squash)
		}, runstate.Merged},
		"landed under a newer tip": {func(f *runFixture, squash string) {
			gittest.Git(f.t, f.repo, "merge", "--quiet", "--ff-only", squash)
			gittest.Git(f.t, f.repo, "commit", "--quiet", "--allow-empty", "-m", "newer")
		}, runstate.Merged},
		"diverged": {func(f *runFixture, squash string) {
			gittest.Git(f.t, f.repo, "commit", "--quiet", "--allow-empty", "-m", "other")
		}, runstate.WaitingGate},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			f.runNew("ticket-001")
			f.waitAtGate(testRun)
			squash := f.requestLanding(testRun)
			c.after(f, squash)
			if problems := f.reconcile(); len(problems) != 0 {
				t.Fatalf("problems = %v", problems)
			}
			r := f.load(testRun)
			if r.state.Status != c.state || f.worktreePresent(testRun) != (c.state == runstate.WaitingGate) {
				t.Fatalf("state = %+v, worktree = %v", r.state, f.worktreePresent(testRun))
			}
			if c.state == runstate.Merged {
				gittest.Git(t, f.repo, "merge-base", "--is-ancestor", squash, "main")
			}
			events := len(r.events)
			f.reconcile()
			if len(f.load(testRun).events) != events {
				t.Fatal("reconciliation is not idempotent")
			}
		})
	}
}

func TestReconcileDirtyLandingStaysPending(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	f.requestLanding(testRun)
	gittest.WriteFile(t, f.repo, "README.md", "dirty\n")
	problems := f.reconcile()
	if len(problems) != 1 {
		t.Fatalf("problems = %v", problems)
	}
	wantCode(t, problems[0].err, CodeLandPending)
	gittest.WriteFile(t, f.repo, "README.md", "hello\n")
	if problems := f.reconcile(); len(problems) != 0 || f.load(testRun).state.Status != runstate.Merged {
		t.Fatalf("problems = %v, state = %+v", problems, f.load(testRun).state)
	}
}

func TestReconcileHalfFinishedSupersede(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	child := f.queueRevision(testRun)
	_, err := f.stop(testRun)
	wantCode(t, err, CodeSuperseded)
	if s := f.load(testRun).state; s.SupersededBy != child || f.worktreePresent(testRun) {
		t.Fatalf("state = %+v", s)
	}
}

func TestReconcileLeavesWorktreesToLiveDaemon(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.appendEvents(testRun, runstate.Event{Event: runstate.RunStarted})
	f.addWorktree(testRun)
	daemon, err := store.TryLock(f.st.DaemonLockPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	f.reconcile()
	if !f.worktreePresent(testRun) {
		t.Fatal("worktree removed while a step may still be running")
	}
	daemon.Release()
	f.reconcile()
	if f.worktreePresent(testRun) {
		t.Fatal("leftover worktree not removed")
	}
}
