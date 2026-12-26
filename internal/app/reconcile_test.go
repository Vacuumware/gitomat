package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	squash, err := gitx.SquashCommit(context.Background(), f.repo, r.state.HeadSHA, base, "squash")
	if err != nil {
		f.t.Fatal(err)
	}
	f.appendEvents(runID, runstate.Event{
		Event: runstate.LandRequested, Actor: "alice", CommitSHA: r.state.HeadSHA,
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
	child, err := queueRun(context.Background(), f.st, f.repo, ref, runSource{
		ticket: ticket, workflow: wf, start: func(string) (string, error) { return head, nil },
	}, runstate.Event{
		Actor: "carol", ParentRunID: parentID, ParentKind: "revise", BaseSHA: parent.queued().BaseSHA,
		Detail: map[string]any{"workflow": "default", "comment": "Rename the flag."},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return child.id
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
		}, runstate.Passed},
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
			if r.state.Status != c.state || f.worktreePresent(testRun) {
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

// breakGitAfterLanding puts a git wrapper on PATH whose fast-forward merge
// moves the branch but reports a failure. Once the caller has seen the moved
// branch, every later git command named broken fails too. The returned
// function restores the real git.
func breakGitAfterLanding(t *testing.T, broken string) (restore func()) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, path := t.TempDir(), os.Getenv("PATH")
	script := `#!/bin/sh
real='` + git + `'
state='` + dir + `'
case " $* " in
*" merge --ff-only "*)
	"$real" "$@" || exit
	touch "$state/landed"
	echo "fatal: I/O error after ref update" >&2
	exit 128 ;;
*" ` + broken + ` "*)
	if [ -e "$state/seen" ]; then
		echo "fatal: transient I/O error" >&2
		exit 128
	fi ;;
esac
case " $* " in
*" show-ref --verify --hash "*)
	if [ -e "$state/landed" ]; then touch "$state/seen"; fi ;;
esac
exec "$real" "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+path)
	return func() {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, "seen")); err != nil {
			t.Fatal("the moved branch was never observed")
		}
		t.Setenv("PATH", path)
	}
}

func TestUnverifiedLandingStaysPending(t *testing.T) {
	for _, broken := range []string{"for-each-ref", "merge-base"} {
		for _, recovering := range []bool{false, true} {
			name := broken + " fails during approve"
			if recovering {
				name = broken + " fails during recovery"
			}
			t.Run(name, func(t *testing.T) {
				f, head := waitingFixture(t)
				if recovering {
					f.requestLanding(testRun)
				}
				restore := breakGitAfterLanding(t, broken)
				var err error
				if recovering {
					problems := f.reconcile()
					if len(problems) != 1 {
						t.Fatalf("problems = %v", problems)
					}
					err = problems[0].err
				} else {
					_, err = f.approve(testRun, head)
				}
				restore()
				wantCode(t, err, CodeLandPending)
				r := f.load(testRun)
				if r.state.Status != runstate.Merging || lastOf(r).Event != runstate.LandRequested {
					t.Fatalf("state = %+v, events = %v", r.state, eventNames(r))
				}

				squash := detailString(lastOf(r), "squash_sha")
				if problems := f.reconcile(); len(problems) != 0 {
					t.Fatalf("problems = %v", problems)
				}
				r = f.load(testRun)
				if r.state.Status != runstate.Merged || r.state.MergedSHA != squash || f.git("rev-parse", "main") != squash {
					t.Fatalf("state = %+v, want merged at %s", r.state, squash)
				}
			})
		}
	}
}

func TestReconcileHalfFinishedSupersede(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	child := f.queueRevision(testRun)
	res, err := f.stop(testRun)
	if err != nil || !res.Idempotent {
		t.Fatal(res, err)
	}
	if s := f.load(testRun).state; s.SupersededBy != child || f.worktreePresent(testRun) {
		t.Fatalf("state = %+v", s)
	}
}

func TestReconcileLeavesWorktreesToLiveDaemon(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.appendEvents(testRun, runstate.Event{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: f.load(testRun).state.HeadSHA})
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
