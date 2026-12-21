# 0002 — Workflow Engine: Plan

## Bootstrap & Cutover Safety
- During Slices 1 and 2, `.gitomat/workflows/default.md` remains in `schema_version: 1` so `gm v0.1.0` executes and merges both implementation tickets onto `v0.2`.
- At cutover: **stop `gitomat.service` first** (so a `v0.1` daemon never reads `v2` logs), build `~/.local/bin/gm` from `v0.2`, commit `.gitomat/workflows/{default,review,spec}.md` (`schema_version: 2`) on `v0.2`, then restart `gitomat.service`.

## Slice 1 — Pure Domain Core (Ticket 1)
Zero `os/exec`, `net/http`, or `flag` imports; strictly additive so all `v0.1.0` callers stay green:
1. `internal/workflow`:
   - `schema_version: 2` parser & strict validator (all §1 rules, unique evaluator IDs, `on_reject` → earlier `change`, `max_rounds` required iff `on_reject` present, strict prompt headings).
   - `Resolve(defaults)` & `Explain(defaults)` returning the exact resolved plan used by both `gm workflow explain` and execution.
   - Pure 5-rule `DecideCheck(wf, stepIdx, round, headSHA, outcomes)` + `EndOutcome`.
   - Comprehensive unit tests covering valid/invalid schemas, evaluator ID rules, `max_rounds`, prompt matching, and all 5 decision rules.
2. `internal/runstate`:
   - Add v2 states (`changing`, `checking`, `accepted`, `rejected`, `unchecked`, `errored`) and 3 lifecycle predicates (`Executing()`, `Busy()`, `Final()`).
   - Add v2 events (`change_started`, `change_finished`, `evaluator_started`, `evaluator_finished`, `decision`, `run_ended`, `run_resumed`) and replay-derived cursor fields (`StepIndex`, `AcceptedSHA`, `PreLandingStatus`, `PendingFeedback`, `CompletedVerdicts`).
   - Always start new/revised/updated runs at `StepIndex = 0` (zero `start_step` machinery).
   - Preserve 100% `v0.1` replay compatibility with real historical `v0.1` event log fixtures.
3. `internal/gate`:
   - Add `CheckV2` for `Merge` (alias `Approve`), `Revise` (`HasChange`, no `--step`), `Update` (requires `head_sha != base_sha`, stale, unchanged workflow; no trailing-check restriction since it starts at step 1), `Resume` (`errored` except `workflow_invalid`), and `Stop` (any non-final except `landing`).
   - Forbid `Merge` when `head_sha == base_sha`; check `TicketBusy` on sibling runs.
   - Full table-driven unit tests.

## Slice 2 — Engine, Actions, CLI, Web & E2E (Ticket 2)
1. `internal/app`:
   - Rewrite `execution.go` around the replay-derived cursor (always starting at step 1 for fresh/revise/update runs), `Changing`/`Checking`/`DecideCheck`, safe `git checkout --force --detach <head_sha> && git clean -fd` evaluator isolation, strict candidate publication sequence, artifact naming `<evaluator>-r<round>-a<attempt>`, worktree cleanup on `accepted`/`rejected`/`unchecked`, and resume reconciliation.
   - Update `prompt.go` (accumulated human revision comments in frozen brief; update context for `update` runs; diff included for evaluators when `head_sha != base_sha`; sibling/prior verdicts never passed to evaluators; rejecting group feedback passed only to `change` target).
   - Update `actions.go`, `land.go`, `reconcile.go`, `run.go`, `status.go`, `init.go` (`Merge`/`Approve`, `Revise`, `Update`, `Resume`, `Stop`, `ExplainWorkflow`, v1 view-only status resilience, `gm init` v2 starter workflow).
   - Acceptance tests for crash/resume at every boundary, `land_blocked` restoring `accepted`/`unchecked`, `Revise` and `Update` starting at step 1 with context, review-only runs, and v0.1 log fixtures.
2. `internal/cli` & `internal/web`:
   - CLI: `gm workflow explain`, `gm run merge` (`approve` alias), `gm run resume`, `gm run revise` (no `--step`), updated `gm status` & `--log`.
   - Web: updated dashboard groups, calm review-only run page, stale verdict markers, decision trace, eligible-only action forms (`/merge`, `/resume`), updated parity & web tests.
3. `cmd/gm/e2e_test.go`: built-binary E2E tests covering default build workflow, review-only 2-evaluator workflow, resume after evaluator error, and `gm workflow explain`.

## Verification & Live Dogfood
1. `go test -count=1 ./...`, `go vet ./...`, `gofmt -l .`.
2. Stop `gitomat.service`, rebuild `~/.local/bin/gm`, commit `.gitomat/workflows/{default,review,spec}.md` on `v0.2`, restart `gitomat.service`.
3. Verify `gm status` on historical `v0.1` runs and `gm workflow explain` on `default`, `review`, `spec`.
4. Run a live 2-reviewer `review` workflow (Claude + Codex) on `specs/0002-workflow-engine/spec.md` and verify CLI + Tailscale UI rendering.
