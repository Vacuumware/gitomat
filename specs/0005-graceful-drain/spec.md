# 0005 — Graceful Drain: Specification

Technical specification for `intent.md`. It amends `specs/0001-mvp/spec.md` (0001) §1 (service), §2.1, §3.3, §6 (`gm up`, `gm status`), §6.1, and §8. Everything else in 0001 still applies.

## 1. Terms

- **Executing run**: a run that this `gm up` process has claimed and is executing, i.e. a run held in the daemon's in-memory `active` set (state `working` or `validating`). While a daemon is alive, every `working` or `validating` run on disk is one of its executing runs, because startup reconciliation ends any left over from an earlier process (0001 §3.5).
- **Draining**: the mode a running `gm up` enters on `SIGUSR1`. It never leaves it; it exits instead.

## 2. Signals (amends 0001 §6, `gm up`)

| Signal | Effect |
|---|---|
| `SIGINT`, `SIGTERM` | Unchanged: stop now. Running steps are killed and their runs end in `error` (`interrupted`) at the next start. This also applies while draining. |
| `SIGUSR1` | Enter draining mode (§3). A second `SIGUSR1` while draining does nothing. |

- `gm up` registers all three signals before `StartDaemon`, when no daemon exists yet to drain. `SIGUSR1` is delivered on its own buffered channel (`signal.Notify`, capacity 1), which `gm up` reads only after `StartDaemon` has returned. A `SIGUSR1` that arrives during startup reconciliation therefore waits in the channel and starts the drain as soon as the daemon exists.

## 3. Draining Mode

On entering draining mode, `gm up`:
1. Creates the drain marker `locks/daemon.draining` (§4) and logs one line to stderr: `draining: <n> executing runs`, singular for 1 (`draining: 1 executing run`).
2. Wakes the daemon loop, so a daemon with no executing runs exits at once.

While draining, `gm up`:
- **Does not claim** any `waiting` run. Runs queued before or during the drain, resumed runs, and revision/update child runs all stay `waiting` on disk.
- **Finishes every executing run** exactly as outside a drain: its remaining steps, checks, retries, and `run_ended`. A run executes all of its steps under its single claim (0001 §3.3), so it finishes completely and never stops half-way between steps.
- **Keeps everything else running**: the poll loop, reconciliation on every poll (including retrying unresolved landings), notifications, stop propagation (`gm run stop` still kills a running step), and the web UI and its actions.
- **Accepts all CLI and web actions unchanged**. `gm run new` queues a `waiting` run and exits `0` as always; no caller needs to know about the drain.

**Exit**: the daemon checks for the end of the drain once per poll, after that poll's `schedule`. When the daemon is draining and its `active` set is empty, `gm up`:
1. Stops the poll loop. Like a normal stop, it waits for notification commands already in flight (each is bounded by its `timeout`, 0001 §2.3).
2. Shuts the HTTP server down gracefully with `http.Server.Shutdown`, **with no deadline**. The server stops accepting connections, closes idle ones, and waits until every request in flight has returned. Shutdown does not cancel request contexts, so a web merge that is landing (0001 §4.6) runs to completion inside the old process. Only `SIGINT`/`SIGTERM` cuts this wait short: the server is then closed at once (`srv.Close`), as on a normal stop (§2).
3. Runs one **final pass**: it reconciles every project and sends the notifications reconciliation calls for, exactly like a poll, but claims nothing. It then waits for those notification commands to exit.
4. Removes the drain marker, then releases `daemon.lock`. The lock is held until every request has returned and the final pass is done, so the new daemon (which retries `daemon.lock` at startup) never reconciles a run that the old process is still landing.
5. Logs `drained; exiting` and exits `0`.

A finishing run wakes the loop (as today), so the exit follows within one poll of the last executing run ending.

**Why the final pass**: a poll's reconciliation can read a project just before a worker writes `run_ended` for that project's run and leaves the `active` set. The same poll's exit check then sees an empty set. Without another pass, the old daemon would exit without notifying that run, and the new daemon would treat it as history (0001 §2.3). The final pass starts only after the `active` set is empty and the web server has stopped, so no worker and no web request of this process can change a run after it. Every run that ends, or is merged through the web UI, in the old process is therefore notified by it, including the last one. A CLI merge runs in its own process; if it lands in the ~1 s gap between daemons it is not notified, as today.

**Final pass and invalid config**: the final pass loads `config.yaml` like every poll. If `LoadSettings` fails, `gm up` logs the error (as a poll does) and retries the final pass every poll interval, still holding `daemon.lock` and the marker, until it succeeds or `SIGINT`/`SIGTERM` arrives. It never exits drained without a successful final pass. A `SIGINT`/`SIGTERM` at that point stops as usual (§2): it removes the marker, releases the lock, and exits `0`. Changes not yet notified are lost, as on any stop.

**Merging runs** do not hold up the poll loop. A merge is executed by the CLI process or web request that asked for it (0001 §4.6), never by a daemon slot:
- A CLI merge finishes in its own process whatever the daemon does.
- A web merge in flight finishes before `gm up` exits (step 2 above), and the final pass (step 3) notifies its `merged`. If `SIGINT`/`SIGTERM` interrupts it, the run is left `merging` with its `land_requested` recorded, and the next daemon's reconciliation resolves or retries the landing (0001 §3.5).
- A run already left `merging` with an unresolved landing (`land_pending`) and no request in flight is retried by the next daemon's reconciliation. Waiting for it could keep the old daemon alive forever.

**Not under `systemd`**: a foreground `gm up` that drains simply exits `0`. Nothing restarts it.

## 4. Drain Marker (amends 0001 §2.1)

```text
~/.local/state/gitomat/
└── locks/
    ├── daemon.lock
    └── daemon.draining             # exists while the gm up holding daemon.lock is draining
```

- An empty file, created when draining starts and removed by `gm up` before it releases `daemon.lock`, on every exit path (drained, `SIGINT`/`SIGTERM`).
- `gm up` also removes a leftover marker right after acquiring `daemon.lock` at startup, so a marker left by a crashed process never makes the new daemon look like it is draining.
- The marker means "draining" only while a daemon is alive (`daemon.lock` held). Readers check both; a marker without a live daemon is ignored.
- `locks/` is already ignored by the state directory's `.gitignore`.
- `internal/store` adds `DaemonDrainPath()` next to `DaemonLockPath()`.

## 5. Status (amends 0001 §6 `gm status` and §6.1)

`app.Status` adds one `daemon` object to its result, used by both the CLI and `--json`:

```json
{"projects": [...], "overall": {...}, "daemon": {"running": true, "draining": true, "executing_runs": 2}}
```

- `running`: a `gm up` holds `daemon.lock` (the existing liveness check).
- `draining`: `running` and the drain marker exists.
- `executing_runs`: when `draining`, the number of runs in state `working` or `validating` across **all** registered projects, even when `gm status <project>` scopes the listing to one project; otherwise `0`. It is derived from the run logs like every other state, so `gm status` needs nothing from the daemon but the marker. A project or run that cannot be read is not counted (it is already reported in `problems`).
- `gm status <project>/<run-id>` is unchanged.

Plain text: when draining, `gm status` and `gm status <project>` print one line before the projects:

```text
daemon: draining, 2 executing runs (exits when 0; queued runs start after restart)
```

A count of 1 uses the singular (`1 executing run`); every other count uses `runs`. Nothing is printed when the daemon is running normally or not running, so existing output is unchanged.

## 6. Systemd Unit and Upgrades (amends 0001 §1)

`contrib/systemd/gitomat.service` changes:

```ini
ExecStart=%h/.local/bin/gm up
ExecReload=/bin/kill -USR1 $MAINPID
Restart=always
RestartSec=1
```

- `Restart=always` restarts `gm up` after its clean exit `0` from a drain. `systemctl --user stop` still stops it for good: `systemd` never restarts a unit stopped on request.
- `ExecReload` only sends the signal; `systemctl --user reload` returns at once, and the drain proceeds in the background. `systemctl --user status gitomat` and `gm status` show its progress.
- `KillMode=control-group` and `TimeoutStopSec=30` are unchanged: they govern `stop`/`restart`, not the drain.
- Because a drain may take as long as the longest step (or web merge), the unit has no drain timeout; `systemctl --user restart gitomat` remains the forced path.
- `RestartSec=1` with `Restart=always` means a daemon that fails at startup (invalid config, port in use) reaches `systemd`'s default start limit (5 starts in 10 s) within seconds and the unit is left `failed`. This is intended: it stops a crash loop. After fixing the cause, run `systemctl --user reset-failed gitomat` and `systemctl --user start gitomat`. A drain causes one restart, so it never approaches the limit.

`contrib/README.md` "Upgrading `gm`" becomes:

```sh
go build -o ~/.local/bin/gm.new ./cmd/gm
~/.local/bin/gm.new version
mv ~/.local/bin/gm.new ~/.local/bin/gm
systemctl --user reload gitomat     # drain, exit, and restart on the new binary
```

and explains: executing runs finish on the old binary; queued runs (including any created during the drain) start on the new one in FIFO order; `restart` instead of `reload` interrupts executing runs as before. After editing the installed unit file, run `systemctl --user daemon-reload` once. A troubleshooting note covers the start limit and `reset-failed` (above).

### 6.1 First Upgrade to a Drain-Capable `gm`

The reload-based upgrade needs the **running** daemon to handle `SIGUSR1` and the **loaded** unit to have `ExecReload` and `Restart=always`. A daemon built before this spec does neither: `gm up` registers only `SIGINT` and `SIGTERM`, and a Go program ignores other signals it has not registered, so `reload` does nothing. Installing a new binary or unit file and running `daemon-reload` leaves that old process running.

`contrib/README.md` therefore describes a one-time migration, separate from later upgrades:
1. Install the new binary (as above) and copy the new unit to `~/.config/systemd/user/gitomat.service`.
2. `systemctl --user daemon-reload`.
3. Wait until `gm status` shows no `working` or `validating` runs, then `systemctl --user restart gitomat`. A restart while runs execute interrupts them as before (they end `error`/`interrupted` and can be resumed).

From then on, every upgrade is the reload sequence above. The README says so and explains how to confirm that a `reload` took effect. A missing `draining` line in `gm status` proves nothing, because an idle daemon drains and restarts within about a second, before the operator can look. Instead:
- Compare `systemctl --user show gitomat -p MainPID` before and after the reload. A new PID means the daemon drained and restarted; after a busy drain, the PID changes once the executing runs finish.
- `journalctl --user -u gitomat` shows `draining: …`, `drained; exiting`, and the restart.

If the journal shows no `draining:` line after a reload, the running daemon predates this spec and needs the one-time migration above.

**Startup of the new daemon** needs no new code: startup reconciliation keeps `waiting` runs queued (0001 §3.5), and the scheduler claims them FIFO by `run_queued` timestamp (0001 §3.3). Runs that ended during the drain were already notified by the old daemon; changes made in the ~1 s gap between processes are not notified (0001 §2.3, "history").

## 7. Code Shape

- `internal/app`: `Daemon` gains a `draining` flag under `d.mu` and a `Drain()` method (idempotent; sets the flag under `d.mu`, writes the marker, logs, wakes). `schedule` reconciles as today; before each claim, and before taking a slot, it reads `draining` under `d.mu` and stops claiming if it is set. No claim begins after `Drain()` returns; a claim that had already passed the check simply becomes an executing run that the drain waits for. `Run` returns when `ctx` is cancelled or, checked after each `schedule` call, when draining with an empty `active` set, and reports which (e.g. `Run(ctx) (drained bool)`). `FinalPass(ctx) error` performs the final pass of §3: the reconcile-and-notify half of `schedule`, without claiming. It waits for its notifications and returns an error when `LoadSettings` fails, so the caller can retry. `Close` removes the marker before releasing the lock. `StartDaemon` removes a leftover marker after taking the lock.
- `internal/app` status: one helper counts `working`/`validating` runs across all projects; `Status` fills `Daemon`. No status logic lives in the CLI.
- `internal/cli` (`up.go`): registers `SIGUSR1` on a buffered channel before `StartDaemon` (§2) and forwards it to `d.Drain()` once `d` exists. After a drained `Run`, calls `srv.Shutdown` with a context that is cancelled only by `SIGINT`/`SIGTERM` (not by the server's own exit), falling back to `srv.Close` if it is. It then calls `d.FinalPass` until it succeeds, waiting one poll interval between attempts and giving up on `SIGINT`/`SIGTERM`, and finally calls `d.Close()`. After a signalled stop, keeps `srv.Close`. Both exit `0`. Text output adds the daemon line of §5.

## 8. Tests

1. **Drain with active and queued runs** (`internal/app`, fake runner whose step blocks until released): start the daemon with run A claimed and `working`; call `Drain()`; queue run B with `RunNew`; over several polls B stays `waiting`, `Run` has not returned, and the marker exists. Once A is observed `working` on disk, `Status` reports `draining: true, executing_runs: 1`. (A claimed run reaches `working` only with its first step event, so the test must not check `Status` before then.) Release A: A ends normally (`passed`), `Run` returns drained, and after `FinalPass` the configured notify command has recorded A's `run_ended` exactly once. After `Close` the marker is gone and `daemon.lock` is free.
2. **Restart picks up the queue**: a new `StartDaemon` on the same state directory after test 1 leaves B `waiting` through startup and then claims it; with two queued runs and one slot, the older is claimed first.
3. **Last run ends during the exit poll** (`internal/app`): a test hook makes the worker write A's `run_ended` and leave the `active` set after that poll's reconciliation has read A's project but before the poll's exit check. `Run` returns drained before A is notified; `FinalPass` then records A's `run_ended` exactly once.
4. **Invalid config during the final pass**: with `config.yaml` made invalid after the drain starts, `FinalPass` returns an error and the marker and `daemon.lock` stay. After the config is fixed, `FinalPass` succeeds and notifies.
5. **Idle drain**: `Drain()` on a daemon with no executing runs makes `Run` return within one poll; waiting runs stay `waiting`.
6. **Stop still works while draining**: `gm run stop` on the executing run kills its step; the drain then completes.
7. **SIGTERM during drain**: cancelling `ctx` while draining kills the step as today (run ends `error`/`interrupted` at next start) and removes the marker.
8. **Stale marker**: a marker without a live daemon reports `draining: false`; `StartDaemon` removes it.
9. **Status**: `--json` carries `daemon` with all three fields; the plain-text line appears only while draining and reads `1 executing run` or `2 executing runs`; `gm status <project>` counts executing runs of other projects too.
10. **CLI signal** (`internal/cli`): `gm up` on a random port, `SIGUSR1` sent to the process (test helper subprocess), exits `0` with `drained; exiting` on stderr.
11. **Web merge outlives the drain** (`internal/cli`, same helper): with a run ready to merge, the test holds the project's `branch.lock`, posts **Merge** through the web UI, then sends `SIGUSR1`. The daemon has no executing runs, yet `gm up` keeps running and `daemon.lock` stays held for as long as the merge is blocked; the test holds `branch.lock` for longer than one poll after the drain would otherwise have exited, so no fixed shutdown deadline can pass it. Releasing `branch.lock` lets the request return; the run is `merged`, the final pass notifies its `merged`, and `gm up` then exits `0` with `drained; exiting`.
12. **Unit file** (`contrib/contrib_test.go`): `Restart=always`, `RestartSec=1`, `ExecReload=/bin/kill -USR1 $MAINPID`; the README covers `systemctl --user reload gitomat`, the one-time migration restart (§6.1), confirming a reload by `MainPID` or journal, and `reset-failed`.
