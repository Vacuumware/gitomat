package store

import (
	"errors"
	"fmt"
	"os"
	"path"
)

// WorkflowsDir is the repo-relative directory holding workflow files.
const WorkflowsDir = ".gitomat/workflows"

// StarterWorkflow is the .gitomat/workflows/default.md written by gm init.
const StarterWorkflow = `---
schema_version: 1
name: default
max_rounds: 3
steps:
  - id: implement
    type: agent
    runner: codex
    timeout: 30m
  - id: test
    type: exec
    cmd: ["go", "test", "./..."]
    timeout: 10m
    on_fail: implement
  - id: review
    type: agent
    runner: claude
    readonly: true
    timeout: 15m
    on_fail: implement
  - id: approve
    type: gate
---

## implement
Implement the ticket cleanly and add tests.

## review
Review the diff for correctness, clarity, and adherence to AGENTS.md.
`

// ScaffoldWorkflow writes the starter default.md into a checkout's working
// tree when .gitomat/workflows/ does not exist. It never overwrites files and
// never touches the index or commits. It reports whether a file was written.
//
// A checkout is untrusted input, so all writes go through an os.Root confined
// to the worktree and a symlinked or non-directory .gitomat is rejected: a
// planted link must never make gm init create files elsewhere.
func ScaffoldWorkflow(worktree string) (bool, error) {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return false, err
	}
	defer root.Close()

	parent := path.Dir(WorkflowsDir)
	fi, err := root.Lstat(parent)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := root.Mkdir(parent, 0o755); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case fi.Mode()&os.ModeSymlink != 0:
		return false, fmt.Errorf("%s is a symlink; refusing to scaffold through it", parent)
	case !fi.IsDir():
		return false, fmt.Errorf("%s exists and is not a directory", parent)
	}

	if _, err := root.Lstat(WorkflowsDir); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := root.Mkdir(WorkflowsDir, 0o755); err != nil {
		return false, err
	}
	f, err := root.OpenFile(path.Join(WorkflowsDir, "default.md"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.WriteString(StarterWorkflow); err != nil {
		f.Close()
		return false, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}
