# 0003 — Web UI: Intent

## Problem
The web UI is a flat list of runs per project. With several projects, many tickets, and several runs per ticket, that is hard to use from a phone:
- **Runs without their ticket**: the dashboard lists run IDs, not ticket titles, and a revised ticket shows up as several unrelated rows.
- **No ticket list**: a ticket without a run is invisible on the web, and nothing says which tickets still need work.
- **Long names**: `gitomat/ticket-020-run-003` fills a phone line and repeats words that carry no information.
- **Misleading history**: a run replaced by Revise or Update shows as `cancelled`, as if someone had stopped it, and a child run does not say why it exists.
- **Raw Markdown**: ticket bodies, review summaries, findings, and specs are Markdown but are shown as source text.

## Goal
Make it quick to see on a phone what needs attention, read it, and act on it:
1. **Projects → Tickets → Runs**: filter pills for projects, `Open | Closed` tabs for tickets, and runs grouped under their ticket.
2. **Open/closed derived from runs** by replaying existing events. No new state file.
3. **Compact handles** in the web UI and CLI text: `gitomat/020` for a ticket, `gitomat/020-003` for a run. Storage, URLs, and existing CLI arguments keep working.
4. **Clear lineage**: child runs show `← 002 (revise)` or `← 002 (update)`, and replaced runs show `superseded`.
5. **Safe Markdown**, rendered on the server.
6. **Zero JavaScript**: plain HTML and `s-bahn-stuttgart` CSS, light and dark, with large tap targets.
7. **One data path**: the CLI and the web UI use the same `internal/app` read models.

This spec revises backlog ticket-012: creating tickets and starting runs from the web is dropped for now. The web UI shows state and offers the existing run actions only: merge, revise, update, resume, and stop.

## Non-Goals
- Creating, editing, or deleting tickets, or starting new runs of a ticket, from the web. Use the CLI.
- Renaming projects or giving them display titles. The project folder name stays the ID and the label.
- Any storage migration, new state file, or manual open/close switch.
- JavaScript, auto-refresh, or notifications.
- New run actions, or changes to when an action is allowed.
- Search, pagination, or syntax highlighting.
