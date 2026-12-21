---
schema_version: 1
name: default
max_rounds: 3
steps:
  - id: implement
    type: agent
    runner: claude
    timeout: 30m
  - id: test
    type: exec
    cmd: ["go", "test", "./..."]
    timeout: 10m
    on_fail: implement
  - id: review
    type: agent
    runner: codex
    readonly: true
    include_prior_findings: true
    timeout: 15m
    on_fail: implement
  - id: approve
    type: gate
---

## implement
Implement the ticket cleanly, follow AGENTS.md, and add or update tests.

## review
Review the diff against the ticket and AGENTS.md.
The `test` step has already run and passed; do not re-run the test suite.
Fail only on genuine blockers: spec or contract violations, broken behavior, security issues, or missing tests for new logic. Do not fail on style nits or optional refactors.
If prior-round findings are included, verify whether each was resolved and fail only if a prior blocker remains or the fix introduced a new blocker.
