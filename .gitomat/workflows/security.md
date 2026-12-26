---
schema_version: 2
name: security
steps:
  - name: review
    check:
      - id: security-claude
        runner: claude
        timeout: 20m
---

## security-claude
Run a read-only security review of the target project or files named in the ticket using the `owasp-security-check` skill (`~/.claude/skills/owasp-security-check/SKILL.md`, OWASP Top 10:2025).
Report findings worst first (what is wrong, where, OWASP 2025 category, attacker path, confidence, and smallest fix), plus what was checked and what could not be checked. Never declare the project secure.
Fail only on genuine security blockers with a concrete attacker path or verifiable misconfiguration; do not fail on style nits or speculative concerns.
