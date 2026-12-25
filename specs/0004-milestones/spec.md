# 0004 — Milestones: Specification

Technical specification for `intent.md`. It amends `specs/0001-mvp/spec.md` (0001) §2.3, §2.5, and §6, and replaces the **Open** grouping of `specs/0003-web-ui/spec.md` (0003) §5 (Ticket list, item 4). Everything else in those specs still applies.

Items marked **(proposal)** go beyond the decisions agreed with HC. §8 lists them.

## 1. Milestone Values

A milestone is a plain string, as on GitHub, Forgejo, Gitea, and Codeberg. It is not an object of its own: a milestone exists while some ticket or project names it.

- **Valid value**: 1 to 64 characters of valid UTF-8, no control characters (so no line breaks), and no leading or trailing whitespace. Spaces inside are allowed (`Sprint 3`), so forge titles fit unchanged.
- **Comparison**: exact and case-sensitive. `v0.3` and `V0.3` are different milestones.
- **Order** where milestones are listed (§6): natural order. Names are split into runs of digits and runs of other characters; digit runs compare as numbers and other runs byte by byte, then the whole names byte by byte to break ties. So `v0.3` < `v0.10` < `v1.0`.
- One pure function in `internal/store` checks a value, and one in `internal/app` compares two, so the ticket file, the config, the CLI, and the web UI share them.

## 2. Ticket Frontmatter (amends 0001 §2.5)

```markdown
---
id: ticket-001
title: Add gm version flag
workflow: default
created_at: 2026-12-20T16:00:00Z
created_by: assistant
milestone: v0.3            # optional; omitted when the ticket has none
deleted: true              # optional; present only on soft-deleted tickets
---
```

- `milestone` is optional and must be a valid value (§1) when present. An empty `milestone: ""` is invalid; a ticket without a milestone omits the key. No other forge field is added: no `labels`, and no companion `.events.jsonl` file.
- **Mutable fields**: `milestone` is the one mutable scheduling field, changed only by `gm ticket edit` (§4), as `deleted: true` is changed only by `gm ticket delete`. `id`, `title`, `workflow`, `created_at`, `created_by`, and the body never change after creation.
- **Runs are unaffected**: a run's frozen `ticket.md` is still a copy of the ticket file at queue time, so it carries the milestone of that moment and its prompt's `## Ticket` section shows it (0001 §5.2). Later edits never change a run. Changing a milestone is therefore allowed while a run is busy.
- **History**: `gm` keeps no edit log. When the operator keeps `~/.local/state/gitomat` in Git (0001 §2.1), its history records each change.

## 3. Project Config (amends 0001 §2.3)

```yaml
projects:
  gitomat:
    repo_path: ~/repos/gitomat
    branch: main
    current_milestone: v0.3     # optional; omitted = no current milestone
```

- `current_milestone` is optional and must be a valid value (§1) when present; an explicitly empty value is rejected. It is per project, set by editing `config.yaml`, and never guessed or derived from tickets. No CLI command sets it.
- It may name a milestone no ticket has yet. It only affects how the web UI groups the Open tab (§6); runs, gates, and phases ignore it.

## 4. CLI (amends 0001 §6)

Plain `--milestone <m>` and `--milestone=<m>` work as for other flags. Whether the flag was passed is what counts, so `--milestone ""` is different from leaving it out.

**`gm ticket new <project> --title <text> [...] [--milestone <m>]`**
- Writes `milestone: <m>` into the new ticket. `--milestone ""` is the same as leaving it out. An invalid value is `validation_error` (exit 1), and no ticket is created.
- `--json` data gains `milestone`, omitted when empty.

**`gm ticket edit <project>/<ticket-id> --milestone <m> --actor <name>`** (new)
- `--milestone` is the only field flag and is required; without it, the command is a `usage_error`. Any other flag, such as `--title`, is an unknown flag (`usage_error`). There is no `--no-milestone`: `--milestone ""` clears the milestone.
- Needs an actor (`--actor` or `GM_ACTOR`, `actor_required`), like every mutation that changes a ticket's meaning. The ticket file has no field for it and none is added (§2, History).
- Refused inside worker runs (`worker_forbidden`, exit 2), like every other mutation (0001 §6.4).
- Under `project.lock`:
  1. Unknown project or ticket, or a ticket whose file is missing or invalid: `not_found` or `validation_error` (exit 1). An invalid ticket file is never rewritten.
  2. A deleted ticket: `ticket_deleted` (exit 2).
  3. The same milestone as now (including clearing a ticket without one): exit 0 with `idempotent: true`; the file is not rewritten.
  4. Otherwise sets or removes the `milestone` key and writes the file atomically (sibling temp file, `fsync`, `rename`), like `gm ticket delete`. Every other field and the body stay as they were.
- Busy runs do not block it (§2). It touches no Git refs, worktrees, or runs.
- Plain output: `milestone gitomat/020 v0.3`, or `milestone gitomat/020 cleared`.
- `--json` data: `{"project", "ticket_id", "milestone", "idempotent"}`; `milestone` is `""` when cleared.

**`gm ticket list [<project>] [--milestone <m>]`**
- With `--milestone <m>`, lists only tickets whose milestone is exactly `<m>`. With `--milestone ""`, lists only tickets without one. An invalid non-empty value is `validation_error` (exit 1); a valid value that no ticket has gives an empty list and exit 0.
- The filter applies to `tickets` only. `projects`, problems, and the rules for deleted and damaged tickets do not change. A damaged ticket has no milestone (0003 §2).
- Each ticket gains `milestone` in `--json`, omitted when empty. Each `projects` item gains `current_milestone`, omitted when unset.
- Plain output gains a `MILESTONE` column after `PHASE`, empty for tickets without one. **(proposal)**

**`gm ticket show <project>/<ticket-id>`**
- Plain output prints `milestone   v0.3` below the phase, only when the ticket has one.
- `--json` gains `milestone`, omitted when empty.

**Lists in 0001 §6** gain `ticket edit`: the synopsis of `gm ticket`, the commands that need an actor, and the mutations refused by the worker guard. No new error code or exit code is added.

## 5. Read Models (`internal/app`)

- `Ticket` gains `Milestone string \`json:"milestone,omitempty"\``, so `TicketDetail`, `TicketNew`, `TicketList`, and `TicketShow` carry it with no extra code.
- `TicketList` takes an optional milestone filter (absent, empty, or a value), used by the CLI flag. Its `projects` items gain `CurrentMilestone` (`current_milestone`), read from the config the list already loads.
- `TicketEdit(ctx, st, getenv, ref, milestone, actor)` returns `TicketEditResult`, and holds the rules of §4.
- **Open groups**: `OpenGroups(list TicketListResult) []TicketGroup`, a pure function over a ticket list, holds the grouping and order rules of §6. The web UI calls it and does not sort or group tickets itself. Each `TicketGroup` has a `Kind` (`needs_you`, `now`, `later`, or `none`), its `Milestones` (the milestone names shown in its heading), and its `Tickets`.
- All `--json` changes add fields; none is renamed, removed, or given a new meaning.

## 6. Web UI

### Open tab (`/` and `/projects/<p>`)
This replaces the three Open groups of 0003 §5. From top to bottom:

1. **Needs you**: unchanged. Every ticket with phase `needs_you`, whatever its milestone, always shown open, in the existing order.
2. Below it, the tickets with phase `in_progress` or `not_started`, grouped by milestone, each group a native `<details>` element:
   - **Now · `<current_milestone>`**: tickets whose milestone equals their own project's `current_milestone`. Open by default (`<details open>`).
   - **Later · `<milestone>`**: one group per other milestone, in natural order (§1). Collapsed by default.
   - **No milestone**: tickets without a milestone. Collapsed by default, last.
3. On `/`, each ticket is judged against **its own project's** `current_milestone`. So one Now group can hold tickets of several milestones; its heading then lists them in natural order, for example `Now · v0.3, v1.2`. A milestone that is current in one project and not in another can appear under both Now and Later; the handle on each row says which project a ticket belongs to.
4. A project without `current_milestone` puts nothing in Now: its tickets go to Later or No milestone.

Rules for every group:
- Empty groups are left out, including Now.
- Each `<summary>` shows the group's name and its ticket count, for example `Now · v0.3 (4)`. It is at least 48 px high, like other `<summary>` rows (0003 §7).
- Within a milestone group, `in_progress` tickets come before `not_started` ones. Inside `in_progress`, the two tiers of 0003 §5 still apply (executing runs first), and within each tier or phase the most recently updated ticket comes first, with the existing tie rules.
- Ticket rows look as in 0003 §5. Each row also shows its milestone, if any, as small plain text after the title, in every group and on the Closed tab. **(proposal)**
- Opening or closing a group is the browser's own `<details>` behaviour. It is not remembered between page loads, and no JavaScript is used.

The tabs, their counts, the project switcher, problems, and the Closed tab do not change. The Open tab's empty text stays `No open tickets.`

### Ticket page
The **Description** facts (0003 §5) show `milestone` after the workflow, only when the ticket has one. If it is its project's `current_milestone`, the value is followed by `(now)`. **(proposal)** The page has no edit form; the CLI edits.

## 7. Tests
All tests use temporary state directories, local repositories, and fake runners, as today.

- **Values** (`internal/store`, `internal/app`): valid names with dots, hyphens, and inner spaces; empty, 65 characters, leading or trailing space, newline, other control characters, and invalid UTF-8 rejected; natural order for `v0.3`, `v0.10`, `v1.0`, `v1`, and equal digit runs.
- **Ticket file**: round trip with and without `milestone`; `milestone: ""` and unknown keys rejected; a file without `milestone` is still read and written byte for byte the same as before.
- **Config**: `current_milestone` accepted, absent, explicitly empty (rejected), and invalid (rejected).
- **`gm ticket new`**: with, without, and with an empty or invalid `--milestone`; `--json` field present only when set.
- **`gm ticket edit`**: set, change, clear, idempotent repeat (file modification time unchanged), missing `--milestone`, `--title` refused, missing actor, deleted ticket, invalid ticket file left untouched, unknown ticket, worker guard, and allowed while a run is busy with that run's frozen `ticket.md` unchanged. Every other field and the body are unchanged after an edit.
- **`gm ticket list --milestone`**: exact match, empty value for tickets without one, invalid value, unknown value, combined with a project argument; `current_milestone` in `projects`; deleted tickets still omitted.
- **`gm ticket show`**: milestone line and `--json` field, present only when set.
- **`OpenGroups`** (pure, table-driven): Needs you first and unchanged; Now, Later in natural order, then No milestone; empty groups left out; a project without `current_milestone`; on all projects, two projects with different current milestones in one Now group with both names in its heading, and the same milestone under Now for one project and Later for another; order inside a group.
- **Web pages**: Now is `<details open>`, Later and No milestone are `<details>` without `open`, Needs you is not inside any group; summaries with counts; milestone on the ticket page; zero JavaScript; parity of milestones with `gm ticket list --json` and `gm ticket show --json` for the same fixture.

## 8. Proposals Beyond HC's Decisions
None of these blocks the work. They are built as written unless HC objects when approving this spec:
1. Milestone values allow inner spaces and up to 64 characters, and Later groups use natural order (§1).
2. `gm ticket list` gains a `MILESTONE` column (§4).
3. Every ticket row shows its milestone, also under Needs you and on the Closed tab (§6).
4. The ticket page marks the current milestone with `(now)` (§6).
5. `gm ticket edit` needs an actor but stores none, because the ticket file has no field for it and HC chose no events file (§4).
