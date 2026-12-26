# 0007 — Status Lamp Colors: Spec

This spec changes the status lamp of `specs/0003-web-ui/spec.md` and the `overall` object of `gm --json status`. It supersedes these parts of 0003:

- §3, the **`StatusResult` gains `overall`** bullet and its sub-bullets (replaced by §2 and §3 below).
- §5, the **Lamp** bullet of the project switcher (replaced by §6).
- §7, **Status lamp** (replaced by §5 and §7).
- §8, the lamp parts of the **Project switcher** test and the **Status lamp** test (replaced by §9).

Everything else in 0003 still applies, including zero JavaScript, the CSP, the run-state badge colors, and the phase rule.

## 1. Lamp Model
The lamp is a round **bulb** with one **color**, the cream Gitomat **G** on top, and an optional orange **ring**:

| Lamp | Color | Meaning |
|---|---|---|
| Blue | `#2c63e6` | Idle: no busy run and no error. |
| Green | `#2fbf5a` | Running: at least one busy run, and no error. |
| Red | `#d94040` | Error: a system or runner fault needs fixing (§3). |
| Ring | `#f08a24` | Attention: a person must decide something. Independent of the color. |
| G | `#F6F3F2` | The Gitomat G, drawn on every lamp. Carries no state. |

These five colors are the whole lamp palette. Every client and every lamp in the web UI uses them, and they are fixed: they do not follow the light or dark theme. Blue `#2c63e6` is the dark theme's `--blue-action`, the color of its brand block.

## 2. `overall`
`overall` gains one boolean, `error`, as its last field:

```json
"overall": {"running": true, "needs_attention": false, "error": false}
```

- `running` and `needs_attention` keep their names and meaning, apart from the one change to `failed` runs in §3.
- `internal/app` computes `overall` once in `Status`. `gm --json status` and `GET /status.json` still return the same envelope, byte for byte.
- In Go, `Overall` gains `Error bool` with the JSON name `error`.
- `error` is always present. A client that reads an older `gm` without it treats it as `false`.

## 3. Derivation
`overall` covers every run of the projects in scope, including finished runs that the listing leaves out, as today. Each run counts by its listed fields:

| Run | busy | needs attention | error |
|---|---|---|---|
| `waiting`, `working`, `validating`, `merging` | yes | | |
| `passed`, `unvalidated`, with `head_sha` ≠ `base_sha` or `stale` true | | yes | |
| `passed`, `unvalidated`, with no changes and not stale | | | |
| `failed` | | yes | |
| `error` | | yes | yes |
| `merged`, `cancelled`, `superseded` | | | |
| Any other state | | yes | |
| A run whose log cannot be read | | yes | yes |

- `running` is true if any run is busy, and `needs_attention` is true if any run needs attention.
- `error` is true if **any** of these holds:
  1. A run in scope is in state `error` or cannot be read.
  2. A project in scope has a non-empty `problems` list, for example an unreadable branch, unreadable workflows, or a corrupt run log.
  3. `daemon.running` is false.
- Only runs set `needs_attention`. A project problem or a stopped daemon sets `error` alone, so it is red with no ring. An unreadable run log both counts as a run that needs attention and adds a problem, so it is red and ringed.
- **`failed` now needs attention.** This changes current behaviour. A failed review or check rings the lamp until somebody revises the run (its parent becomes `superseded`) or cancels it. Before this spec, a `failed` run counted as settled.
- **A stopped daemon is always an error**, whether or not runs are waiting. Without a daemon, nothing new runs, and gm is meant to run as a service. The daemon state goes into `error` so that clients need no second rule. `daemon.running` keeps its own meaning, and a draining daemon is running. `/status.json` is served by `gm up`, so in practice this case appears only in `gm --json status`, but both use the same rule. A fresh install with no projects and no daemon therefore reports `error: true`.
- Ticket problems from `gm ticket list` do not count. `overall` reads only what `gm status` reads.

## 4. Precedence
One fixed rule for every client:

```
color = red   if overall.error
        green else if overall.running
        blue  otherwise
ring  = overall.needs_attention
```

Red outranks green, so a stuck run or a broken project is never hidden by busy work elsewhere. The ring never changes the color, and the color never hides the ring. A run in state `error` is therefore red and ringed.

## 5. Web Header Lamp
The `Gitomat` link in the header starts with the **brand lamp**: the same inline SVG as in 0003 §7, 28 px square, sitting directly before the name. It draws the bulb in the color of §4, the cream G, and the orange ring when `needs_attention` is true. Its colors are SVG attributes, because the CSP refuses inline styles.

- Every page reads `overall` from `app.Status` for all projects when it renders, as today.
- If `app.Status` fails, for example because the config cannot be read, the lamp shows `{"error": true, "needs_attention": true}`: red and ringed.

### Appearance
- **No border.** The bulb is a plain filled circle with no stroke, rim, or outline of its own. The ring is the only stroke, and only when `needs_attention` is true.
- **Idle blends in.** The idle bulb `#2c63e6` is the dark theme's brand block color. In the dark theme an idle, unringed brand lamp is invisible against the block, and only the cream G shows, as the logo. In the light theme the block is `#006190` and the idle bulb shows as a blue disc.
- **States stand out.** A green or red bulb, or the orange ring, stands out against the brand block in both themes.
- **Alignment.** The lamp and the `GITOMAT` text are vertically centered in the brand link, so the G's center lines up with the text's center line in both themes.

### Running sheen
The brand lamp alone has a glossy sheen, and only while it is green: `running` is true and `error` is false, as §4 colors it. A red lamp has no sheen, even while runs are busy, and a blue lamp has none. The ring does not affect the sheen: a green, ringed brand lamp shows both.

- **Markup.** Only a green brand lamp carries the sheen elements inside its SVG, after the bulb and before the G:
  - a `clipPath` holding a copy of the bulb circle, so the sheen never leaves the bulb;
  - a diagonal highlight band: a rectangle wider than the bulb, filled with a linear gradient from transparent white through about 45 % white back to transparent, rotated about 45°, clipped to the bulb;
  - a glossy rim: a thin white stroke just inside the bulb edge, at most about 35 % opacity, clipped to the bulb.

  The brand lamp appears once per page, so the `clipPath` and gradient use fixed ids.
- **Motion.** One CSS animation in `gm.css`, 60 s long, `infinite`, `ease-in-out`, moves the band once diagonally across the bulb, from fully outside one side to fully outside the other, in the first 1.5–2 s of the cycle, and stays outside for the rest of the minute. The rim fades in and out with the band in the same window and is fully transparent the rest of the time. The result is a brief, subtle glint once a minute and a quiet bulb in between.
- **At rest.** Without the animation, the band sits outside the bulb and the rim is transparent, so the green lamp looks exactly like the static switcher lamp.
- **Reduced motion.** `@media (prefers-reduced-motion: reduce)` sets `animation: none` on the sheen, which leaves it at rest.
- **CSP and JavaScript.** The sheen is SVG markup plus CSS in `gm.css`. It needs no JavaScript, no SMIL, no inline `style` attribute, and no change to the Content Security Policy.

## 6. Project Switcher Lamps
- Each project row draws the same lamp, 20 px square, from that project's `ProjectHead.Overall`: the bulb in the §1 palette (blue `#2c63e6`, green `#2fbf5a`, red `#d94040`) by the rule of §4, the cream G `#F6F3F2` on every row, and the orange ring `#f08a24` when `needs_attention` is true.
- Switcher lamps are static. They never carry the sheen of §5, whatever their color.
- `ProjectHead.Overall` must equal the `overall` of `gm --json status <project>`, field by field, including `error`. That covers the project's own runs and `problems`, plus the daemon state, which is shared by all projects. It is computed by the same `internal/app` code, not by rules in `internal/web`.
- A project with an unreadable repository or branch still has a `gm status` result: the failure is in its `problems`, so it uses that `Overall` unchanged (red, ringed only if a run needs attention).
- Only a project for which `gm status <project>` itself fails, for example because its run directory cannot be listed, gets the fallback `{"error": true, "needs_attention": true}`: red and ringed. There is no `Overall` to match in that case, and the other projects still render.
- The `All projects` row draws the header's `overall` as a static switcher lamp, with its G and without the sheen.
- `ProjectHead` is not part of `/status.json`, and this spec does not add it.

## 7. Screen-Reader Text
Switcher rows keep the visually hidden lamp text, which follows the color of §4 and then the ring:

- `error`, `running`, or `idle`;
- followed by `, needs attention` when the ring is shown.

Examples: `idle`, `running, needs attention`, `error, needs attention`. The header lamp stays `aria-hidden`, as in 0003.

## 8. `gmlamp` and Other Clients
`gmlamp` lives in its own repository. It polls `GET /status.json` and draws the lamp with the rule in §4 and the palette in §1: idle `#2c63e6`, running `#2fbf5a`, error `#d94040`, ring `#f08a24`, and the cream G `#F6F3F2`. The running sheen of §5 belongs to the web brand lamp; other clients draw a static lamp.

- **Server unreachable** (no connection, timeout, a status other than 200, or JSON it cannot parse): red, with no ring. That is a client-side condition, not something `gm` reports.
- **No `error` field** (an older `gm`): treat it as `false`.

## 9. Tests
- **`internal/app`**, table-driven over `Overall`: each row of the §3 table; a failed run now needs attention; an error run with a busy run gives `running`, `needs_attention`, and `error`; a project problem (unreadable branch) with no runs gives `error` without `needs_attention`; an unreadable run log gives `error` and `needs_attention`; `error` true without a live daemon and false while a daemon lock is held, both draining and not draining.
- **`ProjectHeads`**: every project's `Overall` equals `Status(project).Overall` for the same fixture, including an error run, a failed run, an unreadable run log, and an unreadable branch (red, no ring). A project whose run directory cannot be listed, so that `Status(project)` returns an error, gets the red-and-ringed fallback while the other projects keep their own `Overall`.
- **JSON**: `overall` has the keys `running`, `needs_attention`, and `error`; `gm --json status` and `/status.json` stay byte-for-byte equal.
- **Palette**: the rendered lamps use exactly `#2c63e6`, `#2fbf5a`, `#d94040`, `#f08a24`, and `#F6F3F2`, and no other bulb, ring, or G color appears.
- **Web lamp**: for each of the 8 combinations of `error`, `running`, and `needs_attention`, the brand lamp's bulb fill (red outranks green, and the ring is independent) and whether it carries the sheen: present exactly when the bulb is green, with or without the ring; absent when idle, and absent when red, including red while running. The bulb circle has no `stroke`; the ring is the only stroked circle and appears only with `needs_attention`. The lamp still sits directly before the name in the brand link; red, ringed, and without the sheen when the config cannot be read.
- **Switcher**: each row's lamp and its screen-reader text follow that project's `gm --json status <project>` overall: blue, green, red, each with and without the ring, and red and ringed for an unreadable run log. Every row's lamp, including `All projects`, contains the G, and no row's lamp carries the sheen, including a green one.
- **CSS**: `gm.css` defines the sheen animation with a 60 s duration and a `@media (prefers-reduced-motion: reduce)` rule that sets `animation: none` on it. Pages still send the unchanged CSP and contain no `<script>` and no `style` attribute.
- Web tests that expect blue or green hold the daemon lock, because a fixture without a daemon is red under §3.
