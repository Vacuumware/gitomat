# contrib

## Service: `systemd/gitomat.service`

A reference `systemd --user` unit that keeps `gm up` running. It expects `gm`
at `~/.local/bin/gm`; edit `ExecStart` if yours lives elsewhere. The user
manager does not read your shell profile, so `git`, `claude`, and `codex` must
be on the unit's `PATH` too. Add their directories to it (`command -v claude`
shows where one is). The unit sets no other environment; add
`Environment=GM_LISTEN=...` or `GM_STATE_DIR=...` lines if you need them.

```sh
mkdir -p ~/.config/systemd/user
cp contrib/systemd/gitomat.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now gitomat
```

User services stop when your last session ends. To keep `gm up` running after
you log out and start it at boot, enable lingering once:

```sh
loginctl enable-linger "$USER"
```

Logs (`gm up` writes to stderr, which goes to the journal):

```sh
systemctl --user status gitomat
journalctl --user -u gitomat -f
```

On stop, `gm up` sends running steps `SIGTERM`, waits up to `kill_grace`
(default 10s), then kills them; any processes left over are removed with the
service's cgroup. Keep `TimeoutStopSec` above `kill_grace`. Runs interrupted by
a stop or restart end in state `error` (`interrupted`) on the next start, with
their worktrees kept; resume them from the Web UI or with `gm run resume`.

### Upgrading `gm`

Build the new binary next to the old one, rename it into place, and reload.
`mv` within one filesystem is atomic, so the path never holds a partial binary,
and the running process keeps its old copy until it exits:

```sh
go build -o ~/.local/bin/gm.new ./cmd/gm
~/.local/bin/gm.new version
mv ~/.local/bin/gm.new ~/.local/bin/gm
systemctl --user reload gitomat     # drain, exit, and restart on the new binary
```

`reload` sends `gm up` `SIGUSR1` and returns at once. `gm up` then drains: it
starts no new runs, lets the runs it is executing finish on the old binary
(including their notifications), waits for web requests in flight such as a
merge, and exits `0`. `Restart=always` starts the new binary about a second
later, and it starts the queued runs, including any created during the drain,
oldest first. `gm run new` and every other action keep working while the
daemon drains; `gm status` shows `daemon: draining, N executing runs`.

There is no drain timeout: a long step keeps the old daemon running. To stop
waiting, use `systemctl --user restart gitomat`, which interrupts executing
runs as before (they end `error`/`interrupted` and can be resumed).

After editing the installed unit file, run `systemctl --user daemon-reload`
once.

#### Confirming a reload

An idle daemon drains and restarts within about a second, so a missing
`draining` line in `gm status` proves nothing. Instead, compare the main PID
before and after the reload; a new PID means the daemon drained and restarted
(after a busy drain, once the executing runs have finished):

```sh
systemctl --user show gitomat -p MainPID
```

The journal (`journalctl --user -u gitomat`) shows `draining: …`,
`drained; exiting`, and the restart. If it shows no `draining:` line after a
reload, the running daemon predates drain support and needs the one-time
migration below.

#### First upgrade to a drain-capable `gm` (once)

A daemon built before drain support ignores `SIGUSR1`, and an old unit has no
`ExecReload` or `Restart=always`, so `reload` does nothing. Installing a new
binary or unit and running `daemon-reload` leaves the old process running.
Migrate once:

1. Install the new binary (as above) and copy the new unit:
   `cp contrib/systemd/gitomat.service ~/.config/systemd/user/`.
2. `systemctl --user daemon-reload`.
3. Wait until `gm status` shows no `working` or `validating` runs, then run
   `systemctl --user restart gitomat`. A restart while runs execute
   interrupts them (they end `error`/`interrupted` and can be resumed).

`systemctl --user show gitomat -p ExecReload,Restart` shows the new settings.
From then on, every upgrade is the `reload` sequence above.

#### Troubleshooting: unit left `failed`

With `Restart=always` and `RestartSec=1`, a `gm up` that fails at startup (an
invalid `config.yaml`, the port in use) reaches systemd's start limit (5 starts
in 10 s) within seconds, and the unit is left `failed` instead of looping. A
drain causes only one restart, so it never gets near the limit. After fixing
the cause:

```sh
systemctl --user reset-failed gitomat
systemctl --user start gitomat
```

### Moving to the shared run state names

Run states are called `waiting`, `working`, `validating`, `merging`, `passed`,
`failed`, `unvalidated`, `error`, `merged`, and `cancelled`. `gm` reads only
these names: a run whose log still says `accepted`, `rejected`, `unchecked`, or
`errored` shows as unreadable, and v0.1 logs are not read at all.

Saved history is not migrated by `gm` or by any run. The operator runs
`migrate-run-states` by hand, once, after this version is merged and the new
`gm` is installed (see above). Until then, runs with old names show as
unreadable. Do a dry run first, read the plan, then apply it:

```sh
systemctl --user stop gitomat
go run ./contrib/migrate-run-states            # dry run: prints the plan, changes nothing
go run ./contrib/migrate-run-states -apply     # backs up, then migrates
systemctl --user start gitomat
```

Before changing or deleting anything, `-apply` copies the whole state
directory to a timestamped backup, `gitomat.backup-<UTC time>`, beside it. If
the state directory is a symlink, the backup holds a copy of the real
directory it points to, not another link. If the backup fails, nothing is
changed. It then removes the known v0.1 runs of the `gitomat` project whose
logs contain a v0.1 event, and renames the outcome of every `decision` and
`run_ended` event. `-remove` takes `project/run` pairs that narrow that list;
it refuses any pair not on it, so a run with the same ID in another project is
never touched. Symlinks below the state directory are backed up as links, so
the tool refuses to run if the `projects` directory, a project, its `runs`
directory, a run, or an `events.jsonl` is a symlink; replace it with the real
directory or file first. Ticket files,
snapshots, artifacts, and `config.yaml` are left alone; if `notify.on` still
names an old state, the tool says so and you edit it yourself. It refuses to
run while `gm up` holds its lock. Install the new `gm` (see above) before
starting the service again.

## Notifications: `notify-webhook.sh`

`gm` can run a command of your choice when a run enters a state you care about.
It is off unless `notify.command` is set in `config.yaml`:

```yaml
notify:
  command: ["/home/me/bin/gm-notify"]                # absolute path, then arguments
  on: ["passed", "unvalidated", "failed", "error"]   # optional; these are the default
  timeout: 10s                                       # optional; this is the default
```

`on` also accepts `merged` and `cancelled`. The command is run directly, not
through a shell, so `~` and `$VARS` are not expanded. It gets one JSON object on
stdin:

```json
{"schema_version":1,"ts":"2026-12-21T20:00:00Z","project":"gitomat","ticket_id":"ticket-004","run_id":"ticket-004-run-001","handle":"gitomat/004-001","title":"Add a feature","workflow":"default","state":"passed","reason":"","base_sha":"...","head_sha":"..."}
```

`notify-webhook.sh` POSTs that JSON to `WEBHOOK_URL` and signs the body with
`WEBHOOK_SECRET` (`X-Signature-256: sha256=<hex HMAC-SHA256>`). It needs `curl`
and `python3`, which reads the secret from the environment so that it never
appears in any process's command line.

Notifications are sent by the running `gm up` daemon, within about one poll
interval (default 1s) of the change, so set the variables in a small wrapper
instead of in one shell. Keep it private (`chmod 700`), because it holds the
secret:

```sh
#!/bin/sh
# /home/me/bin/gm-notify
export WEBHOOK_URL='https://example.com/hooks/gm'
export WEBHOOK_SECRET='change-me'
exec sh /path/to/gitomat/contrib/notify-webhook.sh
```

Any receiver that accepts a JSON POST works, including your own. An ntfy topic
URL works as is and shows the raw JSON. Telegram expects its own fields, so write
a small wrapper that builds the message from stdin and calls its API.

Try it without a run:

```sh
echo '{"state":"passed"}' | /home/me/bin/gm-notify
```

### Limits

- Delivery is best-effort: one attempt, no retries, no queue. The Web UI and
  `gm status` remain the source of truth.
- A command that fails or times out never affects the run. `gm` logs one line
  with the exit status to the `gm up` log and discards the command's own output.
- The command runs in the background and never delays commands or runs. Do not
  change runs or tickets from it.
- Nothing is sent while `gm up` is stopped; changes made meanwhile are not
  notified later.
