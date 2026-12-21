---
schema_version: 2
name: default
max_rounds: 3
steps:
  - name: implement
    change:
      runner: claude
      timeout: 30m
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
The `test` step has already run and passed; do not re-run the test suite.
Fail only on genuine blockers: spec or contract violations, broken behavior, security issues, or missing tests for new logic. Do not fail on style nits or optional refactors.
