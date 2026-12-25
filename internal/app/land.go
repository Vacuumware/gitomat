package app

import (
	"context"
	"errors"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/protect"
	"github.com/vacuumware/gitomat/internal/store"
)

// LandRequest identifies a candidate approved for merge. Title and TicketID come
// from the run's frozen ticket snapshot and AllowProtectedPaths from its frozen
// workflow.
type LandRequest struct {
	Project             string
	TicketID            string
	Title               string
	RunID               string
	BaseSHA             string
	CandidateSHA        string
	AllowProtectedPaths []string
}

// Landing is a squash commit prepared for the project's target branch. Its
// SHAs are what land_requested records (spec §2.6, §4.6).
type Landing struct {
	Project           string
	RunID             string
	RepoPath          string
	Branch            string
	CandidateSHA      string
	ExpectedBranchSHA string
	SquashSHA         string
}

// LandHooks persist landing progress so state is written before acting.
// Requested runs after the squash commit is built and before the target
// branch moves; Merged runs after the branch moved and before the run's
// worktree is removed. Nil hooks are skipped.
type LandHooks struct {
	Requested func(Landing) error
	Merged    func(Landing) error
}

// Land runs the landing of spec §4.6 for a run whose merge checks already
// passed.
// The caller holds project.lock → run.lock → branch.lock.
func Land(ctx context.Context, st *store.Store, getenv func(string) string, req LandRequest, hooks LandHooks) (Landing, error) {
	l, err := PrepareLanding(ctx, st, getenv, req)
	if err != nil {
		return Landing{}, err
	}
	if hooks.Requested != nil {
		if err := hooks.Requested(l); err != nil {
			return Landing{}, err
		}
	}
	if err := ApplyLanding(ctx, l); err != nil {
		return l, err
	}
	if hooks.Merged != nil {
		if err := hooks.Merged(l); err != nil {
			return l, err
		}
	}
	return l, RemoveRunWorktree(ctx, st, getenv, req.Project, req.RunID)
}

// PrepareLanding verifies that the target branch still points to the run's
// base, that the base is an ancestor of the candidate, that no protected path
// changed, and that a checkout on the target branch has no tracked changes,
// then builds the squash commit without moving any ref.
func PrepareLanding(ctx context.Context, st *store.Store, getenv func(string) string, req LandRequest) (Landing, error) {
	p, repo, err := projectRepo(st, getenv, req.Project)
	if err != nil {
		return Landing{}, err
	}
	expected, err := branchTip(ctx, repo, req.Project, p)
	if err != nil {
		return Landing{}, err
	}
	if expected != req.BaseSHA {
		return Landing{}, staleBranch(p.Branch, expected)
	}

	ok, err := gitx.IsAncestor(ctx, repo, req.BaseSHA, req.CandidateSHA)
	if err != nil {
		return Landing{}, Errorf(CodeIO, "%v", err)
	}
	if !ok {
		return Landing{}, Errorf(CodeAncestryViolation, "base %s is not an ancestor of candidate %s", req.BaseSHA, req.CandidateSHA)
	}
	if err := checkProtected(ctx, repo, p, req.AllowProtectedPaths, req.BaseSHA, req.CandidateSHA); err != nil {
		return Landing{}, err
	}

	dirty, err := targetDirty(ctx, repo, p.Branch)
	if err != nil {
		return Landing{}, Errorf(CodeIO, "%v", err)
	}
	if dirty {
		return Landing{}, Errorf(CodeRepoDirty, "the checkout of %s in %s has tracked changes, is missing, or is checked out in several worktrees; commit or discard them (or prune or remove the extra worktrees) before landing", p.Branch, repo)
	}

	msg := gitx.SquashMessage(req.Title, req.TicketID, req.RunID, req.CandidateSHA)
	squash, err := gitx.SquashCommit(ctx, repo, req.CandidateSHA, expected, msg)
	if err != nil {
		return Landing{}, Errorf(CodeIO, "build squash commit: %v", err)
	}
	return Landing{
		Project:           req.Project,
		RunID:             req.RunID,
		RepoPath:          repo,
		Branch:            p.Branch,
		CandidateSHA:      req.CandidateSHA,
		ExpectedBranchSHA: expected,
		SquashSHA:         squash,
	}, nil
}

// ApplyLanding moves the target branch from ExpectedBranchSHA to SquashSHA.
// It returns stale_branch only if the branch is confirmed to have moved
// elsewhere, and land_pending for any other failure (including a checkout that
// became dirty), in which case the run stays merging and reconciliation retries.
func ApplyLanding(ctx context.Context, l Landing) error {
	err := gitx.LandBranch(ctx, l.RepoPath, l.Branch, l.SquashSHA, l.ExpectedBranchSHA, "gm land "+l.RunID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gitx.ErrStaleBranch):
		// The branch may have moved to or past the squash commit although Git
		// reported a failure, e.g. when it was killed after updating the ref.
		// Unless divergence is confirmed, the run must stay merging so that
		// reconciliation can still recognize a squash commit that landed.
		cur, err := gitx.BranchSHA(ctx, l.RepoPath, l.Branch)
		if err != nil {
			return Errorf(CodeLandPending, "landing pending: verify target branch: %v", err)
		}
		landed, err := gitx.IsAncestor(ctx, l.RepoPath, l.SquashSHA, cur)
		if err != nil {
			return Errorf(CodeLandPending, "landing pending: verify target branch: %v", err)
		}
		if landed {
			return nil
		}
		return staleBranch(l.Branch, cur)
	case errors.Is(err, gitx.ErrRepoDirty):
		return &Error{Code: CodeLandPending, Message: "landing pending: " + err.Error(), Detail: map[string]any{"reason": CodeRepoDirty}}
	default:
		return Errorf(CodeLandPending, "landing pending: %v", err)
	}
}

// RemoveRunWorktree removes a merged or cancelled run's worktree (spec §3.6).
// Its commits stay archived under refs/gm/runs/<run-id>. Removing a worktree
// that is already gone succeeds.
func RemoveRunWorktree(ctx context.Context, st *store.Store, getenv func(string) string, project, runID string) error {
	if !ids.ValidRun(runID) {
		return Errorf(CodeUsage, "invalid run id %q", runID)
	}
	_, repo, err := projectRepo(st, getenv, project)
	if err != nil {
		return err
	}
	if err := gitx.RemoveWorktree(ctx, repo, st.WorktreePath(project, runID)); err != nil {
		return Errorf(CodeIO, "remove worktree of %s: %v", runHandle(project, runID), err)
	}
	return nil
}

// checkProtected fails if base..head changes a path the project protects and
// the run's workflow does not allow.
func checkProtected(ctx context.Context, repo string, p store.Project, allow []string, base, head string) error {
	rules, err := protect.New(p.ProtectedPaths, allow)
	if err != nil {
		return Errorf(CodeInvalidConfig, "protected_paths: %v", err)
	}
	hits, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	if len(hits) > 0 {
		return &Error{Code: CodeProtectedPath, Message: "protected paths changed", Detail: map[string]any{"paths": hits}}
	}
	return nil
}

func projectRepo(st *store.Store, getenv func(string) string, name string) (store.Project, string, error) {
	p, err := lookupProject(st, name)
	if err != nil {
		return store.Project{}, "", err
	}
	repo, err := store.ExpandHome(p.RepoPath, getenv)
	if err != nil {
		return store.Project{}, "", Errorf(CodeIO, "%v", err)
	}
	return p, repo, nil
}

// branchTip returns the commit the project's target branch points to.
func branchTip(ctx context.Context, repo, name string, p store.Project) (string, error) {
	sha, err := gitx.BranchSHA(ctx, repo, p.Branch)
	if errors.Is(err, gitx.ErrBranchNotFound) {
		return "", Errorf(CodeNotFound, "branch %q of project %s does not exist in %s", p.Branch, name, repo)
	}
	if err != nil {
		return "", Errorf(CodeIO, "%v", err)
	}
	return sha, nil
}

func staleBranch(branch, current string) error {
	return &Error{
		Code:    CodeStaleBranch,
		Message: "target branch " + branch + " moved since base",
		Detail:  map[string]any{"current_branch_sha": current},
	}
}

// Only a worktree, main or linked, checked out on the target branch is
// modified by landing. One that is missing on disk, or several holding the
// branch at once, block landing like tracked changes do, because their indexes
// cannot all move together with the branch.
func targetDirty(ctx context.Context, repo, branch string) (bool, error) {
	dir, err := gitx.BranchCheckout(ctx, repo, branch)
	if errors.Is(err, gitx.ErrCheckoutMissing) || errors.Is(err, gitx.ErrMultipleCheckouts) {
		return true, nil
	}
	if err != nil || dir == "" {
		return false, err
	}
	clean, err := gitx.TrackedClean(ctx, dir)
	return !clean, err
}
