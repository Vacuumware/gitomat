# 0001 — Gitomat Core Spec

Technical specification for `specs/0001-mvp/intent.md`, describing `gm` as built on `v0.2`. Read `VISION.md`, `AGENTS.md`, and `intent.md` first. Where this spec is silent, follow `AGENTS.md`.

This spec owns the state layout, IDs, config, locks, crash recovery, Git safety, landing, runner supervision, the CLI basics, and HTTP hardening. Two later specs own the rest and are not repeated here:
- `specs/0002-workflow-engine/spec.md` (0002): the workflow schema, run states, events, decision rules, evaluator isolation, and action eligibility.
- `specs/0003-web-ui/spec.md` (0003): handles, ticket phases, read models, pages and routes, Markdown, and the web UI's look.

## 1. Package & Build Constraints

- One Go binary, `gm`, MIT-licensed. Module path `github.com/vacuumware/gitomat`.
- Dependencies: Go standard library (Go ≥ 1.24 for `os.OpenInRoot`) plus `go.yaml.in/yaml/v3` and `github.com/yuin/goldmark`. All YAML is decoded with `decoder.KnownFields(true)`. goldmark is used only for safe server-side Markdown rendering with raw HTML disabled (0003 §6). Direct and transitive dependencies must be MIT, BSD, Apache-2.0, or ISC.
- Plain `flake.nix` dev shell (Go, golangci-lint). `gm` itself must build with plain `go build` and needs no Nix at runtime.
- Runtime tools on the VM: `git` ≥ 2.40 (for `git merge-tree --write-tree`), `claude`, `codex`, `bubblewrap` (for the Codex sandbox).
- Target: Linux, 1 vCPU / 1 GB RAM + swap. `gm up` runs as a `systemd --user` service with cgroup cleanup after it exits (`KillMode=mixed`). `contrib/systemd/gitomat.service` is the reference unit (`Type=simple`, `Restart=on-failure`, `RestartSec=1`, `TimeoutStopSec=infinity` so a stop can drain (0005), explicit `PATH`); `contrib/README.md` covers lingering, logs, binary upgrades (`systemctl --user restart gitomat`, which drains), force-stop, and notifications.
- Code style (`AGENTS.md`): clean, idiomatic, self-explanatory Go prioritizing readability; comments explain only current state and non-obvious "why" — never restate obvious code or include chat/history.
- Single data path: CLI (`--json`) and web UI call the same internal Go functions and structs for reads, actions, diffs, and eligibility checks. Ports & Adapters boundaries follow `AGENTS.md`.

## 2. Filesystem Layout & Data Schemas

### 2.1 State directory

State root: `$GM_STATE_DIR`, else `$XDG_STATE_HOME/gitomat`, else `~/.local/state/gitomat/`.

`gm` works **directly in each project's registered Git repo** (`repo_path`). It keeps no copy or clone of it. Run worktrees live in the state directory; archived run refs live in the registered repo alongside its normal refs, so the operator's repo is the single source of truth for code.

```text
~/.local/state/gitomat/
├── .gitignore                      # ignores locks/, *.lock, worktrees/ (durable state can be its own Git repo)
├── config.yaml
├── config.lock                     # serializes atomic config.yaml updates
├── locks/
│   ├── daemon.lock                 # held by gm up for its lifetime (single instance + liveness)
│   └── daemon.draining             # exists while that gm up drains (0005 §4)
└── projects/<project>/
    ├── project.lock                # serializes ID allocation, ticket creation, run creation, and reconciliation
    ├── branch.lock                 # serializes landing to the project's target branch
    ├── tickets/ticket-NNN.md
    ├── runs/ticket-NNN-run-NNN/
    │   ├── events.jsonl            # append-only run log
    │   ├── run.lock                # serializes every state transition and event append on this run
    │   ├── ticket.md               # frozen ticket snapshot (queue time; a revision appends its comment)
    │   ├── workflow.md             # frozen workflow snapshot (queue time; inherited by child runs)
    │   ├── steps/<id>-r<round>-a<attempt>.{prompt.md,stdout,stderr,last.txt,schema.json,verdict.json}
    │   └── artifacts/              # run artifacts root (e.g. screenshots)
    │       └── <evaluator>-r<round>-a<attempt>/   # one folder per evaluator attempt
    └── worktrees/ticket-NNN-run-NNN/   # detached-HEAD worktrees of the registered repo
```

In the registered repo (`<repo_path>`): target branch `refs/heads/<branch>`, archived run refs `refs/gm/runs/<run-id>`, and Git's own `worktree` admin entries for the worktrees above.

- **Step files**: `<id>` is the change step's name or the evaluator's ID, so every change step, evaluator, round, and attempt has its own files. `prompt.md` and `last.txt` exist for agents only, `schema.json` and `verdict.json` for agent evaluators only. A command evaluator has only `stdout` and `stderr`.
- **Artifacts**: change steps and command evaluators get the run artifacts root as `GM_ARTIFACTS_DIR`. Each agent evaluator gets its own `artifacts/<evaluator>-r<round>-a<attempt>/` folder, created just before it starts, so evaluators judge independently and resumed attempts never collide. Read-only Claude evaluators may still read the whole run artifacts root (§5.3), where earlier steps saved their files.
- **Portable state**: durable state is `config.yaml`, `projects/<p>/tickets/`, and `projects/<p>/runs/`. `gm init` writes the default `.gitignore` if absent (never overwrites it). Box-specific values (`listen`, `allowed_origin`) can be overridden by environment variables (§2.3), so they never need to live in a synced `config.yaml`.
- Derived state: a run's state and SHAs are derived by replaying its `events.jsonl`. There is no separate mutable status file and no database.

### 2.2 IDs

- Project name: `^[a-z0-9][a-z0-9._-]{0,63}$`, unique in `config.yaml`.
- Workflow name: `^[a-z0-9][a-z0-9-]{0,63}$`.
- Ticket: `ticket-NNN` (zero-padded to at least 3 digits, `^ticket-[0-9]{3,}$`), numbered per project from `ticket-001`.
- Run: `ticket-NNN-run-MMM` (`^ticket-[0-9]{3,}-run-[0-9]{3,}$`), numbered **per ticket** from `run-001`.
- Qualified IDs: tickets and runs are always addressed with their project, as `<project>/<id>` (e.g. `gitomat/ticket-001`, `gitomat/ticket-001-run-002`) or as the short handle of 0003 §1 (`gitomat/001`, `gitomat/001-002`), even when only one project is registered.
- IDs are allocated under `project.lock` as max existing + 1 and created with `O_EXCL`/`mkdir` exclusivity. IDs are never reused, including after failure or cancellation. A run directory left without a `run_queued` event (crash during creation) is ignored by all readers, but its ID stays reserved.
- Step names and evaluator IDs: `^[a-z][a-z0-9_-]*$`.

### 2.3 `config.yaml`

```yaml
schema_version: 1
listen: "127.0.0.1:8787"            # optional, default shown; must be a loopback address; GM_LISTEN overrides
allowed_origin: ""                  # optional, e.g. "https://gitomat.tailnet.ts.net"; GM_ALLOWED_ORIGIN overrides
gmark_script_url: ""                # optional, off when empty; development over Tailscale only, must be unset for releases (see below)
defaults:                           # optional
  runner: codex                     # claude | codex
  model: ""                         # optional; empty = harness default (resolution rules in 0002 §1 rule 10)
  step_timeout: 15m                 # Go duration; per-step wall-clock timeout
  kill_grace: 10s                   # SIGTERM -> SIGKILL grace period
limits:                             # optional
  max_concurrent_steps: 2           # default 2; runs executing at once, and so steps at once. Set to 1 on 1 GB RAM machines
notify:                             # optional; off unless command is set
  command: ["/home/me/bin/gm-notify"]               # argv, run directly (never via a shell)
  on: ["passed", "unvalidated", "failed", "error"]  # optional; default shown; merged and cancelled are also allowed
  timeout: 10s                                      # optional; default shown
projects:
  demo:
    repo_path: ~/repos/demo         # "~/" is expanded at use; validated at gm init
    branch: main                    # target branch for runs and landing
    default_workflow: default       # optional, default "default" (matches the .gitomat/workflows/default.md scaffolded by `gm init`)
    current_milestone: v0.3         # optional; groups the web UI's Open tab (0004 §3)
    protected_paths:                # optional; .gitomat/ is always included
      - VISION.md
      - AGENTS.md
```

Validation: `schema_version == 1`; effective `listen` must resolve to a loopback IP (or `localhost`); effective `allowed_origin` (when non-empty) must be a valid `http://` or `https://` origin with no path/query/fragment; durations > 0; limits ≥ 1; runner ∈ `claude`|`codex`; `branch` must be a valid branch name. Project `default_workflow` is optional and defaults to `default`; if set, it must match the workflow name regex. Unknown keys are rejected, and so is more than one YAML document.
`gmark_script_url` (when non-empty) must be an absolute `http://` or `https://` URL with a host name or IP address, a path, and no user info. It is for development over Tailscale only and must be unset for releases: every web page then loads that script (`<script src>` before `</body>`), and the Content-Security-Policy gains `script-src <origin>` and `connect-src <origin>` for the script's origin. When unset, the web UI sends no JavaScript and the policy is unchanged.
Writes to `config.yaml` acquire `config.lock`, write a sibling temp file, `fsync`, and atomically `rename` into place.
The execution bounds are `step_timeout` (per change step or evaluator, overridable in the workflow) and `max_rounds` (per workflow, 0002 §1).

**Notifications (`notify`)**:
- `command` is a non-empty argv whose first element is a non-empty program name. `on` lists run states from `passed`, `unvalidated`, `failed`, `error`, `merged`, and `cancelled`; omitted, it is `passed`, `unvalidated`, `failed`, `error`. `timeout` defaults to `10s`. An explicitly empty `command`, `on`, or `timeout`, non-string list elements, and merge keys (`<<`) that supply notify values are rejected.
- The `gm up` daemon watches the run logs on every poll (§3.3). When an event moves a run into a state listed in `on`, it runs `command` in the background, never via a shell, with one JSON line on stdin: `schema_version` (`1`), `ts`, `project`, `ticket_id`, `run_id`, `handle`, `title`, `workflow`, `state`, `reason`, `base_sha`, `head_sha`. The command runs in its own process group, which is killed when `timeout` passes.
- Delivery is best effort: one attempt, no retries, no queue. A failing or timed-out command never affects a run; `gm up` logs one line and discards the command's output. No command, request, or step waits for it.
- Runs that already exist when the daemon first scans a project are history and are not notified, and changes made while the daemon is stopped are never sent later. `contrib/README.md` shows a webhook script.

### 2.4 Workflows: `.gitomat/workflows/<name>.md`

The workflow schema (`schema_version: 2`: `change` and `check` steps, evaluators, `on_reject`, `max_rounds`, `allow_protected_paths`, prompt sections) and its validation rules are specified in 0002 §1.

- Workflows are read from the run's `base_sha` tree (`git show <base_sha>:.gitomat/workflows/<name>.md`), never from a working checkout, and frozen into `runs/<run-id>/workflow.md` at queue time. A workflow that exists only as an uncommitted file is therefore not found. `gm run new` refuses a workflow that does not validate (`validation_error`).
- A frozen workflow that no longer validates when the daemon claims the run ends the run in state `error` (`workflow_invalid`), which cannot be resumed.
- `gm init` scaffolds the starter workflow of §6 (`schema_version: 2`, `implement` → `test` → `review`).

### 2.5 Tickets: `projects/<project>/tickets/ticket-NNN.md`

```markdown
---
id: ticket-001
title: Add gm version flag
workflow: default          # the workflow chosen at creation (project default_workflow if none given)
created_at: 2026-12-20T16:00:00Z
created_by: assistant      # the actor that created it
milestone: v0.3            # optional; the one mutable scheduling field (0004 §2)
deleted: true              # optional; present only on soft-deleted tickets
---

Free-form Markdown body describing the work.
```

Strict frontmatter (`KnownFields(true)`); `id` must match the file name; optional `deleted: true` marks a soft-deleted ticket (§6, `gm ticket delete`) and is omitted otherwise; `title` must be non-empty; body may be empty (title-only tickets are valid) and is unschematized. The only forge field is the optional `milestone` (0004 §1–§2). The ticket is frozen into `runs/<run-id>/ticket.md` when the run is queued; child runs copy the parent's frozen `ticket.md` and `workflow.md`, and a revision appends its comment to the child's `ticket.md` (§4.7). The ticket file itself never changes after creation, except for `milestone` (`gm ticket edit`, 0004 §4) and `deleted: true`. `title`, `workflow`, and the body are immutable; runs keep their frozen `ticket.md`.

### 2.6 Run log: `events.jsonl`

Append-only, one JSON object per line, UTF-8, `\n`-terminated.

**Locked append protocol** (used by every writer — daemon, CLI, and web; the caller already holds the required locks, §3.4):
1. The run's `run.lock` is held.
2. Inspect the end of `events.jsonl`: if the file is non-empty and does not end with `\n` (partial write from a prior crash), truncate back to the last `\n` (or byte 0) and `fsync`.
3. Replay `events.jsonl` to verify current state and compute `seq = last_seq + 1`.
4. Write one complete `\n`-terminated JSON line in a single `write(2)` call and `fsync`.
5. On read, any trailing partial line without `\n` is ignored. A complete line that is not valid JSON is corruption: report `corrupt_log`, never skip it.
6. **No line-length cap**: read lines with `bufio.Reader.ReadBytes('\n')`, not `bufio.Scanner` (whose default 64 KiB token limit would reject long comments or findings).
7. **Final events**: on replay, once a final event (`merged`, `run_stopped`, `run_superseded`) is seen, the run's state is fixed and any subsequent event is ignored. Appending to a final run is refused.

Envelope — required core fields are always present; all other fields use `omitempty` so lines stay compact and readable:

```json
{
  "seq": 7,
  "ts": "2026-12-20T16:40:12.123Z",
  "event": "evaluator_finished",
  "project": "gitomat",
  "ticket_id": "ticket-001",
  "run_id": "ticket-001-run-002",
  "commit_sha": "bbb2222…",
  "step": "review",
  "round": 2,
  "runner": "codex",
  "model": "gpt-5.5",
  "detail": {"evaluator": "review", "outcome": "pass", "summary": "…", "findings": [], "exit_code": 0, "duration_ms": 14200}
}
```

Field meanings:
- Required core: `seq` (1-based), `ts` (RFC3339Nano UTC), `event`, `project`, `ticket_id`, `run_id`.
- Optional (`omitempty`):
  - `parent_run_id` / `parent_kind`: `revise` (Comment & revise) \| `update` (Update & re-check).
  - `actor`: operator-side attribution (`web` in the web UI; `--actor`/`GM_ACTOR` on the CLI). Omitted on daemon events.
  - `base_sha`: target-branch commit the run is based on (always the full 40-char SHA).
  - `commit_sha`: commit a step or evaluator started on, or the candidate a merge or decision is about; `head_sha`: run tip after this event.
  - `step`, `round`, `runner`, `model`: step attribution (`round` starts at 1 and increments on every `loop_back` decision).
  - `merged_sha`: squash commit that landed on the target branch.
  - `superseded_by`: new run ID when a run is superseded.
  - `reason`: machine-readable reason (§3.2).
  - `detail`: event-specific JSON object (workflow name, comment, initial context, evaluator outcome and findings, decision rule, conflicted files, exit code, duration, runner version, command argv).

The event types, their required payloads, and the state each leads to are the table in 0002 §2. A child run's `run_queued` is the single record of a revision or update (`parent_run_id`, `parent_kind`, `actor`, and for revisions `detail.comment`). There are no separate parent-side comment or update-start events. Logs that hold retired state names or `v0.1` events are unreadable (0002 §2); `contrib/README.md` describes the one-time migration.

## 3. Run State Machine, Invariants & Concurrency

### 3.1 States

The states, their lifecycle predicates (executing, busy, ended, final), and their meanings are specified in 0002 §2:

| State | Predicate |
|---|---|
| `waiting` | busy; queued or resumed, waiting for the daemon |
| `working`, `validating` | busy and executing (a `change` step or a `check` evaluator runs) |
| `merging` | busy; `land_requested` written, landing not yet resolved; rejects Stop and every other action |
| `passed`, `failed`, `unvalidated`, `error` | ended; not busy, actionable if eligible (0002 §4) |
| `merged`, `cancelled` | final |

### 3.2 Transitions

```text
(new)                                      -> waiting       run_queued
waiting | working | validating             -> working       change_started
working                                    -> working       change_finished
waiting | working | validating             -> validating    evaluator_started
validating                                 -> validating    evaluator_finished
waiting | validating                       -> validating | passed | failed | error    decision
waiting | working | validating             -> passed | unvalidated | error            run_ended
error                                      -> waiting       run_resumed
passed | unvalidated                       -> merging       land_requested
merging                                    -> passed | unvalidated (the state before merging)   land_blocked
passed | unvalidated                       -> unchanged     land_blocked (merge refused: stale branch; audit event)
passed | unvalidated                       -> unchanged     update_conflict (audit event)
merging                                    -> merged        merged
waiting | working | validating | passed | failed | unvalidated | error -> cancelled   run_stopped
passed | failed | unvalidated | error      -> cancelled     run_superseded
```

`decision` and `run_ended` follow the decision rules and end-of-steps rule of 0002 §2. `decision` may occur in `waiting` because a resumed run whose evaluators all settled before a crash decides without launching anything.

Reasons on a run in state `error`: `workflow_invalid`, `protected_path`, `readonly_violation` (a change step left `HEAD` attached), `ancestry_violation`, `timeout` (a change step ran past its timeout), `runner_error` (an evaluator `error` — harness failure, invalid verdict, or timeout — or any other step error), `interrupted` (daemon restart, §3.5). Cancelled runs carry `stopped` or `superseded`; `land_blocked` carries `stale_branch`. A `failed` run has no reason: a check rejected the candidate with no retry left.

Invariants:
- **At most one busy run per ticket.** Checked and enforced atomically under `project.lock`. `gm run new` while a busy run exists fails with `ticket_busy`; `revise`, `update`, and `resume` fail with `ticket_busy` while a sibling run is busy.
- **Candidate integrity**: a run's candidate is its `head_sha`, which changes only through `change_finished`. `passed` requires the last accepting check group to have accepted that exact `head_sha` (0002 §2, end-of-steps rule); merge and every action bound to `--sha` check it again.
- **No self-approval**: a worker run never merges its own candidate (§6.4).
- **Staleness is derived**: a `passed` or `unvalidated` run is stale iff `refs/heads/<branch> != base_sha`. `land_blocked` is an audit event, not a separate state.

### 3.3 Execution model

- `gm up` is the only process that executes steps. CLI and web handlers create runs and perform actions by appending events under locks; the daemon polls the state directory every 1 s (and wakes immediately for in-process web actions), reconciling each project on every poll and sending notifications (§2.3).
- **Scheduler**: FIFO by `run_queued` timestamp across all projects. Only `waiting` runs are claimed, and none while the daemon drains (0005 §3); a `waiting` run whose parent cannot be read or repaired is not claimed. Ended runs and `merging` runs hold no execution slot.
- **Concurrency**: one shared in-memory semaphore (`make(chan struct{}, max_concurrent_steps)`, default 2). A claimed run holds one slot from its claim until it stops executing; because a run executes its steps one at a time, this caps concurrent change steps and evaluators across all runs. **Set to `1` on 1 GB RAM machines** (no auto-detection).
- **Step timeout**: a change step or evaluator exceeding its timeout is killed with its process group. A change step that times out ends the run in state `error` (`timeout`). An agent evaluator that times out has outcome `error`, so its check ends the run in state `error` (`any_error`, reason `runner_error`, with the timeout in the message). A command evaluator that times out is a `fail` (0002 §3).
- **Stop propagation**: `gm run stop` (CLI or web) only appends `run_stopped` under the locks. While a step is running, the daemon checks the run log every poll interval (1 s) and kills the child process group once the run is final, then removes the worktree. A run with no step running has its worktree removed by the stop itself, or else by the next reconciliation (§3.5). Stop on a `merging` run is rejected (`invalid_state`).
- **Stop vs. launch race**: the daemon holds `project.lock` → `run.lock` through the final check that the run is still waiting or executing, the `change_started` or `evaluator_started` append, and `cmd.Start()`, and releases them immediately after launch, before waiting on the child. A Stop therefore either lands before launch (the step never starts) or after launch (the daemon sees `run_stopped` and kills the process group).
- **Workflow execution**: specified in 0002 §2–§3. A `change` step commits and advances `refs/gm/runs/<run-id>` (§4.1); a `check` step runs its evaluators one at a time on the pinned `head_sha` and appends one `decision`. When the steps run out, `run_ended` records `passed` or `unvalidated`, and the run's worktree is removed. A run in state `error` keeps its worktree.

### 3.4 Locking (`flock` via stdlib `syscall.Flock`)

Advisory file locks released automatically on process exit:
- `config.lock`: atomic `config.yaml` updates (never nested with other locks).
- `locks/daemon.lock`: held by `gm up` for its lifetime (single-instance guard; a second `gm up` fails with `daemon_running`).
- `project.lock` (per project): ticket creation, ticket deletion, ID allocation, run creation, busy-run-per-ticket check, scheduler claims, actions, stop, and reconciliation.
- `run.lock` (per run): **every** event append and state transition on that run. Released while a child step process is actually running so `gm run stop` never blocks waiting for a long step.
- `branch.lock` (per project): landing to `refs/heads/<branch>`.

**Strict lock order**: `project.lock` → `run.lock` → `branch.lock`. Never acquire an earlier lock while holding a later one.
- Every mutating path (`ticket new`, `ticket delete`, `run new`, `run merge`/`approve`, `run revise`, `run update`, `run resume`, `run stop`, scheduler claim, daemon step results) acquires `project.lock` first, runs reconciliation for that project, then acquires the further locks it needs, and holds all of them through validation and the write.
- Internal helpers assume the required locks are already held and never acquire locks themselves (no nested re-locking, no inversion).

### 3.5 Crash recovery & reconciliation

All crash repairs live in one deterministic, idempotent reconciliation function that runs:
1. At `gm up` startup (holding `daemon.lock`, before the scheduler starts).
2. On every daemon poll.
3. At the start of every mutating CLI/web path (under `project.lock`), excluding step 1 below since live runs may be executing under `gm up`.

Deterministic checks (locks in the order of §3.4):
1. **Interrupted runs** (daemon startup only): any run that is `working` or `validating` gets `run_ended` with outcome `error` and reason `interrupted`, so it can be resumed (`gm run resume`). It is never replayed automatically, and `waiting` runs simply stay queued. **Never kill saved PIDs/PGIDs from disk** (PID reuse risk); rely on `systemd` cgroup cleanup (`KillMode=mixed`, 0005 §6) when `gm up` stops or restarts. Its worktree is kept.
2. **Half-finished supersede**: a committed child `run_queued` logically supersedes its parent. If a child run's `run_queued` names `parent_run_id: P` and `P` is neither busy nor final, append `run_superseded` (`superseded_by: child`) to `P`. This repair runs before either run can be acted on or scheduled.
3. **Unresolved landing**: for each `merging` run, take the last `land_requested` (`expected_branch_sha`, `squash_sha`), acquire `branch.lock`, and inspect `refs/heads/<branch>`:
   - If `squash_sha` equals `refs/heads/<branch>` **or** is an ancestor of it: the squash commit already landed; append `merged` (`merged_sha: squash_sha`).
   - Else if `refs/heads/<branch> == expected_branch_sha`: retry the landing once with all guards (§4.6). On success append `merged`. On any other failure (including `repo_dirty`) the run **stays `merging`** and the condition is reported as `land_pending`; the next reconciliation retries.
   - Else (the branch moved to something else): append `land_blocked` (`stale_branch`); the run returns to the state it had before merging, where `gm run update` is available.
4. **Leftover worktrees**: a run that is neither busy nor in state `error` (`passed`, `failed`, `unvalidated`, `merged`, `cancelled`) and whose worktree still exists has it removed, once no child process of that run is still alive. Outside the daemon, while `gm up` runs, the removal is left to the daemon, which knows which children are alive.

### 3.6 Worktree lifecycle (zero hidden background magic)

- **Removed**: `gm` removes a run's worktree (`git -C <repo_path> worktree remove --force <worktree-path>`, followed by `git -C <repo_path> worktree prune`) when the run ends `passed`, `failed`, or `unvalidated`, and when it becomes `merged` or `cancelled`, **once any running child process of that run has exited**. All commits remain archived under `refs/gm/runs/<run-id>`.
- **Kept**: a run in state `error` keeps its worktree for inspection. `gm run resume` replaces it with a fresh worktree at the logged `head_sha` when the daemon claims the run (0002 §3); revising or stopping the run removes it.
- `gm status --json` includes `worktree_present` (bool) and `worktree_path` (when present) on each run, plus `failed_worktrees` per project: the number of runs in state `error` whose worktree is still on disk. `gm status <project>/<run-id> --json` adds `worktree_cleanup`, the exact command `git -C <repo_path> worktree remove --force <worktree-path>`.
- The web UI never shows a worktree path (0003 §5).

## 4. Git Plumbing & Safety Invariants

All Git commands `gm` runs itself use `GIT_TERMINAL_PROMPT=0`, `LC_ALL=C`, and an explicit `-C <dir>`. Diffs use `--no-ext-diff --no-textconv --no-renames --ignore-submodules=none`, so a rename shows up as a delete plus an add, and a submodule (gitlink) change is never hidden by repository config. Every commit created by `gm` sets explicit identity via environment variables: `GIT_AUTHOR_NAME=gitomat`, `GIT_AUTHOR_EMAIL=gm@localhost`, `GIT_COMMITTER_NAME=gitomat`, `GIT_COMMITTER_EMAIL=gm@localhost`.

**Git isolation (gm's own plumbing only)**: every Git command `gm` runs itself uses `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_NO_REPLACE_OBJECTS=1`, `-c commit.gpgSign=false -c core.hooksPath=/dev/null`, and an environment with inherited `GIT_*` variables removed (then the explicit ones above added). This keeps user hooks, signing prompts, repository-local `refs/replace/*`, and stray `GIT_DIR`/`GIT_WORK_TREE` settings from changing results. These settings are **never** passed to change steps or evaluators, which inherit the normal environment.

### 4.1 Repository topology

- `gm init` registers the repo at `<path>` (a normal checkout or a bare repo) with its target `branch` (§6). It never writes Git config into the user's repo.
- Each run gets an isolated detached-HEAD worktree at `projects/<project>/worktrees/<run-id>/`, created from the registered repo when the daemon claims the run: `git -C <repo_path> worktree add --detach <dir> <head_sha>`, where `head_sha` is the run's current head (the `head_sha` of `run_queued` for a new run).
- **Archived ref at queue time**: every run (fresh, revise, or update) gets `refs/gm/runs/<run-id>` created with a must-not-exist CAS (`git update-ref refs/gm/runs/<run-id> <start_sha> ""`) **before** its `run_queued` is appended:
  - Fresh: `base_sha = refs/heads/<branch>` at queue time; ref → `base_sha`.
  - Revise: `base_sha` = parent's `base_sha`; ref → parent's `head_sha`.
  - Update: `base_sha` = latest `refs/heads/<branch>`; ref → the update commit.
- **Change step publication** (strict order, 0002 §3):
  1. Verify `HEAD` is detached (else `readonly_violation`) and `base_sha` is an ancestor of `HEAD` (else `ancestry_violation`); commits the agent made itself are kept as long as history was not rewritten.
  2. If working tree or index has changes, run `git add -A && git commit -m "gm: <run-id> <step> r<round>"`. Empty changes with no new commits create no commit.
  3. Check protected paths on `base_sha..<new_head>` (§4.2). A violation ends the run in state `error` (`protected_path`) without moving the archived ref or `head_sha`.
  4. Update the archived ref with expected-old-SHA CAS (`git update-ref refs/gm/runs/<run-id> <new_head> <old_head>`), then append `change_finished` (`head_sha: <new_head>`).
- **Evaluators** never publish: before and after each evaluator the worktree is reset to the pinned `head_sha` (`git checkout --force --detach <head_sha>` then `git clean -ffd`), so anything an evaluator writes, commits, or checks out is discarded. Ignored files are left alone.
- `gm` does **not** require the target branch to stay unchanged during steps, because parallel runs may land independently; staleness is checked only at merge.

### 4.2 Protected paths

- Protected set = `.gitomat/` + project `protected_paths`, minus the frozen workflow's `allow_protected_paths` (0002 §1 rule 9), which can never exempt `.gitomat/`.
- Normalization: strip leading `./`, reject `..` or absolute paths in config.
  - A directory rule (ending with `/`, e.g. `.gitomat/`) matches any changed path equal to the trimmed dir name or starting with the rule prefix.
  - A file rule (no trailing `/`, e.g. `VISION.md`) matches exact path `VISION.md` **or** any path starting with `VISION.md/` (blocking file-to-directory replacement).
- The check runs after every change step (§4.1) and again at merge (§4.6): inspect `git diff --no-renames --ignore-submodules=none --raw -z <base_sha> <head_sha>` and reject symlinks whose target resolves into a protected path. Moving a protected file away is caught because the old path shows as deleted. After a change step, a match ends the run in state `error` (`protected_path`) and lists the offending paths; at merge it fails with `protected_path`.

### 4.3 Evaluator isolation

Evaluator isolation, ordering, and verdict mapping are specified in 0002 §3. In short: evaluators in a `check` step run one at a time on the pinned `head_sha`; the worktree is reset before and after each (§4.1); agent evaluators run their harness read-only (§5.3); command evaluators (`run:`) run their argv directly, never via a shell, in the worktree with the normal environment. Untracked build output a command leaves behind (and anything else an evaluator writes) is cleaned before the next evaluator.

### 4.4 Review verdict schema

Agent evaluators must produce a single JSON object (the final message) matching:

```json
{
  "verdict": "pass",
  "summary": "Short overall assessment.",
  "findings": [
    {"severity": "minor", "file": "main.go", "line": 42, "message": "…"}
  ]
}
```

- **Code fence**: for all runners, one optional surrounding Markdown code fence (triple backticks, optionally followed by `json`) around the JSON object is stripped before parsing.
- **Strict validation**: decode with `DisallowUnknownFields`, reject trailing tokens after the JSON object, reject duplicate keys (via a small token-level check), and reject keys that differ from a schema key only by case (e.g. `Verdict`), in Go for every runner. Require `verdict` ∈ `pass`|`fail`, non-empty `summary`, and non-nil `findings` array (may be empty `[]`). Each finding requires `severity` ∈ `blocker`|`major`|`minor`|`nit` and non-empty `message`; `file` and `line` are optional.
- `pass` with any `blocker` finding is treated as `fail`.
- A harness that reports failure (non-zero exit, Claude `is_error: true` or `subtype != "success"`) is an evaluator `error` even if the message looks like a verdict.
- Invalid JSON, schema error, ambiguous keys, harness failure, or timeout: **fail closed** — the evaluator's outcome is `error`, with no silent automatic retry. `gm run resume` retries it.
- A valid verdict is saved as `steps/<evaluator>-r<round>-a<attempt>.verdict.json` and recorded in `evaluator_finished`.
- **Loop-back feedback**: what a rejecting check passes back to its `on_reject` step, and what evaluators never see, is specified in 0002 §2 (rule 5) and §3. A failing command evaluator's report holds its argv, exit code or timeout, and the last 4 KiB of its stdout and stderr.

### 4.5 End of steps

When the steps run out, the run ends `passed` if the last accepting check group accepted the current `head_sha`, else `unvalidated` (0002 §2, end-of-steps rule). There is no gate step; merging is an action outside the workflow (§4.6, 0002 §4).

### 4.6 Merge

Merging is an external action bound to `(run_id, sha)` and recorded with its `actor`. A worker run never merges its own candidate. Built-in autonomous approval is a permanent non-goal.

CLI: `gm run merge <project>/<run-id> --sha <sha>` (`gm run approve` is an alias). Web: `POST /projects/<p>/runs/<r>/merge` (`/approve` is an alias; hidden `sha`, full 40 chars).

`--sha` is **required** on `gm run merge`, `gm run revise`, and `gm run update`. It accepts the full 40-char SHA or any lowercase hex prefix of at least 7 characters that matches that run's exact `head_sha`: valid iff it matches `^[0-9a-f]{7,40}$` **and** `strings.HasPrefix(headSHA, sha)`. Otherwise `stale_sha` (exit 2); a malformed value is `usage_error` (exit 1). This lets users copy the 7-char short SHA straight from plain-text `gm status` output. Web forms always submit the full 40-char SHA, and events and `--json` output always record full 40-char SHAs.

Checks under `project.lock` → `run.lock` → `branch.lock` (after reconciliation), in this order (eligibility lives in `internal/gate`, 0002 §4):
1. Run exists, else `not_found`.
2. Idempotency: if this run is already `merged` and `sha` matches its candidate, return exit 0 with `idempotent: true` and change nothing; `merged` with a different `sha` → `gate_decided`.
3. `cancelled` → `superseded` (if `superseded_by` set) or `stopped`. Any state other than `passed` or `unvalidated` → `invalid_state`.
4. `sha` must match `head_sha` (rule above), else `stale_sha`.
5. `head_sha != base_sha`, else `no_changes` (nothing to merge).
6. `head_sha` must equal `refs/gm/runs/<run-id>`, else `ref_mismatch`.
7. `refs/heads/<branch> == base_sha`, else append `land_blocked` (`stale_branch`), leave the run as it was, and return `stale_branch` with `current_branch_sha`; nothing lands.
8. The worktree that has the target branch checked out (below) has a clean tracked working tree and index (`git status --porcelain --untracked-files=no` empty), else `repo_dirty`. Unrelated untracked files do not block.

**Landing** (`PrepareLanding`, then `ApplyLanding`):
1. Read `expected_branch_sha = refs/heads/<branch>` and require it to equal `base_sha` (else `stale_branch` as above).
2. Require `git merge-base --is-ancestor base_sha head_sha` (else `ancestry_violation`) and the protected-path check (§4.2) on `base_sha..head_sha` (else `protected_path`).
3. **Find the holding worktree**: from `git worktree list --porcelain -z`, the one worktree of the registered repo, main or linked, that has `refs/heads/<branch>` checked out. Bare and detached worktrees never count. If that worktree is missing on disk (prunable or not an accessible directory), or more than one worktree holds the branch, landing is refused like a dirty checkout (`repo_dirty`), because their indexes cannot all move with the branch. If it has tracked changes: `repo_dirty`.
4. Build the squash commit without moving any ref:
   `new = git commit-tree <head_sha>^{tree} -p <expected_branch_sha> -m "<ticket title> (<ticket-id>)\n\nGitomat-Run: <run-id>\nGitomat-Ticket: <ticket-id>\nGitomat-Candidate: <head_sha>"`.
5. Append the single `land_requested` event (`actor`, `commit_sha: head_sha`, `expected_branch_sha`, `squash_sha: new`). The run is now `merging`.
6. Update the target branch:
   - If no worktree holds the branch (a bare repo, or every checkout is on another branch or detached): atomic CAS `git update-ref -m "gm land <run-id>" refs/heads/<branch> <new> <expected_branch_sha>`.
   - Otherwise, in the holding worktree, re-check that the branch is at `expected_branch_sha` and that tracked files are clean, then run `git merge --ff-only --no-squash --quiet --no-autostash --no-overwrite-ignore <new>`, which moves the branch and updates the working tree and index together, and verify the branch now points to `new`. A merge refused because tracked changes appeared, or an untracked or ignored file would be overwritten, is `repo_dirty`.
   - If the branch is confirmed to have moved away from `expected_branch_sha` (and not to or past `new`): append `land_blocked` (`stale_branch`), return to the state before merging, and return `stale_branch`.
   - On any other Git or disk I/O error (including `repo_dirty`, a missing or multiply checked-out branch, at this stage): leave the run `merging` and return `land_pending`; reconciliation (§3.5) retries.
7. Append `merged` (`merged_sha: new`).
8. Remove the run's worktree (§3.6). `refs/gm/runs/<run-id>` remains pointing at the candidate. When `gm run merge` returns `0`, the code is already landed.

### 4.7 Comment & revise (`gm run revise`)

CLI: `gm run revise <project>/<run-id> --sha <sha> [--comment <text> | --comment -]` (stdin rules as `--body`, §6).
Web: `POST /projects/<p>/runs/<r>/revise` (hidden `sha`, textarea `comment`).

Under `project.lock` → source `run.lock` (after reconciliation):
- Allowed when the source run is `passed`, `failed`, `unvalidated`, or `error` (0002 §4). Rejected for `waiting`/`working`/`validating` (`ticket_busy`), `merging` (`invalid_state`), `merged` (`gate_decided`), and `cancelled` (`superseded`/`stopped`); also `ticket_busy` while a sibling run of the ticket is busy.
- `sha` must match the source `head_sha` (§4.6 rule), else `stale_sha`.
- The frozen workflow must have at least one `change` step, else `no_change_step`.
- The comment, after trimming whitespace, must be non-empty; otherwise exit 1, `comment_required`.
- **Crash-safe supersede order**:
  1. Allocate next run ID for the ticket (`ticket-NNN-run-MMM`).
  2. Create child run directory; copy the parent's frozen `workflow.md`, and its `ticket.md` with `## Revision Comment` (`From <actor>:` and the comment) appended; create `refs/gm/runs/<child-id>` → parent's `head_sha` (must-not-exist CAS).
  3. Append child `run_queued` (`parent_run_id: source`, `parent_kind: revise`, `actor`, `base_sha: source.base_sha`, `head_sha: source.head_sha`, `detail.workflow`, `detail.comment`, `detail.initial_context`). **This is the commit point.**
  4. Append `run_superseded` (`superseded_by: child`) to source `events.jsonl`.
  5. Remove source worktree (§3.6).
- The child starts at step 1 with a fresh round budget (0002 §2). `detail.initial_context` (the comment plus the source's latest rejecting findings) is passed to its first `change` step.

### 4.8 Update & re-check (`gm run update`)

CLI: `gm run update <project>/<run-id> --sha <sha>`.
Web: `POST /projects/<p>/runs/<r>/update` (hidden `sha`).

Under `project.lock` → source `run.lock` (after reconciliation):
- Source must be `passed` or `unvalidated` (else as in §4.7), with no busy sibling run, and `sha` must match its `head_sha` (else `stale_sha`).
- `head_sha != base_sha`, else `no_changes`.
- Read `latest_branch_sha = refs/heads/<branch>`. Require `latest_branch_sha != source.base_sha` (else `not_stale`).
- **Workflow-change guard**: read `.gitomat/workflows/<name>.md` from `latest_branch_sha`; if missing or byte-different from the source run's frozen `workflow.md`, reject cleanly with `workflow_changed` (the operator stops the run and starts a fresh `gm run new` under the new workflow).
- Run `git merge-tree --write-tree --name-only --no-messages -z --merge-base=<source.base_sha> <latest_branch_sha> <source.head_sha>`.
  - **Exit 0 (clean)**:
    1. Allocate next run ID for the ticket.
    2. `updated = git commit-tree <tree> -p <latest_branch_sha> -m "gm: <new-run-id> update onto <latest_branch_sha7>"`.
    3. Create child run directory; copy the parent's frozen `ticket.md` and `workflow.md`; create `refs/gm/runs/<child-id>` → `updated` (must-not-exist CAS).
    4. Append child `run_queued` (`parent_run_id: source`, `parent_kind: update`, `actor`, `base_sha: latest_branch_sha`, `head_sha: updated`, `detail.workflow`, `detail.initial_context`). **Commit point.**
    5. Append `run_superseded` (`superseded_by: child`) to source.
    6. Remove source worktree (§3.6).
    The child starts at step 1; its `initial_context` tells the first `change` step that the candidate is already updated onto the new base and to make no edits unless needed to adapt. Every check then runs again on the updated commit.
  - **Exit 1 (conflict)**:
    - Parse conflicted file paths from the NUL-delimited output, append `update_conflict` (`actor`, `detail.latest_branch_sha`, `detail.conflict_files`) to source, leave the source run as it was, and return exit 2 `merge_conflict` with `conflict_files` and `archived_ref: refs/gm/runs/<run-id>`. Nothing else changes.
    - The operator or assistant stops the old run (`gm run stop`) and starts a fresh `gm run new <project>/<ticket-id>` on the latest branch, or revises it.
  - Other exit: error.

## 5. Runner Integration & Process Supervision

```go
type Runner interface {
    Name() string
    Version(ctx context.Context) (string, error)
    Run(ctx context.Context, req Request) (Result, error)
}
type Request struct {
    Worktree, Prompt, Model, ArtifactsDir string
    StdoutPath, StderrPath, LastMsgPath   string
    OutputSchemaPath                      string // agent evaluators only
    RunArtifactsDir                       string // the run artifacts root
    ReadOnly                              bool
    Timeout, KillGrace                    time.Duration
    Env                                   []string
    OnStart                               func() // called once the child started or failed to start
}
type Result struct {
    ExitCode     int
    FinalMessage string
    TimedOut     bool
    Duration     time.Duration
}
```

`claude` and `codex` adapt the agent CLIs, `Exec` runs a command evaluator's argv, and `Fake` does a step's work in-process for tests.

### 5.1 Unified process supervisor (change steps and evaluators)

- Working directory = run worktree. Environment is the inherited one plus `GM_WORKER_RUN=1`, `GM_RUN_ID=<run-id>`, and `GM_ARTIFACTS_DIR` (the run artifacts root for change steps and command evaluators; the evaluator's own `artifacts/<evaluator>-r<round>-a<attempt>/` folder for agent evaluators, §2.1).
- `SysProcAttr{Setpgid: true}` puts every child in its own OS process group.
- Stdout and stderr are streamed directly to `steps/<id>-r<round>-a<attempt>.stdout` and `.stderr` files (no in-memory pipe deadlock or silent buffer truncation).
- `cmd.WaitDelay = 5 * time.Second` bounds how long `cmd.Wait()` waits for I/O pipes held open by orphaned grandchildren.
- On step exit with leftover group members, step timeout, or a stop: send `SIGTERM` to `-pgid`, wait up to `kill_grace`, then send `SIGKILL` to `-pgid`.
- `runner_version` (the harness's `--version` output) is recorded in `change_started.detail` and `evaluator_started.detail` (record only; no version pinning). Command evaluators record `detail.cmd` instead.

### 5.2 Prompt envelope (fixed order)

Agent prompts are written to `steps/<id>-r<round>-a<attempt>.prompt.md` before launch. Sections, in order:
1. The step's or evaluator's own `## <id>` section from the frozen workflow.
2. `## Ticket`: the frozen ticket snapshot, including any appended revision comments (§4.7).
3. `## Run Context`: `run_id`, `base_sha`, `head_sha`, `GM_ARTIFACTS_DIR`.
4. Change steps only: `## Change Context`, if the run has pending feedback — a revision's comment and findings, an update notice, or the reports of the check group that looped back (0002 §2).
5. Evaluators only, when `head_sha != base_sha`: `## Changed Files` (`git diff --name-status base_sha head_sha`) and `## Reading the Change` with the exact `git diff <base_sha>..<head_sha>` command to run in the worktree. The diff itself is never embedded, so prompts stay under Codex's 128 KiB argument limit. Then `## Verdict Format` with the strict JSON instructions of §4.4.

Evaluators never receive sibling verdicts, prior-round verdicts, or prior conversations (0002 §3).

### 5.3 Day-one harnesses

- **`codex`**: the prompt is the last positional argument and stdin is `/dev/null` (with stdin a pipe, codex appends its content to the prompt). A prompt over 128 KiB − 1 byte is refused as a harness error before launch. Every step is a fresh, unsaved session (`--ephemeral`).
  - Change step: `codex exec --sandbox workspace-write --ephemeral --add-dir "$GM_ARTIFACTS_DIR" -o <last.txt> [--model <m>] -C <worktree> <prompt>`.
  - Agent evaluator: `codex exec --sandbox read-only --ephemeral --ignore-user-config --output-schema <schema.json> -o <last.txt> [--model <m>] -C <worktree> <prompt>`. `--ignore-user-config` keeps the user's `config.toml` (and its MCP servers) out; authentication still uses `CODEX_HOME`. The embedded verdict JSON schema is written to the step's `schema.json` before launch.
  - `FinalMessage` is read from `<last.txt>`; an evaluator without one is a harness error.
- **`claude`**: the prompt is on stdin, closed at EOF.
  - Change step: `claude -p --output-format stream-json --verbose --permission-mode acceptEdits [--model <m>]`.
  - Agent evaluator: `claude -p --tools Read,Grep,Glob --permission-mode dontAsk --strict-mcp-config --setting-sources user --no-session-persistence --output-format json --add-dir <run artifacts root> --json-schema <schema JSON> [--model <m>]`, with `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`. `--json-schema` takes the schema itself, not a path, so the step's `schema.json` is read and passed compacted to one line; claude then returns the schema-checked verdict object as `structured_output`. `--tools` leaves no other built-in tool, `dontAsk` keeps anything from waiting for approval, `--strict-mcp-config` without `--mcp-config` drops the operator's MCP servers, and `--setting-sources user` skips the project's settings, hooks, and `CLAUDE.md`, which the candidate controls. `--add-dir` lets the read tools look at files earlier steps saved in the run artifacts root, such as screenshots; it widens only where they may read. The worktree reset after each evaluator (§4.1) is the authoritative guard.
  - `FinalMessage` is the `structured_output` JSON of the last `result` event in the JSON output, byte for byte, when present and not `null`; otherwise it is that event's `result` field. The verdict is still validated strictly (§4.4). A non-zero exit, a missing result event, `is_error: true`, or `subtype != "success"` is a harness error, with claude's own message when it reported one.
- Tests use a fake `Runner`; adapter unit tests check argv and parse captured output fixtures.

## 6. CLI Contract (7 Top-Level Commands)

- **Flag parsing**: support interspersed flags (flags before or after positional arguments) via a small stdlib helper — do not rely on `flag.FlagSet` stopping at the first positional argument.
- **Global flags**: `--json`, `-h`/`--help`.
- **Actor**: mutating commands (`ticket new`, `ticket edit`, `run new`, `run merge`/`approve`, `run revise`, `run update`, `run resume`, `run stop`) require `--actor <name>` or `GM_ACTOR` (non-empty, `^[A-Za-z0-9._-]{1,64}$`); `--actor` wins over `GM_ACTOR`. Missing/invalid → exit 1, `actor_required`. `init` and `ticket delete` are administrative commands, need no actor, and record none; read-only commands (`status`, `ticket list`, `ticket show`, `workflow …`, `version`) and `up` need none.
- **Qualified IDs**: every ticket or run argument is `<project>/<id>` (long form or handle, 0003 §1) and is always required in that form.
- **Plain output** (without `--json`): crisp plain Unix text — compact aligned tables for lists, one-line confirmations for actions (e.g. `queued gitomat/001-001`), unified diff for `--diff`, one event per line for `--log`. Data on stdout, diagnostics on stderr. Handles and labels follow 0003 §1, §4, and §5 (CLI text).

| # | Command | Synopsis |
|---|---|---|
| 1 | `gm init` | `gm init [<path>] [--name <project>] [--branch <name>]` — register a local Git repo |
| 2 | `gm ticket` | `gm ticket new <project> --title <text> [--body <md> \| --body -] [--workflow <name>] [--milestone <m>]`; `gm ticket edit <project>/<ticket-id> --milestone <m>`; `gm ticket list [<project>] [--milestone <m>]`; `gm ticket show <project>/<ticket-id>`; `gm ticket delete <project>/<ticket-id>` |
| 3 | `gm status` | `gm status [<project>] [--all]`; `gm status <project>/<run-id> [--diff \| --log]` |
| 4 | `gm workflow` | `gm workflow list <project>`; `gm workflow show <project> <workflow>` or `gm workflow show <project>/<run-id>`; `gm workflow explain <project> <workflow>` |
| 5 | `gm run` | `gm run new <project>/<ticket-id>` — queue a fresh run using the ticket's workflow; `gm run merge <project>/<run-id> --sha <sha>` (alias `gm run approve`) — Merge; `gm run revise <project>/<run-id> --sha <sha> [--comment <text> \| --comment -]` — Comment & revise; `gm run update <project>/<run-id> --sha <sha>` — Update & re-check; `gm run resume <project>/<run-id>` — resume a run in state `error`; `gm run stop <project>/<run-id>` — cancel any run that is not final or `merging` |
| 6 | `gm up` | `gm up [--listen <addr>]` — foreground daemon + web UI |
| 7 | `gm version` | `gm version` (alias `gm --version`) |

`gm version` (alias `gm --version`, accepted only before any command word) is read-only, allowed inside worker runs, and reports `{"version", "commit", "commit_time", "dirty", "go_version"}` from `runtime/debug.ReadBuildInfo()`. `commit`, `commit_time` (the commit's time; Go records no build time), and `dirty` come from the `vcs.*` settings every `go build` of a Git checkout embeds; fields the build did not record are omitted. `version` is the main module version, else `devel`, and release builds override it with `-ldflags "-X github.com/vacuumware/gitomat/internal/version.override=v0.2.0"`.

**1. `gm init [<path>] [--name <project>] [--branch <name>]`**
- `<path>` defaults to `.`; `~/` is supported. It must be a Git repo (checkout or bare).
- `--name` defaults to the directory basename. If that name is already registered, fail (exit 1) and tell the user to pass `--name`.
- `--branch` defaults to the repo's currently checked-out branch (`git symbolic-ref --short HEAD`). If `HEAD` is detached and `--branch` is omitted, fail (exit 1) and ask for `--branch <name>`; never guess. The target branch must exist (`refs/heads/<branch>`), else fail.
- Creates the state root, its default `.gitignore` (if absent), and empty `projects/<project>/tickets/` and `runs/`; registers `name`, `repo_path`, `branch` in `config.yaml` under `config.lock`.
- If the repo is a checkout (not bare) and `.gitomat/workflows/` does not exist, writes a starter `.gitomat/workflows/default.md` (never overwrites existing files, never commits, never writes through a symlinked `.gitomat`) and prints a reminder to set the test step's command plus `git add .gitomat && git commit -m "Add gitomat workflow"`. The starter is a `schema_version: 2` workflow: an `implement` change step (`claude`), a `test` check with `on_reject: implement`, and a `review` check (`codex`) with `on_reject: implement`, `max_rounds: 3`. It is language-neutral: its `test` check is `run: [""]` with commented examples (`go test`, `pytest`, `npm test`, `cargo test`), so it fails validation (`run requires an executable`) until the operator chooses a command. The workflow must be committed on the target branch before the first `gm run new`, because runs read workflows from `base_sha`. For a bare repo, `gm` writes nothing and, if the branch lacks workflows, prints how to add one from a checkout.
- Always prints the registered `project`, `repo_path`, and `branch` on success. To target another branch of the same repo, register it under another project name. To change a project's branch later, edit `branch:` in `config.yaml`.

**2. `gm ticket`**
- `new`: `--title` required. Body and stdin, explicit only:
  - `--body "text"`: inline text. Stdin is ignored, even if piped or redirected (never fails or waits on stdin).
  - `--body -`: read stdin until EOF (also allows typing interactively and ending with Ctrl+D). Stdin is read **only** in this case.
  - `--body` omitted: the body is empty (title-only ticket). Stdin is never read automatically.
  - `--workflow <name>` defaults to the project's `default_workflow`; the workflow must exist in the target branch's tree, else exit 1 listing the valid workflow names.
  - Under `project.lock`, allocates the next ticket ID and writes the ticket file. Touches no Git refs or worktrees.
- `--milestone`, `edit`, and the milestone filter of `list`: 0004 §4.
- `list [<project>]`: all tickets, or one project's, omitting tickets with `deleted: true`, with their phase (0003 §2–§3). Read-only.
- `show <project>/<ticket-id>`: shows the ticket, its phase, and its runs, including a deleted ticket (`"deleted": true` in `--json`; plain text marks it `[deleted]`). Read-only.
- `delete <project>/<ticket-id>`: soft delete. Needs no actor. Under `project.lock`, refuses with `ticket_has_active_run` (exit 2) if any run of the ticket is busy (`waiting`, `working`, `validating`, `merging`); otherwise writes `deleted: true` atomically into the ticket's frontmatter. Already deleted → exit 0, `idempotent: true`. The file stays on disk, so ticket IDs (max existing + 1) are never reused and run history stays intact. Touches no Git refs or worktrees.

**3. `gm status`** (read-only)
- `gm status`: a `daemon: draining, …` line first while the daemon drains (0005 §5); then every registered project with its `branch`, branch tip SHA (7 chars), comma-separated workflow names, `failed_worktrees` count, and its runs that are not final (busy and ended runs). A project with none shows `(no active runs)`.
- `gm status <project>`: the same for one project, plus its `repo_path` and full workflow file paths (e.g. `.gitomat/workflows/feature.md`).
- `--all`: also include final runs (`merged`, `cancelled`), newest first.
- `gm status <project>/<run-id>`: state, reason, ticket, workflow, `base_sha`, `head_sha`, `stale`, evaluator verdicts (marked `stale` when on an earlier commit), decisions, stages (0003 §10), latest `update_conflict` if any, `artifacts`, `worktree_present`, `worktree_path`, and eligible actions. `--diff`: per-file patch of `base_sha..head_sha`. `--log`: the run's `events.jsonl`. `--diff` and `--log` are mutually exclusive.
- Problems such as an unreadable run log are reported per project without hiding other runs, and the command still exits 0.
- `--json` always includes workflow names and paths per project, and `overall` (0003 §3).
- Workflow lists come from the target branch's tree. Plain-text output shows short 7-char SHAs; `--json` shows full 40-char SHAs.

**4. `gm workflow`** (read-only): `list` prints the workflows committed on the target branch; `show` prints a workflow file verbatim (or a run's frozen snapshot) and, for an invalid file, the parse error on stderr; `explain` prints the resolved plan (steps, kinds, evaluators with resolved runner, model, and timeout, `on_reject`, `max_rounds`, and the decision rules). Details in 0002 §5 and 0003 §5 (Workflow pages).

**5. `gm run`**

`new <project>/<ticket-id>`
- Refuses a ticket with `deleted: true` (`ticket_deleted`, exit 2).
- Queues a fresh run using the workflow recorded on the ticket. No `--workflow` or comment flags.
- Under `project.lock`: check `ticket_busy`, freeze `base_sha`, ticket, and workflow (which must validate), create the archived ref, append `run_queued` (§4.1), print the new run ID, exit 0. `gm up` picks it up within 1 s.

`merge`/`approve`, `revise`, `update`, `resume`, `stop`: semantics in §4.6–§4.8, §3.3, and 0002 §4. `--comment` follows the same stdin rules as `--body` (`--comment <text>` is used and stdin ignored; `--comment -` reads stdin), except `--comment` is required: if omitted, exit 1 `comment_required`. The result, after trimming, must be non-empty (`comment_required`). `gm run stop` on an already cancelled run returns 0 (`idempotent: true`). `gm run resume` appends `run_resumed` to a run in state `error` (except `workflow_invalid`), which then waits for the daemon with its cursor and reusable verdicts kept.

**6. `gm up [--listen <addr>]`**
- Listen address: `--listen`, else `GM_LISTEN`, else `config.listen`.
- Startup: acquire `daemon.lock`, run reconciliation (§3.5), start the HTTP server.
- Foreground loop: poll `runs/` every 1 s, execute waiting runs under the shared semaphore, send notifications (§2.3), serve the web UI. The first `SIGINT` or `SIGTERM` (Ctrl+C or `systemctl --user stop`/`restart`) drains: no new claims, executing runs and in-flight web merges finish, a final pass runs, then exit `0`. A second `SIGINT` or `SIGTERM` force-stops at once: running steps are killed and their runs end in `error` (`interrupted`) at the next start (0005 §2–§3).

Web UI → CLI mapping (1-to-1): **Merge** → `gm run merge`; **Comment & revise** → `gm run revise`; **Update & re-check** → `gm run update`; **Resume** → `gm run resume`; **Cancel** → `gm run stop`.

### 6.1 `--json` output & minimal payload schemas

stdout carries one JSON object (for `gm up --json`, one readiness JSON line once `net.Listen` succeeds); diagnostics go to stderr.

```json
{"ok": true, "data": { }}
{"ok": false, "error": {"code": "stale_branch", "message": "target branch moved since base", "detail": {"current_branch_sha": "…"}}}
```

Minimal `data` shapes (0003 §3 adds fields to the ticket and status shapes):
- `init`: `{"project", "repo_path", "branch", "branch_sha", "workflow_scaffolded"}`
- `ticket new`: `{"project", "ticket_id", "title", "workflow", "created_at", "created_by", "body"}`; `ticket show`: the same plus `phase`, `updated_at`, `runs`, `open_runs`, `progress`, `problems` (`"deleted": true` only for a deleted ticket); `ticket list`: `{"tickets": [...], "projects": [...]}` (deleted tickets omitted); `ticket delete`: `{"project", "ticket_id", "deleted": true, "idempotent"}`; `ticket edit`: `{"project", "ticket_id", "milestone", "idempotent"}` (0004 §4 adds `milestone` to the ticket shapes)
- `status` (list): `{"projects": [{"project", "repo_path", "branch", "branch_sha", "workflows": [{"name", "path"}], "failed_worktrees", "runs": [...], "problems"}], "overall": {"running", "needs_attention", "error"}, "daemon": {"running", "draining", "executing_runs"}}` (0005 §5, 0007 §2)
- `status <project>/<run-id>`: the run summary (`project`, `ticket_id`, `run_id`, `state`, `reason`, `workflow`, `base_sha`, `head_sha`, `stale`, `worktree_present`, `worktree_path`, …) plus `title`, `body`, `verdicts`, `decisions`, `trace`, `actions`, `checks`, `findings`, `update_conflict`, `artifacts`, `worktree_cleanup` (with `--diff`: `{"files": [{"path", "patch"}]}`; with `--log`: `{"events": [...]}`)
- `run new`: `{"project", "ticket_id", "run_id", "state"}`
- `run revise` / `run update`: `{"project", "ticket_id", "run_id", "parent_run_id", "state"}`
- `run merge` / `run approve`: `{"run_id", "state", "merged_sha", "idempotent"}`
- `run resume`: `{"run_id", "state"}`
- `run stop`: `{"run_id", "state", "idempotent"}`
- `up`: `{"listen", "pid"}` (emitted on stdout when listener is ready)

### 6.2 Exit codes

- `0`: success, including idempotent repeats.
- `1`: error — `usage_error` (malformed `--sha`, missing or unknown command, subcommand, or flag), `actor_required`, `comment_required`, `not_found` (unknown project, ticket, run, path, or workflow), `validation_error`, `invalid_config`, `ref_mismatch`, `no_changes`, `no_change_step`, `ancestry_violation`, `protected_path`, `daemon_running`, `io_error`, `corrupt_log`.
- `2`: conflict or stale state — `stale_branch`, `stale_sha`, `gate_decided`, `superseded`, `stopped`, `invalid_state`, `ticket_busy`, `ticket_has_active_run`, `ticket_deleted`, `not_stale`, `merge_conflict`, `workflow_changed`, `repo_dirty`, `land_pending`, `worker_forbidden`.

### 6.3 Idempotency

- `gm run merge` repeating the same `(run_id, sha)` already landed → exit 0, `idempotent: true`.
- Any other action on a merged, superseded, stopped, or merging run → exit 2 with the specific code.
- `gm run stop` on an already cancelled run → exit 0, `idempotent: true`; on `merged`/`merging` → exit 2 `invalid_state`.

### 6.4 Worker guard & trust boundary

Every change step and evaluator runs with `GM_WORKER_RUN=1`. If `GM_WORKER_RUN` is set (even empty), `gm` refuses every CLI mutation — `init`, `ticket new`, `ticket edit`, `ticket delete`, `run new`, `run merge`/`approve`, `run revise`, `run update`, `run resume`, `run stop`, and `up` — with `worker_forbidden` (exit 2). Because agents run as the same host OS user, this is a cheap CLI guardrail — not a cryptographic or HTTP security boundary (as documented in `intent.md`).

## 7. Web UI Contract (`gm up`)

Pages, routes, layout, and the look of the web UI are specified in 0003 §5–§7, which replaced the v0.1 dashboard. This section keeps the rules every page and route follows.

- `net/http` + `html/template`, templates and CSS embedded with `embed`. Zero JavaScript (except the development-only `gmark_script_url`, §2.3), no auto-refresh, no Refresh link.
- Listens on the effective loopback `listen` address (refuse non-loopback). Exposed via Tailscale Serve.
- **HTTP hardening**:
  - Server timeouts: `ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 30s`, `IdleTimeout: 60s`.
  - POST body size cap: `http.MaxBytesReader` (1 MiB).
  - Route parameter validation: `<p>`, `<r>`, `<t>`, `<w>` must match their strict ID regexes (§2.2); invalid IDs return 400.
  - Cross-site POST protection: POST requests must have `Content-Type: application/x-www-form-urlencoded` and an `Origin` (or `Referer` origin) matching `http://<listen>` or the effective `allowed_origin` (never trust the `Host` header blindly). Mismatch → 403. **Behind Tailscale Serve, `allowed_origin` (or `GM_ALLOWED_ORIGIN`) must be set to the tailnet URL** (e.g. `https://gitomat.tailnet.ts.net`), otherwise phone POSTs are rejected.
  - Security headers on HTML: `Content-Security-Policy: default-src 'none'; img-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'` and `X-Content-Type-Options: nosniff`.
- **Artifact serving** (`GET /projects/<p>/runs/<r>/artifacts/<file>`):
  - `<file>` is a name listed in the run's `artifacts`: a file directly in the run artifacts root, or `<evaluator-folder>/<name>` path-escaped into one URL segment.
  - Open via `os.OpenInRoot` rooted at `runs/<run-id>/artifacts` (blocks traversal and symlink escape); only regular files are opened.
  - Allowed extensions: `.png`, `.jpg`, `.jpeg`, `.webp`, `.gif`; explicitly reject `.svg`, `.html`, etc. Verify image magic bytes via `http.DetectContentType` and serve the detected image MIME type with `X-Content-Type-Options: nosniff`.
  - Size cap: 10 MiB per artifact.

All POST actions (`merge`, `approve`, `revise`, `update`, `resume`, `stop`) record `actor: "web"` and use the same eligibility checks and error codes as the CLI. Success redirects via HTTP 303 (PRG) to the run page (or the new child run page on revise/update). Failure redirects via 303 to the run page with `?err=<code>`, which shows a fixed message for that code (unknown codes show a generic message; the code is never echoed as text).

## 8. Testing & Verification Plan

All tests in Go with fake runners and `t.TempDir()` state dirs and repos; `GM_STATE_DIR` points tests at temp dirs. Zero network, zero live `claude`/`codex` calls. Git ≥ 2.40 required. 0002 §5 and 0003 §8 list the tests of the workflow engine and the web UI.

Coverage mapped to `intent.md` success criteria:
1. **Phone loop**: `httptest` drives run page, revise POST, merge POST; asserts 303, hidden full `sha`, `actor: web`, squash commit on the target branch with candidate tree, exactly the eligible action forms, failed action → 303 `?err=<code>`, no Refresh link, no `<script>`, CSP + `frame-ancestors 'none'`, the stylesheet.
2. **CLI assistant loop**: missing actor fails fast; `--actor assistant` recorded; interspersed flags work; unqualified IDs rejected; ticket (inline `--body` with stdin piped is used and stdin ignored, `--body -` reads stdin, `--body` omitted gives an empty body even with piped stdin) → run → status → revise → merge; events carry actor; blank revise comment → `comment_required`; `--sha` accepts 7-char and full prefixes of `head_sha`, rejects < 7 chars, uppercase, and non-matching prefixes.
3. **Cross-model workflow**: fake codex change step, command evaluator (leaving an untracked build file, cleaned afterwards), fake claude review failing once then passing; asserts the loop-back feedback in the change prompt, rounds, commits, and `passed`.
4. **Stale branch**: two runs from same base; first lands and removes its worktree; second gets `stale_branch`; clean update → new run, re-checks, lands; conflict → source unchanged, conflict files + archived ref reported and shown on run page; workflow change on branch → `workflow_changed`; non-`main` target branch works end to end.
5. **Merge & safety**: idempotent merge; wrong sha rejected on merge, revise, and update; superseded run rejected; concurrent merge vs revise race → exactly one wins; protected path (including file-to-dir, symlink, and **rename of a protected file**) ends the run in `error`; invalid, duplicate-key, and case-variant-key verdicts are evaluator errors; fenced verdict accepted; Claude `is_error` → error; an evaluator's edits never reach the candidate; stop kills grandchild processes in the group for change steps and evaluators; **Stop during launch** never starts the step or never leaves it running; stop on `merging` rejected; landing into a checkout with tracked changes → `repo_dirty`, unrelated untracked files allowed; landing into a bare repo or a repo on another branch uses CAS `update-ref`; landing into a linked worktree holding the branch; a missing or multiply checked-out branch → `repo_dirty`.
6. **Parity**: same Go functions; compare JSON status vs rendered data for identical fixtures.
7. **Recovery, interleaving & bounds**:
   - Daemon restart with working/validating/waiting runs (interrupted run ends `error` (`interrupted`) without killing PIDs, worktree kept, resumable; waiting runs survive).
   - Graceful drain on the first `SIGINT`/`SIGTERM`, force-stop on the second (0005 §8).
   - Partial non-`\n`-terminated JSONL tail truncated cleanly under lock; event lines > 64 KiB read correctly.
   - Concurrent scheduler claim vs `gm run stop`; concurrent duplicate `gm run new` on same ticket.
   - Crash after child `run_queued` before parent `run_superseded` (interrupted supersession) → repaired on reconciliation; crash after archived-ref creation before `run_queued` → run ignored, ID not reused.
   - Crash after `land_requested`: branch == `squash_sha`, `squash_sha` ancestor of newer branch, branch == `expected_branch_sha` (retried), diverged branch (`land_blocked`, then `gm run update` works); transient I/O error or dirty checkout during recovery stays `merging` (`land_pending`).
   - Concurrent legitimate landing by another run while a run's step executes does not fail that step.
   - Step timeout ends cleanly; `max_rounds` exhaustion ends `failed`.
8. **Suite health**: `go test ./...`, `go vet ./...`, `gofmt -l .` empty.

Additional schema & security tests: unknown YAML fields in config and workflows, notify validation, invalid workflow names, `gm init` on detached HEAD without `--branch`, duplicate project name, invalid IDs on CLI/web, `os.OpenInRoot` traversal + symlink-escape rejection, `.svg`/`.html` + magic-byte mismatch rejection, `allowed_origin` / `GM_ALLOWED_ORIGIN` CSRF check, worker guard on every mutating command including `init` and `up`; bare `gm run`, unknown subcommands of `gm run`/`gm ticket`/`gm workflow`, and top-level `gm approve|revise|update|stop` are usage errors (exit 1); `gm ticket delete` (no busy run → `deleted: true`, hidden from `ticket list`, shown by `ticket show`, idempotent repeat, refused with `ticket_has_active_run` while a run is busy, `gm run new` on it → `ticket_deleted`, next ticket gets the next higher number).
