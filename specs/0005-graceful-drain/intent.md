# 0005 — Graceful Drain: Intent

## Problem
To upgrade `~/.local/bin/gm`, the operator restarts `gitomat.service`. A stop that kills every running step makes those runs end in `error` (`interrupted`) and need a manual `gm run resume`. Waiting until every project happens to be idle is no answer: on a busy factory that may never happen.

## Goal
1. **The usual stop never loses work**: the first `SIGINT` (Ctrl-C) or `SIGTERM` makes `gm up` drain. It stops starting new runs, lets the runs it is executing finish, and exits `0` the moment none are left.
2. **One command upgrades `gm`**: install the new binary, then `systemctl --user restart gitomat`. The stop drains; `systemd` then starts the new binary, which picks up the queued runs in FIFO order. `systemctl --user stop gitomat` drains the same way and leaves the service stopped.
3. **An explicit way to stop now**: a second `SIGINT` or `SIGTERM` while draining stops `gm up` at once. When the drain starts, `gm up` says so on stderr.
4. **Nothing changes for callers**: `gm run new` (and every other action) keeps working while the daemon drains. New runs simply wait in the queue on disk, which survives restarts.
5. **Visible**: `gm status` and `gm status --json` show that the daemon is draining and how many runs it is still executing.

## Non-Goals
- Rejecting or delaying `gm run new` or any other action while draining.
- New webhook events (no "run declined", no "daemon ready").
- Self-`exec`, a supervisor of our own, or handing work to the new process. `systemd` restarts `gm up`.
- A drain timeout. A long step keeps the old daemon alive; a second signal is the way to force it.
- Other signals (`SIGUSR1`, `SIGHUP`) or a reload action.
- Cancelling a drain. Once draining, the daemon exits when idle.
- A draining indicator in the web UI.
