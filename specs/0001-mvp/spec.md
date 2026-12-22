# 0001 — Gitomat v0.1 MVP Spec

Technical specification for `specs/0001-mvp/intent.md`. Read `VISION.md`, `AGENTS.md`, and `intent.md` first. Where this spec is silent, follow `AGENTS.md`.

## 1. Package & Build Constraints

- One Go binary, `gm`, MIT-licensed. Module path `github.com/vacuumware/gitomat`.
- Dependencies: Go standard library (Go ≥ 1.24 for `os.OpenInRoot`) plus `go.yaml.in/yaml/v3`. All YAML is decoded with `decoder.KnownFields(true)`. Direct and transitive dependencies must be MIT, BSD, Apache-2.0, or ISC.
- Plain `flake.nix` dev shell (Go, golangci-lint). `gm` itself must build with plain `go build` and needs no Nix at runtime.
- Runtime tools on the VM: `git` ≥ 2.40 (for `git merge-tree --write-tree`), `claude`, `codex`, `bubblewrap` (for the Codex sandbox).
- Target: Linux, 1 vCPU / 1 GB RAM + swap. `gm up` runs as a `systemd --user` service with default cgroup cleanup (`KillMode=control-group`). `contrib/systemd/gitomat.service` is the reference unit (`Type=simple`, `Restart=on-failure`, `TimeoutStopSec=30`, explicit `PATH`); `contrib/README.md` covers lingering, logs, and binary upgrades.
- Code style (`AGENTS.md`): clean, idiomatic, self-explanatory Go prioritizing readability; comments explain only current state and non-obvious "why" (e.g. why `exec` steps check only tracked modifications) — never restate obvious code or include chat/history.
- Single data path: CLI (`--json`) and webpage call the same internal Go functions and structs for reads, actions, diffs, and approval checks. Ports & Adapters boundaries follow `AGENTS.md`.

## 2. Filesystem Layout & Data Schemas

### 2.1 State directory

State root: `$GM_STATE_DIR`, else `$XDG_STATE_HOME/gitomat`, else `~/.local/state/gitomat/`.

`gm` works **directly in each project's registered Git repo** (`repo_path`). It keeps no copy or clone of it. Agent worktrees live in the state directory; archived run refs live in the registered repo alongside its normal refs, so the operator's repo is the single source of truth for code.

```text
~/.local/state/gitomat/
├── .gitignore                      # ignores locks/, *.lock, worktrees/ (durable state can be its own Git repo)
├── config.yaml
├── config.lock                     # serializes atomic config.yaml updates
├── locks/
│   └── daemon.lock                 # held by gm up for its lifetime (single instance + liveness)
└── projects/<project>/
    ├── project.lock                # serializes ID allocation, ticket creation, run creation, and reconciliation
    ├── branch.lock                 # serializes landing to the project's target branch
    ├── tickets/ticket-NNN.md
    ├── runs/ticket-NNN-run-NNN/
    │   ├── events.jsonl            # append-only run log
    │   ├── run.lock                # serializes every state transition and event append on this run
    │   ├── ticket.md               # frozen ticket snapshot (queue time; inherited by child runs)
    │   ├── workflow.md             # frozen workflow snapshot (queue time; inherited by child runs)
    │   ├── steps/<step-id>-r<round>.{prompt.md,stdout,stderr,last.txt,verdict.json}
    │   └── artifacts/              # per-run artifacts (e.g. screenshots)
    └── worktrees/ticket-NNN-run-NNN/   # detached-HEAD worktrees of the registered repo
```

In the registered repo (`<repo_path>`): target branch `refs/heads/<branch>`, archived run refs `refs/gm/runs/<run-id>`, and Git's own `worktree` admin entries for the worktrees above.

- **Portable state**: durable state is `config.yaml`, `projects/<p>/tickets/`, and `projects/<p>/runs/`. `gm init` writes the default `.gitignore` if absent (never overwrites it). Box-specific values (`listen`, `allowed_origin`) can be overridden by environment variables (§2.3), so they never need to live in a synced `config.yaml`.
- Derived state: a run's state and SHAs are derived by replaying its `events.jsonl`. There is no separate mutable status file and no database.

### 2.2 IDs

- Project name: `^[a-z0-9][a-z0-9._-]{0,63}$`, unique in `config.yaml`.
- Workflow name: `^[a-z0-9][a-z0-9-]{0,63}$`.
- Ticket: `ticket-NNN` (zero-padded to at least 3 digits, `^ticket-[0-9]{3,}$`), numbered per project from `ticket-001`.
- Run: `ticket-NNN-run-MMM` (`^ticket-[0-9]{3,}-run-[0-9]{3,}$`), numbered **per ticket** from `run-001`.
- Qualified IDs: tickets and runs are always addressed as `<project>/<id>` (e.g. `gitomat/ticket-001`, `gitomat/ticket-001-run-002`), even when only one project is registered.
- IDs are allocated under `project.lock` as max existing + 1 and created with `O_EXCL`/`mkdir` exclusivity. IDs are never reused, including after failure or cancellation. A run directory left without a `run_queued` event (crash during creation) is ignored by all readers, but its ID stays reserved.
- Step IDs: `^[a-z][a-z0-9_-]*$`.

### 2.3 `config.yaml`

```yaml
schema_version: 1
listen: "127.0.0.1:8787"            # optional, default shown; must be a loopback address; GM_LISTEN overrides
allowed_origin: ""                  # optional, e.g. "https://gitomat.tailnet.ts.net"; GM_ALLOWED_ORIGIN overrides
gmark_script_url: ""                # optional, off when empty; development over Tailscale only, must be unset for releases (see below)
defaults:                           # optional
  runner: codex                     # claude | codex
  model: ""                         # optional; empty = harness default
  step_timeout: 30m                 # Go duration; per-step wall-clock timeout
  kill_grace: 10s                   # SIGTERM -> SIGKILL grace period
limits:                             # optional
  max_concurrent_steps: 2           # default 2; one shared semaphore for agent and exec steps. Set to 1 on 1 GB RAM machines
projects:
  demo:
    repo_path: ~/repos/demo         # "~/" is expanded at use; validated at gm init
    branch: main                    # target branch for runs and landing
    default_workflow: default      # optional, default "default" (matches the .gitomat/workflows/default.md scaffolded by `gm init`)
    protected_paths:                # optional; .gitomat/ is always included
      - VISION.md
      - AGENTS.md
```

Validation: `schema_version == 1`; effective `listen` must resolve to a loopback IP; effective `allowed_origin` (when non-empty) must be a valid `http://` or `https://` origin with no path/query/fragment; durations > 0; limits ≥ 1; runner ∈ `claude`|`codex`; `branch` must be a valid branch name. Project `default_workflow` is optional and defaults to `default`; if set, it must match the workflow name regex. Unknown keys are rejected.
`gmark_script_url` (when non-empty) must be an absolute `http://` or `https://` URL with a host name or IP address, a path, and no user info. It is for development over Tailscale only and must be unset for releases: every web page then loads that script (`<script src>` before `</body>`), and the Content-Security-Policy gains `script-src <origin>` and `connect-src <origin>` for the script's origin. When unset, the web UI sends no JavaScript and the policy is unchanged.
Writes to `config.yaml` acquire `config.lock`, write a sibling temp file, `fsync`, and atomically `rename` into place.
The only execution bounds in v0.1 are `step_timeout` (per step, overridable per step in the workflow) and `max_rounds` (per workflow, §2.4).

### 2.4 Workflows: `.gitomat/workflows/<name>.md`

Markdown with YAML frontmatter. Each `agent` step's prompt is the `## <step-id>` section in the body.

```markdown
---
schema_version: 1
name: default
max_rounds: 3
steps:
  - id: implement
    type: agent
    runner: claude
    timeout: 30m
  - id: test
    type: exec
    cmd: ["go", "test", "./..."]
    timeout: 10m
    on_fail: implement
  - id: review
    type: agent
    runner: codex
    readonly: true
    include_prior_findings: true
    timeout: 15m
    on_fail: implement
  - id: approve
    type: gate
---

## implement
Implement the ticket cleanly, follow AGENTS.md, and add or update tests.

## review
Review the diff against the ticket and AGENTS.md.
The `test` step has already run and passed; do not re-run the test suite.
Fail only on genuine blockers: spec or contract violations, broken behavior, security issues, or missing tests for new logic. Do not fail on style nits or optional refactors.
If prior-round findings are included, verify whether each was resolved and fail only if a prior blocker remains or the fix introduced a new blocker.
```

Frontmatter fields (strict, `KnownFields(true)`):

| Field | Applies to | Rules |
|---|---|---|
| `schema_version` | workflow | required, `1` |
| `name` | workflow | required, equals file name without `.md`, matches the workflow name regex |
| `max_rounds` | workflow | required, ≥ 1; maximum total attempts per run, counting the first attempt (so at most `max_rounds - 1` `on_fail` loop-back jumps) |
| `steps` | workflow | required, non-empty ordered list |
| `id` | all | required, unique, matches step ID regex |
| `type` | all | required: `agent` \| `exec` \| `gate` |
| `runner` | agent | optional; falls back to `defaults.runner` |
| `model` | agent | optional; falls back to `defaults.model` |
| `readonly` | agent | optional bool, default false. `true` = review step: runs read-only and must return a strict JSON verdict |
| `include_prior_findings` | readonly agent | optional bool, default false. `true` = on later rounds, the review prompt includes this step's most recent **failed** verdict from an earlier round in the same run (§4.4). Rejected on any other step |
| `cmd` | exec | required for `exec`: non-empty argv array of strings, run directly (never via a shell) |
| `timeout` | agent, exec | optional Go duration; falls back to `defaults.step_timeout` |
| `on_fail` | exec, readonly agent | optional; ID of an earlier writable `agent` step |

Structural validation (reject with a precise error naming file and field):
- Unknown fields, wrong types, or `name` mismatch.
- Fields used on the wrong step type (e.g. `cmd` on an agent, `readonly` on exec).
- `on_fail` on a writable `agent` step or `gate` step. Allowed **only** on `exec` and `readonly: true` `agent` steps.
- `on_fail` target pointing forward, pointing to itself, or pointing to a non-writable or non-agent step.
- Missing `max_rounds`, or `max_rounds < 1`.
- **Single final gate**: exactly one `gate` step, and it must be the last step. Workflows with more than one gate, or a gate that is not last, are rejected.
- At least one writable `agent` step before the gate (so Comment & revise always has a deterministic jump target).
- At least one `exec` step **and** at least one `readonly: true` `agent` step **after** the last writable `agent` step and before the gate (so unchecked or unreviewed code can never reach approval).
- Markdown sections: exactly one `## <id>` per `agent` step, in any order, non-empty; missing sections, extra `##` sections, or sections for `exec`/`gate` steps are rejected. `###` and deeper headings inside a section are prompt text.

Workflows are read from the run's `base_sha` tree (`git show <base_sha>:.gitomat/workflows/<name>.md`), never from a working checkout, and frozen into `runs/<run-id>/workflow.md` at queue time. A workflow that exists only as an uncommitted file is therefore not found.

### 2.5 Tickets: `projects/<project>/tickets/ticket-NNN.md`

```markdown
---
id: ticket-001
title: Add gm version flag
workflow: default          # the workflow chosen at creation (project default_workflow if none given)
created_at: 2026-12-20T16:00:00Z
created_by: assistant      # the actor that created it
deleted: true              # optional; present only on soft-deleted tickets
---

Free-form Markdown body describing the work.
```

Strict frontmatter (`KnownFields(true)`); `id` must match the file name; optional `deleted: true` marks a soft-deleted ticket (§6, `gm ticket delete`) and is omitted otherwise; `title` must be non-empty; body may be empty (title-only tickets are valid) and is unschematized. No GitHub fields in v0.1. The ticket is frozen into `runs/<run-id>/ticket.md` when the run is queued; child runs copy the parent's frozen `ticket.md` and `workflow.md`. Revision comments are not written into tickets; they live in run events (§2.6).

### 2.6 Run log: `events.jsonl`

Append-only, one JSON object per line, UTF-8, `\n`-terminated.

**Locked append protocol** (used by every writer — daemon, CLI, and web; the caller already holds the required locks, §3.4):
1. The run's `run.lock` is held.
2. Inspect the end of `events.jsonl`: if the file is non-empty and does not end with `\n` (partial write from a prior crash), truncate back to the last `\n` (or byte 0) and `fsync`.
3. Replay `events.jsonl` to verify current state and compute `seq = last_seq + 1`.
4. Write one complete `\n`-terminated JSON line in a single `write(2)` call and `fsync`.
5. On read, any trailing partial line without `\n` is ignored. A complete line that is not valid JSON is corruption: report `corrupt_log`, never skip it.
6. **No line-length cap**: read lines with `bufio.Reader.ReadBytes('\n')`, not `bufio.Scanner` (whose default 64 KiB token limit would reject long comments or findings).
7. **Absorbing terminal events**: on replay, once a terminal event (`merged`, `run_failed`, `run_interrupted`, `run_stopped`, `run_superseded`) is seen, the run's state is fixed and any subsequent event is ignored.

Envelope — required core fields are always present; all other fields use `omitempty` so lines stay compact and readable:

```json
{
  "seq": 7,
  "ts": "2026-12-20T16:40:12.123Z",
  "event": "step_finished",
  "project": "gitomat",
  "ticket_id": "ticket-001",
  "run_id": "ticket-001-run-002",
  "parent_run_id": "ticket-001-run-001",
  "parent_kind": "revise",
  "base_sha": "aaa1111…",
  "commit_sha": "bbb2222…",
  "head_sha": "bbb2222…",
  "step": "review",
  "step_type": "agent",
  "round": 2,
  "runner": "claude",
  "model": "claude-sonnet-4-6",
  "detail": {"exit_code": 0, "duration_ms": 14200}
}
```

Field meanings:
- Required core: `seq` (1-based), `ts` (RFC3339Nano UTC), `event`, `project`, `ticket_id`, `run_id`.
- Optional (`omitempty`):
  - `parent_run_id` / `parent_kind`: `revise` (Comment & revise) \| `update` (Update & re-check).
  - `actor`: operator-side attribution (`web` on the webpage; `--actor`/`GM_ACTOR` on the CLI). Omitted on daemon/agent events.
  - `base_sha`: target-branch commit the run is based on (always the full 40-char SHA).
  - `commit_sha`: commit produced or examined by this event; `head_sha`: run tip after this event.
  - `step`, `step_type`, `round`, `runner`, `model`: step attribution (`round` = 1 + number of `on_fail` jumps taken so far).
  - `merged_sha`: squash commit that landed on the target branch.
  - `superseded_by`: new run ID when a run is superseded.
  - `reason`: machine-readable reason (§3.2).
  - `detail`: event-specific JSON object (comment text, findings, conflicted files, exit code, duration, runner version, artifact names).

Event types:

| Event | Written when | Key fields |
|---|---|---|
| `run_queued` | run created (after its archived ref exists, §4.1) | actor, parent_run_id, parent_kind, base_sha, head_sha, detail.workflow, detail.start_step, detail.comment (revise only) |
| `run_started` | scheduler picks up a queued run | — |
| `step_started` | before a step | step, step_type, round, runner, model, commit_sha (HEAD before), detail.runner_version |
| `step_finished` | step succeeded | step, commit_sha, head_sha, detail.exit_code, detail.duration_ms |
| `step_failed` | step failed | step, reason, detail.exit_code, detail.duration_ms |
| `review_verdict` | readonly review parsed | step, commit_sha, detail.verdict, detail.summary, detail.findings |
| `check_passed` / `check_failed` | protected-path / ancestry / readonly / detached-HEAD guards | reason, detail.paths |
| `loop_back` | `on_fail` jump taken | step, round, detail.to |
| `gate_waiting` | run pauses at the final gate | commit_sha (candidate shown, = head_sha) |
| `land_requested` | approval accepted at the final gate, before updating the target branch; enters `landing` | actor, commit_sha (candidate), detail.expected_branch_sha, detail.squash_sha |
| `merged` | target branch updated to the squash commit | commit_sha, merged_sha |
| `land_blocked` | target branch moved since `base_sha` (at approval, or found diverged during landing recovery); state is or returns to `waiting_gate` | reason: `stale_branch`, detail.current_branch_sha |
| `update_conflict` | Update & re-check hit a merge conflict | actor, detail.latest_branch_sha, detail.conflict_files |
| `run_superseded` | run replaced by a child run | superseded_by, reason: `superseded` |
| `run_stopped` | Stop | actor, reason: `stopped` |
| `run_failed` | terminal failure | reason |
| `run_interrupted` | found `running` at daemon startup | reason: `interrupted` |

A child run's `run_queued` is the single record of a revision or update (`parent_run_id`, `actor`, and for revisions `detail.comment`). There are no separate parent-side comment or update-start events.

## 3. Run State Machine, Invariants & Concurrency

### 3.1 States

| State | Meaning |
|---|---|
| `queued` | created, waiting for daemon |
| `running` | executing steps |
| `waiting_gate` | paused at the final gate |
| `landing` | `land_requested` written, landing not yet resolved; rejects Stop and every other action |
| `merged` | approved and squashed commit landed on the target branch |
| `failed` | terminal failure (see reasons) |
| `cancelled` | stopped, or superseded (`superseded_by` set) |

Terminal: `merged`, `failed`, `cancelled`.

### 3.2 Transitions

```text
(new)            -> queued          run_queued
queued           -> running         run_started (scheduler)
queued           -> cancelled       run_stopped
queued           -> failed          run_failed (workflow_invalid)
running          -> waiting_gate    gate_waiting
running          -> failed          run_failed / run_interrupted
running          -> cancelled       run_stopped
waiting_gate     -> landing         land_requested
waiting_gate     -> waiting_gate    land_blocked (stale_branch; audit event)
waiting_gate     -> waiting_gate    update_conflict (audit event)
waiting_gate     -> cancelled       run_superseded (Comment & revise, or clean Update & re-check)
waiting_gate     -> cancelled       run_stopped
landing          -> merged          merged
landing          -> waiting_gate    land_blocked (diverged branch found during recovery)
```

Reasons for `failed`: `workflow_invalid`, `protected_path`, `check_failed` (`exec` or review failed with no `on_fail`), `rounds_exhausted`, `invalid_verdict`, `readonly_violation`, `timeout` (step timeout), `runner_error`, `ancestry_violation`, `interrupted`.

Invariants:
- **At most one non-terminal run per ticket.** Checked and enforced atomically under `project.lock`. `gm run new` while a non-terminal run exists fails with `ticket_busy`; `gm run revise` and `gm run update` supersede only a `waiting_gate` run.
- **The final gate is reached at most once per run** (it is the last step and loops never jump past it); asserted internally before writing `gate_waiting`.
- **Candidate immutability**: the candidate shown at the gate is `commit_sha` of `gate_waiting` (= the run's `head_sha`); it never changes while waiting.
- **No self-approval**: a worker run never approves its own gate (§6.4).
- **Candidate integrity**: any change to the candidate after checks or review invalidates them; the gate candidate must be the exact commit that passed the checks and review after the last writable `agent` step.
- **Staleness is derived**: a run in `waiting_gate` is stale iff `refs/heads/<branch> != base_sha`. `land_blocked` is an audit event, not a separate state.

### 3.3 Execution model

- `gm up` is the only process that executes steps. CLI and web handlers create runs and perform actions by appending events under locks; the daemon polls the state directory every 1 s (and wakes immediately for in-process web actions), reconciling each project on every poll.
- **Scheduler**: FIFO by `run_queued` timestamp across all projects. Runs in `waiting_gate` or `landing` hold no execution slot.
- **Concurrency**: one shared in-memory semaphore (`make(chan struct{}, max_concurrent_steps)`, default 2) caps concurrent steps across **both** `agent` and `exec` steps. **Set to `1` on 1 GB RAM machines** (no auto-detection). Within a single run, steps execute sequentially. A run waits for a free slot before each of its steps.
- **Step timeout**: a step exceeding its `timeout` (or `defaults.step_timeout`) is killed with its process group and fails with `timeout` (an `exec` timeout follows `on_fail` like any check failure).
- **Stop propagation**: `gm run stop` (CLI or web) only appends `run_stopped` under the locks. While a step is running, the daemon checks for `run_stopped` every 1 s and kills the child process group. If the run was `queued` or `waiting_gate`, `run_stopped` transitions it directly to `cancelled` and removes its worktree if present. Stop on a `landing` run is rejected (`invalid_state`).
- **Stop vs. launch race**: the scheduler holds `project.lock` → `run.lock` through the final cancellation check, appending `step_started`, and `cmd.Start()`, and releases them immediately before waiting on the child. A Stop therefore either lands before launch (the step never starts) or after launch (the daemon sees `run_stopped` and kills the process group).
- **Workflow execution**: steps run in order. A writable `agent` step commits and advances `refs/gm/runs/<run-id>` (§4.1). An `exec` or `readonly` failure with `on_fail` and rounds remaining jumps back (`loop_back`). When every step passed, `gm` checks the gate preconditions (§4.5), appends `gate_waiting`, and stops executing.

### 3.4 Locking (`flock` via stdlib `syscall.Flock`)

Advisory file locks released automatically on process exit:
- `config.lock`: atomic `config.yaml` updates (never nested with other locks).
- `locks/daemon.lock`: held by `gm up` for its lifetime (single-instance guard).
- `project.lock` (per project): ticket creation, ticket deletion, ID allocation, run creation, active-run-per-ticket check, scheduler claims, gate actions, stop, and reconciliation.
- `run.lock` (per run): **every** event append and state transition on that run. Released while a child step process is actually running so `gm run stop` never blocks waiting for a long step.
- `branch.lock` (per project): landing to `refs/heads/<branch>`.

**Strict lock order**: `project.lock` → `run.lock` → `branch.lock`. Never acquire an earlier lock while holding a later one.
- Every mutating path (`ticket new`, `ticket delete`, `run new`, `run revise`, `run update`, `run approve`, `run stop`, scheduler claim, daemon step results) acquires `project.lock` first, runs reconciliation for that project, then acquires the further locks it needs, and holds all of them through validation and the write.
- Internal helpers assume the required locks are already held and never acquire locks themselves (no nested re-locking, no inversion).

### 3.5 Crash recovery & reconciliation

All crash repairs live in one deterministic, idempotent reconciliation function that runs:
1. At `gm up` startup (holding `daemon.lock`, before the scheduler starts).
2. On every daemon poll.
3. At the start of every mutating CLI/web path (under `project.lock`), excluding step 1 below since live runs may be executing under `gm up`.

Deterministic checks (locks in the order of §3.4):
1. **Interrupted runs** (daemon startup only): any run whose last state is `running` gets `run_interrupted` appended → `failed` (`interrupted`). Never replay automatically. **Never kill saved PIDs/PGIDs from disk** (PID reuse risk); rely on `systemd` cgroup cleanup (`KillMode=control-group`) when `gm up` stops or restarts. Its worktree is kept for inspection.
2. **Half-finished supersede**: a committed child `run_queued` logically supersedes its parent. If a child run exists with `run_queued` referencing `parent_run_id: P` (`parent_kind` ∈ `revise`|`update`) and `P` is still `waiting_gate` without `run_superseded`, append `run_superseded` (`superseded_by: child`) to `P` and remove `P`'s worktree. This repair runs before either run can be acted on or scheduled.
3. **Unresolved landing**: consider only a `land_requested` (`expected_branch_sha`, `squash_sha`) with **no later terminal event and no later `land_blocked`** (run is `landing`). Acquire `branch.lock` and inspect `refs/heads/<branch>`:
   - If `squash_sha` equals `refs/heads/<branch>` **or** is an ancestor of it: the squash commit already landed; append `merged` (`merged_sha: squash_sha`) and remove the worktree.
   - Else if `refs/heads/<branch> == expected_branch_sha`: retry the landing once with all guards (§4.6). On success append `merged` and remove the worktree. On a transient Git or disk I/O error (including `repo_dirty`) the run **stays `landing`** and the condition is reported as `land_pending`; the next reconciliation retries.
   - Else (the branch moved to something else): append `land_blocked` (`stale_branch`); the run returns to `waiting_gate`, where `gm run update` is available.
4. **Leftover terminal worktrees**: a `merged` or `cancelled` run whose worktree still exists (crash before removal) has it removed, once no child process of that run is still alive.

### 3.6 Worktree lifecycle (zero hidden background magic)

- **Merged or cancelled runs**: `gm` removes the worktree (`git -C <repo_path> worktree remove --force <worktree-path>`, followed by `git -C <repo_path> worktree prune`) as part of completing `merged`, `run_superseded`, or `run_stopped`, **once any running child process of that run has exited**. All commits remain archived under `refs/gm/runs/<run-id>`.
- **Failed or interrupted runs**: `gm` **never** auto-deletes their worktrees. Instead, `gm` surfaces them explicitly:
  - `gm status --json` includes `worktree_present` (bool) and `worktree_path` (when present) on each run, plus `failed_worktrees` (count) per project.
  - Dashboard (`/`) shows a subtle count note (e.g. `2 failed worktrees on disk`) at the bottom of a project's section **only** when the count > 0.
  - Failed run detail page shows `worktree_path` and the exact cleanup command: `git -C <repo_path> worktree remove --force <worktree-path>`.

## 4. Git Plumbing & Safety Invariants

All Git commands run with `GIT_TERMINAL_PROMPT=0`, `LC_ALL=C`, and explicit `--git-dir`/`-C`. Diffs use `--no-ext-diff --no-textconv`. Every commit created by `gm` sets explicit identity via environment variables: `GIT_AUTHOR_NAME=gitomat`, `GIT_AUTHOR_EMAIL=gm@localhost`, `GIT_COMMITTER_NAME=gitomat`, `GIT_COMMITTER_EMAIL=gm@localhost`.

**Git isolation (gm's own plumbing only)**: every Git command `gm` runs itself uses `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `-c commit.gpgSign=false -c core.hooksPath=/dev/null`, and an environment with inherited `GIT_*` variables removed (then the explicit ones above added). This keeps user hooks, signing prompts, and stray `GIT_DIR`/`GIT_WORK_TREE` settings from changing results. These settings are **never** passed to agent or `exec` steps, which inherit the normal environment.

### 4.1 Repository topology

- `gm init` registers the repo at `<path>` (a normal checkout or a bare repo) with its target `branch` (§6). It never writes Git config into the user's repo.
- Each run gets an isolated detached-HEAD worktree at `projects/<project>/worktrees/<run-id>/`, created from the registered repo: `git -C <repo_path> worktree add --detach <dir> <start_sha>`. `start_sha` is the `head_sha` recorded in `run_queued`.
- **Archived ref at queue time**: every run (fresh, revise, or update) gets `refs/gm/runs/<run-id>` created with a must-not-exist CAS (`git update-ref refs/gm/runs/<run-id> <start_sha> ""`) **before** its `run_queued` is appended:
  - Fresh: `base_sha = refs/heads/<branch>` at queue time; ref → `base_sha`.
  - Revise: `base_sha` = parent's `base_sha`; ref → parent's `head_sha`.
  - Update: `base_sha` = latest `refs/heads/<branch>`; ref → the update commit.
- **Per-step commits**:
  - After a writable `agent` step: verify `HEAD` is detached and `pre_head` is an ancestor of current `HEAD` (if the agent made commits itself, they are preserved as long as history was not rewritten). If working tree or index has changes, run `git add -A && git commit -m "gm: <run-id> <step-id> r<round>"`. Empty changes with no new commits create no commit.
  - Update the archived ref with expected-old-SHA CAS: `git update-ref refs/gm/runs/<run-id> <new_head> <old_ref_sha>`.
- **After every step** (agent and `exec`): verify `HEAD` is detached; otherwise fail the run with `readonly_violation`. `gm` does **not** require the target branch to stay unchanged during steps, because parallel runs may land independently; staleness is checked only at landing.
- **Ancestry guard**: after every writable step and before the gate, require `git merge-base --is-ancestor <base_sha> <head_sha>`; otherwise fail `ancestry_violation`.

### 4.2 Protected paths

- Protected set = `.gitomat/` + project `protected_paths`.
- Normalization: strip leading `./`, reject `..` or absolute paths in config.
  - A directory rule (ending with `/`, e.g. `.gitomat/`) matches any changed path equal to the trimmed dir name or starting with the rule prefix.
  - A file rule (no trailing `/`, e.g. `VISION.md`) matches exact path `VISION.md` **or** any path starting with `VISION.md/` (blocking file-to-directory replacement).
- Check runs after every writable step and before the gate: inspect `git diff --no-renames --name-only -z <base_sha>..<head_sha>` (and check symlink entries in `git diff --no-renames --raw -z` to reject symlinks whose target resolves into a protected path). `--no-renames` makes a rename show up as a delete plus an add, so moving a protected file away is caught. Any match fails the run with `protected_path` and lists the offending paths. Every diff used in a check passes `--no-renames`.

### 4.3 `exec` steps and read-only review enforcement

- **`exec` steps**:
  - Before launch, record `HEAD`.
  - After exit, verify `HEAD` is unchanged and detached, and `git status --porcelain --untracked-files=no` is empty.
  - *Why*: `exec` steps (such as `go test ./...`) may leave harmless untracked build or coverage files; only tracked-file modifications or `HEAD` changes fail the step (`readonly_violation`).
  - **Clean handoff**: after the check, run `git clean -fd` (also on failure paths, before any loop-back) so untracked build output never leaks into the next step or a reviewer's view. Ignored files are left alone.
  - Non-zero exit or timeout: follow `on_fail` if set and rounds remain (`loop_back`); otherwise fail with `check_failed` (or `timeout`).
- **Read-only `agent` (review) steps**:
  - Before launch, record `HEAD` and `git status --porcelain --untracked-files=all` (lists files inside untracked directories individually).
  - After exit, verify `HEAD` is unchanged and detached, and `git status --porcelain --untracked-files=all` is byte-for-byte identical to the pre-step snapshot (so any file created/modified/deleted by the reviewer fails the run with `readonly_violation`).

### 4.4 Review verdict schema & `on_fail` loop context

Read-only agent steps must produce a single JSON object (the final message) matching:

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
- A harness that reports failure (non-zero exit, Claude `is_error: true` or `subtype != "success"`) is `runner_error` even if the message looks like a verdict.
- Invalid JSON, schema error, ambiguous keys, non-zero exit, or timeout: **fail closed immediately** (`invalid_verdict`, `runner_error`, or `timeout`) — no silent automatic retry.
- `fail`: if `on_fail` is set and `round < max_rounds`, increment `round`, append `loop_back`, and jump to `on_fail`; otherwise fail with `rounds_exhausted` (or `check_failed` if no `on_fail`). `max_rounds` counts total attempts: `max_rounds: 1` never loops back, and `max_rounds: 3` allows 3 attempts (2 loop-backs).
- **Loop-back failure context**: when jumping via `on_fail`, the prompt envelope for the target writable agent step includes a `## Prior Failure Context` section containing:
  - For `exec`: failing step ID, command, exit code, and the last 4 KiB of combined stderr/stdout.
  - For `readonly` review: failing step ID, `summary`, and the structured `findings` list.
- **Prior review findings**: a `readonly` review step with `include_prior_findings: true` gets a `## Prior Review Findings` section before the diffs only when its most recent earlier attempt in this run failed. The section contains `review step` (the step ID), `previous round`, `summary`, and `findings` of that failed verdict. A passing verdict is never injected: when the step passes, any earlier failure it recorded is cleared, so if a later step loops back and the step runs again, it gets no prior findings. With the default `false`, review prompts stay fresh on every round.
- **Reviewer prompt**: includes the ticket, full diff `base_sha..head_sha`, incremental diff `parent_head..head_sha` for `revise` runs, and `parent_base..base_sha` summary for `update` runs.

### 4.5 Gate preconditions

Before writing `gate_waiting`:
1. `HEAD` is detached and equals `head_sha` and `refs/gm/runs/<run-id>`; tracked worktree is clean.
2. Ancestry guard (`base_sha` is ancestor of `head_sha`).
3. Protected-path check passes on `base_sha..head_sha`.
4. Every `exec` check and `readonly` review step **after the last writable `agent` step** passed on this exact `head_sha`.

### 4.6 Approvals

Approval is an external action bound to `(run_id, sha)` and recorded with its `actor`. A worker run never approves its own gate. Built-in autonomous approval is a permanent non-goal.

`--sha` is **required** on `gm run approve`, `gm run revise`, and `gm run update`. It accepts the full 40-char SHA or any lowercase hex prefix of at least 7 characters that matches that run's exact `head_sha`: valid iff it matches `^[0-9a-f]{7,40}$` **and** `strings.HasPrefix(headSHA, sha)`. Otherwise `stale_sha` (exit 2); a malformed value is `usage_error` (exit 1). This lets users copy the 7-char short SHA straight from plain-text `gm status` output. Web forms always submit the full 40-char SHA, and events and `--json` output always record full 40-char SHAs.

Common checks under `project.lock` → `run.lock` (after reconciliation):
1. Run exists.
2. Idempotency: if this run already `merged` with the same `sha` (compared against the approved candidate), return exit 0 with `idempotent: true` and change nothing.
3. If the run is `cancelled` → `superseded` (if `superseded_by` set) or `stopped`; if `failed` or `landing` → `invalid_state`; if `merged` with a different `sha` → `gate_decided`.
4. Run must be `waiting_gate`; otherwise `invalid_state`.
5. `sha` must match the `commit_sha` of the current `gate_waiting` (rule above), else `stale_sha`.
6. That `commit_sha` must equal `refs/gm/runs/<run-id>`; otherwise exit 1, `ref_mismatch`.

**Approve & merge** (under `project.lock` → `run.lock` → `branch.lock`):
1. Common checks above.
2. Read `expected_branch_sha = git rev-parse refs/heads/<branch>`.
3. Require `expected_branch_sha == base_sha`. If not: append `land_blocked` (`stale_branch`), leave run `waiting_gate`, return `stale_branch` with `current_branch_sha`; nothing lands.
4. Require `git merge-base --is-ancestor base_sha head_sha`.
5. If the registered repo is a checkout on `refs/heads/<branch>`: require its tracked working tree and index clean (`git status --porcelain --untracked-files=no` empty), else return `repo_dirty` and change nothing. Unrelated untracked files do not block.
6. Build squash commit:
   `new = git commit-tree <head_sha>^{tree} -p <expected_branch_sha> -m "<ticket title> (<ticket-id>)\n\nGitomat-Run: <run-id>\nGitomat-Ticket: <ticket-id>\nGitomat-Candidate: <head_sha>"`.
7. Append the single `land_requested` event (`actor`, `commit_sha: head_sha`, `expected_branch_sha`, `squash_sha: new`). The run is now `landing`.
8. Update the target branch:
   - If the registered repo is bare, **or** its `HEAD` is not `refs/heads/<branch>`: atomic CAS `git update-ref -m "gm land <run-id>" refs/heads/<branch> <new> <expected_branch_sha>`.
   - If the registered repo is checked out on `refs/heads/<branch>`: `git merge --ff-only <new>`, which moves the branch and updates the working tree and index together. If it fails because an untracked file collides with the merge, or tracked changes appeared, the result is `repo_dirty`.
   - If the update fails because the branch moved away from `expected_branch_sha`: append `land_blocked` (`stale_branch`), return to `waiting_gate`, return `stale_branch`.
   - On any other Git or disk I/O error (including `repo_dirty` after step 7): leave the run `landing` and return `land_pending`; reconciliation (§3.5) retries.
9. Append `merged` (`merged_sha: new`).
10. Remove the run's worktree (§3.6). `refs/gm/runs/<run-id>` remains pointing at the candidate. When `gm run approve` returns `0`, the code is already landed.

### 4.7 Comment & revise (`gm run revise`)

CLI: `gm run revise <project>/<run-id> --sha <sha> [--comment <text> | --comment -]` (stdin rules as `--body`, §6).
Web: `POST /projects/<p>/runs/<r>/revise` (hidden `sha`, textarea `comment`).

Under `project.lock` → source `run.lock` (after reconciliation):
- Allowed **only** when the source run is `waiting_gate`. Rejected for `queued`/`running` (`ticket_busy`), `landing` (`invalid_state`), `merged` (`gate_decided`), `cancelled` (`superseded`/`stopped`), and `failed` (`invalid_state`).
- `sha` must match the source `gate_waiting.commit_sha` (§4.6 rule), else `stale_sha`.
- The comment, after trimming whitespace, must be non-empty; otherwise exit 1, `comment_required`.
- **Deterministic start step**: the **last writable `agent` step** before the gate.
- **Crash-safe supersede commit order**:
  1. Allocate next run ID for the ticket (`ticket-NNN-run-MMM`).
  2. Create child run directory; copy the parent's frozen `ticket.md` and `workflow.md`; create `refs/gm/runs/<child-id>` → parent's `head_sha` (must-not-exist CAS).
  3. Append child `run_queued` (`parent_run_id: source`, `parent_kind: revise`, `actor`, `base_sha: source.base_sha`, `head_sha: source.head_sha`, `detail.start_step`, `detail.comment`). **This is the commit point.**
  4. Append `run_superseded` (`superseded_by: child`) to source `events.jsonl`.
  5. Remove source worktree (§3.6).
- Child starts detached at `source.head_sha` (preserving `source.base_sha`). Its prompt envelope includes the comment, its `actor`, and: *"Limit your changes to the requested revision."*

### 4.8 Update & re-check (`gm run update`)

CLI: `gm run update <project>/<run-id> --sha <sha>`.
Web: `POST /projects/<p>/runs/<r>/update` (hidden `sha`).

Under `project.lock` → source `run.lock` (after reconciliation):
- Source must be `waiting_gate` (else as in §4.7), and `sha` must match `gate_waiting.commit_sha` (else `stale_sha`).
- Read `latest_branch_sha = git rev-parse refs/heads/<branch>`. Require `latest_branch_sha != source.base_sha` (else `not_stale`).
- **Workflow-change guard**: read `.gitomat/workflows/<name>.md` from `latest_branch_sha`; if missing or byte-different from the source run's frozen `workflow.md`, reject cleanly with `workflow_changed` (operator should stop the run and start a fresh `gm run new` under the new workflow).
- Run `git merge-tree --write-tree --name-only -z --merge-base=<source.base_sha> <latest_branch_sha> <source.head_sha>`.
  - **Exit 0 (clean)**:
    1. Allocate next run ID for the ticket.
    2. `updated = git commit-tree <tree> -p <latest_branch_sha> -m "gm: <new-run-id> update onto <latest_branch_sha7>"`.
    3. **Deterministic start step**: the **first step immediately after the last writable `agent` step** (i.e. all `exec` checks and `readonly` reviews re-run, followed by a fresh final gate).
    4. Create child run directory; copy the parent's frozen `ticket.md` and `workflow.md`; create `refs/gm/runs/<child-id>` → `updated` (must-not-exist CAS).
    5. Append child `run_queued` (`parent_run_id: source`, `parent_kind: update`, `actor`, `base_sha: latest_branch_sha`, `head_sha: updated`, `detail.start_step`). **Commit point.**
    6. Append `run_superseded` (`superseded_by: child`) to source.
    7. Remove source worktree (§3.6).
  - **Exit 1 (conflict)**:
    - Parse conflicted file paths from the NUL-delimited output, append `update_conflict` (`detail.latest_branch_sha`, `detail.conflict_files`) to source, leave source `waiting_gate` intact, and return exit 2 `merge_conflict` with `conflict_files` and `archived_ref: refs/gm/runs/<run-id>`. Nothing else changes.
    - The operator or assistant stops the old run (`gm run stop`) and starts a fresh `gm run new <project>/<ticket-id>` on the latest branch.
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
    OutputSchemaPath                      string // readonly review steps only
    ReadOnly                              bool
    Timeout                               time.Duration
    Env                                   []string
}
type Result struct {
    ExitCode     int
    FinalMessage string
    TimedOut     bool
    Duration     time.Duration
}
```

### 5.1 Unified process supervisor (both `agent` and `exec` steps)

- Working directory = run worktree. Environment includes `GM_ARTIFACTS_DIR=<runs/<run-id>/artifacts>`, `GM_WORKER_RUN=1`, `GM_RUN_ID=<run-id>`.
- `SysProcAttr{Setpgid: true}` puts every child in its own OS process group.
- Stdout and stderr are streamed directly to `steps/<step-id>-r<round>.stdout` and `.stderr` files (no in-memory pipe deadlock or silent buffer truncation).
- `cmd.WaitDelay = 5 * time.Second` bounds how long `cmd.Wait()` waits for I/O pipes held open by orphaned grandchildren.
- On step exit with leftover group members, step timeout, or `run_stopped`: send `SIGTERM` to `-pgid`, wait up to `kill_grace`, then send `SIGKILL` to `-pgid`.

### 5.2 Prompt envelope (fixed order)

1. Step prompt section (`## <step-id>` from frozen workflow).
2. Frozen ticket snapshot (`ticket.md`).
3. Run context (`run_id`, `base_sha`, `head_sha`, `GM_ARTIFACTS_DIR`).
4. Revision comment + `actor` (if `revise`).
5. Prior failure context (if `loop_back` via `on_fail`, §4.4).
6. Prior review findings (for `readonly` review steps with `include_prior_findings: true` whose most recent earlier attempt in this run failed, §4.4), then diffs (for `readonly` review steps, §4.4) and strict JSON verdict format instructions.

### 5.3 Day-one harnesses (verified on target VM)

- **`codex`** (verified on `codex-cli 0.179.0`):
  - Write step: `codex exec --sandbox workspace-write --add-dir "$GM_ARTIFACTS_DIR" --config 'approval_policy="never"' --output-last-message <last.txt> [--model <m>] -` with prompt written to stdin pipe and closed at EOF.
  - Read-only step: `codex exec --sandbox read-only --output-schema <verdict-schema.json> --output-last-message <last.txt> [--model <m>] -` with prompt written to stdin pipe and closed at EOF. The embedded verdict JSON schema is written to the step's file before launch.
  - `FinalMessage` is read from `<last.txt>`.
- **`claude`** (verified on `2.1.353`):
  - Write step: `claude -p --output-format stream-json --verbose --permission-mode acceptEdits [--model <m>]` with prompt on stdin closed at EOF.
  - Read-only step: `claude -p --output-format stream-json --verbose --permission-mode plan --allowedTools "Read,Grep,Glob" [--model <m>]` with prompt on stdin closed at EOF. Post-step Git check (§4.3) is the authoritative guard. (Confirm `--tools` vs `--allowedTools` behaviour on the VM in `plan.md`.)
  - `FinalMessage` is the `result` field of the final `result` event in the JSON stream. If that event has `is_error: true` or `subtype != "success"`, the step is `runner_error`.
- Record `runner_version` in `step_started.detail` (record only; no version pinning).
- Tests use a fake `Runner`; adapter unit tests parse captured output fixtures.

## 6. CLI Contract (5 Top-Level Commands)

- **Flag parsing**: support interspersed flags (flags before or after positional arguments) via a small stdlib helper — do not rely on `flag.FlagSet` stopping at the first positional argument.
- **Global flags**: `--json`, `-h`/`--help`.
- **Actor**: mutating commands (`ticket new`, `run new`, `run revise`, `run update`, `run approve`, `run stop`) require `--actor <name>` or `GM_ACTOR` (non-empty, `^[A-Za-z0-9._-]{1,64}$`); `--actor` wins over `GM_ACTOR`. Missing/invalid → exit 1, `actor_required`. `init` and `ticket delete` are administrative commands, need no actor, and record none; read-only commands (`status`, `ticket list`, `ticket show`) and `up` need none.
- **Qualified IDs**: every ticket or run argument is `<project>/<id>` and is always required in that form.
- **Plain output** (without `--json`): crisp plain Unix text — compact aligned tables for lists, one-line confirmations for actions (e.g. `queued gitomat/ticket-001-run-001`), unified diff for `--diff`, one event per line for `--log`. Data on stdout, diagnostics on stderr.

| # | Command | Synopsis |
|---|---|---|
| 1 | `gm init` | `gm init [<path>] [--name <project>] [--branch <name>]` — register a local Git repo |
| 2 | `gm ticket` | `gm ticket new <project> --title <text> [--body <md> \| --body -] [--workflow <name>]`; `gm ticket list [<project>]`; `gm ticket show <project>/<ticket-id>`; `gm ticket delete <project>/<ticket-id>` |
| 3 | `gm status` | `gm status [<project>] [--all]`; `gm status <project>/<run-id> [--diff \| --log]` |
| 4 | `gm run` | `gm run new <project>/<ticket-id>` — queue a fresh run using the ticket's workflow; `gm run revise <project>/<run-id> --sha <sha> [--comment <text> \| --comment -]` — Comment & revise; `gm run update <project>/<run-id> --sha <sha>` — Update & re-check; `gm run approve <project>/<run-id> --sha <sha>` — Approve & merge; `gm run stop <project>/<run-id>` — cancel a queued, running, or waiting run |
| 5 | `gm up` | `gm up [--listen <addr>]` — foreground daemon + phone webpage |

`gm version` (alias `gm --version`, accepted only before any command word) is read-only, allowed inside worker runs, and reports `{"version", "commit", "commit_time", "dirty", "go_version"}` from `runtime/debug.ReadBuildInfo()`. `commit`, `commit_time` (the commit's time; Go records no build time), and `dirty` come from the `vcs.*` settings every `go build` of a Git checkout embeds; fields the build did not record are omitted. `version` is the main module version, else `devel`, and release builds override it with `-ldflags "-X github.com/vacuumware/gitomat/internal/version.override=v0.2.0"`.

**1. `gm init [<path>] [--name <project>] [--branch <name>]`**
- `<path>` defaults to `.`; `~/` is supported. It must be a Git repo (checkout or bare).
- `--name` defaults to the directory basename. If that name is already registered, fail (exit 1) and tell the user to pass `--name`.
- `--branch` defaults to the repo's currently checked-out branch (`git symbolic-ref --short HEAD`). If `HEAD` is detached and `--branch` is omitted, fail (exit 1) and ask for `--branch <name>`; never guess. The target branch must exist (`refs/heads/<branch>`), else fail.
- Creates the state root, its default `.gitignore` (if absent), and empty `projects/<project>/tickets/` and `runs/`; registers `name`, `repo_path`, `branch` in `config.yaml` under `config.lock`.
- If the repo is a checkout (not bare) and `.gitomat/workflows/` does not exist, writes a starter `.gitomat/workflows/default.md` (never overwrites existing files, never commits) and prints a reminder to set the test step's command plus `git add .gitomat && git commit -m "Add gitomat workflow"`. The starter is language-neutral: its `test` check is `run: [""]` with commented examples (`go test`, `pytest`, `npm test`, `cargo test`), so it fails validation (`run requires an executable`) until the operator chooses a command. The workflow must be committed on the target branch before the first `gm run new`, because runs read workflows from `base_sha`. For a bare repo, `gm` writes nothing and, if the branch lacks workflows, prints how to add one from a checkout.
- Always prints the registered `project`, `repo_path`, and `branch` on success. To target another branch of the same repo, register it under another project name. To change a project's branch later, edit `branch:` in `config.yaml`.

**2. `gm ticket`**
- `new`: `--title` required. Body and stdin, explicit only:
  - `--body "text"`: inline text. Stdin is ignored, even if piped or redirected (never fails or waits on stdin).
  - `--body -`: read stdin until EOF (also allows typing interactively and ending with Ctrl+D). Stdin is read **only** in this case.
  - `--body` omitted: the body is empty (title-only ticket). Stdin is never read automatically.
  - `--workflow <name>` defaults to the project's `default_workflow`; the workflow must exist in the target branch's tree, else exit 1 listing the valid workflow names.
  - Under `project.lock`, allocates the next ticket ID and writes the ticket file. Touches no Git refs or worktrees.
- `list [<project>]`: all tickets, or one project's, omitting tickets with `deleted: true`. Read-only.
- `show <project>/<ticket-id>`: shows the ticket, including a deleted one (`"deleted": true` in `--json`; plain text marks it `[deleted]`). Read-only.
- `delete <project>/<ticket-id>`: soft delete. Needs no actor. Under `project.lock`, refuses with `ticket_has_active_run` (exit 2) if any run of the ticket is active (`queued`, `running`, `waiting_gate`, `landing`); otherwise writes `deleted: true` atomically into the ticket's frontmatter. Already deleted → exit 0, `idempotent: true`. The file stays on disk, so ticket IDs (max existing + 1) are never reused and run history stays intact. Touches no Git refs or worktrees.

**3. `gm status`** (read-only)
- `gm status`: every registered project with its `branch`, branch tip SHA (7 chars), comma-separated workflow names, `failed_worktrees` count, and its active/waiting runs (`queued`, `running`, `waiting_gate`, `landing`). A project with none shows `(no active runs)`.
- `gm status <project>`: the same for one project, plus its `repo_path` and full workflow file paths (e.g. `.gitomat/workflows/feature.md`).
- `--all`: also include finished runs (`merged`, `cancelled`, `failed`), newest first.
- `gm status <project>/<run-id>`: state, ticket, workflow, `base_sha`, `head_sha`, `stale`, reviewer findings, latest `update_conflict` if any, `artifacts`, `worktree_present`, `worktree_path`. `--diff`: per-file patch of `base_sha..head_sha`. `--log`: the run's `events.jsonl`. `--diff` and `--log` are mutually exclusive.
- `--json` always includes workflow names and paths per project.
- Workflow lists come from the target branch's tree. Plain-text output shows short 7-char SHAs; `--json` shows full 40-char SHAs.

**4. `gm run`**

`new <project>/<ticket-id>`
- Refuses a ticket with `deleted: true` (`ticket_deleted`, exit 2).
- Queues a fresh run using the workflow recorded on the ticket. No `--workflow` or comment flags.
- Under `project.lock`: check `ticket_busy`, freeze `base_sha`, ticket, and workflow, create the archived ref, append `run_queued` (§4.1), print the new run ID, exit 0. `gm up` picks it up within 1 s.

`revise`, `update`, `approve`, `stop`: semantics in §4.6–§4.8 and §3.3. `--comment` follows the same stdin rules as `--body` (`--comment <text>` is used and stdin ignored; `--comment -` reads stdin), except `--comment` is required: if omitted, exit 1 `comment_required`. The result, after trimming, must be non-empty (`comment_required`). `gm run stop` on an already stopped run returns 0 (`idempotent: true`).

**5. `gm up [--listen <addr>]`**
- Listen address: `--listen`, else `GM_LISTEN`, else `config.listen`.
- Startup: acquire `daemon.lock`, run reconciliation (§3.5), start the HTTP server.
- Foreground loop: poll `runs/` every 1 s, execute queued runs under the shared semaphore, serve the webpage. Stopped cleanly by `SIGINT`/`SIGTERM` (Ctrl+C or `systemd`).

Webpage → CLI mapping (1-to-1): **Approve & merge** → `gm run approve`; **Comment & revise** → `gm run revise`; **Update & re-check** → `gm run update`; **Stop** → `gm run stop`.

### 6.1 `--json` output & minimal payload schemas

stdout carries one JSON object (for `gm up --json`, one readiness JSON line once `net.Listen` succeeds); diagnostics go to stderr.

```json
{"ok": true, "data": { }}
{"ok": false, "error": {"code": "stale_branch", "message": "target branch moved since base", "detail": {"current_branch_sha": "…"}}}
```

Minimal `data` shapes:
- `init`: `{"project", "repo_path", "branch", "branch_sha", "workflow_scaffolded"}`
- `ticket new/show`: `{"project", "ticket_id", "title", "workflow", "created_at", "created_by", "body"}` (`show` adds `"deleted": true` only for a deleted ticket); `ticket list`: `{"tickets": [...]}` (deleted tickets omitted); `ticket delete`: `{"project", "ticket_id", "deleted": true, "idempotent"}`
- `status` (list): `{"projects": [{"project", "repo_path", "branch", "branch_sha", "workflows": [{"name", "path"}], "failed_worktrees", "runs": [...]}]}`
- `status <project>/<run-id>`: `{"project", "ticket_id", "run_id", "state", "workflow", "base_sha", "head_sha", "stale", "worktree_present", "worktree_path", "findings", "update_conflict", "artifacts"}` (with `--diff`: `{"files": [{"path", "patch"}]}`; with `--log`: `{"events": [...]}`)
- `run new`: `{"project", "ticket_id", "run_id", "state"}`
- `run revise` / `run update`: `{"project", "ticket_id", "run_id", "parent_run_id", "state"}`
- `run approve`: `{"run_id", "state", "merged_sha", "idempotent"}`
- `run stop`: `{"run_id", "state", "idempotent"}`
- `up`: `{"listen", "pid"}` (emitted on stdout when listener is ready)

### 6.2 Exit codes

- `0`: success, including idempotent repeats.
- `1`: error — `usage_error` (malformed `--sha`, missing or unknown command, subcommand, or flag), `actor_required`, `comment_required`, `not_found` (unknown project, ticket, run, path, or workflow), validation failure, I/O, `corrupt_log`.
- `2`: conflict or stale state — `stale_branch`, `stale_sha`, `gate_decided`, `superseded`, `stopped`, `invalid_state`, `ticket_busy`, `ticket_has_active_run`, `ticket_deleted`, `not_stale`, `merge_conflict`, `workflow_changed`, `repo_dirty`, `land_pending`, `worker_forbidden`.

### 6.3 Idempotency

- `gm run approve` repeating the same `(run_id, sha)` already landed → exit 0, `idempotent: true`.
- Any other action on a decided, superseded, stopped, or landing run → exit 2 with the specific code.
- `gm run stop` on an already stopped run → exit 0, `idempotent: true`; on `merged`/`failed`/`landing` → exit 2 `invalid_state`.

### 6.4 Worker guard & trust boundary

Every agent and `exec` step runs with `GM_WORKER_RUN=1`. If `GM_WORKER_RUN` is set, `gm` refuses every CLI mutation — `init`, `ticket new`, `ticket delete`, `run new`, `run revise`, `run update`, `run approve`, `run stop`, and `up` — with `worker_forbidden` (exit 2). Because agents run as the same host OS user, this is a cheap CLI guardrail — not a cryptographic or HTTP security boundary (as documented in `intent.md`).

## 7. Phone Webpage Contract (`gm up`)

- `net/http` + `html/template`, templates and CSS embedded with `embed`. Zero JavaScript, no auto-refresh, no Refresh link.
- Mobile-friendly CSS served at `GET /static/style.css`: single column, large tap targets, soft-wrapped diffs, colour-coded `+`/`−` lines.
- Listens on the effective loopback `listen` address (refuse non-loopback). Exposed via Tailscale Serve.
- **HTTP hardening**:
  - Server timeouts: `ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 30s`, `IdleTimeout: 60s`.
  - POST body size cap: `http.MaxBytesReader` (1 MiB).
  - Route parameter validation: `<p>`, `<r>`, `<t>` must match their strict ID regexes (§2.2); invalid IDs return 400.
  - Cross-site POST protection: POST requests must have `Content-Type: application/x-www-form-urlencoded` and an `Origin` (or `Referer` origin) matching `http://<listen>` or the effective `allowed_origin` (never trust the `Host` header blindly). Mismatch → 403. **Behind Tailscale Serve, `allowed_origin` (or `GM_ALLOWED_ORIGIN`) must be set to the tailnet URL** (e.g. `https://gitomat.tailnet.ts.net`), otherwise phone POSTs are rejected.
  - Security headers on HTML: `Content-Security-Policy: default-src 'none'; img-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'` and `X-Content-Type-Options: nosniff`.
- **Artifact serving** (`GET /projects/<p>/runs/<r>/artifacts/<file>`):
  - Open via `os.OpenInRoot` rooted at `runs/<run-id>/artifacts` (blocks traversal and symlink escape).
  - Allowed extensions: `.png`, `.jpg`, `.jpeg`, `.webp`, `.gif`; explicitly reject `.svg`, `.html`, etc. Verify image magic bytes via `http.DetectContentType` and serve the detected image MIME type with `X-Content-Type-Options: nosniff`.
  - Size cap: 10 MiB per artifact.

Routes:

| Method & path | Purpose |
|---|---|
| `GET /` | projects, runs waiting at the gate, landing, running, queued, recent finished; subtle `N failed worktree(s) on disk` note per project only when N > 0 |
| `GET /static/style.css` | embedded stylesheet |
| `GET /projects/<p>/runs/<r>` | run view: state, `base7 → sha7`, stale-branch warning, ticket, checks, reviewer findings, latest `update_conflict` (conflicting files + archived ref) if present, artifacts, diffstat, per-file `<details>` diffs, the 4 action forms when eligible; error message for `?err=<code>`; on failed runs with worktree present, shows path + cleanup command |
| `GET /projects/<p>/runs/<r>/diff.patch` | full diff as `text/plain` |
| `GET /projects/<p>/runs/<r>/artifacts/<file>` | artifact image (via `os.OpenInRoot`) |
| `GET /projects/<p>/tickets/<t>` | ticket view (read-only) |
| `POST /projects/<p>/runs/<r>/approve` | Approve & merge (hidden `sha`, full 40 chars) → 303 |
| `POST /projects/<p>/runs/<r>/revise` | Comment & revise (hidden `sha`, textarea `comment`) → 303 |
| `POST /projects/<p>/runs/<r>/update` | Update & re-check (hidden `sha`) → 303 |
| `POST /projects/<p>/runs/<r>/stop` | Stop → 303 |

All POST actions record `actor: "web"` and use the same eligibility checks and error codes as the CLI. Success redirects via HTTP 303 (PRG) to the run page (or the new child run page on revise/update). Failure redirects via 303 to the run page with `?err=<code>`, which shows a fixed message for that code (unknown codes show a generic message; the code is never echoed as text).

## 8. Testing & Verification Plan

All tests in Go with fake runners and `t.TempDir()` state dirs and repos; `GM_STATE_DIR` points tests at temp dirs. Zero network, zero live `claude`/`codex` calls. Git ≥ 2.40 required. (Live parallel-capacity validation belongs in `plan.md`.)

Coverage mapped to `intent.md` success criteria:
1. **Phone loop**: `httptest` drives run page, revise POST, approve POST; asserts 303, hidden full `sha`, `actor: web`, squash commit on the target branch with candidate tree, exactly 4 action forms, failed action → 303 `?err=<code>`, no Refresh link, no `<script>`, CSP + `frame-ancestors 'none'`, `/static/style.css`.
2. **CLI assistant loop**: missing actor fails fast; `--actor assistant` recorded; interspersed flags work; unqualified IDs rejected; ticket (inline `--body` with stdin piped is used and stdin ignored, `--body -` reads stdin, `--body` omitted gives an empty body even with piped stdin) → run → status → revise → approve; events carry actor; blank revise comment → `comment_required`; `--sha` accepts 7-char and full prefixes of `head_sha`, rejects < 7 chars, uppercase, and non-matching prefixes.
3. **Cross-model workflow**: fake codex write, fake exec (leaving untracked build file, cleaned afterwards; plus a separate test where exec edits a tracked file and fails), fake claude review failing once then passing; asserts `loop_back` failure context in prompt, rounds, commits.
4. **Stale branch**: two runs from same base; first lands and removes its worktree; second gets `stale_branch`; clean update → new run, re-checks, lands; conflict → source unchanged, conflict files + archived ref reported and shown on run page; workflow change on branch → `workflow_changed`; non-`main` target branch works end to end.
5. **Approval & safety**: idempotent approve; wrong sha rejected on approve, revise, and update; superseded run rejected; concurrent approve vs revise race → exactly one wins; protected path (including file-to-dir, symlink, and **rename of a protected file**) fails; invalid, duplicate-key, and case-variant-key review verdicts fail closed; fenced verdict accepted; Claude `is_error` → `runner_error`; readonly modification fails; stop kills grandchild processes in the group for both agent and `exec` steps; **Stop during launch** never starts the step or never leaves it running; stop on `landing` rejected; landing into a checkout with tracked changes → `repo_dirty`, unrelated untracked files allowed; landing into a bare repo or a repo on another branch uses CAS `update-ref`.
6. **Parity**: same Go functions; compare JSON status vs rendered data for identical fixtures, including `worktree_present` and `failed_worktrees`.
7. **Recovery, interleaving & bounds**:
   - Daemon restart with running/queued/waiting runs (interrupted run marked failed without killing PIDs; worktree preserved).
   - Partial non-`\n`-terminated JSONL tail truncated cleanly under lock; event lines > 64 KiB read correctly.
   - Concurrent scheduler claim vs `gm run stop`; concurrent duplicate `gm run new` on same ticket.
   - Crash after child `run_queued` before parent `run_superseded` (interrupted supersession) → repaired on reconciliation; crash after archived-ref creation before `run_queued` → run ignored, ID not reused.
   - Crash after `land_requested`: branch == `squash_sha`, `squash_sha` ancestor of newer branch, branch == `expected_branch_sha` (retried), diverged branch (`land_blocked`, then `gm run update` works); transient I/O error or dirty checkout during recovery stays `landing` (`land_pending`); a `land_requested` followed by a terminal event is never landed.
   - Concurrent legitimate landing by another run while a run's step executes does not fail that step.
   - Step timeout fails cleanly; `max_rounds` exhaustion fails cleanly.
8. **Suite health**: `go test ./...`, `go vet ./...`, `gofmt -l .` empty.

Additional schema & security tests: unknown YAML fields, missing `max_rounds`, missing/extra `##` sections, more than one gate or gate not last, invalid workflow names, missing `exec` or `readonly` review after the last writable step, `gm init` on detached HEAD without `--branch`, duplicate project name, invalid IDs on CLI/web, `os.OpenInRoot` traversal + symlink-escape rejection, `.svg`/`.html` + magic-byte mismatch rejection, `allowed_origin` / `GM_ALLOWED_ORIGIN` CSRF check, worker guard on every mutating command including `init` and `up`; bare `gm run`, unknown subcommands of `gm run`/`gm ticket`, and old top-level `gm approve|revise|update|stop` are usage errors (exit 1); `gm ticket delete` (no active run → `deleted: true`, hidden from `ticket list`, shown by `ticket show`, idempotent repeat, refused with `ticket_has_active_run` while a run is active, `gm run new` on it → `ticket_deleted`, next ticket gets the next higher number).
