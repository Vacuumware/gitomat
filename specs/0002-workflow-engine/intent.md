# 0002 — Workflow Engine: Intent

## Problem
In `v0.1.0`, `gm` hardcodes one software-delivery pipeline inside Go (`agent(writable) → exec → agent(readonly) → gate`). That blocks:
- **Independent multi-reviewer workflows** (e.g., Claude + Codex both independently reviewing a spec or diff in fresh sessions, where every evaluator settles before deciding).
- **Review-only workflows** that inspect a repo or spec without producing commits and without showing a fake `waiting_gate` / `Approve` button.
- **Doc/spec workflows** (`author → review[claude, codex]`) that need no shell test step.
- **Multi-stage workflows** (e.g., `reproduce → red-test → fix → green-test`) where different checks loop back to different earlier change steps.
- **Transparent control flow** where `.gitomat/workflows/<name>.md` is the honest specification of what runs, with no hidden Go policing, no `on_fail: continue`, and no fake `gate` step.

## Goal
Replace the hardcoded `v0.1.0` pipeline with one minimal, deterministic, traceable workflow engine:
1. **One run primitive, two step kinds**: `change` (publishes a candidate commit) and `check` (a group of 1+ independent evaluators that all settle on the same pinned commit before deciding).
2. **Ordered step list with optional per-check `on_reject`** pointing to an earlier `change` step, bounded by one global `max_rounds`. No `continue`, no `gate` step, no arbitrary DAG syntax.
3. **Explicit internal state machine** (`working` / `validating` / ended outcomes) with a **pure, traced 5-rule decision core** after every `check` group and a **replay-derived execution cursor** for crash recovery and resume.
4. **Human actions outside the run**: `merge` (CLI alias `approve`), `revise`, `update`, `resume`, and `stop` operate on runs based on their outcome and whether they produced commits (`head_sha != base_sha`).
5. **Single source of truth**: `gm workflow explain` and execution traces come from the exact same resolved workflow plan the engine executes.
6. **Clean history**: `v0.1` run logs are not read; saved `v0.1` runs are removed once, after a backup, and any left over show as unreadable without affecting other runs.

## Non-Goals
- Parallel evaluator execution on 1-vCPU boxes (evaluators in a `check` group run sequentially in isolation).
- `change.run` (fixed commands that cannot act on feedback) — omitted for v0.2 KISS.
- Arbitrary DAGs, conditionals, or expression languages in YAML.
- Security sandboxing beyond Git worktree isolation.
- Supporting mutations on legacy `v0.1` `waiting_gate` runs.
