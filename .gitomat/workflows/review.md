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
Perform an independent adversarial review of the files named in the ticket against VISION.md, AGENTS.md, and the codebase.
Fail only on genuine blockers: design flaws, broken invariants, contract violations, security issues, or unnecessary complexity. Do not fail on style nits.

## review-codex
Perform an independent adversarial review of the files named in the ticket against VISION.md, AGENTS.md, and the codebase.
Fail only on genuine blockers: design flaws, broken invariants, contract violations, security issues, or unnecessary complexity. Do not fail on style nits.
