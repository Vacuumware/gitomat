package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/web"
)

const firstTicketPath = "/projects/demo/tickets/ticket-001"

func wantMissing(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(body, s) {
			t.Errorf("unexpected %q in\n%s", s, body)
		}
	}
}

func TestTicketListNavigation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cliData[app.InitResult](f, "init", gittest.NewRepo(t, "other", "main"))
	const (
		current = ` aria-current="page"`
		text    = `<span class="gm-switcher__text">`
	)
	head := "main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main"))
	for target, want := range map[string][]string{
		"/": {
			`<summary>` + text + `All projects</span>`,
			`href="/"` + current + `>` + text + `All projects<`, `href="/projects/demo">` + text + `demo<`, `href="/projects/other">` + text + `other<`,
			`href="/"` + current + `>Open (1)<`, `href="/?state=closed">Closed (0)<`,
		},
		"/?state=closed": {
			`href="/?state=closed"` + current + `>` + text + `All projects<`, `href="/projects/demo?state=closed">` + text + `demo<`,
			`href="/">Open (1)<`, `href="/?state=closed"` + current + `>Closed (0)<`, "No closed tickets.",
		},
		"/projects/other": {
			`<summary>` + text + `other · main @ `,
			`href="/">` + text + `All projects<`, `href="/projects/demo">` + text + `demo<`, `href="/projects/other"` + current + `>` + text + `other<`,
			`href="/projects/other"` + current + `>Open (0)<`, `href="/projects/other?state=closed">Closed (0)<`, "No open tickets.",
		},
		"/projects/demo?state=closed": {
			`<summary>` + text + `demo · ` + head + `</span>`,
			`href="/projects/demo?state=closed"` + current + `>` + text + `demo<`, `href="/projects/demo">Open (1)<`,
		},
	} {
		body := f.page(target)
		wantContains(t, body, want...)
		if n := strings.Count(body, current); n != 2 {
			t.Errorf("GET %s marks %d links as current, want a project and a tab", target, n)
		}
		if switcher, tabs := strings.Index(body, `<details class="gm-switcher">`), strings.Index(body, `<nav class="gm-tabs"`); switcher < 0 || switcher > tabs {
			t.Errorf("GET %s has no closed project switcher above the tabs", target)
		}
	}
}

// TestSwitcherWithUnreadableRepo checks that a broken repo stays selectable and
// does not hide the other projects.
func TestSwitcherWithUnreadableRepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := gittest.NewRepo(t, "other", "main")
	cliData[app.InitResult](f, "init", other)
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "switcher", all(`<a class="gm-switcher__row"[^>]*>(.*?)</a>`, f.page("/projects/demo")),
		[]string{"All projects", "demo main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main")), "other main"})
}

func TestTicketListWithoutProjects(t *testing.T) {
	t.Parallel()
	getenv := func(string) string { return "" }
	st := store.New(filepath.Join(t.TempDir(), "state"), getenv)
	f := &fixture{t: t, st: st, getenv: getenv, handler: web.Handler(st, getenv, web.Options{})}
	wantContains(t, f.page("/"), "No projects yet.", "<code>gm init</code>")
	if rec := f.get("/projects/demo"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /projects/demo = %d, want 404", rec.Code)
	}
}

// TestLineage follows a revised run through the ticket list and the ticket and
// run pages.
func TestLineage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stopDaemon := f.startDaemon(writeFeature)
	head := f.waitFor(firstRun, runstate.Passed).HeadSHA
	stopDaemon()
	const childPath = "/projects/demo/runs/ticket-001-run-002"
	if loc := f.post(firstRunPath+"/revise", url.Values{"sha": {head}, "comment": {"Say goodbye."}}); loc != childPath {
		t.Fatalf("revise redirects to %s", loc)
	}

	parentLink := `href="` + firstRunPath + `">← 001 (revise)</a>`
	childLink := `href="` + childPath + `">→ 002</a>`
	list := f.page("/")
	wantContains(t, list, "In progress", "demo/001 · 2 runs", `href="`+childPath+`"`, "← 001 (revise)")
	wantMissing(t, list, "superseded", `href="`+firstRunPath+`"`)

	ticket := f.page(firstTicketPath)
	wantContains(t, ticket, parentLink, childLink, "superseded")
	wantMissing(t, ticket, "cancelled")
	if strings.Index(ticket, `href="`+childPath+`"`) > strings.Index(ticket, `href="`+firstRunPath+`"`) {
		t.Error("the runs are not listed newest first")
	}

	wantContains(t, f.page(childPath), parentLink, "demo/001-002")
	parent := f.page(firstRunPath)
	wantContains(t, parent, childLink, "demo/001-001", `<span class="sb-badge">superseded</span>`)
	wantMissing(t, parent, ">Actions</h2>", "<form")

	if loc := f.post(childPath+"/stop", nil); loc != childPath {
		t.Fatalf("stop redirects to %s", loc)
	}
	closed := f.page("/projects/demo?state=closed")
	wantContains(t, closed, `href="`+childPath+`"`, "cancelled")
	wantMissing(t, closed, `href="`+firstRunPath+`"`, "superseded")
}

// TestRelativeTimes follows the time of a run's latest status change on the
// ticket rows of both tabs and on the run page.
func TestRelativeTimes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stamp := func(at time.Time) string {
		return `<time class="gm-ago" datetime="` + at.UTC().Format(time.RFC3339) + `" title="` + utc(at) + `">just now</time>`
	}
	detail := func() app.RunDetail { return cliData[app.RunDetail](f, "status", "demo/"+firstRun) }

	waiting := detail()
	if !waiting.UpdatedAt.Equal(waiting.QueuedAt) {
		t.Errorf("waiting run updated at %s, queued at %s", waiting.UpdatedAt, waiting.QueuedAt)
	}
	wantContains(t, f.page("/"), `<span class="gm-note">· `+stamp(waiting.UpdatedAt)+`</span>`)
	wantContains(t, f.page(firstRunPath), stamp(waiting.UpdatedAt)+`</p>`)

	f.post(firstRunPath+"/stop", nil)
	stopped := detail()
	if stopped.State != runstate.Cancelled || stopped.UpdatedAt.Before(waiting.UpdatedAt) {
		t.Errorf("stopped run = %+v", stopped.RunSummary)
	}
	closed := f.page("/?state=closed")
	wantContains(t, closed, `href="`+firstRunPath+`"`, `<span class="gm-note">· `+stamp(stopped.UpdatedAt)+`</span>`)
	wantContains(t, f.page(firstRunPath), stamp(stopped.UpdatedAt)+`</p>`)
	wantMissing(t, closed, "<script")
}

func TestTicketsWithoutRunsAndDeletedTickets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cliData[app.Ticket](f, "ticket", "new", "demo", "--title", "Later", "--body", "**Rendered** <b>text</b>", "--actor", "alice")
	const (
		path    = "/projects/demo/tickets/ticket-002"
		command = "gm run new demo/002"
	)
	wantContains(t, f.page("/"), "Not started", `href="`+path+`"`, "demo/002 · 0 runs")
	wantContains(t, f.page(path), "Not started", command, "<strong>Rendered</strong> &lt;b&gt;text&lt;/b&gt;")

	cliData[app.TicketDeleteResult](f, "ticket", "delete", "demo/ticket-002")
	for _, target := range []string{"/", "/?state=closed", "/projects/demo", "/projects/demo?state=closed"} {
		wantMissing(t, f.page(target), path)
	}
	body := f.page(path)
	wantContains(t, body, "Later", `<span class="sb-badge">deleted</span>`)
	wantMissing(t, body, command)
}

// TestStepProgressOnTicketList follows the steps of a run on the ticket list
// from waiting to passed, next to a ticket without runs.
func TestStepProgressOnTicketList(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cliData[app.Ticket](f, "ticket", "new", "demo", "--title", "Later", "--actor", "alice")
	const waiting = `<span class="sb-led sb-led--inactive"><span class="sb-led__dot" aria-hidden="true"></span><span class="sb-led__label">waiting</span></span>`
	const passed = `<span class="sb-led sb-led--ok"><span class="sb-led__dot" aria-hidden="true"></span><span class="sb-led__label">passed</span></span>`

	body := f.page("/")
	wantContains(t, body, `<details class="gm-steps">`, "run 001 · 0 of 3 passed",
		`<span class="sb-mono">implement</span>`, `<span class="sb-mono">test</span>`, `<span class="sb-mono">review</span>`,
		`<a class="gm-tap" href="`+firstRunPath+`">Run 001</a>`)
	if n := strings.Count(body, waiting); n != 3 {
		t.Errorf("%d waiting steps, want 3", n)
	}
	if n := strings.Count(body, `<details class="gm-steps"`); n != 1 {
		t.Errorf("%d step blocks, want none for the ticket without runs", n)
	}
	f.checkTicketLists()

	f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Passed)
	body = f.page("/")
	wantContains(t, body, "run 001 · 3 of 3 passed")
	if n := strings.Count(body, passed); n != 3 {
		t.Errorf("%d passed steps, want 3", n)
	}
	list := f.checkTicketLists()
	if p := list.Tickets[0].Progress; p == nil || p.RunID != firstRun || len(p.Steps) != 3 || p.Steps[2].Step != "review" || p.Steps[2].Status != runstate.StepPassed {
		t.Errorf("progress = %+v", p)
	}
	if list.Tickets[1].Progress != nil {
		t.Errorf("ticket without runs has progress %+v", list.Tickets[1].Progress)
	}
}

func TestDamagedTicketsStayListed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	corrupt := f.newRun("Corrupt log")
	invalid := f.newRun("Invalid file")
	if err := os.WriteFile(f.st.EventsPath("demo", corrupt), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.st.TicketPath("demo", "ticket-003"), []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := f.page("/")
	wantContains(t, body, "Open (3)", "Add &lt;feature&gt;", "Corrupt log", "unreadable", "gm-notice--error", "invalid ticket ",
		`<span class="gm-ticket__title">ticket-003</span>`, `href="`+pathOf(corrupt)+`"`, `href="`+pathOf(invalid)+`"`)

	ticket := f.page("/projects/demo/tickets/ticket-002")
	wantContains(t, ticket, "gm-notice--error", "unreadable", `href="`+pathOf(corrupt)+`"`)
	wantMissing(t, ticket, "gm run new", "0001-01-01")
}

func TestRunPageOrder(t *testing.T) {
	t.Parallel()
	f := workflowFixture(t, `---
schema_version: 2
name: default
steps:
  - {name: implement, change: {runner: codex}}
  - {name: test, check: [{run: ["false"]}]}
---

## implement
Implement it.
`)
	f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Failed)
	gittest.WriteFile(t, f.st.ArtifactsDir("demo", firstRun), "notes.txt", "notes")

	body := f.page(firstRunPath)
	at := 0
	for _, part := range []string{
		`<h1 class="sb-headline-md">Add &lt;feature&gt;</h1>`, `href="` + firstTicketPath + `">demo/001</a>`,
		"demo/001-001", `<span class="sb-badge sb-badge--attention">failed</span>`, "1 evaluator · 1 finding",
		">Run</h2>", `<details class="sb-card gm-review" open>`, "<summary>Review · 1 finding</summary>",
		`<h3 class="gm-verdict__title">test <span class="sb-badge sb-badge--attention">fail</span></h3>`,
		`<p class="gm-note">Step test · round 1</p>`, `<p class="gm-text">`,
		`<span class="sb-tag">blocker</span>`, `<p class="gm-text">`,
		">Diff</h2>", ">Artifacts</h2>",
		">Actions</h2>", `action="` + firstRunPath + `/revise"`, `action="` + firstRunPath + `/stop"`, ">Cancel</button>",
		"</section>\n\n</main>",
	} {
		i := strings.Index(body[at:], part)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in\n%s", part, body)
		}
		at += i + len(part)
	}
	if n := strings.Count(body, "<form"); n != 2 {
		t.Errorf("%d forms, want revise and stop", n)
	}
	wantMissing(t, body, "The ticket body.", `href="#`, ">Checks</h2>")
}
