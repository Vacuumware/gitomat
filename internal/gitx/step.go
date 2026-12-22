package gitx

import (
	"context"
	"errors"
	"fmt"
)

// ErrPathNotFound is returned by ShowFile when rev has no blob at the path.
var ErrPathNotFound = errors.New("path not found in tree")

// ShowFile returns the content of the blob at path in the tree of rev.
func ShowFile(ctx context.Context, repo, rev, path string) ([]byte, error) {
	obj := rev + ":" + path
	if _, err := Run(ctx, repo, "cat-file", "-e", obj); err != nil {
		if exitCode(err) > 0 {
			return nil, fmt.Errorf("%s: %w", obj, ErrPathNotFound)
		}
		return nil, err
	}
	out, err := Run(ctx, repo, "cat-file", "blob", obj)
	if err != nil {
		return nil, err
	}
	return []byte(out), nil
}

// Blob returns the content of the blob object sha.
func Blob(ctx context.Context, repo, sha string) (string, error) {
	return Run(ctx, repo, "cat-file", "blob", sha)
}

// StatusSnapshot returns git status --porcelain listing every untracked file
// individually, so any file a read-only step creates, modifies, or deletes
// changes the snapshot.
func StatusSnapshot(ctx context.Context, dir string) (string, error) {
	return Run(ctx, dir, "status", "--porcelain", "--untracked-files=all")
}

// CleanUntracked removes untracked files and directories from the worktree at
// dir. Ignored files are left alone.
func CleanUntracked(ctx context.Context, dir string) error {
	_, err := Run(ctx, dir, "clean", "-ffd", "--quiet")
	return err
}

// Diff returns the unified diff between commits base and head. The prefixes
// and submodule options are explicit because repository-local config could
// otherwise change the "diff --git" headers or drop gitlink patches, and
// DiffFiles pairs these patches one-to-one with DiffChanges.
func Diff(ctx context.Context, repo, base, head string) (string, error) {
	return Run(ctx, repo, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color",
		"--submodule=short", "--ignore-submodules=none", "--src-prefix=a/", "--dst-prefix=b/", base, head, "--")
}

// DiffNameStatus returns one "<status>\t<path>" line per file changed
// between commits base and head.
func DiffNameStatus(ctx context.Context, repo, base, head string) (string, error) {
	return Run(ctx, repo, "diff", "--no-ext-diff", "--no-renames", "--ignore-submodules=none",
		"--name-status", base, head, "--")
}

// LogOneline returns one "<sha7> <subject>" line per commit in base..head.
func LogOneline(ctx context.Context, repo, base, head string) (string, error) {
	return Run(ctx, repo, "log", "--no-color", "--format=%h %s", base+".."+head, "--")
}

// ResetEvaluator detaches before cleaning so even an attached HEAD cannot move a branch.
func ResetEvaluator(ctx context.Context, dir, head string) error {
	if _, err := Run(ctx, dir, "checkout", "--force", "--detach", head); err != nil {
		return err
	}
	return CleanUntracked(ctx, dir)
}
