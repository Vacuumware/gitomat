# Gitomat (`gm`) — Agent Instructions

## What This Repo Is
Gitomat (`gm`, https://gitomat.com) is a minimal, brand-neutral, MIT-licensed FOSS software-factory CLI and orchestrator written in Go.

## Core Principles
- **Minimal & boring**: Prefer the Go standard library (`net/http`, `embed`, `encoding/json`, `os/exec`, `flag`) over third-party frameworks. Keep v0.1 small, readable, and easy to audit.
- **Zero lock-in**: Plain-text, LLM-friendly state (Markdown tickets with YAML frontmatter + append-only JSONL runs/ledger). No SQLite or binary databases.
- **Harness-agnostic**: `gm` shells out to external agent CLIs behind a small `Runner` interface. Day-one harnesses: `claude` (`claude -p --output-format stream-json`) and `codex` (`codex exec`). Never hardcode proprietary SDKs into core logic.
- **Deterministic control flow**: Workflows (`.gitomat/workflows/<name>.md`) and other Markdown artifacts are validated against strict schemas (`schema_version` + required `##` headings) by Go code. Never hand workflow control flow to an LLM.
- **License hygiene**: MIT license. Only MIT, BSD, Apache-2.0, or ISC dependencies are permitted; never add GPL/AGPL dependencies.

## Workflow (AI-Native SDLC)
1. Read `AGENTS.md` and the relevant `specs/<id>-<slug>/intent.md` and `spec.md` before changing code.
2. Every non-trivial change starts with `intent.md` → `spec.md` → `plan.md` under `specs/<id>-<slug>/`.
3. Write tests first for bug fixes and alongside every new feature (`go test ./...`).
4. Keep every CLI command scriptable with `--json` output and clean exit codes.
5. Never merge PRs, push to `main`, delete infrastructure, or change external services without explicit human approval.

## Protected Paths
Do not modify these without explicit human approval:
- `AGENTS.md`
- `LICENSE`
- `flake.nix`
- `.github/`

## Verification Before Completion
Run before opening or updating any PR:
- `go test ./...`
- `go vet ./...`
- `gofmt -l .` (must return empty)
