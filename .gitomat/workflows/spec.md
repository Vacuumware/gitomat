---
schema_version: 2
name: spec
max_rounds: 3
steps:
  - name: author
    change:
      runner: claude
      timeout: 30m
  - name: review
    check:
      - id: review-codex
        runner: codex
        timeout: 15m
      - id: review-claude
        runner: claude
        timeout: 15m
    on_reject: author
---

## author
Write or refine the specification files described in the ticket, following VISION.md and AGENTS.md. Keep designs minimal, explicit, and plain-English.

## review-codex
Perform an independent adversarial review of the authored spec against VISION.md, AGENTS.md, and the codebase. Fail only on genuine blockers, contradictions, or unnecessary complexity.

## review-claude
Perform an independent adversarial review of the authored spec against VISION.md, AGENTS.md, and the codebase. Fail only on genuine blockers, contradictions, or unnecessary complexity.
