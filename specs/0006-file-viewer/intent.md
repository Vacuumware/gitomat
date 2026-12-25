# 0006 — File Viewer: Intent

## Problem
From a phone, the web UI shows a run's diff but never a whole file. To read a spec next to the change, or to check what a file looks like on the target branch, HC has to leave `gm` for a terminal or a forge. Only changed `.md` files of a run have a rendered preview.

## Goal
1. **Project `Files` tab**: on `/projects/<p>`, a third tab next to `Open` and `Closed` lists the tree of the project's target branch. Folders and files can be tapped, and a path breadcrumb leads back up.
2. **Whole-file view**: a file is read from a Git object at a fixed commit and shown read-only, as text with line numbers. A `.md` file has both **Preview** (rendered by `internal/markdown`) and **View** (its source).
3. **Diff integration**: every file a run leaves behind as a regular file gets a **View** link to the whole file at the run's `head_sha`; `.md` files also keep **Preview**.

## Non-Goals
- JavaScript, editing, uploads, or any write route.
- Blame, history, log, search, or comparing two commits outside a run's diff.
- Syntax highlighting, line anchors, or a raw download route.
- Browsing other branches, tags, or commits than the target branch tip and a run's `head_sha`.
- A `Files` tab on the all-projects page `/`.
- A new CLI command. Terminal users already have `git ls-tree` and `git show`.
