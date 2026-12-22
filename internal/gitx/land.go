package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

var (
	ErrStaleBranch = errors.New("target branch moved")
	ErrRepoDirty   = errors.New("registered checkout has tracked changes")
	// ErrLandNotApplied means Git reported success but the target branch did
	// not reach the squash commit.
	ErrLandNotApplied = errors.New("target branch was not advanced to the squash commit")
	// ErrCheckoutMissing means the worktree that has the target branch
	// checked out is missing on disk, so its index and working tree cannot be
	// moved together with the branch.
	ErrCheckoutMissing = errors.New("worktree with the target branch checked out is missing")
	// ErrMultipleCheckouts means more than one worktree has the target branch
	// checked out (git worktree add --force), so a fast-forward in one of them
	// would leave the others' indexes and working trees out of sync.
	ErrMultipleCheckouts = errors.New("target branch is checked out in more than one worktree")
)

// SquashMessage is the commit message of a landed run (spec §4.6).
func SquashMessage(title, ticketID, runID, candidate string) string {
	return fmt.Sprintf("%s (%s)\n\nGitomat-Run: %s\nGitomat-Ticket: %s\nGitomat-Candidate: %s\n",
		title, ticketID, runID, ticketID, candidate)
}

// SquashCommit creates, without moving any ref, a commit with the tree of
// candidate and the single parent parent.
func SquashCommit(ctx context.Context, repo, candidate, parent, msg string) (string, error) {
	return CommitTree(ctx, repo, candidate+"^{tree}", parent, msg)
}

// BranchCheckout returns the directory of the worktree of repo, main or
// linked, that has refs/heads/<branch> checked out, or "" if none has. Bare
// and detached worktrees never count. Only such a worktree has to be updated
// when landing. A holding worktree that Git reports as prunable or whose
// directory is inaccessible yields ErrCheckoutMissing; more than one holding
// worktree yields ErrMultipleCheckouts.
func BranchCheckout(ctx context.Context, repo, branch string) (string, error) {
	out, err := Run(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	var holders []string
	var missing error
	// Every attribute ends in NUL and every worktree record in one more NUL.
	for _, record := range strings.Split(out, "\x00\x00") {
		var dir string
		var onBranch, prunable bool
		for _, attr := range strings.Split(record, "\x00") {
			key, value, _ := strings.Cut(attr, " ")
			switch key {
			case "worktree":
				dir = value
			case "branch":
				onBranch = value == ref
			case "prunable":
				prunable = true
			}
		}
		if !onBranch {
			continue
		}
		holders = append(holders, dir)
		if missing != nil {
			continue
		}
		if prunable {
			missing = fmt.Errorf("%w: %s (holding %s) is prunable", ErrCheckoutMissing, dir, ref)
		} else if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			missing = fmt.Errorf("%w: %s (holding %s) is not an accessible directory", ErrCheckoutMissing, dir, ref)
		}
	}
	switch {
	case len(holders) > 1:
		return "", fmt.Errorf("%w: %s is held by %s", ErrMultipleCheckouts, ref, strings.Join(holders, ", "))
	case missing != nil:
		return "", missing
	case len(holders) == 1:
		return holders[0], nil
	}
	return "", nil
}

// LandBranch moves refs/heads/<branch> from expected to commit, which must be
// a child of expected. If a worktree of repo, main or linked, has branch
// checked out, it runs merge --ff-only in that worktree so the branch, index,
// and working tree move together; otherwise it uses an atomic CAS update-ref.
// It returns ErrStaleBranch if the branch no longer points to expected,
// ErrRepoDirty if tracked changes or colliding untracked or ignored files block
// the fast-forward, ErrCheckoutMissing if the holding worktree is gone, and
// ErrMultipleCheckouts if several worktrees hold branch.
func LandBranch(ctx context.Context, repo, branch, commit, expected, msg string) error {
	ref := "refs/heads/" + branch
	dir, err := BranchCheckout(ctx, repo, branch)
	if err != nil {
		return err
	}
	if dir == "" {
		err := UpdateRef(ctx, repo, ref, commit, expected, msg)
		if errors.Is(err, ErrRefMoved) {
			return fmt.Errorf("%w: %v", ErrStaleBranch, err)
		}
		return err
	}

	if err := requireBranchAt(ctx, dir, ref, expected); err != nil {
		return err
	}
	if clean, err := TrackedClean(ctx, dir); err != nil {
		return err
	} else if !clean {
		return ErrRepoDirty
	}
	// Git overwrites ignored files by default; a candidate adding a tracked
	// file at the path of the operator's ignored local file must not destroy it.
	// Repository-local branch.<name>.mergeOptions still apply under the
	// isolation env, so --no-squash keeps a configured --squash from updating
	// only the index and working tree; command-line options take precedence.
	_, mergeErr := Run(ctx, dir, "merge", "--ff-only", "--no-squash", "--quiet", "--no-autostash", "--no-overwrite-ignore", commit)
	if mergeErr == nil {
		// A zero exit is not proof the branch moved; landing reports success
		// only once the target ref is verified at the squash commit.
		cur, err := RefSHA(ctx, dir, ref)
		if err != nil {
			return err
		}
		if cur != commit {
			return fmt.Errorf("%w: merge left %s at %q, want %s", ErrLandNotApplied, ref, cur, commit)
		}
		return nil
	}
	if err := requireBranchAt(ctx, dir, ref, expected); err != nil {
		return err
	}
	var gerr *Error
	if clean, err := TrackedClean(ctx, dir); err == nil && !clean ||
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
