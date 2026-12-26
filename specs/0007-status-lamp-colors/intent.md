# 0007 — Status Lamp Colors: Intent

## Problem
The status lamp in the web UI header, in the project switcher, and in the `gmlamp` Android widget is green when a run is busy and red otherwise. Most of the time nothing is running, so the lamp is red most of the time. HC learns to ignore red, and then misses a real fault such as a runner out of credits or a stopped daemon. A failed review also does not ring the lamp today, so it can sit unnoticed.

## Goal
One lamp model, agreed by HC on 25 Dec 2026, shared by the web UI and `gmlamp`:

- **Blue** `#2c63e6`: idle. No busy run and no error.
- **Green** `#2fbf5a`: running. At least one run is busy and there is no error.
- **Red** `#d94040`: a system or runner error only: a run in state `error`, a project problem, a stopped daemon, or (for `gmlamp`) a server it cannot reach.
- **Orange ring** `#f08a24`: a person must decide something, whatever the color. `failed` runs ring, like `passed` and `unvalidated` runs with changes.

Every lamp carries the cream Gitomat G `#F6F3F2`. The idle blue is the dark theme's brand blue, so in the dark theme an idle, unringed header lamp melts into the brand block and only the G shows: the G becomes the logo, and the lamp only draws the eye when something is running, broken, or waiting for a person. A running header lamp catches the light with one brief glossy sheen a minute, so a busy factory looks alive without becoming a distraction. The project switcher lamps stay static.

`/status.json` and `gm --json status` give clients everything they need through one added boolean, `overall.error`. Then the web UI and `gmlamp` draw the same lamp from the same fields with one fixed rule.

## Non-Goals
- New endpoints, JavaScript, live updates, or polling in the web UI. The sheen is a CSS animation of server-rendered markup, not a live update.
- Changing the run-state badges, the ticket phase rule, events, replay, or gate rules.
- A lamp state for a draining daemon. A draining daemon is running.
- Changing `gmlamp` in this repository. It adopts the model in its own repository afterwards.
