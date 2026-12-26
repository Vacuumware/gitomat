package app

import (
	"context"
	"errors"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// reconcileOptions adapts reconciliation to its caller. startup marks runs
// left running by a previous daemon as interrupted. childAlive reports
// whether a step process of a run may still be using its worktree. cache, if
// set, serves unchanged runs without reading them again.
type reconcileOptions struct {
	startup    bool
	childAlive func(runID string) bool
	cache      *RunCache
}

// cliReconcile is used outside the daemon's scheduler, where live runs may be
// executing under gm up. Only the daemon knows whether a child is alive, so
// worktree cleanup is left to it while it runs.
func cliReconcile(st *store.Store) reconcileOptions {
	return reconcileOptions{childAlive: func(string) bool { return daemonAlive(st) }}
}

// daemonAlive reports whether a gm up process holds daemon.lock.
func daemonAlive(st *store.Store) bool {
	l, err := store.TryLock(st.DaemonLockPath())
	if err != nil {
		return true
	}
	l.Release()
	return false
}

// runProblem is a run that could not be read or repaired. runID is empty for
// a problem that affects the whole project.
type runProblem struct {
	runID string
	err   error
}

// reconcile performs every crash repair of a project (spec §3.5). It is
// deterministic and idempotent, and one broken run does not keep the others
// from being repaired. It returns all readable runs with their states after
// repair. The caller holds project.lock.
func reconcile(ctx context.Context, st *store.Store, getenv func(string) string, project string, opts reconcileOptions) ([]*run, []runProblem) {
	runIDs, err := st.ListRunIDs(project)
	if err != nil {
		return nil, []runProblem{{err: Errorf(CodeIO, "%v", err)}}
	}
	var runs []*run
	var problems []runProblem
	byID := map[string]*run{}
	opts.cache.retainRuns(project, runIDs)
	for _, id := range runIDs {
		r, err := opts.cache.load(st, project, id)
		if err != nil {
			problems = append(problems, runProblem{id, err})
		} else if r != nil {
			runs = append(runs, r)
			byID[id] = r
		}
	}

	repair := func(r *run, fn func() error) {
		if err := withRunLock(r, fn); err != nil {
			problems = append(problems, runProblem{r.id, err})
		}
	}
	for _, r := range runs {
		if opts.startup && r.state.Executing() {
			repair(r, func() error {
				return r.append(runstate.Event{Event: runstate.RunEnded, Detail: map[string]any{"outcome": runstate.Error}, Reason: runstate.Interrupted})
			})
		}
	}
	for _, child := range runs {
		parent := byID[child.queued().ParentRunID]
		if parent != nil && !parent.state.Busy() && !parent.state.Final() {
			repair(parent, func() error {
				return parent.append(supersededBy(child))
			})
		}
	}
	for _, r := range runs {
		if r.state.Status == runstate.Merging {
			repair(r, func() error { return recoverLanding(ctx, st, getenv, r) })
		}
	}
	for _, r := range runs {
		if r.state.Busy() || r.state.Status == runstate.Error {
			continue
		}
		present, err := st.WorktreePresent(project, r.id)
		if err == nil && present && !opts.childAlive(r.id) {
			err = RemoveRunWorktree(ctx, st, getenv, project, r.id)
		}
		if err != nil {
			problems = append(problems, runProblem{r.id, err})
		}
	}
	return runs, problems
}

func withRunLock(r *run, fn func() error) error {
	l, err := r.st.LockRun(r.project, r.id)
	if err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	defer l.Release()
	return fn()
}

// recoverLanding resolves a landing interrupted after land_requested by
// inspecting the target branch. A transient failure leaves the run merging
// and returns land_pending. The caller holds project.lock and run.lock.
func recoverLanding(ctx context.Context, st *store.Store, getenv func(string) string, r *run) error {
	p, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		return err
	}
	bl, err := st.LockBranch(r.project)
	if err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	defer bl.Release()

	var requested runstate.Event
	for _, e := range r.events {
		if e.Event == runstate.LandRequested {
			requested = e
		}
	}
	squash, expected := detailString(requested, "squash_sha"), detailString(requested, "expected_branch_sha")
	if squash == "" || expected == "" {
		return Errorf(CodeCorruptLog, "%s: land_requested lacks squash_sha or expected_branch_sha", r.handle())
	}
	current, err := gitx.BranchSHA(ctx, repo, p.Branch)
	if err != nil {
		return Errorf(CodeLandPending, "landing pending: %v", err)
	}
	landed, err := gitx.IsAncestor(ctx, repo, squash, current)
	if err != nil {
		return Errorf(CodeLandPending, "landing pending: %v", err)
	}
	if !landed && current == expected {
		err := ApplyLanding(ctx, Landing{
			Project: r.project, RunID: r.id, RepoPath: repo, Branch: p.Branch,
			CandidateSHA: r.state.HeadSHA, ExpectedBranchSHA: expected, SquashSHA: squash,
		})
		var appErr *Error
		switch {
		case err == nil:
			landed = true
		case errors.As(err, &appErr) && appErr.Code == CodeStaleBranch:
			current, _ = appErr.Detail["current_branch_sha"].(string)
		default:
			return err
		}
	}
	if landed {
		return r.append(runstate.Event{Event: runstate.Merged, CommitSHA: r.state.HeadSHA, MergedSHA: squash})
	}
	return r.append(runstate.Event{
		Event: runstate.LandBlocked, Reason: runstate.StaleBranch,
		Detail: map[string]any{"current_branch_sha": current},
	})
}

func detailString(e runstate.Event, key string) string {
	s, _ := e.Detail[key].(string)
	return s
}
