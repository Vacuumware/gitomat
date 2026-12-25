# Roadmap

Work planned after v0.2.

Ticket titles that start with "[v0.2]" stay as they are. This file says
which version each deferred ticket now belongs to.

## Next version after v0.2

The version number for this release is not decided yet.

Moved out of v0.2:

- gitomat/008: Add depends_on for tickets
- gitomat/009: Optional zero-JS theme toggle and companion JSON Schemas
- gitomat/013: Release packaging and optional Git CI release workflow
- gitomat/061: Major review findings fail a check, with a configurable
  severity threshold

## v0.3

Planned directions. Each one gets its own spec before any code.

### Portable container and bootstrap script

- One OCI container, built from a `Containerfile` for Docker or Podman.
  It holds `gm`, `git`, the agent CLIs, and optionally headless
  Chromium.
- The host bind-mounts the state folder (`~/.local/state/gitomat`), the
  repos, and the CLI login folders (`~/.claude`, `~/.codex`).
- A small host bootstrap script installs a container runtime and
  Tailscale, then runs the one-time interactive device login inside the
  container.
- Goal: moving Gitomat to another box is trivial.

### Controller and worker mode (later phase)

- The same container runs as either a controller or a worker.
- The controller owns config, the web UI, `events.jsonl`, and merges.
- Workers hold no state. They add compute across boxes.
- Keep it simple: no capability advertising at first.
- How workers send back diffs or commits, verdicts, and artifacts is
  left open for a future spec.
