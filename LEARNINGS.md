# Gitomat (`gm`) — Learnings

Practical lessons from building `gm` with `gm` (dogfooding) across v0.1 and v0.2. Each entry states what happened, why it matters, and what to do about it.

## 1. Review rounds > 1 need the prior round's findings
A fresh-slate re-review keeps finding new, unrelated issues, so the goalposts move and the run stalls until `max_rounds` runs out. Pass the previous round's findings into the re-review and use a blocker-only rubric ("fail only on genuine blockers; no style nits"). Re-reviews then check whether the earlier blockers are fixed instead of starting over, and they converge in a round or two.

## 2. Parse runner `stdout` JSON even on a non-zero exit
Harness CLIs can exit non-zero with an empty `stderr` and put the real error inside the JSON on `stdout`. One example is a Claude 429 usage-limit response. Always decode `stdout` before reporting a failure. Runner errors (rate limits, auth, crashes) must fail closed as runner failures. They must not count as review rejections, which would burn retry rounds on work that never ran.

## 3. Flexible workflows make real dogfooding possible
One hardcoded pipeline could not cover every kind of work. Three small workflows cover it:
- **`default`**: change the code, run deterministic checks, then review.
- **`review`**: read-only review. Any file change fails the step (zero-diff gate).
- **`spec`**: authoring specs. A failing review loops back to the author (`on_reject: author`) until `max_rounds` runs out.

With these, `gm` can build and review both itself and other projects.

## 4. Queueing two or more runs causes stale-branch cascades
When one run merges, the target branch moves, and every waiting or passed sibling becomes `stale_branch` and needs `gm run update` to rebase. With one serial worker this is manageable. With parallel workers it calls for a merge queue that serializes landing and rebases automatically.

## 5. Async daemon notifications beat inline CLI hooks
Inline hooks in CLI commands block the caller and miss transitions that happen elsewhere. Watching state transitions asynchronously inside `gm up`, and reloading config live, keeps notifications non-blocking and avoids restarting the daemon to change them.

## 6. Restart a shared daemon only when `gm status` is idle
The daemon runs agent CLIs as child processes. Restarting the service unit (for example `gitomat.service`) while any project is running a step kills those processes mid-step. Before a restart or upgrade, confirm that `gm status` shows no active runs in any project.

## 7. Prune the backlog before autonomous batches
During rapid redesigns, newer tickets replace older ones. A stale ticket can still pass a `VISION.md` review and then add subtle duplication or bring back superseded behavior. Before queueing a batch, audit the backlog and close tickets that newer work has already covered.

## 8. A zero-JS phone UI needs good ergonomics
The web UI is mostly used from a phone. What made it practical:
- one shared vocabulary of state names for the web, CLI, and JSON, instead of internal event names;
- active runs (`working`, `validating`) sorted ahead of `waiting` ones;
- relative timestamps ("3m ago") next to absolute UTC times;
- each run's workflow step progress shown inline on its row.
