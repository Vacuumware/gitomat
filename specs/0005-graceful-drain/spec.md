# 0005 — Graceful Drain: Specification

Technical specification for `intent.md`. It amends `specs/0001-mvp/spec.md` (0001) §1 (service), §2.1, §3.3, §3.5, §6 (`gm up`, `gm status`), §6.1, and §8. Everything else in 0001 still applies.

## 1. Terms

- **Executing run**: a run that this `gm up` process has claimed and is executing, i.e. a run held in the daemon's in-memory `active` set (state `working` or `validating`). While a daemon is alive, every `working` or `validating` run on disk is one of its executing runs, because startup reconciliation ends any left over from an earlier process (0001 §3.5).
- **Draining**: the mode a running `gm up` enters on its first `SIGINT` or `SIGTERM`. It never leaves it; it exits instead.
- **Force-stop**: stopping at once. Running steps are killed (`SIGTERM` to the step's process group, `kill_grace`, then `SIGKILL`, 0001 §5.1), the web server is closed, and the killed runs end in `error` (`interrupted`) at the next start (0001 §3.5).

## 2. Signals (amends 0001 §6, `gm up`)

`gm up` handles exactly two signals, `SIGINT` and `SIGTERM`, and treats them alike. It counts them over the life of the process:

| Signal | Effect |
|---|---|
| First `SIGINT` or `SIGTERM` | Enter draining mode (§3). |
| Second `SIGINT` or `SIGTERM` | Force-stop (§1), at any point after the first and with no time window: during startup, while runs execute, while waiting for web requests, or while retrying the final pass. |

Later signals change nothing. Both ways out exit `0`.

- `gm up` registers `SIGINT` and `SIGTERM` (`signal.Notify`) **before** `StartDaemon`, so a signal never kills the process during startup reconciliation. A first signal that arrives during startup is remembered, and the drain starts as soon as `StartDaemon` returns, before the first poll claims anything. A second signal during startup cancels the context passed to `StartDaemon`; `gm up` then force-stops as soon as `StartDaemon` returns.
- On the first signal, `gm up` logs at once to stderr:

  ```text
  drain requested; press Ctrl-C or send SIGTERM again to force-stop
  ```

  On the second, it logs `force-stop requested` before it stops.
- Steps run in their own process groups (0001 §5.1), so Ctrl-C in a terminal reaches only `gm up`, never the agent processes it is waiting for.
- Signals stay registered until `gm up` returns, so a late signal never kills it mid-cleanup.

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
2. Shuts the HTTP server down gracefully with `http.Server.Shutdown`, **with no deadline**. The server stops accepting connections, closes idle ones, and waits until every request in flight has returned. Shutdown does not cancel request contexts, so a web merge that is landing (0001 §4.6) runs to completion inside the old process. Only a force-stop (§2) cuts this wait short: the server is then closed at once (`srv.Close`).
3. Runs one **final pass**: it reconciles every project and sends the notifications reconciliation calls for, exactly like a poll, but claims nothing. It then waits for those notification commands to exit.
4. Removes the drain marker, then releases `daemon.lock`. The lock is held until every request has returned and the final pass is done, so the new daemon (which retries `daemon.lock` at startup) never reconciles a run that the old process is still landing.
5. Logs `drained; exiting` and exits `0`.

A finishing run wakes the loop (as today), so the exit follows within one poll of the last executing run ending.

**Why the final pass**: a poll's reconciliation can read a project just before a worker writes `run_ended` for that project's run and leaves the `active` set. The same poll's exit check then sees an empty set. Without another pass, the old daemon would exit without notifying that run, and the new daemon would treat it as history (0001 §2.3). The final pass starts only after the `active` set is empty and the web server has stopped, so no worker and no web request of this process can change a run after it. Every run that ends, or is merged through the web UI, in the old process is therefore notified by it, including the last one. A CLI merge runs in its own process; if it lands in the ~1 s gap between daemons it is not notified, as today.

**Final pass and invalid config**: the final pass loads `config.yaml` like every poll. If `LoadSettings` fails, `gm up` logs the error (as a poll does) and retries the final pass every poll interval, still holding `daemon.lock` and the marker, until it succeeds or a force-stop (§2) arrives. It never exits drained without a successful final pass. A force-stop at that point removes the marker, releases the lock, and exits `0`. Changes not yet notified are lost, as on any force-stop.

**Merging runs** do not hold up the poll loop. A merge is executed by the CLI process or web request that asked for it (0001 §4.6), never by a daemon slot:
- A CLI merge finishes in its own process whatever the daemon does.
- A web merge in flight finishes before `gm up` exits (step 2 above), and the final pass (step 3) notifies its `merged`. If a force-stop interrupts it, the run is left `merging` with its `land_requested` recorded, and the next daemon's reconciliation resolves or retries the landing (0001 §3.5).
- A run already left `merging` with an unresolved landing (`land_pending`) and no request in flight is retried by the next daemon's reconciliation. Waiting for it could keep the old daemon alive forever.

**Not under `systemd`**: a foreground `gm up` that drains simply exits `0`. Nothing restarts it.

## 4. Drain Marker (amends 0001 §2.1)

```text
~/.local/state/gitomat/
└── locks/
    ├── daemon.lock
    └── daemon.draining             # exists while the gm up holding daemon.lock is draining
```

- An empty file, created when draining starts and removed by `gm up` before it releases `daemon.lock`, on every exit path (drained, force-stop).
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

`contrib/systemd/gitomat.service` has these `[Service]` lines, with `Type=simple` and the explicit `PATH` of 0001 §1, and no `ExecReload`:

```ini
ExecStart=%h/.local/bin/gm up
Restart=on-failure
RestartSec=1
KillMode=mixed
TimeoutStopSec=infinity
```

- **Stop drains**: `systemctl --user stop gitomat` sends `SIGTERM` to `gm up`, which drains (§3) and exits `0`. The service stays stopped.
- **Restart upgrades**: `systemctl --user restart gitomat` is that stop followed by a start, so executing runs finish on the old binary and the new binary starts once they have. `restart` blocks until the drain ends; `systemctl --user --no-block restart gitomat` returns at once. `systemctl --user status gitomat` (`deactivating`) and `gm status` show the drain's progress.
- **`Restart=on-failure`** restarts `gm up` after a crash or a non-zero exit, and never after its exit `0` from a drain or a force-stop.
- **`TimeoutStopSec=infinity`**: a drain may take as long as the longest step (or web merge), so `systemd` never kills `gm up` mid-drain.
- **`KillMode=mixed`**: on stop, `systemd` sends `SIGTERM` to the main process only, so executing steps keep running through the drain. Once `gm up` has exited, any process left in the unit's cgroup is killed with `SIGKILL`. `KillMode=control-group` would send `SIGTERM` to every step at once and defeat the drain.
- **Force-stop under `systemd`**: a second `systemctl stop` joins the stop already in progress and sends no signal. The operator sends the second `SIGTERM` to the main process directly:

  ```sh
  kill -TERM "$(systemctl --user show -p MainPID --value gitomat)"
  ```

  `systemctl --user kill gitomat` is not used for this: by default it signals every process in the cgroup, including the steps.
- **Start limit**: `RestartSec=1` with `Restart=on-failure` means a daemon that fails at startup (invalid config, port in use) reaches `systemd`'s default start limit (5 starts in 10 s) within seconds and the unit is left `failed`. This is intended: it stops a crash loop. After fixing the cause, run `systemctl --user reset-failed gitomat` and `systemctl --user start gitomat`.
- **System shutdown**: the user manager's own stop timeout (`user@.service`) bounds a stop during shutdown or reboot, whatever `TimeoutStopSec` says. Runs still executing when it expires are killed and end `error` (`interrupted`) at the next start.

`contrib/README.md` "Upgrading `gm`" reads:

```sh
go build -o ~/.local/bin/gm.new ./cmd/gm
~/.local/bin/gm.new version
mv ~/.local/bin/gm.new ~/.local/bin/gm
systemctl --user restart gitomat    # drain, exit, and start the new binary
```

and explains:
- Executing runs finish on the old binary; queued runs, including any created during the drain, start on the new one in FIFO order. `gm run new` and every other action keep working during the drain.
- There is no drain timeout. The force-stop command above stops waiting; it interrupts executing runs (they end `error`/`interrupted` and can be resumed).
- The journal (`journalctl --user -u gitomat`) shows `drain requested`, `draining: …`, and `drained; exiting`.
- After editing the installed unit file, run `systemctl --user daemon-reload` once.
- A running daemon that does not drain on `SIGTERM` (the journal shows no `drain requested` line after a stop) stops at once. To restart such a daemon without interrupting runs, wait until `gm status` shows no `working` or `validating` runs first.
- A troubleshooting note covers the start limit and `reset-failed` (above).

**Startup of the new daemon** needs no new code: startup reconciliation keeps `waiting` runs queued (0001 §3.5), and the scheduler claims them FIFO by `run_queued` timestamp (0001 §3.3). Runs that ended during the drain were already notified by the old daemon; changes made in the gap between processes are not notified (0001 §2.3, "history").

## 7. Code Shape

- `internal/app`: `Daemon` gains a `draining` flag under `d.mu` and a `Drain()` method (idempotent; sets the flag under `d.mu`, writes the marker, logs, wakes). `schedule` reconciles as today; before each claim, and before taking a slot, it reads `draining` under `d.mu` and stops claiming if it is set. No claim begins after `Drain()` returns; a claim that had already passed the check simply becomes an executing run that the drain waits for. `Run` returns when `ctx` is cancelled or, checked after each `schedule` call, when draining with an empty `active` set, and reports which (e.g. `Run(ctx) (drained bool)`). `FinalPass(ctx) error` performs the final pass of §3: the reconcile-and-notify half of `schedule`, without claiming. It waits for its notifications and returns an error when `LoadSettings` fails, so the caller can retry. `Close` removes the marker before releasing the lock. `StartDaemon` removes a leftover marker after taking the lock.
- `internal/app` status: one helper counts `working`/`validating` runs across all projects; `Status` fills `Daemon`. No status logic lives in the CLI.
- `internal/cli` (`up.go`): before `StartDaemon`, registers `SIGINT` and `SIGTERM` on one buffered channel and starts one goroutine that counts them (§2). The first closes a `drainRequested` channel and logs the hint; the second logs `force-stop requested` and cancels a `forced` context derived from the invocation context. `StartDaemon` receives `forced`; `Run` receives a child of it that a failing web server also cancels. Once `d` exists, `drainRequested` is forwarded to `d.Drain()`; if it is already closed, `Drain()` is called before `Run`, so the first poll claims nothing. After a drained `Run`, calls `srv.Shutdown(forced)` (not cancelled by the server's own exit), falling back to `srv.Close` if `forced` is cancelled. It then calls `d.FinalPass` until it succeeds, waiting one poll interval between attempts and giving up when `forced` is cancelled, and finally calls `d.Close()`. After a force-stop, calls `srv.Close`. Both exit `0`. No other signal is registered. Text output adds the daemon line of §5.

## 8. Tests

1. **Drain with active and queued runs** (`internal/app`, fake runner whose step blocks until released): start the daemon with run A claimed and `working`; call `Drain()`; queue run B with `RunNew`; over several polls B stays `waiting`, `Run` has not returned, and the marker exists. Once A is observed `working` on disk, `Status` reports `draining: true, executing_runs: 1`. (A claimed run reaches `working` only with its first step event, so the test must not check `Status` before then.) Release A: A ends normally (`passed`), `Run` returns drained, and after `FinalPass` the configured notify command has recorded A's `run_ended` exactly once. After `Close` the marker is gone and `daemon.lock` is free.
2. **Restart picks up the queue**: a new `StartDaemon` on the same state directory after test 1 leaves B `waiting` through startup and then claims it; with two queued runs and one slot, the older is claimed first.
3. **Last run ends during the exit poll** (`internal/app`): a test hook makes the worker write A's `run_ended` and leave the `active` set after that poll's reconciliation has read A's project but before the poll's exit check. `Run` returns drained before A is notified; `FinalPass` then records A's `run_ended` exactly once.
4. **Invalid config during the final pass**: with `config.yaml` made invalid after the drain starts, `FinalPass` returns an error and the marker and `daemon.lock` stay. After the config is fixed, `FinalPass` succeeds and notifies.
5. **Idle drain**: `Drain()` on a daemon with no executing runs makes `Run` return within one poll; waiting runs stay `waiting`.
6. **Stop still works while draining**: `gm run stop` on the executing run kills its step; the drain then completes.
7. **Force-stop during drain**: cancelling `ctx` while draining kills the step (the run ends `error`/`interrupted` at the next start) and `Close` removes the marker.
8. **Stale marker**: a marker without a live daemon reports `draining: false`; `StartDaemon` removes it.
9. **Status**: `--json` carries `daemon` with all three fields; the plain-text line appears only while draining and reads `1 executing run` or `2 executing runs`; `gm status <project>` counts executing runs of other projects too.
10. **CLI drain** (`internal/cli`, test helper subprocess running `gm up` on a random port): one `SIGTERM` makes it exit `0` with `drain requested; press Ctrl-C or send SIGTERM again to force-stop` and then `drained; exiting` on stderr. One `SIGINT` does the same.
11. **CLI force-stop** (same helper, fake runner whose step blocks): with a run executing, a first `SIGINT` logs the hint, and `gm up` keeps running and holds `daemon.lock` for longer than one poll. A second signal, `SIGTERM` (so the two kinds count together), logs `force-stop requested` and kills the step's process group; `gm up` exits `0` without `drained; exiting`, the marker is gone, and the next start ends the run `error` (`interrupted`).
12. **Signal during startup** (same helper, a test hook that blocks startup reconciliation): one `SIGTERM` sent while startup is blocked does not kill the process; once startup is released, `gm up` drains without claiming the `waiting` run and exits `0` with `drained; exiting`. With two signals sent while startup is blocked, `gm up` exits `0` without draining, and the run is still `waiting`.
13. **Web merge outlives the drain** (`internal/cli`, same helper): with a run ready to merge, the test holds the project's `branch.lock`, posts **Merge** through the web UI, then sends `SIGTERM`. The daemon has no executing runs, yet `gm up` keeps running and `daemon.lock` stays held for as long as the merge is blocked; the test holds `branch.lock` for longer than one poll after the drain would otherwise have exited, so no fixed shutdown deadline can pass it. Releasing `branch.lock` lets the request return; the run is `merged`, the final pass notifies its `merged`, and `gm up` then exits `0` with `drained; exiting`.
14. **Unit file** (`contrib/contrib_test.go`): `Restart=on-failure`, `RestartSec=1`, `KillMode=mixed`, `TimeoutStopSec=infinity`, and no `ExecReload` key. The README covers `systemctl --user restart gitomat` for upgrades, the force-stop command (`kill -TERM` of `MainPID`), and `reset-failed`, and mentions neither `SIGUSR1` nor `systemctl --user reload gitomat`.
