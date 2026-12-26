# 0004 — Milestones: Specification

Technical specification for `intent.md`. It amends `specs/0001-mvp/spec.md` (0001) §2.5 and §6, and replaces the **Open** grouping of `specs/0003-web-ui/spec.md` (0003) §5 (Ticket list, item 4). Everything else in those specs still applies.

Items marked **(proposal)** go beyond the decisions agreed with HC. §8 lists them.

## 1. Milestone Values

A milestone is a plain string, as on GitHub, Forgejo, Gitea, and Codeberg. It is not an object of its own: a milestone exists while some ticket names it.

- **Valid value**: 1 to 64 characters of valid UTF-8, no control characters (so no line breaks), and no leading or trailing whitespace. Spaces inside are allowed (`Sprint 3`), so forge titles fit unchanged.
- **Comparison**: exact and case-sensitive. `v0.4` and `V0.4` are different milestones.
- **Order** wherever milestones are listed (§6): natural order. Names are split into runs of digits and runs of other characters; digit runs compare as numbers and other runs byte by byte, then the whole names byte by byte to break ties. So `v0.4` < `v0.10` < `v1.0`, and `sprint-01` < `sprint-02` < `sprint-10`.
- One pure function in `internal/store` checks a value, and one in `internal/app` compares two, so the ticket file, `milestones.yaml`, the CLI, and the web UI share them.

## 2. Ticket Frontmatter (amends 0001 §2.5)

```markdown
---
id: ticket-001
title: Add gm version flag
workflow: default
created_at: 2026-12-20T16:00:00Z
created_by: assistant
milestone: v0.4            # optional; omitted when the ticket has none
deleted: true              # optional; present only on soft-deleted tickets
---
```

- `milestone` is optional and must be a valid value (§1) when present. An empty `milestone: ""` is invalid; a ticket without a milestone omits the key. No other forge field is added: no `labels`, and no companion `.events.jsonl` file.
- **Mutable fields**: `milestone` is the one mutable scheduling field, changed only by `gm ticket edit` (§4), as `deleted: true` is changed only by `gm ticket delete`. `id`, `title`, `workflow`, `created_at`, `created_by`, and the body never change after creation.
- **Runs are unaffected**: a run's frozen `ticket.md` is a copy of the ticket file at queue time, so it carries the milestone of that moment and its prompt's `## Ticket` section shows it (0001 §5.2). Later edits never change a run. Changing a milestone is therefore allowed while a run is busy.
- **History**: `gm` keeps no edit log. When the operator keeps `~/.local/state/gitomat` in Git (0001 §2.1), its history records each change.

## 3. Milestone Goals: `.gitomat/milestones.yaml`

A project may give a milestone a short goal in its own repository:

```yaml
v0.4: "Other people can easily set up Gitomat with Grok Bot"
v0.5: "Runs survive a daemon restart"
```

- **Location**: `.gitomat/milestones.yaml` in the project repository, read from the tip of the project's configured `branch` (`git show <branch>:.gitomat/milestones.yaml`), as workflows are (0001 §2.4). An uncommitted file is not seen. `.gitomat/` is protected (0001 §4.2), so workers cannot change it; the operator edits and commits it.
- **Shape**: one YAML mapping from milestone name to goal. Each key is a valid milestone value (§1). Each goal is a string of 1 to 200 characters, with no control characters (one line) and no leading or trailing whitespace. Goals are plain text, never Markdown or HTML. **(proposal: the 200-character limit)**
- **Optional everywhere**: a missing file, an empty file, and a milestone without an entry are all valid and mean "no goal". An entry for a milestone no ticket has is valid and simply unused.
- **Invalid file**: any other content (not a mapping, a non-string value, a duplicate key, an invalid name or goal, a file over 64 KiB) makes the whole file unused: the project shows no goals and gains one problem, `.gitomat/milestones.yaml: <reason>`, in its `problems`. Tickets, runs, and gates are unaffected. **(proposal)**
- **Meaning**: goals only label milestone groups on the project page (§6). Runs, gates, phases, and ordering ignore them.
- One pure function in `internal/store` parses and checks the file's bytes and returns the goals by name; reading the bytes from Git stays in `internal/gitx`.

There is no milestone key in `config.yaml` (0001 §2.3). With strict decoding, a leftover key such as `current_milestone` is rejected like any other unknown key, and the operator deletes the line.

## 4. CLI (amends 0001 §6)

Plain `--milestone <m>` and `--milestone=<m>` work as for other flags. Whether the flag was passed is what counts, so `--milestone ""` is different from leaving it out.

**`gm ticket new <project> --title <text> [...] [--milestone <m>]`**
- Writes `milestone: <m>` into the new ticket. `--milestone ""` is the same as leaving it out. An invalid value is `validation_error` (exit 1), and no ticket is created.
- `--json` data gains `milestone`, omitted when empty.

**`gm ticket edit <project>/<ticket-id> --milestone <m> --actor <name>`**
- `--milestone` is the only field flag and is required; without it, the command is a `usage_error`. Any other flag, such as `--title`, is an unknown flag (`usage_error`). There is no `--no-milestone`: `--milestone ""` clears the milestone.
- Needs an actor (`--actor` or `GM_ACTOR`, `actor_required`), like every mutation that changes a ticket's meaning. The ticket file has no field for it and none is added (§2, History).
- Refused inside worker runs (`worker_forbidden`, exit 2), like every other mutation (0001 §6.4).
- Under `project.lock`:
  1. Unknown project or ticket, or a ticket whose file is missing or invalid: `not_found` or `validation_error` (exit 1). An invalid ticket file is never rewritten.
  2. A deleted ticket: `ticket_deleted` (exit 2).
  3. The same milestone as now (including clearing a ticket without one): exit 0 with `idempotent: true`; the file is not rewritten.
  4. Otherwise sets or removes the `milestone` key and writes the file atomically (sibling temp file, `fsync`, `rename`), like `gm ticket delete`. Every other field and the body stay as they were.
- Busy runs do not block it (§2). It touches no Git refs, worktrees, or runs.
- Plain output: `milestone gitomat/020 v0.4`, or `milestone gitomat/020 cleared`.
- `--json` data: `{"project", "ticket_id", "milestone", "idempotent"}`; `milestone` is `""` when cleared.

**`gm ticket list [<project>] [--milestone <m>]`**
- With `--milestone <m>`, lists only tickets whose milestone is exactly `<m>`. With `--milestone ""`, lists only tickets without one. An invalid non-empty value is `validation_error` (exit 1); a valid value that no ticket has gives an empty list and exit 0.
- The filter applies to `tickets` only. `projects`, problems, and the rules for deleted and damaged tickets do not change. A damaged ticket has no milestone (0003 §2).
- Each ticket has `milestone` in `--json`, omitted when empty.
- Each `projects` item has `milestone_goals`, an object from milestone name to goal (§3), omitted when the project has none. A problem with `milestones.yaml` is in that item's `problems`. **(proposal)**
- Plain output has a `MILESTONE` column after `PHASE`, empty for tickets without one. Goals are not printed.

**`gm ticket show <project>/<ticket-id>`**
- Plain output prints `milestone   v0.4` below the phase, only when the ticket has one.
- `--json` has `milestone`, omitted when empty.

**Lists in 0001 §6** include `ticket edit`: the synopsis of `gm ticket`, the commands that need an actor, and the mutations refused by the worker guard. No error code or exit code is specific to milestones.

## 5. Read Models (`internal/app`)

- `Ticket` has `Milestone string \`json:"milestone,omitempty"\``, so `TicketDetail`, `TicketNew`, `TicketList`, and `TicketShow` carry it with no extra code.
- `TicketList` takes an optional milestone filter (absent, empty, or a value), used by the CLI flag. Each `TicketProject` has `MilestoneGoals map[string]string \`json:"milestone_goals,omitempty"\``, read once per listed project from `.gitomat/milestones.yaml` at the branch tip the list already resolves (§3).
- `TicketEdit(ctx, st, getenv, ref, milestone, actor)` returns `TicketEditResult`, and holds the rules of §4.
- **Open groups**: `OpenGroups(list TicketListResult, byMilestone bool) []TicketGroup`, a pure function over a ticket list, holds the grouping and order rules of §6. The web UI calls it and does not sort or group tickets itself. Each `TicketGroup` has a `Kind` (`needs_you`, `open`, `milestone`, or `none`), its `Milestone` and `Goal` (set only for `milestone`), and its `Tickets`. With `byMilestone` false it returns at most `needs_you` and `open`; with `byMilestone` true at most `needs_you`, `milestone` groups, and `none`. The goal of a group is looked up in the `MilestoneGoals` of its tickets' project.
- No read model, config field, or JSON field names a current milestone.

## 6. Web UI

The Open tab replaces the three Open groups of 0003 §5. **Needs you** is the same on both pages: every ticket with phase `needs_you`, whatever its milestone, always shown (not folding), in the existing order, and left out when empty.

### All projects (`/`)
1. **Needs you**, when any ticket needs attention.
2. **Open**: every other ticket with phase `in_progress` or `not_started`, from every project, in one list that is always shown (not folding). No milestone grouping across projects. **(proposal: the heading `Open`)**

The order inside **Open** is that of 0003 §5: `in_progress` before `not_started`; inside `in_progress`, executing runs first; within each tier or phase the most recently updated ticket first, with the existing tie rules.

### Project page (`/projects/<p>`)
1. **Needs you**, when any ticket needs attention.
2. One group per milestone of the project's other `in_progress` and `not_started` tickets, in natural order (§1), so `v0.4` comes before `v0.10` and `sprint-01` before `sprint-02`.
3. **No milestone**: tickets without a milestone, last.

Rules for the groups of item 2 and 3:
- Each is a native `<details open>` element: expanded by default, and the operator can still fold it. Opening or closing is the browser's own behaviour, not remembered between page loads, with no JavaScript.
- The `<summary>` shows the milestone name and its ticket count, for example `v0.4 (3)`, or `No milestone (2)`. It is at least 48 px high, like other `<summary>` rows (0003 §7).
- When the milestone has a goal (§3), the goal is a second line inside the `<summary>`, directly under the heading, as small plain text, so it stays visible when the group is folded. It is HTML-escaped by `html/template`. Without a goal there is no second line and no placeholder. **No milestone** never has a goal.
- Inside a group, the order is that of the **Open** list above.
- Empty groups are left out.

### Both pages
- Ticket rows look as in 0003 §5. Each row also shows its milestone, if any, as small plain text after the title, in every group and on the Closed tab.
- The tabs, their counts, the project switcher, the problems list (which includes a `milestones.yaml` problem, §3), and the Closed tab do not change. The Open tab's empty text stays `No open tickets.`

### Ticket page
The **Description** facts (0003 §5) show `milestone` after the workflow, only when the ticket has one, as the bare value. The page has no edit form; the CLI edits.

## 7. Tests
All tests use temporary state directories, local repositories, and fake runners, as today.

- **Values** (`internal/store`, `internal/app`): valid names with dots, hyphens, and inner spaces; empty, 65 characters, leading or trailing space, newline, other control characters, and invalid UTF-8 rejected; natural order for `v0.4`, `v0.10`, `v1.0`, `v1`, `sprint-01`, `sprint-02`, `sprint-10`, and equal digit runs.
- **Ticket file**: round trip with and without `milestone`; `milestone: ""` and unknown keys rejected; a file without `milestone` is still read and written byte for byte the same as before.
- **Config**: `current_milestone` under a project is rejected as an unknown key.
- **`milestones.yaml` parsing** (pure, table-driven): valid mapping; empty file; non-mapping top level; non-string value; duplicate key; invalid name; empty, 201-character, multi-line, and padded goal; oversized file.
- **`milestones.yaml` reading**: file missing on the branch; committed file used; uncommitted change in the checkout ignored; invalid file gives no goals and one problem, while tickets still list.
- **`gm ticket new`**: with, without, and with an empty or invalid `--milestone`; `--json` field present only when set.
- **`gm ticket edit`**: set, change, clear, idempotent repeat (file modification time unchanged), missing `--milestone`, `--title` refused, missing actor, deleted ticket, invalid ticket file left untouched, unknown ticket, worker guard, and allowed while a run is busy with that run's frozen `ticket.md` unchanged. Every other field and the body are unchanged after an edit.
- **`gm ticket list --milestone`**: exact match, empty value for tickets without one, invalid value, unknown value, combined with a project argument; deleted tickets still omitted; `milestone_goals` present only when the project has goals; no `current_milestone` field.
- **`gm ticket show`**: milestone line and `--json` field, present only when set.
- **`OpenGroups`** (pure, table-driven): flat mode gives Needs you then one `open` group, with tickets of several projects and milestones mixed in the 0003 §5 order; milestone mode gives Needs you, milestone groups in natural order (`v0.4` before `v0.10`, `sprint-01` before `sprint-02`), then No milestone; goals attached only where an entry exists; empty groups left out, including Needs you; order inside a group.
- **Web pages**: on `/`, no milestone `<details>` and one **Open** list after Needs you; on `/projects/<p>`, every milestone group and No milestone is `<details open>`, Needs you is not inside any group, summaries with counts, the goal line present only for milestones with an entry, and a goal containing `<` shown escaped; a broken `milestones.yaml` shows a problem and no goals; milestone on the ticket page without `(current)`; zero JavaScript; parity of milestones and goals with `gm ticket list --json` and `gm ticket show --json` for the same fixture.

## 8. Proposals Beyond HC's Decisions
None of these blocks the work. They are built as written unless HC objects when approving this spec:
1. Goals are limited to 200 characters (§3).
2. An invalid `milestones.yaml` is ignored as a whole and reported as one project problem, instead of failing the page or the list (§3).
3. `gm ticket list --json` exposes goals as `milestone_goals` on each project, so the web UI and CLI share one data path (§4, §5).
4. The flat list on `/` has the heading **Open** (§6).
