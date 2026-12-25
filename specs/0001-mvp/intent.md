# 0001 — Gitomat v0.1 MVP Intent

The original intent for `gm` v0.1. Where it describes how `gm` behaves, it is kept in line with `v0.2`: the workflow engine, run states, and actions follow `specs/0002-workflow-engine/`, and the web UI follows `specs/0003-web-ui/`. The goal, success criteria, and scope lists record what v0.1 set out to build.

## Goal
Build Gitomat v0.1 (`gm`), a single self-contained MIT-licensed Go binary that runs coding agents (`claude` and `codex`) in isolated Git worktrees on a small Linux VM. It lets one operator — directly or through a personal AI assistant driving the `--json` CLI — direct coding agents, inspect progress, review diffs, leave feedback, and merge approved code into the project's target branch, with a phone webpage over Tailscale as a lightweight window for monitoring, inspecting, and acting on runs.

## Users & Operating Model
- **Primary user**: A single operator running `gm up` as a headless `systemd` user service on a small Linux VM (e.g. 1 vCPU / 1 GB RAM).
- **`--json` CLI — the full control plane**: Intended primarily to be driven by a personal AI assistant (or directly by the operator). It covers everything: registering projects (via `gm init`), tickets, runs, revisions, updates, approvals, and stops. Workflows are plain files in the project repo (`.gitomat/workflows/`), edited and committed through Git by the operator (or their assistant), not through the CLI or agent runs.
- **Phone webpage over Tailscale — monitor, inspect, act**: A lightweight window for monitoring, inspecting, and acting on runs — status, per-file diffs, reviewer findings, and artifacts (zero JavaScript, no auto-refresh) — with only the action buttons a run is eligible for: **Merge**, **Comment & revise**, **Update & re-check**, **Resume**, and **Cancel** (stop). Tickets and workflows are created and edited via the CLI or plain files, not the webpage.
- **Single operator, required `actor`**: v0.1 stays strictly single-operator — no user accounts, logins, or permissions. Every operator-side action records an `actor` label:
  - Phone webpage actions always record `actor: "web"`.
  - Mutating CLI commands (`ticket new`, `run new`, `run merge`/`approve`, `run revise`, `run update`, `run resume`, `run stop`) require `--actor <name>` or `GM_ACTOR` in the environment, with no silent default — `gm` fails fast if neither is set. The operator can set `GM_ACTOR` once in their interactive shell; a personal AI assistant passes `--actor assistant`. `gm init` is an administrative setup command and needs no actor.
  - `actor` attributes operator-side actions (create, new run, merge, revise, update, resume, stop); agent steps are attributed by `runner`/`model`. The label is self-declared attribution for run logs and future lineage views, not an authentication or authorization mechanism.
- **Trust model**: Agents run as the host OS user inside isolated Git worktrees; `gm` enforces deterministic workflow rules, protected paths, and the merge decision outside the harness, but it is not a cryptographic security boundary. As cheap defense in depth, `gm` refuses CLI mutations (including `init` and `up`) from processes carrying `GM_WORKER_RUN`; this is a same-OS-user guardrail, not a security boundary. Tailscale is the access boundary for the webpage and for remote shell access (e.g. Tailscale SSH) used to drive the CLI.

## Core Capabilities (v0.1 — `local` mode)

1. **Two clean locations, plain-text state**
   - **Per-project (committed in repo)**: `.gitomat/workflows/<name>.md` defines reusable workflows (`schema_version: 2`: ordered `change` steps and `check` steps whose evaluators are agents or commands, per-invocation `runner` and `model`, and bounded `on_reject` loops; merging is an action outside the workflow). If a checked-out repo has no `.gitomat/workflows/` yet, `gm init` scaffolds a starter `default.md` for the operator to review and commit (it never commits itself).
   - **Central factory state (`$XDG_STATE_HOME/gitomat`, default `~/.local/state/gitomat/`)**: One YAML factory config (`config.yaml`) listing projects by name, repo path, and target `branch`; plain Markdown tickets (`ticket-001`); append-only JSONL run logs (capturing full ticket/run/parent/commit/runner/model/`actor`/outcome lineage for audit and future visualization); per-run `artifacts/` (e.g. screenshots); and isolated worktrees. `gm` works directly in each registered repo — it keeps no copy of it. The state directory ships a `.gitignore` that excludes locks and worktrees, so the durable state can live in its own private Git repo and move between machines.

2. **Cross-model workflows & deterministic gates**
   - Fresh agent session per step; one model can implement while another reviews in read-only mode.
   - Agent evaluators emit a strict JSON verdict validated in Go; invalid or ambiguous verdicts and runner errors fail closed, ending the run in state `error`, and a failed check ends it `failed` once no retry is left.
   - Protected paths (`.gitomat/` by default plus project-configured paths) are checked deterministically against the base commit, renames included, before any run can pass.
   - A per-step wall-clock timeout (`step_timeout`) and a required `max_rounds` on `on_reject` loops bound every run; stopping a run kills its whole process group.

3. **Immutable runs, parallel work, safe landing**
   - Each run gets a unique, immutable ID (`ticket-001-run-001`, `ticket-001-run-002`, ...) and ends at most once, as `passed`, `failed`, `unvalidated`, or `error`; only a run in state `error` can be resumed. A worker run never merges its own candidate.
   - Each project points at the operator's own Git repo and one target `branch` (default: the branch checked out at `gm init`, often `main`). Multiple runs may execute or wait in parallel per project; only landing to the target branch is serialized.
   - **Golden path**: Implement → deterministic checks → read-only review → run ends `passed` → single **Merge** action adds one squashed commit per ticket to the target branch (fast-forward, verified ancestor). Per-step commits stay archived under `refs/gm/runs/<run-id>` in the registered repo.
   - **Comment & revise** (`gm run revise`): Leaving feedback on an ended run (`passed`, `failed`, `unvalidated`, or `error`) supersedes it and starts a new run at step 1 from its commit (keeping the original base), with the comment and the latest findings as context for the first `change` step. A non-empty comment is required. This works identically from the CLI and the phone webpage: both take the same internal Go path, record the comment (with its `actor`) in the run log, and feed it into the revised run.
   - **Stale target branch**: If the target branch moved before landing, merge blocks cleanly and offers **Update & re-check** (`gm run update`: in-memory Git merge onto the latest target branch, then re-run tests and review before a fresh approval). On conflict, the prior run stays intact and the conflicting files and archived ref are reported, so the operator or assistant can stop it and start a fresh run on the latest branch.

4. **One truth across the CLI & phone webpage**
   - **7 top-level commands** (`init`, `ticket`, `status`, `workflow`, `run`, `up`, `version`): `init`, `ticket new|list|show|delete`, `status`, `workflow list|show|explain`, `run new|merge|resume|revise|update|approve|stop` (`approve` is an alias of `merge`), `up`, `version`. `gm ticket delete` soft-deletes a ticket (`deleted: true` in its frontmatter; the file stays, so numbering continues) unless the ticket has a busy run (`waiting`, `working`, `validating`, `merging`). All support `--json` (stdout-only JSON, stderr diagnostics, clean exit codes); without it they print crisp plain text. Tickets and runs are always addressed as `<project>/<id>`, even when only one project is registered, so command history keeps working after more projects are added.
   - **Phone webpage**: Plain server-rendered HTML (`html/template`, zero JavaScript, no auto-refresh) behind Tailscale Serve showing open and closed tickets with their runs, full per-file collapsible diffs, reviewer findings, `artifacts/` images, and POST action forms for the actions above.
   - Both CLI and webpage call the exact same internal Go functions for reads, actions, and approval checks. Each webpage action maps 1-to-1 to `gm run merge`, `gm run revise`, `gm run update`, `gm run resume`, or `gm run stop`.
   - **Approvals**: Merging is an external action bound to a specific `(run_id, sha)` and recorded with its `actor`. On the CLI, `--sha` (required on `gm run merge`, `gm run revise`, and `gm run update`) accepts the full 40-char SHA or a lowercase hex prefix of at least 7 characters of that run's `head_sha`, so the short SHA shown by `gm status` can be copied directly; web forms, events, and `--json` always use the full SHA. If the run was superseded, stopped, or changed since it was displayed, the action is rejected cleanly and nothing lands. Actions on the same run from the CLI and webpage are serialized; the first valid action wins and later conflicting actions fail cleanly. A worker run never merges its own candidate.

5. **Crash recovery**
   - State transitions are written before acting. On `gm up` restart, `waiting` runs survive, and interrupted `working` or `validating` runs end in state `error` (`interrupted`) without automatic replay; their worktrees remain inspectable, and `gm run resume` picks them up where they left off. A landing interrupted by a crash is finished or cleanly resolved on restart.

## Permanent Non-Goals
- Built-in autonomous approvals ("dark factory"): `gm` never merges on its own. Approval is always an external action.

## Explicitly Out of Scope for v0.1
- Remote pushing and forge PR automation (`publish: push` / GitHub integration — v0.2).
- Optional forge ticket metadata (`labels`, `assignees`, `milestone`, `external_ref`) and USD cash-spend caps.
- Live SVG agent-and-Git lineage graph UI (v0.1 records the lineage data, including `actor`; visualization is v0.2+).
- JavaScript frontend, SSE/WebSockets, PWA offline support, or auto-refresh.
- Multi-user accounts, authentication, or role-based permissions (RBAC).
- Automatic queuing of runs, and daily cost caps (revisit if v0.2 adds auto-queuing or metered API keys).

## v0.1 Success Criteria
1. **End-to-end phone loop**: From a phone over Tailscale, inspect a `passed` run's diff and review findings, leave a comment to trigger a revision, and tap **Merge** to add one squashed commit to the project's target branch.
2. **CLI loop driven by an assistant**: Via the `--json` CLI with `--actor assistant`, create a ticket, start a run, read status, diffs, and reviewer findings, run `gm run revise`, and run `gm run merge` (or its alias `gm run approve`); the run log records each comment and action with its `actor`. A mutating CLI command without `--actor` or `GM_ACTOR` fails fast.
3. **Cross-model workflow**: Run a ticket where Codex implements, a command check runs `go test ./...`, and Claude reviews in read-only mode, looping once on a review failure and passing on the next round.
4. **Stale-branch protection**: Two runs branch from the same target branch; merging the first blocks the second, **Update & re-check** cleanly merges onto the new branch tip, re-runs tests and review, and lands after a fresh approval.
5. **Approval & safety integrity**: Duplicate `gm run merge` calls are idempotent; a merge whose run or commit no longer matches is rejected cleanly; a conflicting action on an already-decided run (e.g. Comment & revise after merge, or simultaneous CLI and webpage actions) is rejected cleanly; modifying a protected path (`.gitomat/`), including by renaming it away, ends the run in state `error`; an invalid review verdict fails closed; stopping a run kills child processes cleanly.
6. **CLI/web parity**: Status, run details, diffs, approvals, revisions, and updates work identically via `--json` CLI and phone HTML with one shared Go code path.
7. **Crash recovery & bounds**: Restarting `gm up` mid-run ends the interrupted run in state `error` (`interrupted`) without replaying it and preserves waiting runs; a step that exceeds `step_timeout` is killed cleanly; a loop that exhausts `max_rounds` fails cleanly.
8. **Clean test suite**: `go test ./...`, `go vet ./...`, and `gofmt -l .` pass using fake runners and temporary repos with zero live network or harness calls.
