# 0005 — Graceful Drain: Plan

One slice, one ticket. It changes no events, replay, run states, or workflow rules, and no protected path.

## Slice 1 — Drain, Status, and Unit (Ticket 1)
1. `internal/store`: `DaemonDrainPath()` (`locks/daemon.draining`).
2. `internal/app` daemon (`spec.md` §3, §4, §7):
   - `draining` flag and `Drain()`, which sets the flag under `d.mu`; `schedule` reads it under `d.mu` before each claim and before taking a slot, and claims nothing while draining.
   - `Run` returns drained when draining with no active runs, checked after each `schedule`.
   - `FinalPass(ctx) error`: reconcile and notify every project without claiming, then wait for the notifications. It returns an error when `LoadSettings` fails. It covers a last `run_ended` written after a poll's reconciliation but before that poll's exit check, and web merges that finish during shutdown.
   - `StartDaemon` removes a leftover marker; `Close` removes the marker before releasing the lock.
3. `internal/app` status (`spec.md` §5): `Daemon` object on `StatusResult`, with the all-projects count of `working`/`validating` runs when draining.
4. `internal/cli`:
   - `up.go` (`spec.md` §2, §7): register only `SIGINT` and `SIGTERM`, on one buffered channel, before `StartDaemon`. One goroutine counts them: the first requests the drain and logs `drain requested; press Ctrl-C or send SIGTERM again to force-stop`; the second logs `force-stop requested` and cancels the `forced` context given to `StartDaemon`, `Run`, `srv.Shutdown`, and the `FinalPass` retry loop. A drain requested during startup is applied with `d.Drain()` before `Run`. After a drain, `srv.Shutdown` has no deadline (cut short only by a force-stop, then `srv.Close`), so in-flight web merges finish before `daemon.lock` is released; then `d.FinalPass` runs until it succeeds, retrying every poll interval, and `gm up` logs `drained; exiting`.
   - `status`: the plain-text daemon line (`1 executing run`, otherwise `runs`).
5. `contrib/systemd/gitomat.service` (`spec.md` §6): `Restart=on-failure`, `RestartSec=1`, `KillMode=mixed`, `TimeoutStopSec=infinity`, no `ExecReload`; its comments explain why each is set. `contrib/README.md`: upgrade with `systemctl --user restart gitomat`, the force-stop command, the journal lines, the note on a daemon that does not drain on `SIGTERM`, the shutdown bound, and the troubleshooting note on the start limit and `reset-failed`.
6. Tests: `spec.md` §8. Update `TestSystemdUnit` and `TestReadmeCoversOperations`.

## Spec Updates
`specs/0001-mvp/spec.md` §1, §2.1, §3.3, §3.5, §6, §6.1, and §8 point to this spec as part of this spec ticket.

## Verification
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. **Foreground**: run `gm up` in a terminal with one run `working`. Ctrl-C prints the force-stop hint and `draining: 1 executing run`; `gm status` shows `daemon: draining, 1 executing run`; `gm run new` still queues a run. Let the run finish: `gm up` prints `drained; exiting` and exits `0`. Repeat, and press Ctrl-C twice: `gm up` exits at once, and the run ends `error` (`interrupted`) at the next start.
3. **Install the unit**: copy it to `~/.config/systemd/user/`, `systemctl --user daemon-reload`, wait until `gm status` shows no `working` or `validating` runs, then `systemctl --user restart gitomat`. `systemctl --user show gitomat -p Restart,KillMode,TimeoutStopUSec` shows `on-failure`, `mixed`, and `infinity`.
4. **Restart-based upgrade**: with one run `working` and one queued, rebuild and install the binary, then `systemctl --user --no-block restart gitomat`.
   - `systemctl --user status gitomat` shows `deactivating`; the step's agent process is still running; `gm status` shows `daemon: draining, 1 executing run`.
   - The working run ends normally and its `run_ended` is notified; `journalctl --user -u gitomat` shows `drain requested`, `drained; exiting`, and the new start.
   - The new daemon claims the queued runs oldest first; no run ends `interrupted`.
5. **Force-stop under `systemd`**: during a busy drain, `kill -TERM "$(systemctl --user show -p MainPID --value gitomat)"` stops `gm up` at once and the start completes.
6. `systemctl --user stop gitomat` with nothing executing stops within about a second, and the service stays stopped.
