# 0002 — Workflow Engine: Plan

## Bootstrap Strategy
Because `gm v0.1.0` executes our implementation tickets on `v0.2`, `.gitomat/workflows/default.md` stays in `schema_version: 1` format during the build tickets. Once all code tickets are merged onto `v0.2`, we rebuild `~/.local/bin/gm`, update `.gitomat/workflows/{default,review,spec}.md` to `schema_version: 2`, restart `gitomat.service`, and dogfood a live `review` run.

## Implementation Scope (Single Cohesive Ticket or 2 Clean Slices)
Keep changes tight, idiomatic, and modular with zero new Go dependencies:

1. **Pure Domain Core (`internal/workflow`, `internal/runstate`, `internal/gate`)**:
   - `internal/workflow`: `schema_version: 2` parser, strict validation (unique names, `change`/`check`, evaluator IDs, `on_reject` → earlier `change`, `max_rounds`, prompt matching), `Explain()` resolved plan struct, and pure 5-rule `DecideCheck(...)` decision core.
   - `internal/runstate`: add v2 states (`changing`, `checking`, `accepted`, `rejected`, `unchecked`, `errored`), v2 events (`change_started/finished/errored`, `check_started`, `evaluator_started/finished`, `decision`, `run_ended`, `run_resumed`), track `FinalCheckAccepted`, `PendingFeedback`, and completed evaluator map for resume, while preserving 100% `v0.1` event replay compatibility.
   - `internal/gate`: update eligibility checks for `Merge` (alias `Approve`), `Revise` (requires `HasChange`, optional `Step`), `Update`, `Resume` (`errored` only), and `Stop`; forbid `Merge` when `head_sha == base_sha`.

2. **Execution Engine, Actions & Status (`internal/app`, `internal/gitx`)**:
   - `internal/app/execution.go`: implement the `Changing(step)` → `Checking(step)` → `DecideCheck` → `Ended(outcome)` loop; clean worktree reset between evaluators; preserve `pending_feedback` across errors; resume skips already-completed evaluators for the same `(round, step, head_sha)`.
   - `internal/app/prompt.go`: clean prompt construction — frozen brief + step prompt + optional `pending_feedback` (for `change` target only); evaluators never receive sibling or prior verdicts.
   - `internal/app/actions.go`, `internal/app/land.go`, `internal/app/reconcile.go`, `internal/app/init.go`: wire `Merge`/`Approve`, `Revise` (with `--step`), `Update`, `Resume`, `Stop`, `ExplainWorkflow`, and `gm init` starter workflow (`schema_version: 2`).
   - `internal/app/status.go`: project v2 states, evaluator verdicts (with `Stale` flag), decision trace, and eligible actions from the single shared data path; keep v1 runs readable.

3. **Driving Adapters & E2E (`internal/cli`, `internal/web`, `cmd/gm`)**:
   - `internal/cli`: add `gm workflow explain`, `gm run merge` (keep `gm run approve` alias), `gm run resume`, `--step` on `gm run revise`, and update `gm status` output.
   - `internal/web`: update dashboard grouping, run detail page (calm review summary, stale verdict tags, decision trace, eligible-only action forms including `Merge` and `Resume`, zero merge button on review-only runs), and POST routes (`/merge`, `/approve`, `/resume`).
   - Update unit, parity, and built-binary E2E tests (`go test -count=1 ./...`, `go vet ./...`, `gofmt -l .`).

4. **Post-Merge Cutover & Dogfood on `v0.2`**:
   - Rebuild `~/.local/bin/gm`, commit `.gitomat/workflows/{default,review,spec}.md` (`schema_version: 2`) on `v0.2`, restart `gitomat.service`.
   - Verify `gm status` on historical `v0.1` runs, `gm workflow explain` on all 3 workflows, and run a live 2-reviewer `review` workflow on `specs/0002-workflow-engine/spec.md`.
