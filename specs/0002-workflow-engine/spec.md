# 0002 — Workflow Engine: Specification

## 1. Workflow Schema (`schema_version: 2`)
Workflows live in `.gitomat/workflows/<name>.md` with YAML frontmatter (decoded with `KnownFields(true)`, single YAML document) and Markdown prompt sections (`## <id>`).

```yaml
---
schema_version: 2
name: default
max_rounds: 3
steps:
  - name: implement
    change:
      runner: claude
      model: claude-opus-4-6   # optional
      timeout: 30m             # optional
  - name: test
    check:
      - run: ["go", "test", "./..."]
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
```

### Review-only multi-reviewer example (no `change`, no `max_rounds`)
```yaml
---
schema_version: 2
name: review
steps:
  - name: review
    check:
      - id: review-claude
        runner: claude
        timeout: 15m
      - id: review-codex
        runner: codex
        timeout: 15m
---

## review-claude
Review the repository and ticket independently.

## review-codex
Review the repository and ticket independently.
```

### Validation Rules (Vocabulary & Syntax Only)
Go validates structure only — never workflow wisdom (no required tests, review, `change`, or `gate`):
1. `schema_version` must be `2`.
2. `name` must be a valid workflow ID (`ids.ValidWorkflow`) matching `<name>.md`.
3. `steps` must be non-empty.
4. Each step must have a unique valid `name` (`ids.ValidStep`) and **exactly one** of `change` or `check`.
5. `change`: must specify `runner` (`claude` | `codex`), optional non-empty `model`, optional positive `timeout`. `on_reject` is forbidden on `change` steps.
6. `check`: must be a non-empty list of evaluators. Each evaluator specifies **exactly one** of:
   - `runner` (`claude` | `codex`), optional non-empty `model`, optional positive `timeout`; OR
   - `run` (argv `[]string`, non-empty slice with non-blank `run[0]`; empty argument strings allowed), optional positive `timeout` (`model` forbidden).
   - Evaluator `id`: if a `check` group has 1 evaluator and `id` is omitted, `id` defaults to the step `name`. If a `check` group has >1 evaluators, every evaluator must set an explicit `id` (`ids.ValidStep`).
   - All evaluator `id`s must be unique across the entire workflow and distinct from all other step names (prevents prompt and artifact collisions).
7. `on_reject`: optional on `check` steps; if set, must name an **earlier** `change` step in `steps`.
8. `max_rounds`:
   - If any `check` step sets `on_reject`, `max_rounds` is **required** and must be `>= 1` (round 1 is the initial pass; `max_rounds: 1` disables retries).
   - If no `check` step sets `on_reject`, `max_rounds` must be omitted (defaults internally to `1`).
9. `allow_protected_paths`: optional non-empty list of paths this workflow's runs may change even though the project's `protected_paths` covers them. Entries follow the `protected_paths` rules (relative, no `..`, normalized; a path matches itself and everything below it) and must not be `.gitomat` or under it, so a workflow can never exempt its own definition. The protected-path check after every `change` step and at landing uses the run's frozen workflow and subtracts these paths from the project's protected paths.
10. **Config resolution** (shared by `gm workflow explain` and execution):
   - `model`: step/evaluator `model` if set; else `config.defaults.model` ONLY when `runner == config.defaults.runner`; else runner CLI default.
   - `timeout`: step/evaluator `timeout` if set; else `config.defaults.step_timeout` (default `15m`).
11. **Markdown prompts**: preserve `v0.1` strict heading rules — every `runner` invocation (`change` step `name` and `check` agent evaluator `id`) requires a non-empty `## <id>` section; duplicate or unknown `##` sections are rejected; command-only workflows may have an empty Markdown body.

## 2. State Machine, Lifecycle Predicates & Event Table

### States & Lifecycle Predicates
Separating execution, ticket occupancy, and finality prevents ended runs from locking tickets while still allowing `merge`, `revise`, `update`, and `resume`:
- **Active / Executing**: `working`, `validating`
- **Busy** (occupies ticket; blocks new runs, `resume`, `revise`, and `update` on sibling runs): `waiting`, `working`, `validating`, `merging`
- **Ended (non-busy, actionable if eligible)**: `passed`, `failed`, `unvalidated`, `error`
- **Final** (replay cut-off, append refusal): `merged`, `cancelled`

The meaning of the ended states: `passed` means every check passed the final commit; `unvalidated` means the run finished but no check passed its final commit; `failed` means a check ran and failed with no retry left; `error` means the run stopped on an error and can be resumed. `merging` is the brief moment while a merge is in progress. Check results (`pass`, `fail`, `error`) are not run states.

Logs store only these names. A run whose log holds a retired name (`accepted`, `rejected`, `unchecked`, `errored`) is unreadable, with a note naming the old word; other runs are unaffected.

### Idempotent Step-1 Entry for ALL Runs
Every run (`gm run new`, `gm run revise`, and `gm run update`) **always starts at step 1 (`steps[0]`)**. There is no `start_step`, no `--step` flag, and no step-skipping machinery anywhere in Go. Additional context (`revise` comment + findings, or `update` notice) is passed to the first `change` step; a `change` step that needs no edits makes zero changes, keeps `head_sha` unchanged, and advances straight to the checks.

### Fixed 5-Rule Decision Core (`workflow.DecideCheck`)
Pure function invoked when all evaluators in a `check` group settle on pinned revision `R` at `(round, step_index)`:
1. **`any_error`**: Any evaluator outcome is `error` → end run in state `error`.
2. **`all_accepted`**: All evaluator outcomes are `pass` → advance to `step_index + 1` (recording `accepted_sha = R`).
3. **`no_on_reject`**: At least one `fail` and `step.OnReject == ""` → end run as `failed`.
4. **`budget_exhausted`**: At least one `fail` and `round >= wf.MaxRounds` → end run as `failed`.
5. **`loop_back`**: Otherwise → increment `round`, attach the entire rejecting group's reports (including passing evaluators) as feedback, and jump to `step.OnReject`.

**End-of-steps rule** (single rule whenever advancing reaches `step_index == len(steps)`):
- If `accepted_sha != "" && accepted_sha == head_sha` → end run as `passed`.
- Otherwise → end run as `unvalidated`.

### Event Transition & Recovery Table (v2)
`runstate.Replay` derives the complete execution cursor `{Status, StepIndex, Step, Round, BaseSHA, HeadSHA, AcceptedSHA, PreMergingStatus, PendingFeedback, CompletedVerdicts}` so fresh runs, crash recovery, and `gm run resume` all start from the exact same replayed state.

| Event | Required Payload | Resulting State | Cursor / State Update | Worktree |
|---|---|---|---|---|
| `run_queued` | `base_sha`, `head_sha`, `detail.workflow`, optional `parent_run_id`/`parent_kind`/`detail.initial_context` | `waiting` | `round=1`, `step_index=0` (always step 1), `head=head_sha`, optional `pending_feedback=initial_context` | none |
| `change_started` | `step`, `round`, `commit_sha` | `working` | `step`, `round` | active |
| `change_finished` | `step`, `round`, `head_sha` | `working` | `head=head_sha`, consume `pending_feedback`, advance to `step_index+1` | active |
| `evaluator_started` | `step`, `round`, `commit_sha`, `runner`/`cmd`, `detail.evaluator`, `detail.attempt` | `validating` | `step`, `round` | active |
| `evaluator_finished` | `step`, `round`, `commit_sha`, `detail.evaluator`, `detail.outcome` (`pass`/`fail`/`error`), verdict/summary/findings | `validating` | record reusable verdict if `pass`/`fail` for `(round, step, commit_sha)` | active |
| `decision` | `step`, `round`, `commit_sha`, `detail.rule`, `detail.next_step`/`detail.next_round` OR `detail.outcome`, optional `detail.feedback` | `validating` (if advancing/looping) or `passed`/`failed`/`error` | atomic transition: sets `accepted_sha` on `all_accepted`, sets `pending_feedback` + `(next_step, next_round)` on `loop_back`, or ends run | remove on `passed`/`failed`; keep on `error` |
| `run_ended` | `detail.outcome` (`passed`/`unvalidated`/`error`), optional `reason`, `message` | `passed`/`unvalidated`/`error` | emitted only when ending outside `decision` (end-of-steps after `change`, `change` error, `workflow_invalid`, `interrupted`) | remove on `passed`/`unvalidated`; keep on `error` |
| `run_resumed` | `actor` | `waiting` | preserves cursor (`step_index`, `round`, `head_sha`, `pending_feedback`, reusable `pass`/`fail` verdicts) | recreated cleanly at `head_sha` on claim |
| `land_requested` | `actor`, `commit_sha`, `detail.expected_branch_sha`, `detail.squash_sha` | `merging` | saves `pre_merging_status` (`passed`/`unvalidated`) | none |
| `land_blocked` | `reason`, `detail.current_branch_sha` | restores `pre_merging_status` when `merging`; audit only when a merge is refused on a stale `passed`/`unvalidated` run | — | none |
| `update_conflict` | `actor`, `detail.latest_branch_sha`, `detail.conflict_files` | unchanged (`passed`/`unvalidated`); audit only | — | unchanged |
| `merged` | `commit_sha`, `merged_sha` | `merged` (final) | `merged_sha` | removed |
| `run_stopped` / `run_superseded` | `actor`, `reason`, optional `superseded_by` | `cancelled` (final) | — | removed |

### No `v0.1` Compatibility
`runstate.Replay` accepts only the events in the table above. The `v0.1`-only events (`run_started`, `step_started`, `step_finished`, `step_failed`, `review_verdict`, `check_passed`, `check_failed`, `loop_back`, `gate_waiting`, `run_failed`, `run_interrupted`) are unknown events, so a `v0.1` log is unreadable like any damaged log and never breaks `gm status` for other runs.

## 3. Execution, Isolation & Candidate Publication
- **Dirty target repo**: allowed on run start (worktree starts from committed branch tip, same as `v0.1.0`); refused on merge (same as `v0.1.0`).
- **`change` step publication sequence** (strict order):
  1. Verify detached HEAD and ancestry (`base_sha` is ancestor of `HEAD`).
  2. If working tree has changes, commit them (`gitx.CommitStep`) → `new_head`. If clean and `HEAD` advanced, verify ancestry and use `HEAD`. If clean and `HEAD == head_sha`, keep `new_head = head_sha`.
  3. Check protected paths against `base_sha..new_head`. If violated, do NOT update archived ref or `head_sha` → emit `run_ended(error, protected_path)`.
  4. Update archived ref `refs/gm/runs/<run-id>` to `new_head`, then append `change_finished(head_sha: new_head)`.
- **`check` group evaluator isolation**:
  - Evaluators of a group run one at a time, in workflow order, at pinned `head_sha`, whatever `limits.max_concurrent_steps` is (that limit caps how many runs execute at once).
  - Before each evaluator (and after it settles): `git checkout --force --detach <head_sha>` followed by `git clean -ffd` (preserving ignored caches like `node_modules` while guaranteeing an evaluator can never move a user branch or leak tracked/untracked files to sibling evaluators).
  - Evaluator context: frozen ticket brief (including accumulated human revision comments), run context, changed files (name-status) + the exact `git diff <base_sha>..<head_sha>` command to read the change in its worktree, never the embedded diff, so prompts stay under Codex's 128 KiB argument limit (both omitted when `head_sha == base_sha`), its own `## <id>` prompt, and verdict JSON schema. Evaluators NEVER receive sibling verdicts, prior round verdicts, or prior conversations.
  - Verdict mapping:
    - Agent evaluator: valid verdict JSON `pass` → `pass`, `fail` (or blocker finding) → `fail`; invalid JSON, runner error, or timeout → `error`.
    - Command evaluator (`run:`): exit 0 → `pass`; non-zero exit or timeout → `fail` (with output tail as finding); exec start error → `error`.
  - Artifact identity: `<evaluator>-r<round>-a<attempt>` so multi-evaluator steps and resumed attempts never collide on disk. It names the evaluator's step files (`steps/<evaluator>-r<round>-a<attempt>.*`) and, for agent evaluators, its own artifacts folder `artifacts/<evaluator>-r<round>-a<attempt>/`, created just before it starts and passed as `GM_ARTIFACTS_DIR`. `change` steps (`steps/<step>-r<round>-a<attempt>.*`) and command evaluators get the run artifacts root as `GM_ARTIFACTS_DIR`, so a command check, such as a screenshot script, saves where a later reviewer can read it (`specs/0001-mvp/spec.md` §2.1, §5.3).
- **Resume mechanics**:
  - On claim of a resumed run, remove any preserved worktree, recreate a fresh worktree at logged `head_sha`, and force-sync `refs/gm/runs/<run-id>` to `head_sha`.
  - Skip evaluators in the current `(round, step, head_sha)` that already have a recorded `pass` or `fail` verdict; retry incomplete or `error` evaluators; if all evaluators already settled before a crash, immediately run `DecideCheck`.

## 4. Human Actions (Outside the Workflow)
All eligibility lives in pure Go (`internal/gate`), shared by CLI and web UI:

| Action | CLI | Eligible States | Preconditions | Effect |
|---|---|---|---|---|
| **Merge** | `gm run merge <ref> --sha <sha>` (alias: `gm run approve`) | `passed`, `unvalidated` | `head_sha != base_sha`, `sha` matches `head_sha`, `branch_sha == base_sha`, archived ref matches, no dirty repo | Lands one squash commit onto target branch (preserving `v0.1` landing & crash reconciliation) → `merged` |
| **Revise** | `gm run revise <ref> --sha <sha> --comment <text>` | `passed`, `failed`, `unvalidated`, `error` | No busy sibling run for ticket; workflow has ≥1 `change` step; non-empty comment | Creates linked child run starting at step 1 from `head_sha` with original `base_sha`, fresh budget, appends comment to frozen brief, passes comment + latest rejecting findings as initial context to the first `change` step; marks parent `cancelled` (`superseded`) |
| **Update** | `gm run update <ref> --sha <sha>` | `passed`, `unvalidated` | No busy sibling run; `head_sha != base_sha`; `branch_sha != base_sha` (stale); workflow unchanged | Merges/rebases candidate onto latest branch tip (recording `update_conflict` if conflicted); creates linked child run starting at step 1 on the updated commit with explicit update context telling the first `change` step the prior candidate is already updated onto the new base and to make no edits unless needed to adapt; marks parent `cancelled` (`superseded`) |
| **Resume** | `gm run resume <ref>` | `error` (except `workflow_invalid`) | No busy sibling run for ticket | Appends `run_resumed`, re-queues the SAME run preserving cursor & reusable verdicts |
| **Stop** | `gm run stop <ref>` | Any non-final state except `merging` (idempotent on `cancelled`) | — | Stops worker if running, removes worktree, appends `run_stopped` → `cancelled` |

## 5. CLI & Web UI

### CLI
- `gm workflow explain <project> <workflow> [--json]`: prints resolved plan (steps, kinds, evaluators with resolved runner/model/timeout, `on_reject`, `max_rounds`, and the 5-rule decision core).
- `gm run merge <project>/<run-id> --sha <sha> [--actor <name>]` (with `gm run approve` kept as an alias).
- `gm run resume <project>/<run-id> [--actor <name>]`.
- `gm run revise <project>/<run-id> --sha <sha> --comment <text> [--actor <name>]` (always starts at step 1; no `--step`).
- `gm status` and `gm status <project>/<run-id> [--log]`: display v2 states/outcomes, evaluator verdicts (marking `stale` whenever `commit_sha != head_sha`), and decision trace entries.

### Web UI (Zero-JS, Shared Data Path)
- Dashboard groups:
  - **Ready to merge**: `passed` or `unvalidated` runs with `head_sha != base_sha` (badge distinguishes `passed` vs `unvalidated`).
  - **Merging**: `merging`.
  - **Running**: `working`, `validating`.
  - **Waiting**: `waiting`.
  - **Recently finished**: review-only `passed`/`failed`, `failed`, `error`, `merged`, `cancelled`.
  - Badges show the same state name as the CLI and `--json`.
- Run detail page:
  - For `failed` runs, lead calmly with evaluator/finding counts (e.g. `2 evaluators · 5 findings`), not an error banner.
  - Show evaluator verdicts with `stale` indicator when `commit_sha != head_sha`, plus decision trace.
  - Render ONLY eligible/relevant actions from `internal/gate`: `Merge` (POST `/merge`) only when `head_sha != base_sha`; `Revise` when workflow has ≥1 `change` step; `Resume` (POST `/resume`) when `error`; `Update` when stale and `head_sha != base_sha`; `Stop` when stoppable. Pure review runs (`head_sha == base_sha`) show zero merge buttons and zero fake gates.
