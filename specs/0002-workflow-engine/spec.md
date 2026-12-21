# 0002 — Workflow Engine: Specification

## 1. Workflow Schema (`schema_version: 2`)
Workflows live in `.gitomat/workflows/<name>.md` with YAML frontmatter (decoded with `KnownFields(true)`) and Markdown prompt sections (`## <id>`).

```yaml
---
schema_version: 2
name: default
max_rounds: 3
steps:
  - name: implement
    change:
      runner: claude
      model: claude-opus-4-6   # optional; falls back to config.yaml runner default
      timeout: 30m             # optional; default 30m
  - name: test
    check:
      - run: ["go", "test", "./..."]
        timeout: 10m           # optional; default 10m
    on_reject: implement
  - name: review
    check:
      - runner: codex
        timeout: 15m           # optional; default 15m
    on_reject: implement
---

## implement
Implement the ticket cleanly, follow AGENTS.md, and add or update tests.

## review
Review the diff against the ticket and AGENTS.md.
```

### Multi-reviewer example (review-only, no `change`, no `max_rounds`)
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
Go validates structure only — never workflow wisdom (no required tests, no required review, no required `change` step, no `gate` step):
1. `schema_version` must be `2`.
2. `name` must be a valid workflow ID matching `<name>.md`.
3. `steps` must be non-empty.
4. Each step must have a unique valid `name` (`ids.ValidStep`), and **exactly one** of `change` or `check`.
5. A `change` step must specify **exactly one** of `runner` (`claude` | `codex`) or `run` (non-empty argv `[]string`). `on_reject` is forbidden on `change` steps.
6. A `check` step must have a non-empty list of evaluators. Each evaluator must specify **exactly one** of `runner` (`claude` | `codex`) or `run` (non-empty argv `[]string`).
   - Evaluator `id`: if a `check` group has 1 evaluator and `id` is omitted, `id` defaults to the step `name`. If a `check` group has >1 evaluators, every evaluator must set an explicit `id` (`ids.ValidStep`).
   - All prompt-bearing IDs (every `change` agent step `name` and every `check` agent evaluator `id`) and all evaluator IDs within a step must be unique.
7. `on_reject`: optional on `check` steps. If present, it must name an **earlier** `change` step in `steps`.
8. `max_rounds`: if any `check` step specifies `on_reject`, `max_rounds` is required and must be `>= 1`. If no `on_reject` is present, `max_rounds` may be omitted (defaults to `1`) or `>= 1`.
9. `timeout`: optional positive duration (defaults: `30m` for `change` agent, `15m` for `check` agent, `10m` for `run` command).
10. `model`: optional non-empty string allowed only when `runner` is set.
11. Markdown prompts: every `runner` invocation (each `change` agent step and each `check` agent evaluator) must have a non-empty `## <id>` section in the Markdown body; unknown `##` sections are rejected.

## 2. State Machine & Outcomes

### States
- `queued` — run created, waiting for daemon worker.
- `changing` — executing a `change` step (`step`, `round`).
- `checking` — executing a `check` group (`step`, `round`).
- `accepted` — ended: workflow completed all steps and at least one `check` group accepted the final `head_sha`.
- `rejected` — ended: a `check` group rejected with no `on_reject` or exhausted `max_rounds`.
- `unchecked` — ended: workflow completed all steps without any `check` group accepting the final `head_sha`.
- `errored` — ended (resumable): execution error (runner failure, timeout, invalid verdict JSON, protected path violation, ancestry violation, workflow invalid, daemon interruption).
- `landing` — merging an ended candidate onto the target branch.
- `merged` — final: candidate merged onto the target branch.
- `cancelled` — final: stopped by operator or superseded by a child run (`revise` or `update`).

*(Legacy `v0.1` states `running`, `waiting_gate`, and `failed` remain recognized during event replay of historical `v0.1` logs.)*

### Fixed 5-Rule Webmachine-Style Decision Core
When all evaluators in a `check` group settle on pinned revision `R` at `(round, step_index)`:
1. **`any_error`**: Any evaluator errored → end run as `errored`.
2. **`all_accepted`**: All evaluators accepted → advance to `step_index + 1` (if at end of `steps`, end run as `accepted`).
3. **`no_on_reject`**: At least one evaluator rejected and `step.OnReject == ""` → end run as `rejected`.
4. **`budget_exhausted`**: At least one evaluator rejected and `round >= wf.MaxRounds` → end run as `rejected`.
5. **`loop_back`**: Otherwise → increment `round`, attach the entire rejecting `check` group's reports (including passing evaluators) as `pending_feedback`, and jump to the `step.OnReject` `change` step.

At the end of the step list (after the final step succeeds):
- If at least one `check` group accepted the final `head_sha`, end as `accepted`.
- Otherwise, end as `unchecked`.

Every check settlement emits an append-only `decision` event recording `rule`, `destination`, `round`, `step`, `commit_sha`, and `evidence`.

### Pure Decision Core Package
The decision core lives in pure Go (`internal/workflow` or `internal/runstate`) with zero I/O, zero `os/exec`, and zero `net/http` imports. Both the runtime engine and `gm workflow explain` consume the exact same resolved `workflow.Workflow`.

## 3. Execution & Context Isolation
- **Dirty input tree**: refused on run start and merge with a clear error.
- **`change` step**:
  - Runs in an isolated worktree at current `head_sha`.
  - Receives the frozen ticket brief, its own prompt, and (if present) `pending_feedback` from the latest rejecting `check` group or human `revise` note.
  - On success: checks protected paths against `base_sha..new_head`. If working tree has changes, stages and commits them as the new `head_sha`. If working tree has no changes, keeps current `head_sha` and advances. Consumes `pending_feedback`.
  - On error/timeout: preserves `head_sha`, partial worktree, and `pending_feedback`, and ends run as `errored`.
- **`check` group**:
  - Evaluators run sequentially (respecting `limits.max_concurrent_steps: 1`) against the exact same pinned `head_sha`.
  - Before each evaluator, the worktree is reset cleanly to `head_sha` (`git reset --hard <head_sha> && git clean -fdx`). Any file edits made by an evaluator are discarded after it settles so evaluators never contaminate each other or the candidate commit.
  - Each agent evaluator runs in a fresh session with ONLY the frozen ticket brief, its own prompt, and the repo at `head_sha`. It NEVER sees sibling verdicts, prior round verdicts, or prior conversations.
  - Agent evaluator verdict JSON (`internal/verdict`) determines `pass` (accept) vs `fail` (reject); invalid JSON or runner error or timeout produces `error`.
  - Command evaluator (`run:`): exit code 0 → `pass` (accept); non-zero exit code → `fail` (reject) with captured output as finding; timeout or exec start error → `error`.
  - Every evaluator verdict is stamped with `commit_sha` (`head_sha`). If a subsequent `change` step advances `head_sha`, earlier verdicts are flagged `stale: true` in status/UI.

## 4. Human Actions (Outside the Workflow)
All human actions check eligibility via pure Go (`internal/gate`).

| Action | CLI | Eligible States | Conditions | Effect |
|---|---|---|---|---|
| **Merge** | `gm run merge <ref> --sha <sha>` (alias: `gm run approve`) | `accepted`, `unchecked` (plus legacy `waiting_gate`) | `head_sha != base_sha`, `sha` matches `head_sha`, target branch fast-forwards (`branch_sha == base_sha`), archived ref matches | Fast-forward/merge onto target branch → `merged` |
| **Revise** | `gm run revise <ref> --sha <sha> --comment <text> [--step <change-step>]` | `accepted`, `rejected`, `unchecked`, `errored` (plus legacy `waiting_gate`) | Workflow has ≥1 `change` step; `--step` required if >1 `change` steps; non-empty comment | Creates linked child run from `head_sha` with original `base_sha`, fresh budget, and comment + latest findings as feedback; marks parent `cancelled` (`superseded`) |
| **Update** | `gm run update <ref> --sha <sha>` | `accepted`, `unchecked` (plus legacy `waiting_gate`) | `head_sha != base_sha`, `branch_sha != base_sha` (stale), workflow unchanged | Merges candidate onto latest target branch tip, spawns child run to re-check; marks parent `cancelled` (`superseded`) |
| **Resume** | `gm run resume <ref>` | `errored` ONLY | Run is `errored` | Emits `run_resumed`, re-queues the SAME run at the same `(round, step)`, keeping completed evaluator verdicts for that `(round, step, head_sha)` |
| **Stop** | `gm run stop <ref>` | `queued`, `changing`, `checking`, `errored` (plus legacy `running`, `waiting_gate`); idempotent on `cancelled` | — | Stops worker, cleans up worktree, ends as `cancelled` |

## 5. CLI & Web UI

### CLI
- Add `gm workflow explain <project> <workflow>` (with `--json`) printing the resolved plan (steps, kinds, evaluators, `on_reject`, `max_rounds`, and the 5-rule decision core).
- Add `gm run merge` (keeping `gm run approve` as an alias).
- Add `gm run resume <project>/<run-id> [--actor <name>]`.
- Add optional `--step <name>` flag to `gm run revise`.
- `gm status` and `gm status <project>/<run-id> [--log]` show v2 states/outcomes, evaluator verdicts (with stale marker when `commit_sha != head_sha`), and decision trace entries.

### Web UI (Zero-JS, Shared Data Path)
- Dashboard groups:
  - **Ready to merge**: `accepted` or `unchecked` runs with `head_sha != base_sha` (plus legacy `waiting_gate`).
  - **Landing**: `landing`.
  - **Running**: `changing`, `checking` (plus legacy `running`).
  - **Queued**: `queued`.
  - **Recently finished**: review-only `accepted`/`rejected`, `rejected`, `errored`, `merged`, `cancelled`, legacy `failed`.
- Run detail page:
  - Shows state/outcome badge; for `rejected` runs without errors, presents evaluator counts and findings calmly (e.g. `2 evaluators · N findings`) rather than an error banner.
  - Shows check group results per evaluator (including `stale` indicator if `commit_sha != head_sha`) and decision trace.
  - Renders ONLY eligible action forms (`Merge` only when `head_sha != base_sha` and eligible; `Revise` only when workflow has a `change` step; `Resume` only when `errored`; `Update` only when stale; `Stop` only when active).
  - Pure review runs (`head_sha == base_sha`) show zero merge buttons and zero fake gates.

## 6. Event Log & `v0.1` Backwards Compatibility
- New v2 events in `events.jsonl`:
  - `change_started`, `change_finished`, `change_errored`
  - `check_started`, `evaluator_started`, `evaluator_finished`
  - `decision` (with `detail.rule`, `detail.destination`, `detail.evidence`)
  - `run_ended` (with `outcome`: `accepted` | `rejected` | `unchecked` | `errored`)
  - `run_resumed`
- `runstate.Replay` continues to replay all historical `v0.1` events cleanly without error so existing runs on disk remain inspectable in `gm status` and the web UI.
