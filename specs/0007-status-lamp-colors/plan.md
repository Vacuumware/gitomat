# 0007 — Status Lamp Colors: Plan

Three small slices, one ticket each. No slice changes events, replay, run states, gates, routes, or any protected path.

## Slice 1 — `overall.error` and the Failed Ring (`internal/app`)
1. Add `Error bool` (JSON `error`) to `Overall`, after `NeedsAttention`.
2. Update `Overall.add`. A run that cannot be read, or a run in state `error`, sets `Error`. Remove `Failed` from `lampSettled`, and rewrite its comment as the rule of `spec.md` §3.
3. In `Status`, set `Error` when any `ProjectStatus` has `Problems`. After `daemonStatus`, also set `Error` when `!res.Daemon.Running`. Keep both in one small helper, so `ProjectHeads` uses the same rule.
4. `ProjectHeads`: compute each project's `Overall` with that helper over the same facts as `gm status <project>`: runs, `problems`, and the daemon state, read once per call. A project with an unreadable repository or branch keeps that computed `Overall` (the failure is a problem, so `Error` without a ring). Only when `projectStatus` itself returns an error, as `Status` would, does the project get `Error` and `NeedsAttention`. Prefer reusing `projectStatus` over copying its problem collection.
5. Update the `ProjectHead` doc comment.
6. Tests: `spec.md` §9, the `internal/app` and JSON items. Update existing status tests whose fixtures have no daemon, or that expect a `failed` run to be settled.
7. Spec updates: add `error` to the `status` envelope in `specs/0001-mvp/spec.md` §8 (done in this spec ticket).

## Slice 2 — Web Lamp Colors and Text (`internal/web`)
1. In the `lamp` template in `layout.html`, choose the bulb fill by `spec.md` §4: `#d94040` if `.Error`, else `#2fbf5a` if `.Running`, else `#2c63e6`. Update the template comment.
2. `server.overall`: on a `Status` error, return `app.Overall{Error: true, NeedsAttention: true}`.
3. `lampText`: `error`, `running`, or `idle`, then `, needs attention`.
4. Tests: `spec.md` §9, the web lamp and switcher items. Update `view_test.go` (add a `blue` constant and the 8 combinations) and the `switcherRow` helper in `parity_test.go`. Fixtures that expect blue or green hold the daemon lock.

## Slice 3 — Brand Lamp Appearance and Running Sheen (`internal/web`)
Self-contained: it needs Slices 1 and 2, and touches only `internal/web/templates/layout.html`, `internal/web/gm.css`, and web tests. It implements `spec.md` §1, §5, §6, and the matching §9 items.

1. **Palette.** Check that the `lamp` template uses exactly `#2c63e6`, `#2fbf5a`, `#d94040`, `#f08a24`, and `#F6F3F2`, and that the bulb circle has no `stroke`.
2. **Two lamp templates, one body.** Move the ring and bulb into a `lampBase` template and the G into a `lampG` template. `lamp` (switcher rows, `All projects` included) renders the SVG with `lampBase` then `lampG`, and stays static. A new `brandLamp` template renders the same SVG with `lampBase`, then the sheen elements when `.Running` is true and `.Error` is false, then `lampG`. The header uses `{{template "brandLamp" overall}}`. Both SVGs keep the `gm-lamp` class; the brand one also gets `gm-lamp--brand`.
3. **Sheen markup**, per `spec.md` §5: a `<defs>` with `clipPath id="gm-sheen-clip"` (circle `cx=32 cy=32 r=24`) and `linearGradient id="gm-sheen-grad"` (white at stop-opacity 0, about 0.45, 0); a `<g clip-path="url(#gm-sheen-clip)">` holding the band, `<rect class="gm-lamp__sheen" … fill="url(#gm-sheen-grad)">` sized and rotated about 45° so it lies fully outside the bulb at rest, and the rim, `<circle class="gm-lamp__rim" cx="32" cy="32" r="23" fill="none" stroke="#ffffff" stroke-width="1.5" opacity="0">`. All attributes, no `style`.
4. **CSS in `gm.css`.** `@keyframes gm-sheen` moves the band across the bulb between 0 % and about 3 % of the cycle (1.5–2 s of 60 s) and holds it outside for the rest; `@keyframes gm-rim` raises the rim's opacity to at most 0.35 in the same window and back to 0. Apply both with `60s ease-in-out infinite` to `.gm-lamp__sheen` and `.gm-lamp__rim`, using `transform-box: view-box` so the move is in SVG units. Add `@media (prefers-reduced-motion: reduce){.gm-lamp__sheen,.gm-lamp__rim{animation:none}}`. Do not change `s-bahn.css`.
5. **Alignment.** The brand link is already a centered flex row; make sure the SVG has no baseline gap (`display:block` on `.gm-lamp--brand` if needed) so the G's center lines up with the `GITOMAT` text.
6. **Tests** (`spec.md` §9, the palette, web lamp, switcher, and CSS items): in `view_test.go`, for all 8 combinations, assert the brand bulb fill, the presence of `gm-lamp__sheen` exactly when green, no `stroke` on the bulb, and the ring only with `needs_attention`; red without a sheen when the config cannot be read. In `parity_test.go`, assert every switcher row, `All projects` included, contains the G path and no `gm-lamp__sheen`, including green rows. Read the embedded `gm.css` and assert the `60s` sheen animation and the reduced-motion rule. Existing CSP tests stay green.

### Verification
1. `go test -count=1 ./...`, `go vet ./...`, `gofmt -l .` (must print nothing).
2. With `gm up` and no runs, in the **dark** theme: the header shows only the cream G on the brand block, with no visible disc or edge, and the G is vertically centered with `GITOMAT`. In the **light** theme: a blue disc on the `#006190` block, with the G still centered on the text line. Check both at 360 px and on a desktop width.
3. Queue a run: the brand lamp is green and, within a minute, shows one brief diagonal glint with a faint rim, then stays quiet. The switcher's green rows never glint.
4. Turn on the system's reduce-motion setting and reload: the green brand lamp stays still.
5. Force a run into `error` while another is busy: red, ringed, and no glint. A `failed` run while another is busy: green with ring and glint.
6. `curl -sI` a page: the `Content-Security-Policy` header is unchanged, and the page source has no `<script>` or `style=`.

## Afterwards — `gmlamp`
In its own repository, `gmlamp` adopts `spec.md` §1, §4, and §8: the precedence rule, the palette of §1 (idle `#2c63e6`) with a static lamp and no sheen, red with no ring when the server cannot be reached, and a missing `error` read as `false`. It can ship before or after Slice 1, because an older `gm` just yields blue or green.

## Verification
1. `go test -count=1 ./...`, `go vet ./...`, `gofmt -l .` (must print nothing).
2. With `gm up` running and no runs: `curl -s localhost:<port>/status.json | jq .overall` shows `{"running":false,"needs_attention":false,"error":false}`, and the header lamp is blue.
3. Queue a run: the lamp is green. If the run ends `failed`, the lamp is blue and ringed. Cancel it: plain blue.
4. Force a run into `error` (for example, a change step whose runner binary is missing from `PATH`, which ends as a runner error; a check that merely rejects ends `failed`, not `error`): red and ringed, even while another run is busy.
5. `systemctl --user stop gitomat`, then `gm --json status | jq .overall.error` prints `true`.
