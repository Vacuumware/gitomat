# 0004 — Milestones: Plan

Two slices, one ticket each, in order. Each leaves `gm` working and can be merged on its own. Neither changes events, replay, phases, or gate rules.

## Slice 1 — Data and CLI (Ticket 1)
1. `internal/store`:
   - Add the milestone value check (`spec.md` §1).
   - Add `Milestone` (`yaml:"milestone,omitempty"`) to `Ticket`, reject an empty one, and add an atomic milestone update next to the existing soft delete.
   - Add `CurrentMilestone` (`yaml:"current_milestone,omitempty"`) to the project config, with its validation.
2. `internal/app`:
   - Add `Milestone` to `Ticket`, the milestone filter to `TicketList`, and `CurrentMilestone` to its `projects` items.
   - Add `TicketEdit` with the rules of `spec.md` §4.
   - Add the natural-order comparison and the pure `OpenGroups` function with table-driven tests. Nothing calls `OpenGroups` yet.
3. `internal/cli`:
   - `--milestone` on `ticket new` and `ticket list`, telling an empty value from an absent flag.
   - The `ticket edit` subcommand with actor and worker guard.
   - The milestone line in `ticket show` and the `MILESTONE` column in `ticket list`. Update the existing table tests.
4. Tests: `spec.md` §7, except the web pages.

## Slice 2 — Open Tab Grouping (Ticket 2)
1. `internal/web`: build the Open tab from `app.OpenGroups`. Remove the web code that grouped tickets into In progress and Not started.
2. Templates: Needs you on top as today; Now, Later, and No milestone as `<details>` groups; the milestone on ticket rows and on the ticket page.
3. `gm.css`: group summaries at least 48 px high, in light and dark, with the existing colour variables.
4. Tests: web pages, zero JavaScript, and parity (`spec.md` §7). Update the existing group-order tests.

## Spec Updates
`specs/0001-mvp/spec.md` §2.3, §2.5, and §6, and `specs/0003-web-ui/spec.md` §5 and §9, point to this spec as part of this spec ticket. The slices change no protected path.

## Verification
For every slice:
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. On the existing state directory, `gm ticket list` and `gm ticket show` still read every old ticket, and no old ticket file changes.

After Slice 1:
1. `gm ticket edit gitomat/<t> --milestone v0.3 --actor hc`, then `--milestone ""`; check the file with `git diff` in the state directory.
2. `gm ticket list gitomat --milestone v0.3` and `--milestone ""`.

After Slice 2, on a phone through Tailscale, with `current_milestone: v0.3` set for one project only:
1. `/projects/<p>`: Needs you on top, Now open, Later and No milestone collapsed.
2. `/`: tickets of the project without `current_milestone` appear only under Later or No milestone.
3. Light and dark mode, and no page scrolls sideways.
