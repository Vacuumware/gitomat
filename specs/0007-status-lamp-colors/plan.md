# 0007 — Status Lamp Colors: Plan

Two small slices, one ticket each. Neither slice changes events, replay, run states, gates, routes, or any protected path.

## Slice 1 — `overall.error` and the Failed Ring (`internal/app`)
1. Add `Error bool` (JSON `error`) to `Overall`, after `NeedsAttention`.
2. Update `Overall.add`. A run that cannot be read, or a run in state `error`, sets `Error`. Remove `Failed` from `lampSettled`, and rewrite its comment as the rule of `spec.md` §3.
3. In `Status`, set `Error` when any `ProjectStatus` has `Problems`. After `daemonStatus`, also set `Error` when `!res.Daemon.Running`. Keep both in one small helper, so `ProjectHeads` uses the same rule.
4. `ProjectHeads`: compute each project's `Overall` with that helper over the same facts as `gm status <project>`: runs, `problems`, and the daemon state, read once per call. A project with an unreadable repository or branch keeps that computed `Overall` (the failure is a problem, so `Error` without a ring). Only when `projectStatus` itself returns an error, as `Status` would, does the project get `Error` and `NeedsAttention`. Prefer reusing `projectStatus` over copying its problem collection.
5. Update the `ProjectHead` doc comment.
6. Tests: `spec.md` §9, the `internal/app` and JSON items. Update existing status tests whose fixtures have no daemon, or that expect a `failed` run to be settled.
7. Spec updates: add `error` to the `status` envelope in `specs/0001-mvp/spec.md` §8 (done in this spec ticket).

## Slice 2 — Web Lamp Colors and Text (`internal/web`)
1. In the `lamp` template in `layout.html`, choose the bulb fill by `spec.md` §4: `#d94040` if `.Error`, else `#2fbf5a` if `.Running`, else `#45b0ff`. Update the template comment.
2. `server.overall`: on a `Status` error, return `app.Overall{Error: true, NeedsAttention: true}`.
3. `lampText`: `error`, `running`, or `idle`, then `, needs attention`.
4. Tests: `spec.md` §9, the web lamp and switcher items. Update `view_test.go` (add a `blue` constant and the 8 combinations) and the `switcherRow` helper in `parity_test.go`. Fixtures that expect blue or green hold the daemon lock.

## Afterwards — `gmlamp`
In its own repository, `gmlamp` adopts `spec.md` §4, §5, and §8: the precedence rule, `#45b0ff` for idle, red with no ring when the server cannot be reached, and a missing `error` read as `false`. It can ship before or after Slice 1, because an older `gm` just yields blue or green.

## Verification
1. `go test -count=1 ./...`, `go vet ./...`, `gofmt -l .` (must print nothing).
2. With `gm up` running and no runs: `curl -s localhost:<port>/status.json | jq .overall` shows `{"running":false,"needs_attention":false,"error":false}`, and the header lamp is blue.
3. Queue a run: the lamp is green. If the run ends `failed`, the lamp is blue and ringed. Cancel it: plain blue.
4. Force a run into `error` (for example, a change step whose runner binary is missing from `PATH`, which ends as a runner error; a check that merely rejects ends `failed`, not `error`): red and ringed, even while another run is busy.
5. `systemctl --user stop gitomat`, then `gm --json status | jq .overall.error` prints `true`.
