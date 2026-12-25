# 0005 — Graceful Drain: Plan

One slice, one ticket. It changes no events, replay, run states, or workflow rules, and no protected path.

## Slice 1 — Drain, Status, and Unit (Ticket 1)
1. `internal/store`: add `DaemonDrainPath()` (`locks/daemon.draining`).
2. `internal/app` daemon (`spec.md` §3, §4, §7):
   - `draining` flag and `Drain()`, which sets the flag under `d.mu`; `schedule` reads it under `d.mu` before each claim and before taking a slot, and claims nothing while draining.
   - `Run` returns drained when draining with no active runs, checked after each `schedule`.
   - `FinalPass(ctx) error`: reconcile and notify every project without claiming, then wait for the notifications. It returns an error when `LoadSettings` fails. It covers a last `run_ended` written after a poll's reconciliation but before that poll's exit check, and web merges that finish during shutdown.
   - `StartDaemon` removes a leftover marker; `Close` removes the marker before releasing the lock.
3. `internal/app` status (`spec.md` §5): `Daemon` object on `StatusResult`, with the all-projects count of `working`/`validating` runs when draining.
4. `internal/cli`:
   - `up.go`: register `SIGUSR1` on a buffered channel, together with `SIGINT`/`SIGTERM`, before `StartDaemon`; call `d.Drain()` once `d` exists. After a drain, call `srv.Shutdown` with no deadline (cut short only by `SIGINT`/`SIGTERM`, then `srv.Close`), so in-flight web merges finish before `daemon.lock` is released. Then call `d.FinalPass` until it succeeds, retrying every poll interval and giving up on `SIGINT`/`SIGTERM`, and log `drained; exiting`.
   - `status`: the plain-text daemon line (`1 executing run`, otherwise `runs`).
5. `contrib/systemd/gitomat.service`: `Restart=always`, `RestartSec=1`, `ExecReload=/bin/kill -USR1 $MAINPID`. `contrib/README.md`: the reload-based upgrade (`spec.md` §6), the one-time migration restart (`spec.md` §6.1), how to confirm a reload by `MainPID` or the journal, and a troubleshooting note on the start limit and `reset-failed`.
6. Tests: `spec.md` §8. Update `TestSystemdUnit`.

## Spec Updates
`specs/0001-mvp/spec.md` §1, §2.1, §3.3, §6, §6.1, and §8 point to this spec as part of this spec ticket.

## Verification
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. **One-time migration** (`spec.md` §6.1). The running daemon predates `SIGUSR1` handling, so `reload` cannot be tested against it. Install the new binary, copy the new unit, `systemctl --user daemon-reload`, wait until `gm status` shows no `working`/`validating` runs, then `systemctl --user restart gitomat`. `systemctl --user show gitomat -p ExecReload,Restart` shows the new settings.
3. **Reload-based upgrade**, now that a drain-capable daemon is running: with one run `working` and one queued, rebuild and install the binary, then `systemctl --user reload gitomat`.
   - `gm status` shows `daemon: draining, 1 executing run`; `gm run new` still queues a run.
   - The working run ends normally and its `run_ended` is notified; `journalctl --user -u gitomat` shows `drained; exiting` and a restart about 1 s later.
   - The new daemon claims the queued runs oldest first; no run ends `interrupted`.
4. `systemctl --user reload gitomat` with nothing executing restarts within about 1 s; `systemctl --user show gitomat -p MainPID` reports a new PID.
5. `systemctl --user stop gitomat` stops the service and it stays stopped.
