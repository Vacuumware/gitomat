# 0004 — Milestones: Intent

## Problem
The Open tab lists every active and unstarted ticket of a project in one flat order. Once a project plans past its next release, work for later releases buries the tickets that matter now, and nothing in a ticket says which release it belongs to.

## Goal
1. **One optional `milestone` per ticket** (e.g. `v0.3`), named like the milestone of GitHub, Forgejo, Gitea, and Codeberg, so tickets can later map to a forge without renaming anything.
2. **One explicit `current_milestone` per project** in `config.yaml`. `gm` never guesses it.
3. **Symmetric CLI**: set the milestone when creating a ticket, change or clear it later, filter the ticket list by it, and see it in `gm ticket show` and `--json`.
4. **Open tab grouped by milestone**: **Needs you** stays on top; below it, **Now** is open and **Later** and **No milestone** are collapsed, with native `<details>` and no JavaScript.

## Non-Goals
- Labels, assignees, due dates, or any other forge field.
- A per-ticket events file or edit history. The state directory's own Git history is the audit trail.
- Changing a ticket's title, workflow, or body after creation.
- Syncing with a forge, or creating milestones as objects of their own. A milestone is just a string on tickets.
- Editing tickets or `current_milestone` from the web UI, or a CLI command for `current_milestone` (edit `config.yaml`).
- Grouping the Closed tab.
