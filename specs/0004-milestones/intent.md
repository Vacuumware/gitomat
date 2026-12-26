# 0004 — Milestones: Intent

## Problem
A project's Open tab lists every active and unstarted ticket in one flat order. Once a project plans past its next release, work for later releases buries the tickets that matter now, and nothing in a ticket says which release it belongs to or what that release is for.

## Goal
1. **One optional `milestone` per ticket** (e.g. `v0.4`), named like the milestone of GitHub, Forgejo, Gitea, and Codeberg, so tickets can later map to a forge without renaming anything.
2. **Symmetric CLI**: set the milestone when creating a ticket, change or clear it later, filter the ticket list by it, and see it in `gm ticket show` and `--json`.
3. **Project page grouped by milestone**: **Needs you** on top when anything needs attention, then one expanded group per milestone in natural order (`v0.4` before `v0.10`), and **No milestone** last. Native `<details>`, no JavaScript.
4. **All-projects page stays flat**: **Needs you** on top, then every other open ticket in one list. Milestones of different projects are not compared or merged.
5. **Optional milestone goals**: a project may commit `.gitomat/milestones.yaml`, mapping a milestone to a one-line goal (e.g. `v0.4: "Other people can easily set up Gitomat with Grok Bot"`). The project page shows each goal under its milestone heading. No file, or no entry, simply means no goal line.

## Non-Goals
- A "current" milestone, or any project setting that ranks one milestone above the others. The natural order of names is the only order.
- Labels, assignees, due dates, or any other forge field.
- A per-ticket events file or edit history. The state directory's own Git history is the audit trail.
- Changing a ticket's title, workflow, or body after creation.
- Syncing with a forge, or creating milestones as objects of their own. A milestone is a string on tickets; `milestones.yaml` only adds a goal to a name.
- Editing tickets or milestone goals from the web UI, or a CLI command for goals (edit and commit `.gitomat/milestones.yaml`).
- Grouping the Closed tab.
