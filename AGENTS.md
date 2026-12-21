# Gitomat (`gm`) — Agent Instructions

## What This Repo Is
Gitomat (`gm`, https://gitomat.com) is a minimal, brand-neutral, MIT-licensed FOSS software-factory CLI and orchestrator written in Go.

## Core Principles
- **Minimal & boring**: Prefer the Go standard library (`net/http`, `html/template`, `embed`, `encoding/json`, `os/exec`) plus a single YAML parser (`go.yaml.in/yaml/v3`, decoded with `KnownFields(true)`) and `github.com/yuin/goldmark` (approved for safe server-side Markdown rendering only, with raw HTML disabled). Keep code small, readable, and easy to audit.
- **Readable code, state-only comments**: Write clean, well-structured, idiomatic, self-explanatory Go, prioritizing readability. Comments must explain only current state and non-obvious "why" (e.g. why an `exec` step checks only tracked modifications rather than untracked build files) — never restate what the code clearly says, and never include conversational chat or code-evolution history (e.g. notes about previously added or removed logic).
- **Zero lock-in, plain-text state**: Central state lives in human- and LLM-readable files (YAML config, Markdown tickets with YAML frontmatter, append-only JSONL run logs) alongside plain Git. No SQLite or binary databases.
- **One single data path**: The CLI (`--json`) and the server-rendered HTML web UI must call the exact same internal Go functions and structs. Never duplicate status, diff, or aggregation logic between CLI and web handlers.
- **Harness-agnostic**: `gm` shells out to external agent CLIs behind a small `Runner` interface (day-one: `claude` and `codex`), using a fresh session per step. Never hardcode proprietary SDKs into core logic.
- **Deterministic control flow**: Go code — never an LLM — owns workflow transitions, checks, and gates. Validate config, workflows (`.gitomat/workflows/<name>.md`), tickets, and JSON review verdicts against strict schemas; leave prose docs (`VISION.md`, `AGENTS.md`, `intent.md`, `spec.md`, ticket bodies) unschematized. `gm` refuses CLI mutations (including `init` and `up`) from processes carrying `GM_WORKER_RUN`; this is a same-OS-user guardrail, not a cryptographic boundary.
- **License hygiene**: MIT license. Only MIT, BSD, Apache-2.0, or ISC dependencies are permitted; never add GPL/AGPL dependencies.

## Architecture & Boundaries (Ports & Adapters)
Follow Go-idiomatic Ports & Adapters ("functional core, imperative shell") without ceremonial abstraction layers:
- **Pure domain core**: Workflow parsing/validation, verdict parsing, event replay (`events → state`), and gate/action eligibility live in pure Go packages with zero `net/http`, `flag`, or `os/exec` imports.
- **Thin driving adapters (`cli`, `web`)**: Inbound adapters only parse flags/forms, invoke shared orchestrator use-cases, and render `--json` or HTML. Never put business rules or state-machine checks in CLI or HTTP handlers.
- **Explicit outbound boundaries (`runner`, `git`, `store`)**: External harnesses (`claude`, `codex`, fake test runners), Git plumbing, and filesystem/lock persistence stay isolated behind clear package boundaries.
- **Interfaces only at real seams**: Define interfaces where multiple implementations genuinely exist or are planned (such as `Runner` or future forge adapters) — never add single-implementation boilerplate interfaces for ceremony.

## Workflow (AI-Native SDLC)
1. Read `VISION.md`, `AGENTS.md`, and the relevant `specs/<id>-<slug>/intent.md` and `spec.md` before changing code.
2. Non-trivial changes follow `intent.md` → `spec.md` → `plan.md` under `specs/<id>-<slug>/`.
3. Write tests first for bug fixes and alongside every new feature (`go test ./...`).
4. Keep every CLI command scriptable with `--json` output and clean exit codes.
5. For work on this repository, never merge to `main`, push to public repos, delete infrastructure, or change external services without explicit human approval.

## Protected Paths
Do not modify these without explicit human approval:
- `VISION.md`
- `AGENTS.md`
- `LICENSE`
- `flake.nix`
- `.gitomat/`
- `.github/`

## Verification Before Completion
Run and report fresh output before claiming work is done or opening/updating a PR:
- `go test ./...`
- `go vet ./...`
- `gofmt -l .` (must return empty)
