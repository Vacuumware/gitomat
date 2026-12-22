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
a stop or restart are marked failed (`interrupted`) on the next start, with
their worktrees kept; resume them from the Web UI or with `gm run resume`.

### Upgrading `gm`

Build the new binary next to the old one, rename it into place, and restart.
`mv` within one filesystem is atomic, so the path never holds a partial binary,
and the running process keeps its old copy until the restart:

```sh
go build -o ~/.local/bin/gm.new ./cmd/gm
~/.local/bin/gm.new version
mv ~/.local/bin/gm.new ~/.local/bin/gm
systemctl --user restart gitomat
```

## Notifications: `notify-webhook.sh`

`gm` can run a command of your choice when a run enters a state you care about.
It is off unless `notify.command` is set in `config.yaml`:

```yaml
notify:
  command: ["/home/me/bin/gm-notify"]                   # absolute path, then arguments
  on: ["accepted", "unchecked", "rejected", "errored"]  # optional; these are the default
  timeout: 10s                                          # optional; this is the default
```

`on` also accepts `merged` and `cancelled`. The command is run directly, not
through a shell, so `~` and `$VARS` are not expanded. It gets one JSON object on
stdin:

```json
{"schema_version":1,"ts":"2026-12-21T20:00:00Z","project":"gitomat","ticket_id":"ticket-004","run_id":"ticket-004-run-001","handle":"gitomat/004-001","title":"Add a feature","workflow":"default","state":"accepted","reason":"","base_sha":"...","head_sha":"..."}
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
echo '{"state":"accepted"}' | /home/me/bin/gm-notify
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
