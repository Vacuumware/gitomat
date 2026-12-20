# Intent: Gitomat (`gm`) v0.1 MVP

## Problem
Running coding agents across multiple projects by hand does not scale: sessions drop, budgets can run away, agents review their own work in the same context, and checking status from a phone requires SSH or chasing chat logs. Existing full-featured orchestrators are too heavy (200k+ LOC, binary DBs, opinionated UIs) for a tiny $6/mo VM and lock workflows into one tool.

## Proposed Outcome
Build `gm`, a minimal standalone Go binary (~1,000–1,500 LOC) that turns a Linux VM into a reliable, local-first "dark factory" for software projects:
- **Local-first plain-text store** (no SQLite): Markdown tickets with frontmatter (`db/tickets/`), append-only JSONL run logs (`db/runs/`), and a per-turn cost ledger (`db/ledger.jsonl`).
- **Markdown recipes**: Project workflows (`feature`, `bug`, `docs`, `security-review`) defined as plain Markdown files rather than hardcoded logic.
- **One small daemon (`gm daemon`)**: Manages the queue, runs each ticket in an isolated `git worktree`, invokes a configurable worker CLI (`claude -p --output-format stream-json`), runs a separate fresh-context reviewer with round caps, and enforces deterministic gates (tests, `go vet`/lint, diff size, protected paths, and per-run + daily USD budget caps).
- **Thin CLI with `--json` everywhere**: `gm init`, `gm ticket`, `gm status`, `gm run`, `gm approve`, `gm stop`, `gm logs`, `gm daemon`, `gm serve` — easy for humans, Grok Bot, and Claude Desktop to drive.
- **Thin embedded PWA (`gm serve`)**: Zero-dependency HTML + SSE dashboard served over Tailscale Serve HTTPS (zero public ports) with three glanceable views: **Needs You**, **Running**, and **Projects**, plus Approve and Stop buttons.

## Constraints
- Written in Go, MIT-licensed, preferring Go stdlib with zero binary DB dependencies.
- Must run comfortably on a 1 vCPU / 1 GB RAM (+ 2 GB swap) Ubuntu VM and build cleanly via `flake.nix`.
- Never merge or push to protected branches without explicit human approval.
- Treat all ticket/issue text as untrusted input.

## Out of Scope for v0.1 (Deferred to v0.2+)
- GitHub Issues/PR sync adapter (v0.1 is local-first; adapter hooks are designed cleanly for v0.2).
- `gm mcp` stdio server for Claude Desktop (wraps the same internal commands in v0.2).
- Multi-VM remote runners, cloud sandboxes, and complex RBAC.

## Success Criteria
1. Create a local ticket, run a recipe end-to-end in a worktree on `gitomat`, pass a fresh-context review + deterministic checks, and approve from the phone PWA or CLI.
2. Exceeding the per-run or daily budget cap cleanly stops execution and marks the queue `budget-paused`.
3. `gm` can be pointed at its own repo (`Vacuumware/gitomat`) to implement v0.2 tickets.
