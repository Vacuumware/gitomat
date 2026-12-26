---
schema_version: 2
name: default
max_rounds: 4
steps:
  - name: preflight
    check:
      - runner: claude
        timeout: 5m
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
      - runner: claude
        timeout: 15m
    on_reject: implement
---

## preflight
Before any implementation, decide whether this ticket may be built yet.
Read the ticket, AGENTS.md, VISION.md, and the specs under specs/.
Pass if the ticket is a bug fix, a small tweak, a refactor, a test, a docs change, or work already covered by an existing spec under specs/.
Fail if the ticket introduces a new feature, CLI command, state layout, or contract change that is not covered by a spec under specs/. In the summary, tell the author to write or update the spec first.
Do not fail on style nits or minor ticket wording.

## implement
Implement the ticket cleanly, follow AGENTS.md, and add or update tests.

## review
Review the diff against the ticket and AGENTS.md.
The `test` step has already run and passed; do not re-run the test suite.
Fail only on genuine blockers: spec or contract violations, broken behavior, security issues, or missing tests for new logic. Do not fail on style nits or optional refactors.
When the diff touches requests, files, auth, secrets, dependencies, or outbound calls, check it against the owasp-security-check skill (diff-scoped only; do not run full-repo scans).
