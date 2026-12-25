# 0001 — Gitomat v0.1 MVP Plan

Build plan for `specs/0001-mvp/spec.md`. Read `VISION.md`, `AGENTS.md`, `intent.md`, and `spec.md` first. Section numbers (§) refer to `spec.md`.

**This is the v0.1 build record, kept as history.** Its milestones use v0.1's workflow vocabulary (`agent`/`exec`/`gate` steps, `on_fail`), run states (`queued`, `running`, `waiting_gate`, `landing`), and events, all of which `v0.2` retired; an interrupted run now ends in state `error` (`interrupted`), not `failed`. Current behaviour is in `spec.md`, `specs/0002-workflow-engine/`, and `specs/0003-web-ui/`.

## Approach

- **Vertical slices, not big bang.** v0.1 is built as 8 sequential milestones. Each is a small, reviewable change that compiles, ships its own tests, and ends green on `go test ./...`, `go vet ./...`, and `gofmt -l .`.
- **Tests first** for every bug fix and alongside every feature (`AGENTS.md`).
- **No live harnesses or network in tests**: fake `Runner`, `t.TempDir()` repos and state dirs, `GM_STATE_DIR`.
- Once milestone 6 lands, `gm` can run its own later milestones, if the operator chooses.

## Package Layout

Go-idiomatic Ports & Adapters ("functional core, imperative shell"), per `AGENTS.md`. Module `github.com/vacuumware/gitomat`.

```text
cmd/gm/                 main: wires packages, calls cli.Main
internal/workflow/      pure: parse + validate workflow Markdown/frontmatter (§2.4)
internal/verdict/       pure: strict review-verdict JSON parsing (§4.4)
internal/runstate/      pure: events → state replay, transitions, reasons (§2.6, §3.1–§3.2)
internal/gate/          pure: action eligibility, --sha prefix rule, idempotency (§4.6–§4.8)
internal/protect/       pure: protected-path rule matching (§4.2)
internal/ids/           pure: ID regexes, qualified <project>/<id> parsing (§2.2)
internal/store/         state dir, config.yaml, tickets, events.jsonl append protocol, flock locks, atomic writes (§2, §3.4)
internal/gitx/          isolated gm Git plumbing: worktrees, refs, diffs, merge-tree, landing (§4)
internal/runner/        Runner interface, process supervisor, claude, codex, exec, fake (§5)
internal/app/           orchestrator use-cases shared by CLI and web: tickets, runs, actions, status, reconciliation, scheduler
internal/cli/           driving adapter: 5 top-level commands, --json + plain text, exit codes, GM_WORKER_RUN guard (§6)
internal/web/           driving adapter: html/template + embed, routes, 4 POST actions, CSRF check (§7)
```

Rules:
- Pure packages import no `net/http`, `flag`, or `os/exec`. A test enforces this.
- `cli` and `web` only parse input, call `app`, and render. No business rules.
- Only `Runner` is an interface. No other interfaces unless a second implementation appears.
- Dependencies: standard library + `go.yaml.in/yaml/v3` only (v0.1; `github.com/yuin/goldmark` was approved later for safe Markdown rendering, `AGENTS.md`).

## Milestone 1 — Skeleton, config, store, locks (`gm init`)

- **Goal**: binary builds; state directory, `config.yaml`, locks, and project registration work.
- **Packages**: `cmd/gm`, `internal/ids`, `internal/store`, `internal/gitx` (repo discovery, branch checks), `internal/app` (init), `internal/cli` (dispatch, interspersed flags, `--json`, exit codes, `GM_WORKER_RUN` guard), `go.mod`.
- **Spec**: §1, §2.1–§2.3, §3.4 (lock helpers), §6 flag/output/exit-code rules, `gm init`.
- **Tests**:
  - Config: strict decode, unknown keys rejected, loopback `listen`, `GM_LISTEN`/`GM_ALLOWED_ORIGIN` overrides, omitted `default_workflow` → `default`.
  - Atomic `config.yaml` write under `config.lock`; default `.gitignore` written only if absent.
  - `gm init`: checkout and bare repo, `--name`/`--branch` defaults, detached HEAD without `--branch` fails, duplicate project name, scaffolds `default.md` only when missing, never commits.
  - Unknown command/flag and bare or unknown subcommands → `usage_error` exit 1; old top-level `gm approve|revise|update|stop` rejected; worker guard blocks `init` (`up` covered in milestone 5).
- **Packaging**: add `packages.default` (`pkgs.buildGoModule`, `CGO_ENABLED=0`) to `flake.nix` once `go.mod` lands (with operator approval, since `flake.nix` is a protected path), so `nix build` produces `gm`.
- **Exit gate**: `gm init --json` registers a temp repo; suite green.

## Milestone 2 — Tickets (`gm ticket new|list|show|delete`)

- **Goal**: ticket files with strict frontmatter, soft delete, actor handling.
- **Packages**: `internal/store` (tickets, ID allocation under `project.lock`), `internal/app`, `internal/cli`.
- **Spec**: §2.2, §2.5, §6 `gm ticket`, actor and stdin rules.
- **Tests**:
  - `ticket new`: `--title` required; `--body <text>` used and stdin ignored even when piped; `--body -` reads stdin; omitted `--body` → empty body; `--workflow` default and unknown workflow lists valid names.
  - Actor: missing `--actor`/`GM_ACTOR` → `actor_required`; `--actor` wins; recorded as `created_by`.
  - `ticket delete`: needs no actor, sets `deleted: true`, hidden from `list`, `show` marks deleted, idempotent repeat, next ticket gets the next higher number; worker guard blocks it. (Active-run refusal is tested in milestone 5.)
  - Unqualified or invalid IDs → error; unknown project/ticket → `not_found`.
- **Exit gate**: ticket lifecycle works through `--json` and plain text; suite green.

## Milestone 3 — Pure domain core

- **Goal**: all deterministic rules as pure functions, fully table-tested.
- **Packages**: `internal/workflow`, `internal/verdict`, `internal/runstate`, `internal/gate`, `internal/protect`; import-boundary test.
- **Spec**: §2.4, §2.6 (replay, absorbing terminal events), §3.1–§3.2, §4.2 (matching rules), §4.4 (verdict), §4.6–§4.8 (eligibility).
- **Tests**:
  - Workflows: unknown fields, missing `max_rounds`, missing/extra `##` sections, more than one gate or gate not last, invalid names, wrong-type fields, bad `on_fail` targets, missing `exec` or `readonly` review after the last writable step.
  - Verdicts: valid pass/fail, fenced JSON accepted, unknown/duplicate/case-variant keys, trailing tokens, `pass` with `blocker` → fail.
  - Replay: every transition, terminal absorption, reasons.
  - Gate: `--sha` 7–40 char prefix accepted, < 7 / uppercase / malformed → `usage_error`, non-matching → `stale_sha`; eligibility per state; idempotent approve.
  - Protected paths: dir and file rules, file-to-dir replacement.
- **Exit gate**: pure packages have no forbidden imports; suite green.

## Milestone 4 — Git worktrees and landing engine

- **Goal**: isolated Git plumbing for runs and landing, without agents.
- **Packages**: `internal/gitx`, `internal/store` (run dirs), `internal/app` (landing function).
- **Spec**: §4 intro (isolation env), §4.1, §4.2 (diff checks), §4.6 landing steps, §3.6.
- **Tests**:
  - Detached worktree creation; archived ref created with must-not-exist CAS; per-step commit and expected-old CAS ref update; Git identity and isolation env applied, hooks and signing disabled.
  - Protected-path check on real diffs: modified, symlink into protected path, **rename of a protected file**; ancestry guard.
  - Landing: squash commit with candidate tree and trailers; checkout on target branch → `--ff-only`; bare repo or other checked-out branch → CAS `update-ref`; tracked changes → `repo_dirty`, unrelated untracked files allowed; moved branch → `stale_branch`.
  - Worktree removal for merged/cancelled runs.
- **Exit gate**: landing works on checkout, bare, and non-`main` branch fixtures; suite green.

## Milestone 5 — Runners, worker loop (`gm up`, `gm run new|stop`)

- **Goal**: runs execute end to end with fake runners and pause at the gate.
- **Packages**: `internal/runner` (interface, supervisor, `exec`, `claude`, `codex`, fake), `internal/store` (events append protocol), `internal/app` (queue run, scheduler, step loop, reconciliation), `internal/cli` (`up`, `run new`, `run stop`).
- **Spec**: §2.6, §3.3, §3.5, §4.1, §4.3–§4.5, §5, §6 `run new`/`run stop`/`up`, §6.4.
- **First task**: on the target VM, confirm Claude read-only behaviour of `--allowedTools "Read,Grep,Glob"` vs `--tools` (§5.3) and record the result here.
- **Tests**:
  - Events: locked append, partial tail truncated under lock, lines > 64 KiB read, corrupt complete line → `corrupt_log`.
  - `run new`: freezes ticket/workflow from `base_sha`, archived ref before `run_queued`, `ticket_busy`, `ticket_deleted`; concurrent duplicate `run new` → one run; crash after ref before `run_queued` → ignored, ID not reused. `ticket delete` with an active run → `ticket_has_active_run`.
  - Cross-model workflow: fake codex write, fake exec leaving untracked build file (cleaned), fake claude review failing once then passing; loop-back failure context in prompt; rounds; commits.
  - `exec` editing a tracked file, readonly modification, detached-HEAD violation, protected path → run fails with the right reason.
  - Verdicts fail closed; Claude `is_error` → `runner_error`; adapter parsing from captured output fixtures.
  - Stop kills grandchild processes for agent and `exec` steps; Stop during launch; concurrent scheduler claim vs stop; stop on `landing` rejected; stop idempotent.
  - Step timeout; `max_rounds` exhaustion.
  - Daemon restart: running → `failed` (`interrupted`) without killing PIDs, worktree kept; queued and waiting runs survive. `daemon.lock` single instance. Worker guard blocks `up`, `run new`, `run stop`.
- **Exit gate**: a ticket runs to `waiting_gate` with fake runners; suite green.

## Milestone 6 — Gate actions and status (`gm run approve|revise|update`, `gm status`)

- **Goal**: the full CLI control loop, including stale-branch handling and crash recovery of landing.
- **Packages**: `internal/app` (approve, revise, update, stop, status, diff, log, landing recovery), `internal/gitx` (`merge-tree`), `internal/cli`.
- **Spec**: §3.5–§3.6, §4.6–§4.8, §6 `gm status`, §6.1–§6.3.
- **Tests**:
  - CLI assistant loop: `ticket new` → `run new` → `status` → `run revise` → `run approve` with `--actor assistant`; events carry actor; omitted or blank `--comment` → `comment_required`; `--comment -` reads stdin.
  - Approve: lands squash commit; idempotent repeat; wrong sha on approve/revise/update; superseded or stopped run rejected; `commit_sha` ≠ archived ref → `ref_mismatch`; concurrent approve vs revise → exactly one wins.
  - Stale branch: first run lands; second gets `stale_branch`; clean `run update` → child run re-checks and lands; conflict → source unchanged, conflict files + archived ref; workflow changed → `workflow_changed`; not stale → `not_stale`.
  - Recovery after `land_requested`: all five cases in §8.7; interrupted supersession repaired; landing by another run during a step does not fail that step.
  - `status` list/project/run, `--all`, `--diff`, `--log`, `worktree_present`, `failed_worktrees`.
- **Exit gate**: CLI success criteria 2, 4, 5 pass; suite green.

## Milestone 7 — Phone webpage

- **Goal**: server-rendered, zero-JS webpage with the 4 action buttons, using the same `app` functions as the CLI.
- **Packages**: `internal/web` (templates, CSS, routes, CSRF), `gm up` wiring.
- **Spec**: §7, §3.6 display rules.
- **Tests** (`httptest`):
  - Phone loop: run page, revise POST, approve POST → 303; hidden full `sha`; `actor: web`; squash commit on target branch; exactly 4 action forms; failed action → 303 `?err=<code>`.
  - No `<script>`, no Refresh link; CSP + `frame-ancestors 'none'`; `/static/style.css`.
  - CSRF: bad/missing Origin and Referer → 403; `allowed_origin`/`GM_ALLOWED_ORIGIN`; wrong content type; 1 MiB body cap.
  - Invalid route IDs → 400; artifacts via `os.OpenInRoot`: traversal and symlink escape rejected, `.svg`/`.html` and magic-byte mismatch rejected, 10 MiB cap.
  - Run page shows `update_conflict`, failed-worktree path and cleanup command; dashboard failed-worktree note only when > 0.
- **Exit gate**: phone loop passes in `httptest`; suite green.

## Milestone 8 — End-to-end, parity, capacity

- **Goal**: close remaining gaps and verify the whole loop.
- **Tests**:
  - Parity: `gm status --json` vs rendered page data for identical fixtures, including `worktree_present` and `failed_worktrees`; CLI and web actions produce identical events for the same input.
  - Full end-to-end scenarios through the built binary with fake harness scripts on `PATH`.
  - Live parallel-capacity check on the 1 vCPU / 1 GB VM (manual, outside the test suite): two concurrent runs with `max_concurrent_steps: 1` and `2`; record memory use here.
  - Manual phone check over Tailscale Serve (intent success criterion 1).
- **Release packaging**: static cross-compiled binaries (`CGO_ENABLED=0 go build` for `linux`/`darwin` `amd64`/`arm64` + `SHA256SUMS`) for GitHub Releases, plus `go install github.com/vacuumware/gitomat/cmd/gm@latest`, so end users never need Nix.
- **Exit gate**: all 8 intent success criteria demonstrated; `go test ./...`, `go vet ./...` pass; `gofmt -l .` empty.

## §8 Acceptance Test Coverage

| §8 item | Milestone(s) |
|---|---|
| 1 Phone loop | 7, 8 (manual) |
| 2 CLI assistant loop | 1 (flags, IDs), 2 (actor, stdin), 5 (`run new`), 6 (revise, approve, `--sha`) |
| 3 Cross-model workflow | 5 |
| 4 Stale branch | 4 (non-`main` landing), 6 |
| 5 Approval & safety | 3 (verdicts, `--sha`), 4 (protected paths, `repo_dirty`, CAS), 5 (stop, readonly), 6 (approve races, idempotency) |
| 6 Parity | 8 |
| 7 Recovery, interleaving & bounds | 5 (restart, JSONL, claim vs stop, duplicate `run new`, orphan ref, timeout, rounds), 6 (supersession repair, landing recovery, parallel landing) |
| 8 Suite health | every milestone |
| Additional schema & security tests | 1 (config, init, usage errors, worker guard), 2 (tickets, delete), 3 (workflows), 5 (active-run delete, deleted ticket run), 7 (IDs on web, artifacts, CSRF) |

## Definition of Done (every milestone)

- New behaviour has tests written first or alongside it; bug fixes start with a failing test.
- `go test ./...`, `go vet ./...` pass and `gofmt -l .` prints nothing; fresh output is reported.
- `cli` and `web` contain no business rules; CLI and web share the same `app` functions.
- No new dependencies beyond the standard library and `go.yaml.in/yaml/v3` (v0.1; `AGENTS.md` lists what is allowed now).
- Protected paths (`VISION.md`, `AGENTS.md`, `LICENSE`, `flake.nix`, `.gitomat/`, `.github/`) are untouched unless the operator approves.
- Each milestone is reviewed before the next starts. Merging to `main` or pushing needs the operator's explicit approval.

## Suggested Tickets

One ticket per milestone keeps slices small and reviewable:

1. `ticket-001` — Milestone 1: skeleton, config, store, locks, `gm init`.
2. `ticket-002` — Milestone 2: tickets.
3. `ticket-003` — Milestone 3: pure domain core.
4. `ticket-004` — Milestone 4: Git worktrees and landing.
5. `ticket-005` — Milestone 5: runners and worker loop.
6. `ticket-006` — Milestone 6: gate actions and status.
7. `ticket-007` — Milestone 7: phone webpage.
8. `ticket-008` — Milestone 8: end-to-end, parity, capacity.

## Open Checks

- Claude read-only flag behaviour (`--allowedTools` vs `--tools`), milestone 5. Resolved: read-only evaluators use `--tools Read,Grep,Glob` (`spec.md` §5.3).
- Parallel-capacity and memory results on the 1 GB VM, milestone 8.
