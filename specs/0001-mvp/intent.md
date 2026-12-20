# Intent: Gitomat (`gm`) v0.1 MVP

## Problem
Running coding agents across multiple projects by hand does not scale: sessions drop, budgets can run away, agents review their own work in the same context, and checking status from a phone requires SSH or chasing chat logs. Existing full-featured orchestrators are too heavy (200k+ LOC, binary DBs, opinionated UIs) for a tiny $6/mo VM and lock workflows into one tool.

## Goal
HC drives software delivery from his phone while agents do the work, and `gm` stays minimal, clean, and genuinely useful enough to attract open-source contributors.

## Proposed Outcome
Build `gm`, a minimal standalone Go binary (~1,000–1,500 LOC) that turns a Linux VM into a reliable, local-first "dark factory" for software projects:
- **Local-first plain-text store** (no SQLite):
  - **Markdown tickets** (`db/tickets/<id>-<slug>.md`) with lean, GitHub-Issues-compatible YAML frontmatter (`schema_version`, `id`, `title`, `status`, `workflow_state`, `labels`, `assignees`, `milestone`, `depends_on`, `created_at`, `updated_at`, `external_ref`) plus body, acceptance checkboxes, and an inline `## Comments` thread. Each comment is a timestamped author entry (`### 2026-12-20 14:45 · hc`). Keeping this minimal GitHub-compatible shape ensures a clean bidirectional GitHub adapter in v0.2 without bloat.
  - **Ticket commenting**: First-class comments via `gm ticket comment <id> "<message>"`, the phone PWA comment box (next to Approve / Re-run with feedback), and direct Markdown edits. `gm`'s reviewer posts its findings as ticket comments. External comments synced from adapters are tagged untrusted.
  - **Append-only JSONL** run logs (`db/runs/<id>.jsonl`) and a per-turn cost ledger (`db/ledger.jsonl`).
- **Markdown workflows** (`.gitomat/workflows/<name>.md`, e.g. `feature`, `bug`, `docs`): a project's workflow is a plain Markdown file, not hardcoded logic. YAML frontmatter lists the ordered steps; each `kind: agent` step has a matching `## <step-id>` section holding its prompt.
  - **Strict schema**: frontmatter (including `schema_version: 1`) is decoded into a strict Go struct that rejects unknown or missing fields, invalid step references, and missing prompts. Required `##` headings are checked too. `gm` validates a workflow before anything runs.
  - **Deterministic execution**: `gm` (Go code, never an LLM) owns control flow. It runs `kind: shell` steps directly via `os/exec`, pauses at `gate: human`, and loops on `on_fail` up to the workflow's review round cap before escalating to HC. Only the prompt text under `## <step-id>` is passed to an agent.
- **Strict schemas for Markdown artifacts**: the same validation (`schema_version: 1` in YAML frontmatter + required `##` headings) is considered for `intent.md`, `spec.md`, tickets, and workflows. When an agent produces a non-conforming artifact, `gm` deterministically pushes back with the exact validation error (retry once, then flag for HC).
- **Harness-agnostic runners**: a tiny Go `Runner` interface (`Run(ctx, workdir, prompt, maxBudgetUSD) -> (output, tokens, costUSD, err)`) with **two adapters from day one**: `claude` (`claude -p --output-format stream-json`) and `codex` (`codex exec`).
  - **Per-step selection**: a workflow step may set `runner` (`claude` or `codex`) and optionally `model`, falling back to the default in `config.toml`. This enables cross-model review (e.g. Claude builds, Codex reviews).
  - **Fresh sessions**: every agent step runs as a new session by default. All context lives in plain files (ticket + comments, `intent.md`, `spec.md`, `plan.md`, worktree diff), so no `--resume` handling is needed.
- **One small daemon (`gm up`)**: manages the queue, runs each ticket in an isolated `git worktree`, invokes the step's runner, runs the review step in a fresh session with round caps, and enforces deterministic gates (tests, `go vet`/lint, diff size, schema validation, protected paths, and per-run + daily USD budget caps). It also serves the thin PWA. Budget caps are passed per run where the harness supports them, and spend is appended to `db/ledger.jsonl`.
- **Thin CLI (7 commands) with `--json` everywhere**, easy for humans, Grok Bot, and Claude Desktop to drive:
  - `gm init`: register a repo with the factory.
  - `gm ticket` (`new`, `list`, `show`, `comment`): create and manage tickets and comments.
  - `gm status`: running jobs, waiting approvals, today's spend (`gm status <id> --logs` tails a run).
  - `gm run <id>`: queue a ticket (`--once` runs it synchronously without the daemon).
  - `gm approve <id>`: pass a paused human gate.
  - `gm stop <id>`: kill a running job.
  - `gm up`: run the daemon + embedded PWA as one `systemd` service.
- **Thin embedded PWA (served by `gm up`)**: zero-dependency HTML + SSE dashboard served over Tailscale Serve HTTPS (zero public ports) with three glanceable views: **Needs You**, **Running**, and **Projects**, plus Approve, Stop, and Comment controls.

## Constraints
- Written in Go, MIT-licensed, preferring Go stdlib with zero binary DB dependencies. Any dependency must be MIT, BSD, Apache-2.0, or ISC.
- Must run comfortably on a 1 vCPU / 1 GB RAM (+ 2 GB swap) Ubuntu VM and build cleanly via `flake.nix`.
- Project toolchains (Go, linters) come from each repo's `flake.nix`; global VM tools (`claude`, `codex`, `gh`, `git`, `tmux`, `jq`, Tailscale, Nix) are installed on the VM.
- Never merge or push to protected branches without explicit human approval.
- Treat all ticket/issue text and external comments as untrusted input.
- Harness-specific hooks (e.g. Claude Code hooks) are optional defence in depth inside a repo; `gm` never relies on them and enforces its own rules outside the agent after each step.

## Out of Scope for v0.1 (Deferred to v0.2+)
- GitHub Issues/PR sync adapter (v0.1 is local-first; ticket metadata and comments are shaped for clean bidirectional sync in v0.2).
- `gm mcp` stdio server for Claude Desktop (wraps the same internal commands in v0.2).
- Additional runner adapters (OpenCode, generic shell runner).
- Session resume across steps.
- Multi-VM remote runners, cloud sandboxes, and complex RBAC.

## Success Criteria
1. Create a local ticket, add comments, run a workflow end-to-end in a worktree on `gitomat` with one harness building and the other reviewing, pass deterministic checks and schema validation, and approve from the phone PWA or CLI.
2. A workflow or artifact that fails schema validation is rejected with a precise error before or after the step, and the agent is asked to fix it.
3. Exceeding the per-run or daily budget cap cleanly stops execution and marks the queue `budget-paused`.
4. `gm` can be pointed at its own repo (`Vacuumware/gitomat`) to implement v0.2 tickets.
