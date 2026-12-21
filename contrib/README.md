# contrib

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
and `openssl`.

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
