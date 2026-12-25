# 0005 — Graceful Drain: Intent

## Problem
To upgrade `~/.local/bin/gm`, the operator must restart `gitomat.service`. A restart stops `gm up` with `SIGTERM`, which kills every running step; those runs end in `error` (`interrupted`) and need a manual `gm run resume`. The only way to avoid that today is to wait until every project happens to be idle, which on a busy factory may never happen.

## Goal
1. **One command upgrades `gm` without losing work**: install the new binary, then `systemctl --user reload gitomat.service`.
2. **Drain on `SIGUSR1`**: `gm up` stops starting new runs, lets the runs it is executing finish, and exits `0` the moment none are left. `systemd` (`Restart=always`) starts the new binary, which picks up the queued runs in FIFO order.
3. **Nothing changes for callers**: `gm run new` (and every other action) keeps working while the daemon drains. New runs simply wait in the queue on disk, which already survives restarts.
4. **Visible**: `gm status` and `gm status --json` show that the daemon is draining and how many runs it is still executing.

## Non-Goals
- Rejecting or delaying `gm run new` or any other action while draining.
- New webhook events (no "run declined", no "daemon ready").
- Self-`exec`, a supervisor of our own, or handing work to the new process. `systemd` restarts `gm up`.
- A drain timeout. A long step keeps the old daemon alive; `systemctl --user restart` is still the way to force it.
- Cancelling a drain. Once draining, the daemon exits when idle.
- A draining indicator in the web UI.
