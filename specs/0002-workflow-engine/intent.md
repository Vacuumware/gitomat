# 0002 — Workflow Engine: Intent

## Problem
In `v0.1.0`, `gm` hardcodes one software-delivery shape inside Go (`agent(writable) → exec → agent(readonly) → gate`). That breaks down as soon as we want:
- **Adversarial multi-reviewer workflows** (e.g., Claude + Codex both independently reviewing a spec or code diff with fresh context, where every reviewer must report before deciding).
- **Review-only workflows** that inspect the repository or a spec without producing commits and without showing a fake `waiting_gate` / `Approve` button.
- **Doc/spec authoring workflows** (`author → review[claude, codex]`) that need no shell test step.
- **Multi-stage code workflows** (e.g., `reproduce → red-test → fix → green-test`) where different checks loop back to different earlier change steps.
- **Transparent control flow** where `.gitomat/workflows/<name>.md` is the honest specification of what runs, with no hidden Go policing and no awkward `on_fail: continue` or fake `gate` steps.

## Goal
Replace the hardcoded `v0.1.0` workflow pipeline with one minimal, deterministic, traceable workflow engine built on:
1. **One run primitive, two step kinds**: `change` (publishes a candidate commit) and `check` (a group of 1+ independent evaluators that all settle on the same pinned commit before deciding).
2. **Ordered step list with optional per-check `on_reject`** pointing to an earlier `change` step, bounded by `max_rounds`. No `continue`, no `gate` step, no arbitrary DAG syntax.
3. **Explicit 3-state internal machine** (`changing` / `checking` / ended outcome) and a **fixed, traced 5-rule Webmachine-style decision core** after every `check` group.
4. **Human actions outside the run**: `merge` (alias `approve`), `revise`, `update`, `resume`, and `stop` operate on runs based on their outcome and whether they produced commits (`head_sha != base_sha`).
5. **Single source of truth**: `gm workflow explain` and execution traces come from the exact same resolved workflow plan the engine executes.
6. **Seamless history**: existing `v0.1` run logs remain readable in `gm status` and the web UI.

## Non-Goals
- Parallel evaluator execution on 1-vCPU boxes (evaluators in a `check` group run sequentially in isolation; the data model supports future concurrency without changing workflows).
- Arbitrary DAGs, conditionals, or expression languages in YAML.
- Security sandboxing beyond Git worktree isolation.
- Breaking existing `v0.1` run history on disk.
