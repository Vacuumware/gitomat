# 0003 — Web UI: Plan

Three slices, one ticket each, in order. Each leaves `gm` working and can be merged on its own. No slice changes stored files, events, replay, or gate rules.

## Slice 1 — Read Models and CLI (Ticket 1)
1. `internal/ids`: convert IDs to handles, and accept short references in the existing parsers.
2. `internal/runstate`: add the pure phase rule with table-driven tests.
3. `internal/app`:
   - Add `TicketDetail` and its single loader, used by `TicketList` and `TicketShow`.
   - Handle damaged files as described in `spec.md` §2.
   - Add `parent_kind` to `RunSummary` and `runner` to `EvaluatorVerdict`.
   - Add the shared state label and lineage text, and use handles in messages.
4. `internal/cli`: handles, `superseded`, lineage notes, the `PHASE` column, and runs in `gm ticket show`.
5. `internal/web`: only what is needed to keep the current pages working with the changed function signatures.
6. Tests: handles, phase rule, damaged files, CLI output, and unchanged `--json` fields. Update existing tests that expect long IDs in text output, or an error for an invalid ticket file.

## Slice 2 — Web Hierarchy and Layout (Ticket 2)
1. Routes: add `GET /projects/<p>` and the `state` parameter. Keep all existing routes.
2. Templates: replace the dashboard with the ticket list, add runs to the ticket page, and reorder the run page.
3. `gm.css`: pills, tabs, nested runs, and lineage text, for light and dark.
4. Remove the old dashboard grouping code and its tests.
5. Tests: routes, hierarchy, lineage, labels, action forms, zero JavaScript, and parity.

Bodies and summaries stay escaped plain text in this slice.

## Slice 3 — Markdown (Ticket 3)
1. Add goldmark at a pinned version. It is already approved in `AGENTS.md` on `v0.2`, so no protected file changes.
2. Add `internal/markdown` with the safety rules and their tests, before any page uses it.
3. Render ticket bodies, agent summaries, and agent findings.
4. Add `app.RunPreview`, the preview page, and the **Preview** links.
5. Tests: Markdown safety, preview access rules, and zero JavaScript on the new page.

## Verification
For every slice:
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. Run `gm status --all`, `gm ticket list`, and `gm ticket show` on the existing state directory. Every old run must still be listed; a run whose log cannot be read, such as a v0.1 run, is listed as a problem.

After Slices 2 and 3, on a phone through Tailscale:
1. Switch between projects and tabs, then go from the home page to a run and back.
2. Open an old run link and an old ticket link.
3. Check a revised ticket: the parent shows `superseded`, and the child shows `← NNN (revise)`.
4. Use Revise and Merge on a real run. Stop a leftover run and see its ticket move to Closed.
5. Check light and dark mode, and that no page scrolls sideways.
6. After Slice 3, open the preview of a changed spec.
