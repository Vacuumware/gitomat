# 0007 — Status Lamp Colors: Intent

## Problem
The status lamp in the web UI header, in the project switcher, and in the `gmlamp` Android widget is green when a run is busy and red otherwise. Most of the time nothing is running, so the lamp is red most of the time. HC learns to ignore red, and then misses a real fault such as a runner out of credits or a stopped daemon. A failed review also does not ring the lamp today, so it can sit unnoticed.

## Goal
One lamp model, agreed by HC on 25 Dec 2026, shared by the web UI and `gmlamp`:

- **Blue**: idle. No busy run and no error.
- **Green**: running. At least one run is busy and there is no error.
- **Red**: a system or runner error only: a run in state `error`, a project problem, a stopped daemon, or (for `gmlamp`) a server it cannot reach.
- **Ring**: a person must decide something, whatever the color. A `failed` run now rings, like `passed` and `unvalidated` runs with changes.

`/status.json` and `gm --json status` give clients everything they need through one added boolean, `overall.error`. Then the web UI and `gmlamp` draw the same lamp from the same fields with one fixed rule.

## Non-Goals
- New endpoints, JavaScript, live updates, or polling in the web UI.
- Changing the run-state badges, the ticket phase rule, events, replay, or gate rules.
- A lamp state for a draining daemon. A draining daemon is running.
- Changing `gmlamp` in this repository. It adopts the model in its own repository afterwards.
