package gitx

import (
	"context"
	"fmt"
	"strings"
)

// MergeTree merges head onto onto in memory, with base as the merge base,
// without touching any ref, index, or working tree. A clean merge returns the
// merged tree; a conflicted one returns the paths of the conflicting files.
func MergeTree(ctx context.Context, repo, base, onto, head string) (tree string, conflicts []string, err error) {
	out, err := Run(ctx, repo, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z",
		"--merge-base="+base, onto, head)
	if err != nil && exitCode(err) != 1 {
		return "", nil, err
	}
	tree, files, ok := strings.Cut(out, "\x00")
	if !ok || tree == "" {
		if err == nil {
			err = fmt.Errorf("unexpected git merge-tree output %q", out)
		}
		return "", nil, err
	}
	if err == nil {
		return tree, nil, nil
	}
	for _, f := range strings.Split(files, "\x00") {
		if f != "" {
			conflicts = append(conflicts, f)
		}
	}
	return "", conflicts, nil
}

// CommitTree creates, without moving any ref, a commit of tree with a single
// parent.
func CommitTree(ctx context.Context, repo, tree, parent, msg string) (string, error) {
	out, err := Run(ctx, repo, "commit-tree", tree, "-p", parent, "-m", msg)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
