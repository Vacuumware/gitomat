# 0004 — Milestones: Plan

Three slices, one ticket each, in order. Each leaves `gm` working and can be merged on its own. None changes events, replay, phases, or gate rules. Slices 1 and 2 are built; Slice 3 brings the code to the current `spec.md`.

## Slice 1 — Data and CLI (built)
Milestone value check and natural order, `milestone` in the ticket file, `gm ticket new|edit|list|show --milestone`, and the `MILESTONE` column (`spec.md` §1, §2, §4).

## Slice 2 — Open Tab Grouping (built)
`app.OpenGroups` drives the Open tab as `<details>` groups; the milestone shows on ticket rows and the ticket page (`spec.md` §6).

## Slice 3 — Flat `/`, Expanded Project Groups, Goals (Ticket 3)
1. `internal/store`:
   - Remove `CurrentMilestone` from the project config and its validation, so `current_milestone` is an unknown key.
   - Add the pure `milestones.yaml` parser and checks (`spec.md` §3).
2. `internal/gitx`: read `.gitomat/milestones.yaml` from a revision, telling "missing" from other errors.
3. `internal/app`:
   - Replace `TicketProject.CurrentMilestone` with `MilestoneGoals`, read at the resolved branch tip; a broken file adds one problem.
   - Remove `TicketDetail.CurrentMilestone`.
   - Change `OpenGroups` to `OpenGroups(list, byMilestone)` with the kinds `needs_you`, `open`, `milestone`, and `none` (`spec.md` §5). Rewrite its table tests.
4. `internal/web`:
   - `/` calls `OpenGroups(res, false)`; `/projects/<p>` calls `OpenGroups(res, true)`.
   - Milestone groups and No milestone are `<details open>`, titled `<name> (<n>)`, with the goal as a second summary line. Drop the Now and Later titles and the `(current)` note on the ticket page.
   - `gm.css`: style the goal line in light and dark with the existing colour variables; summaries stay at least 48 px high.
5. Tests: `spec.md` §7, including web pages, zero JavaScript, and parity.

## Verification
For every slice:
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. On the existing state directory, `gm ticket list` and `gm ticket show` still read every old ticket, and no old ticket file changes.

Before deploying Slice 3, delete every `current_milestone` line from `~/.local/state/gitomat/config.yaml`, or `gm` rejects the config. Then, on a phone through Tailscale, with a committed `.gitomat/milestones.yaml` in one project that has goals for some milestones only:
1. `/`: Needs you on top when present, then one flat **Open** list mixing projects and milestones.
2. `/projects/<p>`: Needs you on top, milestone groups expanded in natural order (`v0.4` before `v0.10`), goal lines only where set, No milestone last.
3. Break the YAML in a test repo: the project page shows a problem and no goals, and tickets still list.
4. Light and dark mode, and no page scrolls sideways.
