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
// gm cannot know a project's language, so the test step's command is left
// empty: the workflow fails validation ("run requires an executable") until
// the operator picks one, rather than silently running the wrong tool.
const StarterWorkflow = `---
schema_version: 2
name: default
max_rounds: 3
steps:
  - name: implement
    change: {runner: claude, timeout: 30m}
  - name: test
    check:
      # Set your project's test command; this workflow is invalid until you do.
      # Examples:
      #   run: ["go", "test", "./..."]
      #   run: ["pytest"]
      #   run: ["npm", "test"]
      #   run: ["cargo", "test"]
      - run: [""]
        timeout: 10m
    on_reject: implement
  - name: review
    check:
      - runner: codex
        timeout: 15m
    on_reject: implement
---

## implement
Implement the ticket cleanly, follow AGENTS.md, and add or update tests.

## review
Review the diff against the ticket and AGENTS.md.
The ` + "`test`" + ` step has already run and passed; do not re-run the test suite.
Fail only on genuine blockers: spec or contract violations, broken behavior, security issues, or missing tests for new logic. Do not fail on style nits or optional refactors.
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
