# 0007 — Status Lamp Colors: Spec

This spec changes the status lamp of `specs/0003-web-ui/spec.md` and the `overall` object of `gm --json status`. It supersedes these parts of 0003:

- §3, the **`StatusResult` gains `overall`** bullet and its sub-bullets (replaced by §2 and §3 below).
- §5, the **Lamp** bullet of the project switcher (replaced by §6).
- §7, **Status lamp** (replaced by §5 and §7).
- §8, the lamp parts of the **Project switcher** test and the **Status lamp** test (replaced by §9).

Everything else in 0003 still applies, including zero JavaScript, the CSP, the run-state badge colors, and the phase rule.

## 1. Lamp Model
The lamp has one **color** and an optional **ring**:

| Lamp | Meaning |
|---|---|
| Blue | Idle: no busy run and no error. |
| Green | Running: at least one busy run, and no error. |
| Red | Error: a system or runner fault needs fixing (§3). |
| Ring | Attention: a person must decide something. Independent of the color. |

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
The header lamp stays as described in 0003 §7: the same SVG, size, cream G `#F6F3F2`, orange ring `#f08a24`, and fixed SVG fill attributes that ignore the theme. Only the bulb's fill changes, following §4:

| Color | Fill |
|---|---|
| Blue | `#45b0ff` |
| Green | `#2fbf5a` (unchanged) |
| Red | `#d94040` (unchanged) |

- Every page reads `overall` from `app.Status` for all projects when it renders, as today.
- If `app.Status` fails, for example because the config cannot be read, the lamp shows `{"error": true, "needs_attention": true}`: red and ringed.

`#45b0ff` is a light sky blue. Its lightness sets it apart from both brand blocks, `#006190` (light theme) and `#2c63e6` (dark theme), with contrast ratios of about 2.9 and 2.2, close to the green's 2.8 and 2.2. The cream G on it has a contrast ratio of about 2.1, close to its 2.2 on green. In the switcher it stays visible on light and dark surfaces.

## 6. Project Switcher Lamps
- Each project row draws the same lamp, smaller, from that project's `ProjectHead.Overall`.
- `ProjectHead.Overall` must equal the `overall` of `gm --json status <project>`, field by field, including `error`. That covers the project's own runs and `problems`, plus the daemon state, which is shared by all projects. It is computed by the same `internal/app` code, not by rules in `internal/web`.
- A project with an unreadable repository or branch still has a `gm status` result: the failure is in its `problems`, so it uses that `Overall` unchanged (red, ringed only if a run needs attention).
- Only a project for which `gm status <project>` itself fails, for example because its run directory cannot be listed, gets the fallback `{"error": true, "needs_attention": true}`: red and ringed. There is no `Overall` to match in that case, and the other projects still render.
- The `All projects` row shows the header's lamp.
- `ProjectHead` is not part of `/status.json`, and this spec does not add it.

## 7. Screen-Reader Text
Switcher rows keep the visually hidden lamp text, which follows the color of §4 and then the ring:

- `error`, `running`, or `idle`;
- followed by `, needs attention` when the ring is shown.

Examples: `idle`, `running, needs attention`, `error, needs attention`. The header lamp stays `aria-hidden`, as in 0003.

## 8. `gmlamp` and Other Clients
`gmlamp` lives in its own repository. It polls `GET /status.json` and draws the lamp with the rule in §4 and the colors in §5.

- **Server unreachable** (no connection, timeout, a status other than 200, or JSON it cannot parse): red, with no ring. That is a client-side condition, not something `gm` reports.
- **No `error` field** (an older `gm`): treat it as `false`.

## 9. Tests
- **`internal/app`**, table-driven over `Overall`: each row of the §3 table; a failed run now needs attention; an error run with a busy run gives `running`, `needs_attention`, and `error`; a project problem (unreadable branch) with no runs gives `error` without `needs_attention`; an unreadable run log gives `error` and `needs_attention`; `error` true without a live daemon and false while a daemon lock is held, both draining and not draining.
- **`ProjectHeads`**: every project's `Overall` equals `Status(project).Overall` for the same fixture, including an error run, a failed run, an unreadable run log, and an unreadable branch (red, no ring). A project whose run directory cannot be listed, so that `Status(project)` returns an error, gets the red-and-ringed fallback while the other projects keep their own `Overall`.
- **JSON**: `overall` has the keys `running`, `needs_attention`, and `error`; `gm --json status` and `/status.json` stay byte-for-byte equal.
- **Web lamp**: the bulb fill for each of the 8 combinations of `error`, `running`, and `needs_attention` (red outranks green, and the ring is independent); the lamp still sits directly before the name in the brand link; red and ringed when the config cannot be read.
- **Switcher**: each row's lamp and its screen-reader text follow that project's `gm --json status <project>` overall: blue, green, red, each with and without the ring, and red and ringed for an unreadable run log.
- Web tests that expect blue or green hold the daemon lock, because a fixture without a daemon is red under §3.
