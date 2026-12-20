package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

var (
	ErrRefExists        = errors.New("ref already exists")
	ErrRefMoved         = errors.New("ref does not have the expected value")
	ErrNotDetached      = errors.New("HEAD is not detached")
	ErrHistoryRewritten = errors.New("previous HEAD is not an ancestor of the current HEAD")
)

// ArchivedRef is the ref in the registered repo that archives a run's commits.
func ArchivedRef(runID string) string { return "refs/gm/runs/" + runID }

// RefSHA returns the object ref points to, or "" if ref does not exist. Like
// BranchSHA it uses show-ref --verify so only the exact full ref name matches.
func RefSHA(ctx context.Context, repo, ref string) (string, error) {
	if _, err := Run(ctx, repo, "show-ref", "--verify", "--quiet", "--", ref); err != nil {
		if exitCode(err) == 1 {
			return "", nil
		}
		return "", err
	}
	out, err := Run(ctx, repo, "show-ref", "--verify", "--hash", "--", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ResolveCommit returns the full SHA of the commit rev names.
func ResolveCommit(ctx context.Context, repo, rev string) (string, error) {
	out, err := Run(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s is not a commit: %w", rev, err)
	}
	return strings.TrimSpace(out), nil
}

// CreateRef creates ref at sha only if it does not exist yet (must-not-exist
// CAS), returning ErrRefExists otherwise.
func CreateRef(ctx context.Context, repo, ref, sha, msg string) error {
	if _, err := Run(ctx, repo, "update-ref", "--no-deref", "-m", msg, ref, sha, ""); err != nil {
		if cur, rerr := RefSHA(ctx, repo, ref); rerr == nil && cur != "" {
			return fmt.Errorf("%s: %w", ref, ErrRefExists)
		}
		return err
	}
	return nil
}

// UpdateRef moves ref from oldSHA to newSHA atomically (expected-old CAS),
// returning ErrRefMoved if ref no longer points to oldSHA.
func UpdateRef(ctx context.Context, repo, ref, newSHA, oldSHA, msg string) error {
	if _, err := Run(ctx, repo, "update-ref", "--no-deref", "-m", msg, ref, newSHA, oldSHA); err != nil {
		if cur, rerr := RefSHA(ctx, repo, ref); rerr == nil && cur != oldSHA {
			return fmt.Errorf("%s is at %q, expected %s: %w", ref, cur, oldSHA, ErrRefMoved)
		}
		return err
	}
	return nil
}

// AddWorktree creates a detached-HEAD worktree of repo at dir, checked out at sha.
func AddWorktree(ctx context.Context, repo, dir, sha string) error {
	_, err := Run(ctx, repo, "worktree", "add", "--quiet", "--detach", "--", dir, sha)
	return err
}

// RemoveWorktree force-removes the worktree at dir and prunes Git's admin
// entries. A dir that is already gone only triggers the prune, so removal is
// safe to repeat after a crash.
func RemoveWorktree(ctx context.Context, repo, dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		if _, err := Run(ctx, repo, "worktree", "remove", "--force", "--", dir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := Run(ctx, repo, "worktree", "prune")
	return err
}

// Head returns the commit HEAD resolves to in dir and whether HEAD is
// detached. HEAD counts as detached only when it is not a symbolic ref at all:
// a symbolic HEAD pointing outside refs/heads/ (e.g. at refs/gm/runs/<run-id>)
// would let a commit advance that ref without gm's expected-old CAS.
func Head(ctx context.Context, dir string) (sha string, detached bool, err error) {
	if _, err := Run(ctx, dir, "symbolic-ref", "--quiet", "HEAD"); err != nil {
		if exitCode(err) != 1 {
			return "", false, err
		}
		detached = true
	}
	sha, err = ResolveCommit(ctx, dir, "HEAD")
	return sha, detached, err
}

// IsAncestor reports whether commit a is an ancestor of (or equal to) commit b.
func IsAncestor(ctx context.Context, repo, a, b string) (bool, error) {
	_, err := Run(ctx, repo, "merge-base", "--is-ancestor", a, b)
	if err == nil {
		return true, nil
	}
	if exitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// TrackedClean reports whether the working tree and index of dir have no
// changes to tracked files. Untracked files are deliberately ignored.
func TrackedClean(ctx context.Context, dir string) (bool, error) {
	out, err := Run(ctx, dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return false, err
	}
	return out == "", nil
}

// CommitStep records the work of a writable step in worktree wt and returns
// the resulting HEAD. HEAD must still be detached and preHead must be an
// ancestor of it, so commits the agent made itself are kept unless history was
// rewritten. Pending changes, including untracked files, are committed with
// msg; a step with no changes and no new commits creates no commit.
func CommitStep(ctx context.Context, wt, preHead, msg string) (string, error) {
	head, detached, err := Head(ctx, wt)
	if err != nil {
		return "", err
	}
	if !detached {
		return "", ErrNotDetached
	}
	ok, err := IsAncestor(ctx, wt, preHead, head)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s is not an ancestor of %s: %w", preHead, head, ErrHistoryRewritten)
	}
	if _, err := Run(ctx, wt, "add", "-A"); err != nil {
		return "", err
	}
	// The index is compared after adding: a change staged and then reverted
	// in the working tree shows in status but adds up to no net change.
	if _, err := Run(ctx, wt, "diff-index", "--cached", "--quiet", "HEAD", "--"); err == nil {
		return head, nil
	} else if exitCode(err) != 1 {
		return "", err
	}
	if _, err := Run(ctx, wt, "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
		return "", err
	}
	return ResolveCommit(ctx, wt, "HEAD")
}
