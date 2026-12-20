package gitx

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrStaleBranch = errors.New("target branch moved")
	ErrRepoDirty   = errors.New("registered checkout has tracked changes")
	// ErrLandNotApplied means Git reported success but the target branch did
	// not reach the squash commit.
	ErrLandNotApplied = errors.New("target branch was not advanced to the squash commit")
)

// SquashMessage is the commit message of a landed run (spec §4.6).
func SquashMessage(title, ticketID, runID, candidate string) string {
	return fmt.Sprintf("%s (%s)\n\nGitomat-Run: %s\nGitomat-Ticket: %s\nGitomat-Candidate: %s\n",
		title, ticketID, runID, ticketID, candidate)
}

// SquashCommit creates, without moving any ref, a commit with the tree of
// candidate and the single parent parent.
func SquashCommit(ctx context.Context, repo, candidate, parent, msg string) (string, error) {
	out, err := Run(ctx, repo, "commit-tree", candidate+"^{tree}", "-p", parent, "-m", msg)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CheckedOutOn reports whether repo is a non-bare checkout whose HEAD is
// refs/heads/<branch>. Only then does landing have to update a working tree.
func CheckedOutOn(ctx context.Context, repo, branch string) (bool, error) {
	out, err := Run(ctx, repo, "rev-parse", "--is-bare-repository")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(out) == "true" {
		return false, nil
	}
	cur, err := CurrentBranch(ctx, repo)
	if errors.Is(err, ErrDetachedHead) {
		return false, nil
	}
	return cur == branch, err
}

// LandBranch moves refs/heads/<branch> from expected to commit, which must be
// a child of expected. In a checkout on branch it runs merge --ff-only so the
// branch, index, and working tree move together; otherwise it uses an atomic
// CAS update-ref. It returns ErrStaleBranch if the branch no longer points to
// expected and ErrRepoDirty if tracked changes or colliding untracked or
// ignored files block the fast-forward.
func LandBranch(ctx context.Context, repo, branch, commit, expected, msg string) error {
	ref := "refs/heads/" + branch
	onBranch, err := CheckedOutOn(ctx, repo, branch)
	if err != nil {
		return err
	}
	if !onBranch {
		err := UpdateRef(ctx, repo, ref, commit, expected, msg)
		if errors.Is(err, ErrRefMoved) {
			return fmt.Errorf("%w: %v", ErrStaleBranch, err)
		}
		return err
	}

	if err := requireBranchAt(ctx, repo, ref, expected); err != nil {
		return err
	}
	if clean, err := TrackedClean(ctx, repo); err != nil {
		return err
	} else if !clean {
		return ErrRepoDirty
	}
	// Git overwrites ignored files by default; a candidate adding a tracked
	// file at the path of the operator's ignored local file must not destroy it.
	// Repository-local branch.<name>.mergeOptions still apply under the
	// isolation env, so --no-squash keeps a configured --squash from updating
	// only the index and working tree; command-line options take precedence.
	_, mergeErr := Run(ctx, repo, "merge", "--ff-only", "--no-squash", "--quiet", "--no-autostash", "--no-overwrite-ignore", commit)
	if mergeErr == nil {
		// A zero exit is not proof the branch moved; landing reports success
		// only once the target ref is verified at the squash commit.
		cur, err := RefSHA(ctx, repo, ref)
		if err != nil {
			return err
		}
		if cur != commit {
			return fmt.Errorf("%w: merge left %s at %q, want %s", ErrLandNotApplied, ref, cur, commit)
		}
		return nil
	}
	if err := requireBranchAt(ctx, repo, ref, expected); err != nil {
		return err
	}
	var gerr *Error
	if clean, err := TrackedClean(ctx, repo); err == nil && !clean ||
		errors.As(mergeErr, &gerr) && strings.Contains(gerr.Stderr, "would be overwritten") {
		return fmt.Errorf("%w: %v", ErrRepoDirty, mergeErr)
	}
	return mergeErr
}

func requireBranchAt(ctx context.Context, repo, ref, expected string) error {
	cur, err := RefSHA(ctx, repo, ref)
	if err != nil {
		return err
	}
	if cur != expected {
		return fmt.Errorf("%w: %s is at %q, expected %s", ErrStaleBranch, ref, cur, expected)
	}
	return nil
}
