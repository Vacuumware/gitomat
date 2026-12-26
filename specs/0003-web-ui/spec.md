# 0003 — Web UI: Specification

This spec replaces the dashboard groups in `specs/0002-workflow-engine/spec.md` §5 and extends `specs/0001-mvp/spec.md` §7. Everything else in those sections still applies, including the HTTP hardening, artifact, and POST rules.

Items marked **(proposal)** go beyond the decisions agreed with HC. §9 lists them.

## 1. Handles

A handle is the short display form of an ID. It is computed, never stored.

| Thing | Stored ID (unchanged) | Handle |
|---|---|---|
| Ticket | `gitomat` + `ticket-020` | `gitomat/020` |
| Run | `gitomat` + `ticket-020-run-003` | `gitomat/020-003` |
| Run, where its ticket is already named | `ticket-020-run-003` | `003` |

- **Conversion**: drop `ticket-` and replace `-run-` with `-`. Digits are copied exactly, never padded or trimmed, so every ID has one handle and every handle one ID.
- **No clashes**: project names cannot contain `/`, so the `/` always ends the project name, even for a project called `app-020`.
- **Location**: conversion and parsing live in `internal/ids`, next to the existing reference parser. The CLI, the web UI, and `internal/app` messages all use it.

### Input
- Every CLI argument that takes `<project>/<ticket-id>` or `<project>/<run-id>` keeps accepting the long form.
- **(proposal)** The short form is accepted in the same places, so a handle copied from the screen can be pasted into a command. The parser converts it to the stored ID straight away; nothing behind the parser sees a short form.
- The project is still required. `020`, `gitomat/20`, and `gitomat/020-3` are usage errors, because IDs have at least three digits.
- A ticket handle where a run is expected, or the reverse, is a usage error, as today.
- URLs accept stored IDs only, so each page has one address.

### Output
- **CLI text**: tables, detail views, and confirmations (`queued gitomat/020-003`) use handles, whichever form was typed. So do `internal/app` messages that name a ticket or run.
- **`--json`**: `project`, `ticket_id`, `run_id`, `parent_run_id`, and `superseded_by` keep the stored IDs. No handle field is added. Error codes and details do not change; only the prose in `error.message` does.
- **Unchanged (proposal)**: file paths, Git refs, commit messages, and `gm status --log` keep stored IDs, because they name real files or show the raw record.

## 2. Tickets: Open and Closed

### Rule
A ticket's **phase** is derived from its runs each time it is read; nothing is stored. A run is **settled** when nothing is left to do on it:
- it is `merged` or `cancelled` (stopped or superseded);
- it is `passed` or `unvalidated` with `head_sha == base_sha`, so there is nothing to merge.

Every other run is an **open run**. The first matching line decides:

| # | Condition | Phase | Tab |
|---|---|---|---|
| 1 | A run is busy (`State.Busy()`: `waiting`, `working`, `validating`, `merging`) | `in_progress` | Open |
| 2 | A run is open | `needs_you` | Open |
| 3 | The ticket has no runs | `not_started` | Open |
| 4 | Otherwise (all runs are settled) | `closed` | Closed |

Consequences:
- A `passed` or `unvalidated` run with changes, a `failed` run, and a run in state `error` each keep the ticket open.
- **Closed means "nothing left to do", not "succeeded"**. A ticket whose only run was stopped is closed. The run's own label says how it ended.
- **Stopping settles a run without merging it.** To close a ticket with a failed review-only run, or with a first attempt in state `error` left over after a later run was merged, stop that run with `gm run stop` or the web UI's **Cancel** button. The ticket shows which run keeps it open, so an actionable run is never hidden.
- A new run on a closed ticket opens it again.
- Deleted tickets appear in neither tab, as in `gm ticket list` today. Their direct URL and `gm ticket show` still work, and `gm status` still lists their runs.

### Damaged files
One bad file must not hide everything else. Each case is reported as a problem and the rest is still shown:
- **Unreadable run log**: the run counts as open but not busy, because its state is unknown. It has no `RunSummary`; the problem names it.
- **Invalid ticket file, or a missing one whose runs exist**: the ticket is listed with its ID as the title and its other ticket fields empty. Its runs stay reachable. `gm ticket show` and the ticket page show the same.
- **Unreadable target branch**: `stale` is false.

A run directory without a `run_queued` event is ignored, as everywhere else. A ticket with neither a file nor runs is `not_found`.

## 3. Read Models (`internal/app`)

One loader builds a ticket with its runs. `TicketList` and `TicketShow` use it, and it shares the run summary code of `Status`.

```go
// TicketDetail is a ticket with everything derived from its runs.
type TicketDetail struct {
	Ticket                 // existing fields, unchanged
	Phase     string       `json:"phase"`      // in_progress | needs_you | not_started | closed
	UpdatedAt time.Time    `json:"updated_at"` // last event of any readable run, else created_at
	Runs      []RunSummary `json:"runs"`       // highest run number first
	OpenRuns  []string     `json:"open_runs"`  // stored IDs of open runs, including unreadable ones, same order
	Problems  []string     `json:"problems,omitempty"`
}
```

- **`TicketList`** returns `tickets` as `[]TicketDetail` and adds `projects`: the `project`, `branch`, `branch_sha`, `failed_worktrees`, and `problems` of each listed project.
- **`TicketShow`** returns a `TicketDetail`. **`TicketNew`** keeps returning the plain `Ticket`.
- **`RunSummary`** gains `parent_kind` (`revise` or `update`, omitted if empty).
- **`EvaluatorVerdict`** gains `runner` from the existing event (omitted for command evaluators). §6 needs it to tell agent text from command output.
- **Phase rule**: a pure function over replayed states in `internal/runstate`, tested without files or Git.
- **State label and lineage text** (§4): methods on `RunSummary`, used by both adapters. The CLI prints the label as it is, and the web UI shows the same label on a coloured badge (§7).
- **`StatusResult`** gains `overall` (superseded by `specs/0007-status-lamp-colors/spec.md` §2–§3, which adds `error` and makes `failed` need attention): `{"running": bool, "needs_attention": bool}`, computed once in `internal/app` over every run of the projects in scope, including finished runs that the listing leaves out. It follows the status lamp rules on each run's listed fields:
  - busy: `waiting`, `working`, `validating`, `merging`.
  - settled: `merged`, `cancelled`, `superseded`, or `failed`; or `passed` or `unvalidated` with `head_sha` equal to `base_sha` and `stale` false. A `failed` run does not need attention: a check failed with no retry left, and revising it is optional. A run in state `error` is stuck until somebody resumes, revises, or cancels it, so it is not settled.
  - needs attention: neither busy nor settled, including any unknown state and a run whose log cannot be read.
  - `running` is true if any run is busy; `needs_attention` if any run needs attention.

All `--json` changes add fields; none is renamed, removed, or given a new meaning. One behaviour changes: `gm ticket list` and `gm ticket show` currently fail on an invalid ticket file. They now report it as a problem and exit 0, like `gm status` does for a corrupt run.

## 4. Superseded and Lineage

Both are display-only. Events, replay, and gate rules do not change.

- **Superseded**: a run with state `cancelled` and reason `superseded` is labelled `superseded`. Every other cancelled run is labelled `cancelled`. In `--json`, `state` stays `cancelled`, with the existing `reason` and `superseded_by` beside it.
- **Lineage**: a run with a `parent_run_id` shows `← 002 (revise)` or `← 002 (update)`. Without a recorded `parent_kind` it shows `← 002`. The run number alone is enough, because a child always belongs to its parent's ticket.
- **Forward link (proposal)**: a superseded run shows `→ 003`, the run that replaced it.
- On the ticket and run pages, both references are links. In the ticket list they are plain text, because the whole row is already a link.

## 5. Pages and Routes

| Method & path | Page |
|---|---|
| `GET /` | Tickets of all projects |
| `GET /projects/<p>` | Tickets of one project (new) |
| `GET /projects/<p>/tickets/<t>` | Ticket and its runs (extended) |
| `GET /projects/<p>/runs/<r>` | Run detail (redesigned) |
| `GET /projects/<p>/runs/<r>/preview?path=<file>` | Redirect to the run file page (`specs/0006-file-viewer/spec.md` §4) |
| `GET /projects/<p>/files`, `GET /projects/<p>/runs/<r>/files` | Files tab and file pages (`specs/0006-file-viewer/spec.md`) |
| `GET /projects/<p>/runs/<r>/workflow` | The workflow the run was frozen with (Workflow pages) |
| `GET /projects/<p>/workflows` | Workflows committed on the target branch (Workflow pages) |
| `GET /projects/<p>/workflows/<w>` | One workflow on the target branch (Workflow pages) |
| `GET …/diff.patch`, `GET …/artifacts/<file>` | Unchanged |
| `GET /static/style-<hash>.css` | Stylesheet, cached forever (§7) |
| `GET /static/style.css` | Redirect to the current stylesheet |
| `GET /status.json` | The `gm --json status` envelope, byte for byte, with `Cache-Control: no-store`, including its `overall` (below) |
| `POST /projects/<p>/runs/<r>/{merge,approve,revise,update,resume,stop}` | Unchanged; `approve` stays an alias of `merge` |

`<p>`, `<t>`, and `<r>` are stored IDs, so old links keep working. No route creates a ticket or starts a new run of one.

The two ticket lists take `?state=open` (the default) or `?state=closed`. Any other value is a 400. An invalid project name is a 400, and an unregistered project is a 404.

### Ticket list
From top to bottom:
1. **Project switcher**: a native `<details>` element.
   - Closed, it is always one line, shortened with an ellipsis if needed: `All projects`, or `<project> · <branch> @ <short-sha>` for one project, with a `▾` marker.
   - Open, it lists `All projects` first, then every registered project by name with its `<branch> @ <short-sha>` on the same row. The current choice is marked. A row keeps the selected tab.
   - Each project row also shows a small status lamp and its ticket counts:
     - **Lamp** (superseded by `specs/0007-status-lamp-colors/spec.md` §6–§7): the same lamp and colours as the header status lamp (§7), from that project's own `overall`, computed by the same shared code in `internal/app` that gives `gm --json status` its `overall`, over that project's runs only. It is green when the project has a busy run and red otherwise, with an orange ring when a run needs attention. Colour and ring are independent, so a project that is both running and needs attention needs no precedence rule. If the project's status cannot be read, its lamp is red and ringed. The state is also written as text for screen readers (for example `running, needs attention`), never by colour alone.
     - **Counts**: `3 open · 12 closed`, using the phase rule of the tabs (§2): a ticket is closed when its phase is `closed` and open otherwise. Deleted tickets are not counted.
   - The `All projects` row shows the header's `overall` lamp and the totals across all projects.
   - A project whose branch cannot be read stays in the list, without a SHA, but with its lamp and counts.
   - Rows stay at least 48 px high, use no JavaScript, and work in light and dark mode. Lamps and counts appear only in the open list.
2. **Tabs**: `Open (n) | Closed (n)`, counting the tickets of the current choice. A single project also has a `Files` tab (`specs/0006-file-viewer/spec.md` §4).
3. **Problems** of the listed projects and tickets.
4. **Tickets**:
   - **Open** has **Needs you** on top, then the other open tickets: one flat **Open** list on `/`, and one expanded group per milestone plus **No milestone** on `/projects/<p>`, as specified in `specs/0004-milestones/spec.md` §6. Empty groups are left out.
   - **Closed** is one list.
   - Among `in_progress` tickets, those with an executing open run (`working`, `validating`) come before the rest, such as `waiting` ones, so what runs right now is on top.
   - Within a group, and within those two tiers of `in_progress`, the most recently updated ticket comes first. Equal times sort by project name, then by higher ticket number.

There is no footer.

Each ticket shows its handle, title, and number of runs, and links to the ticket page. Nested below it are links to its open runs, or to its newest run if the ticket is closed, so the run waiting for a decision is one tap from the home page. A nested run shows its number, state label, lineage text, and `stale` if it is stale; while it is executing, it also shows the current step.

Empty lists say so: `No open tickets.`, `No closed tickets.`, or, without any project, the existing `gm init` hint.

The `Gitomat` link in the header leads to the ticket list, and its project switcher leads to each project. The run page links to its ticket.

### Breadcrumbs
The ticket and run pages each show exactly one breadcrumb, in the meta row (`gm-meta`) directly underneath the `<h1>` title. The main content starts directly with the `<h1>`, with no breadcrumb above it. The project page (`/projects/<p>`) and the all-projects list (`/`) have no breadcrumbs: the project switcher already names the project.

| Page | Breadcrumb | Rest of the meta row |
|---|---|---|
| `/projects/<p>/tickets/<t>` | `<project> / <ticket-num>` | phase badge, and the `deleted` badge if deleted |
| `/projects/<p>/runs/<r>` | `<project> / <ticket-num> / <run-num>` | state badge, lineage or forward link if any, and relative time |

- Examples: `gitomat / 098` `NEEDS YOU` on a ticket page, `gitomat / 098 / 002` `MERGED` on a run page.
- The breadcrumb is the only identifier in the meta row. The ticket handle `<project>/<ticket-num>` and the run handle `<project>/<ticket-num>-<run-num>` are not shown there.
- Items are separated by ` / `, a slash with a space on each side. `<project>` links to `/projects/<p>`. On the run page, `<ticket-num>` links to `/projects/<p>/tickets/<t>`. The last item is the current page and is plain text with `aria-current="page"`, not a link.
- `<ticket-num>` and `<run-num>` are the digits of the stored IDs, as in handles (§1), for example `gitomat / 020 / 003`.
- The breadcrumb is an ordered list inside `<nav aria-label="Breadcrumb">`, in valid HTML, styled with the existing `s-bahn.css` and `gm.css` styles and colour variables for light and dark mode, with no JavaScript. It sits on the same line as the badge beside it, also on a phone, and is shortened with an ellipsis rather than wrapping.
- The file pages of `specs/0006-file-viewer/spec.md` share this markup and these styles. A run file page shows `<project> / <ticket-num> / <run-num>` above its file path title, with all three items linked to the project, ticket, and run. A project Files page has no page breadcrumb; its path breadcrumb below the tabs wraps instead of being shortened.
- Handles stay as they are everywhere else: in CLI output, browser tab titles, URLs, and CLI commands shown on pages.

### Ticket page
1. The `<h1>` ticket title, then the meta row: the breadcrumb `<project> / <ticket-num>`, the phase badge, and a `deleted` badge if deleted (see **Breadcrumbs**). Problems, if any.
2. **Runs**, newest first. Each links to its page and shows its number, state label, lineage or forward link, `base → head`, queued time, and the short merge commit if merged. A ticket without runs shows the command `gm run new gitomat/020`, unless it is deleted.
3. **Description**: workflow, creator, creation time, and the body.

### Run page
1. **Header**: the `<h1>` title, then the meta row: the breadcrumb `<project> / <ticket-num> / <run-num>`, whose `<ticket-num>` links to the ticket page, the state badge, lineage or forward link if any, and relative time (see **Breadcrumbs**).
2. **Notices**: error, stale, and update conflict (see below). A `failed` run still leads calmly with its evaluator and finding counts.
3. **Facts**, including the raw reason code. The message of a run in state `error` is in its notice instead.
   Below them, a **Timeline** card shows the run's stages (§10) with the overall total in its header. The waiting before the first step comes first, and the stages after the last step, such as the final wait on people in `passed`, come last, each with its duration. Steps are grouped by round, Round 1 first; a stage between two steps, such as an `error` the run was resumed from, stays in the round of the step before it. Each round is one `<details>` line, collapsed at first: `Round N`, one small square per stage, and the round's total. Opened, it lists its stages, each with its square and duration, and hides its own row of squares. A run that stopped early shows only the stages that ran.
4. **Validation**: the same look as Timeline, over the evaluator stages and the verdicts. The heading shows no count. Rounds are `<details>` lines, Round 1 first, all collapsed except the latest round, which is open. An open round lists its checks and review steps with squares and durations, then each verdict: its step and evaluator with an outcome badge (green for `pass`, amber for `fail`, red for `error`, plain grey for any other outcome and for verdicts on earlier commits; there are no `stale` markers), its summary, and its findings. A finding shows its severity as a label (`blocker`, `major`, `minor`, `nit`) on its own line, the file and line on the next, then its text; findings are not in a coloured block and not indented. A summary or finding text longer than 160 characters or with three or more line breaks is cut at three lines, with a **show more** `<details>` toggle that unfolds it by CSS alone. A blank evaluator summary is omitted. Command evaluators (`run` checks) are verdicts like agent reviewers, with their output and findings as plain text. There is no separate Checks card; `gm status --json` still reports `checks`.
5. **Diff**. Each changed regular file has a **View** link, and `.md` files also **Preview** (`specs/0006-file-viewer/spec.md` §4).
6. **Artifacts**, if any.
7. **Actions**, last, if any is available. No link jumps to them.

The page does not show the frozen ticket, the decision trace, or the failed worktree. The CLI and the run's files still have them. No page shows a worktree path: where a message, summary, or finding (its text or its file name) on the run page contains the path of the run's worktree, the page writes `(worktree)`, and files inside it are shown relative to it.

**Notices** are in plain English and name only actions that the page offers:
- **Run in state `error`**: what went wrong, derived from the reason, and what can be done, followed by the recorded message. A run interrupted by a restart says `Interrupted when the gm service restarted. Tap Resume to pick up where it left off.` Others name the offered ones of **Resume**, **Comment & revise**, and **Cancel**. An unknown reason gets a general sentence.
- **Stale run**: `Target branch moved since this run started. Tap Update & re-check to rebase and re-check.` The second sentence is left out if Update is not offered.

Only actions allowed by `internal/gate` are shown. Forms, hidden full SHAs, error codes, and redirects stay as they are. The stop button always reads **Cancel**, for running and for ended runs, and web messages say "cancel" too. Its route stays `…/stop`, and the CLI command stays `gm run stop`.

### Workflow pages
Workflows are read-only. The workflow name in the facts of a ticket links to `/projects/<p>/workflows/<w>`; in the facts of a run, it links to `…/runs/<r>/workflow`. A project's ticket list links to its workflows; the list of all projects does not.

- **Workflow list**: every validly named `.gitomat/workflows/*.md` in the tree of the target branch tip, by name, each linking to its page. The page also links back to the project's tickets.
- **Workflow page**: the branch file (what the next run would freeze) or, for a run, its `workflow.md` snapshot, so a past run always shows what it executed. It says which of the two it is, and links back to the workflow list or the run.
  1. A **Steps** card: per step its name and kind and its `on_reject` target; per invocation its evaluator ID (if it differs from the step name), command (shell-quoted) or runner and model, and timeout; and the agent's prompt rendered as Markdown (§6) in a collapsed `<details>`. `max_rounds` is in the card header. Models and timeouts left unset are resolved with the current settings, as `gm workflow explain` does, and a footnote says so.
  2. A collapsed **Source** `<details>` with the file verbatim.
- A file that does not validate still shows its source, opened, below a notice with the parse error and no Steps card. A missing project, workflow, run, or snapshot renders the same page with the error as a notice: 404 for not found, 500 otherwise. An invalid project or workflow name is a 400.

The data comes from `app.WorkflowList`, `app.WorkflowShow`, and `app.RunWorkflow`, which `gm workflow list <project>` and `gm workflow show <project> <workflow>` / `gm workflow show <project>/<run-id>` print. `gm workflow show` prints the file verbatim and, for an invalid file, the parse error on stderr; `--json` carries the text, the resolved plan, and the problem. `gm workflow explain --json` includes each agent's prompt.

### CLI text
- `gm ticket list` gains a `PHASE` column. Its order does not change. Problems are printed below the table.
- `gm ticket show` gains the phase, any problems, and a table of the ticket's runs, printed before the body.
- `gm status` tables and run details use handles and the `superseded` label. Lineage comes first in the `NOTE` column, for example `← 002 (revise); stale`.
- Bodies and summaries are printed as today, not rendered.

## 6. Markdown

### Dependency
Markdown is rendered with `github.com/yuin/goldmark`. HC has approved it, and `AGENTS.md` on `v0.2` allows it for safe server-side Markdown rendering only, with raw HTML disabled.

- **Why a dependency**: the standard library has no Markdown parser, and mistakes in a home-made one become HTML injection.
- **Why goldmark**: pure Go, MIT licence, follows CommonMark, leaves out raw HTML by default, and needs no other modules.
- Pin a released version that builds with the Go version in `go.mod`.

### What is rendered
| Text | Shown as |
|---|---|
| Ticket bodies | Markdown |
| Summaries and finding messages from agent evaluators | Markdown |
| Summaries and findings from command evaluators, or with outcome `error` | Preformatted plain text, because they hold test output or error messages |
| Titles, file names, problems, and other fields | Plain text |
| `.md` files in a run or on the project's branch | Markdown, in the Preview mode of the file pages of `specs/0006-file-viewer/spec.md` |

### Safety rules
All of this text is untrusted. One small package, `internal/markdown`, holds the goldmark configuration and is the only code that turns Markdown into `template.HTML`. Everything else stays escaped by `html/template`.

- **Raw HTML** is never passed through. goldmark's `WithUnsafe` is never used.
- **Links**: only absolute `http`, `https`, and `mailto` URLs become links, with `rel="noopener noreferrer nofollow"`. Any other target, such as `javascript:`, `data:`, or a relative path, shows its text without a link. The same rule covers `<…>` autolinks. Relative links are left out because they would point at `gm` pages, not at repository files.
- **Images** are replaced by their alt text. No `<img>` is produced, so a document cannot trigger a request.
- **Extensions**: tables and strikethrough only. Table alignment uses the `align` attribute, because the CSP blocks inline styles.
- **No generated IDs or custom attributes**, so a document cannot create an anchor that collides with the page.
- **Size limit**: text over 256 KiB is shown as escaped plain text instead of being parsed.
- The Content-Security-Policy does not change.

### Preview page
Replaced by the run file page of `specs/0006-file-viewer/spec.md`. Files in the artifacts directory have no preview; they are listed by name, as today.

## 7. HTML and CSS
- **No JavaScript**: no `<script>`, inline event handlers, inline styles, or auto-refresh. The only exception is the development-only `gmark_script_url` setting (MVP spec §2.3), which is off by default.
- **Styles**: the vendored `s-bahn.css` stays unchanged. Additions go into `gm.css` and use its colour variables, so light and dark both follow `prefers-color-scheme`.
- **Phone first**: one column from 360 px wide. The page itself never scrolls sideways; wide tables and code blocks scroll inside their own box.
- **Tap targets**: the project switcher and its rows, tabs, ticket and run rows, `<summary>` rows, and buttons are at least 48 px high.
- **Accessibility**: project rows and tabs are ordinary links inside a labelled `<nav>`, with `aria-current="page"` on the current one. The switcher is a native `<details>`, so its summary and rows can be reached and used by keyboard. Every state is written as text, never shown by colour alone. Keyboard focus stays visible. Headings inside rendered Markdown are styled smaller than the page's own.

### State badges
Badges show the shared state label exactly as CLI text and `--json` do; only the colour is the web UI's own.

| Label | Badge |
|---|---|
| `passed` | green |
| `failed`, `unvalidated` | amber |
| `error`, `unreadable` | red |
| `working`, `validating`, `merging` | solid blue |
| `waiting` | pale blue |
| `merged`, `superseded`, `cancelled`, any other | plain grey |

### Status lamp
Superseded by `specs/0007-status-lamp-colors/spec.md` §4–§5: blue when idle, green when running, red only for errors, with the ring unchanged.

The `Gitomat` link in the header starts with the Gitomat G, drawn like the gmlamp widget: the favicon's G without its green circle, filled cream `#F6F3F2` and scaled onto a round lamp in the same proportion as on the favicon, green `#2fbf5a` when `overall.running` is true and red `#d94040` when it is false, with an orange ring around it when `overall.needs_attention` is true. It sits on the blue brand block without a tile or a caption, as inline SVG whose colours are SVG attributes, because the CSP refuses inline styles. Its colours are fixed and do not follow the theme.

- Every page reads `overall` from `app.Status` for all projects, the function behind `gm --json status`, when it renders. It does not update while the page is open.
- If the status cannot be read, the lamp is red and ringed, as for a run that cannot be read.
- The project switcher (§5) draws the same lamp, smaller, for each project from that project's own `overall`.

### Page loads
- **Stylesheet caching**: pages link the stylesheet at `/static/style-<hash>.css`, where the hash is taken from its content. It is served with `Cache-Control: public, max-age=31536000, immutable`. `/static/style.css` redirects to it, and any other hash is a 404; neither is marked cacheable.
- **Compression**: HTML pages and the stylesheet are sent with gzip when `Accept-Encoding` allows it, and always carry `Vary: Accept-Encoding`. Images and `diff.patch` are sent as they are.

## 8. Tests
All tests use temporary state directories, local repositories, and fake runners, as today.

- **Handles** (`internal/ids`): stored ID to handle and back, four-digit numbers, project names with digits, dots, and hyphens; long and short input accepted; missing project, too few digits, and wrong kind rejected.
- **Phase rule** (`internal/runstate`), table-driven: no runs; each busy state; passed and unvalidated with and without changes; failed; error; only stopped; superseded parent with an open child; a run in state error next to a merged one, before and after it is stopped; new run after a merge.
- **Damaged files** (`internal/app`): invalid ticket file, missing ticket file with and without runs, corrupt log, unreadable branch. Other tickets stay listed.
- **CLI output**: handles in tables, confirmations, and errors; `superseded` versus `cancelled`; lineage note; `PHASE` column; runs in `gm ticket show`; short and long arguments give the same result; existing `--json` fields keep their values.
- **Web routes** (`httptest`): lists for all and one project, both tabs, project rows keeping the tab, 400 for a bad `state`, 404 for an unknown project, existing run and ticket URLs, and no route for creating tickets or starting new runs.
- **Web pages**: runs nested under the right ticket, groups and their order, closed tickets, tickets without runs, deleted tickets missing from lists but reachable, lineage and forward links, `superseded` label, exactly the allowed action forms, the `Cancel` label and no `Stop` button.
- **Breadcrumbs**: the ticket and run pages each show exactly one breadcrumb with the items of §5, as an ordered list in `<nav aria-label="Breadcrumb">`, inside the meta row directly after the `<h1>` and before the status badge, with no breadcrumb above the `<h1>`; the project and, on the run page, the ticket are links to their pages, and the last item is plain text marked `aria-current="page"`; the meta row shows no ticket or run handle; the project page and the all-projects list have none.
- **Project switcher**: closed text for all and one project, still one line; `All projects` first, branch and SHA of each project, current choice marked, an unreadable repo, and no pills or footer. Each project row has its own lamp (colours superseded by `specs/0007-status-lamp-colors/spec.md` §9): green for a busy run, red without one, the ring for a run that needs attention, both together, and red and ringed for an unreadable run log, each with its screen-reader text; and its `open · closed` counts matching the tabs for that project, without deleted tickets. The `All projects` row shows the header's lamp and the totals.
- **Run page**: section order with actions last and no jump link, ticket link in the header breadcrumb, and no frozen ticket, decision trace, or worktree path, even if the recorded message contains one.
- **Notices**: failure text by reason and offered actions, and stale text with and without Update.
- **State badges**: colour of every state, with the same label as the CLI and `--json`.
- **Status lamp** (superseded by `specs/0007-status-lamp-colors/spec.md` §9): green, red, and the ring for each combination of `overall`, with the lamp directly before the name in the brand link; served pages follow `gm --json status` for a waiting run, a cancelled run, and an unreadable config.
- **Timeline and Validation cards**: stages and verdicts grouped by round, Round 1 first; Timeline rounds collapsed, only the latest Validation round open; squares coloured by status; no findings count in the Validation heading; finding severity, location, and text on separate lines; long texts cut with **show more**; earlier-commit verdicts with plain badges and no `stale` marker; blank summaries omitted.
- **Page loads**: immutable stylesheet at its hashed address, redirect from `/static/style.css`, 404 for an old hash; gzip only when accepted, with the same content and security headers as the plain response, and never for images or `diff.patch`.
- **Markdown safety**: raw HTML and `<script>`; `javascript:`, `data:`, relative, mixed-case, and entity-encoded link targets; autolinks; images; aligned tables without inline styles; text over the size limit; command output left unrendered.
- **Preview**: the old `/preview` route answers `302` to the run file page with `mode=preview`, keeping the path; the destination's responses are tested by `specs/0006-file-viewer/spec.md` §7.
- **Zero JavaScript**: every page type has no `<script>`, `on…=` attribute, `style=` attribute, or meta refresh, and sends the existing CSP.
- **Parity**: tickets, phases, open runs, lineage, and labels on the pages match `gm ticket list --json`, `gm ticket show --json`, and `gm status --json` for the same fixture. The existing action parity tests stay.

## 9. Proposals Beyond HC's Decisions
None of these blocks the work. They are built as written unless HC objects when approving this spec:
1. Short handles are accepted as CLI input; raw output such as `--log` keeps stored IDs (§1).
2. A superseded run links forward to its replacement (§4).
3. The Open tab has three groups (§5). Replaced by the groups of 0004 §6.

HC asked for the open/closed rule to be defined here, so §2 also deserves a look: a ticket closes only when every run is settled, and stopping it (**Cancel** in the web UI) is how a leftover run is settled.

## 10. Duration Trace
How long each stage of a run took is derived from the timestamps in `events.jsonl` each time the run is read. Nothing is stored, and no event or field is added.

- **Derivation**: `runstate.Trace(events, now)`, a pure function. It replays the log and returns spans in order:
  | Kind | From | To |
  |---|---|---|
  | `queue` | the run becoming `waiting` (`run_queued`, or `run_resumed`) | the first step start, or the run ending first |
  | `change` | `change_started` | the next event (normally `change_finished`) |
  | `evaluator` | `evaluator_started` | the next event (normally `evaluator_finished`) |
  | `outcome` | the run becoming `passed`, `unvalidated`, `failed`, or `error` | merge, stop, supersede, or resume; merging and a blocked merge (`land_requested`, `land_blocked`) do not end it |
- A span that has not ended is **live**: it has no `ended_at`, and its duration runs up to the time of the read.
- **Damaged or odd logs**: replay stops at the first event that does not apply, and spans still open at that point are dropped. A timestamp earlier than its span's start gives `0s`, never a negative duration. An event without a timestamp starts no span.
- **Read model**: `RunDetail.Trace` (`trace` in `gm status <run> --json`) holds each span's `kind`, `step`, `evaluator`, `round`, `state` (of an outcome span), `status`, `started_at`, `ended_at`, `duration_ms`, and `live`. `status` is `waiting` for a queue span and the `state` for an outcome span. A step span is `running` while live; it then is `passed`, `failed`, or `error` by its outcome (a change step that finished passed), `error` if the run errored during it, and `skipped` if the run was cancelled during it. `Span.Label` and `Span.DurationText` give the text both adapters show, such as `waiting`, `review / codex · round 2`, `passed`, and `3m 12s so far`; `Span.Name` is the label without the round.
- **CLI**: `gm status <run>` prints one `stage` line per span.
- **Web**: the run page's **Timeline** card shows the same spans grouped by round (§5, Run page), each with its `Span.Name`, a square for its `status`, and its duration, without JavaScript. The **Validation** card shows the evaluator spans the same way.

## 11. Step Progress
Where each workflow step of a ticket's latest run stands is derived from the run's frozen workflow and its `events.jsonl` each time the ticket is read. Nothing is stored, and no event or field is added to the log.

- **Derivation**: `runstate.Progress(events, steps)`, a pure function. `steps` are the step names of the frozen workflow in order; without a valid snapshot they come from the step events in the order they first appear. Each step is `waiting`, `running`, `passed`, `failed`, or `skipped` (step statuses, not run states):
  | Event | Status of its step |
  |---|---|
  | `change_started`, `evaluator_started` | `running`; later steps go back to `waiting` (a loop back runs them again) |
  | `change_finished` | `passed`; later steps go back to `waiting` |
  | `decision` with rule `all_accepted` | `passed` |
  | any other `decision` | `failed` |
  | `run_ended` while a step is running | `failed` |
  | `run_resumed` | the failed step is `waiting` again |
  When a run is `failed`, `merged`, or `cancelled`, its waiting and running steps are `skipped`. A run in state `error` keeps them `waiting`, because it can be resumed. Replay stops at the first event that does not apply, so a damaged log shows what is known.
- **Read model**: `TicketDetail.Progress` (`progress` in `gm ticket list --json` and `gm ticket show --json`) holds the `run_id` of the ticket's highest-numbered run and its `steps`, each with `step`, `status`, and `round` (the round it last started in). It is omitted for a ticket without runs and when that run's log cannot be read.
- **CLI**: `gm ticket show` prints `steps       003: implement passed, test running, review waiting` below the phase.
- **Web**: each ticket row of the ticket lists has a collapsed `<details>` element below its nested runs, summarised as `Steps · run 003 · 1 of 3 passed`. Open, it lists the steps in order, with the step name in monospace on the left and a status LED (`sb-led`) with its uppercase label on the right, then, unless a nested run row above already shows that run, the run's number as a link to the run page, its state badge, and how long ago it was queued (the UTC time as its tooltip). A ticket without runs has no such element. No JavaScript is used.
