# Intent: Gitomat (`gm`) v0.1 MVP

## Problem
Running coding agents across multiple projects by hand does not scale: sessions drop, budgets can run away, agents review their own work in the same context, and checking status from a phone requires SSH or chasing chat logs. Existing full-featured orchestrators are too heavy (200k+ LOC, binary DBs, opinionated UIs) for a tiny $6/mo VM and lock workflows into one tool.

## Proposed Outcome
Build `gm`, a minimal standalone Go binary (~1,000–1,500 LOC) that turns a Linux VM into a reliable, local-first "dark factory" for software projects:
- **Local-first plain-text store** (no SQLite):
  - **Markdown tickets** (`db/tickets/<id>-<slug>.md`) with lean, GitHub-Issues-compatible YAML frontmatter (`id`, `title`, `status`, `workflow_state`, `labels`, `assignees`, `milestone`, `depends_on`, `created_at`, `updated_at`, `external_ref`) plus body, acceptance checkboxes, and an inline `## Comments` thread (timestamped author entries). Keeping this minimal GitHub-compatible shape ensures a clean bidirectional GitHub adapter in v0.2 without bloat.
  - **Append-only JSONL** run logs (`db/runs/<id>.jsonl`) and a per-turn cost ledger (`db/ledger.jsonl`).
- **Ticket commenting**: First-class comments via `gm comment <id> "message"`, the phone PWA comment box (next to Approve / Re-run with feedback), and direct Markdown edits. External comments synced from adapters are tagged untrusted.
- **Markdown recipes**: Project workflows (`feature`, `bug`, `docs`, `security-review`) defined as plain Markdown files rather than hardcoded logic.
- **One small daemon (`gm daemon`)**: Manages the queue, runs each ticket in an isolated `git worktree`, invokes a configurable worker CLI (`claude -p --output-format stream-json`), runs a separate fresh-context reviewer with round caps, and enforces deterministic gates (tests, `go vet`/lint, diff size, protected paths, and per-run + daily USD budget caps).
- **Thin CLI with `--json` everywhere**: `gm init`, `gm ticket`, `gm comment`, `gm status`, `gm run`, `gm approve`, `gm stop`, `gm logs`, `gm daemon`, `gm serve` — easy for humans, Grok Bot, and Claude Desktop to drive.
- **Thin embedded PWA (`gm serve`)**: Zero-dependency HTML + SSE dashboard served over Tailscale Serve HTTPS (zero public ports) with three glanceable views: **Needs You**, **Running**, and **Projects**, plus Approve, Stop, and Comment controls.

## Constraints
- Written in Go, MIT-licensed, preferring Go stdlib with zero binary DB dependencies.
- Must run comfortably on a 1 vCPU / 1 GB RAM (+ 2 GB swap) Ubuntu VM and build cleanly via `flake.nix`.
- Never merge or push to protected branches without explicit human approval.
- Treat all ticket/issue text and external comments as untrusted input.

## Out of Scope for v0.1 (Deferred to v0.2+)
- GitHub Issues/PR sync adapter (v0.1 is local-first; ticket metadata and comments are shaped for clean bidirectional sync in v0.2).
- `gm mcp` stdio server for Claude Desktop (wraps the same internal commands in v0.2).
- Multi-VM remote runners, cloud sandboxes, and complex RBAC.

## Success Criteria
1. Create a local ticket, add comments, run a recipe end-to-end in a worktree on `gitomat`, pass a fresh-context review + deterministic checks, and approve from the phone PWA or CLI.
2. Exceeding the per-run or daily budget cap cleanly stops execution and marks the queue `budget-paused`.
3. `gm` can be pointed at its own repo (`Vacuumware/gitomat`) to implement v0.2 tickets.
