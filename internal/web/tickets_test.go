package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	f.holdDaemonLock()
	other := gittest.NewRepo(t, "other", "main")
	cliData[app.InitResult](f, "init", other)
	otherHead := "main @ " + short(gittest.Git(t, other, "rev-parse", "main"))
	const (
		current = ` aria-current="page"`
		text    = `<span class="gm-switcher__text">`
		row     = `<span class="gm-switcher__name">`
	)
	head := "main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main"))
	for target, want := range map[string][]string{
		"/": {
			`<summary>` + text + `All projects</span>`,
			`href="/"` + current + `>` + row, `href="/projects/demo">` + row, `href="/projects/other">` + row,
			`href="/"` + current + `>Open (1)<`, `href="/?state=closed">Closed (0)<`,
		},
		"/?state=closed": {
			`href="/?state=closed"` + current + `>` + row, `href="/projects/demo?state=closed">` + row,
			`href="/">Open (1)<`, `href="/?state=closed"` + current + `>Closed (0)<`, "No closed tickets.",
		},
		"/projects/other": {
			`<summary>` + text + `other · main @ `,
			`href="/">` + row, `href="/projects/demo">` + row, `href="/projects/other"` + current + `>` + row,
			`href="/projects/other"` + current + `>Open (0)<`, `href="/projects/other?state=closed">Closed (0)<`, "No open tickets.",
		},
		"/projects/demo?state=closed": {
			`<summary>` + text + `demo · ` + head + `</span>`,
			`href="/projects/demo?state=closed"` + current + `>` + row, `href="/projects/demo">Open (1)<`,
		},
	} {
		body := f.page(target)
		wantContains(t, body, want...)
		// Only the switcher row and the tab are current: a project page has no
		// breadcrumbs.
		if n := strings.Count(body, current); n != 2 {
			t.Errorf("GET %s marks %d items as current, want 2", target, n)
		}
		wantEqual(t, target+" rows", all(`<a class="gm-switcher__row"[^>]*>(.*?)</a>`, body), []string{
			"running All projects 1 open · 0 closed",
			"running demo 1 open · 0 closed " + head,
			"idle other 0 open · 0 closed " + otherHead,
		})
		if switcher, tabs := strings.Index(body, `<details class="gm-switcher">`), strings.Index(body, `<nav class="gm-tabs"`); switcher < 0 || switcher > tabs {
			t.Errorf("GET %s has no closed project switcher above the tabs", target)
		}
	}
}

// TestSwitcherWithUnreadableRepo checks that a broken repo stays selectable and
// does not hide the other projects. Its problem makes its lamp, and the one of
// all projects, red with no ring.
func TestSwitcherWithUnreadableRepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.holdDaemonLock()
	other := gittest.NewRepo(t, "other", "main")
	cliData[app.InitResult](f, "init", other)
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "switcher", all(`<a class="gm-switcher__row"[^>]*>(.*?)</a>`, f.page("/projects/demo")),
		[]string{
			"error All projects 1 open · 0 closed",
			"running demo 1 open · 0 closed main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main")),
			"error other 0 open · 0 closed main",
		})
}

// TestBreadcrumbs checks that the ticket and run pages start with their title
// and carry their one breadcrumb in the meta row before the status badge, in
// place of the ticket and run handles, and that other pages, including the
// project page whose switcher already names the project, have none.
func TestBreadcrumbs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const (
		item    = `<li class="gm-crumbs__item">`
		current = `<span aria-current="page">`
		project = item + `<a href="/projects/demo">demo</a></li>`
		nav     = `<nav class="gm-crumbs" aria-label="Breadcrumb"><ol class="gm-crumbs__list">`
	)
	for _, c := range []struct{ target, want string }{
		{"/projects/demo", ""},
		{"/projects/demo?state=closed", ""},
		{"/projects/demo/files", ""},
		{firstTicketPath, project + item + current + `001</span></li>`},
		{firstRunPath, project + item + `<a href="` + firstTicketPath + `">001</a></li>` + item + current + `001</span></li>`},
		{"/projects/demo/workflows", ""},
		{"/", ""},
		{"/?state=closed", ""},
	} {
		body := f.page(c.target)
		if c.want == "" {
			wantMissing(t, body, `<nav class="gm-crumbs"`, "Breadcrumb")
			continue
		}
		if !regexp.MustCompile(`<main class="gm-main">\s*<h1 class="sb-headline-md">`).MatchString(body) {
			t.Errorf("GET %s: the main content does not start with the <h1>", c.target)
		}
		if n := strings.Count(body, `aria-label="Breadcrumb"`); n != 1 {
			t.Errorf("GET %s has %d breadcrumbs, want 1", c.target, n)
		}
		meta := regexp.MustCompile(`(?s)</h1>\n<div class="gm-meta">(.*?)</div>`).FindStringSubmatch(body)
		if meta == nil {
			t.Errorf("GET %s has no meta row directly after the <h1>", c.target)
			continue
		}
		if !strings.HasPrefix(meta[1], nav+c.want+"</ol></nav>\n"+`<span class="sb-badge`) {
			t.Errorf("GET %s meta row does not start with the breadcrumb and then the badge:\n%s", c.target, meta[1])
		}
		wantMissing(t, meta[1], "demo/001", "sb-mono")
	}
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
	wantContains(t, list, `<h2 class="sb-card__title">Open</h2>`, "demo/001 · 2 runs", `href="`+childPath+`"`, "← 001 (revise)")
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
	wantContains(t, f.page(firstRunPath), stamp(waiting.UpdatedAt)+`</div>`)

	f.post(firstRunPath+"/stop", nil)
	stopped := detail()
	if stopped.State != runstate.Cancelled || stopped.UpdatedAt.Before(waiting.UpdatedAt) {
		t.Errorf("stopped run = %+v", stopped.RunSummary)
	}
	closed := f.page("/?state=closed")
	wantContains(t, closed, `href="`+firstRunPath+`"`, `<span class="gm-note">· `+stamp(stopped.UpdatedAt)+`</span>`)
	wantContains(t, f.page(firstRunPath), stamp(stopped.UpdatedAt)+`</div>`)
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
	wantContains(t, f.page("/"), `<h2 class="sb-card__title">Open</h2>`, `href="`+path+`"`, "demo/002 · 0 runs")
	wantContains(t, f.page("/projects/demo"), `<details class="gm-group" open>`, "No milestone (2)")
	wantContains(t, f.page(path), "Not started", command, "<strong>Rendered</strong> &lt;b&gt;text&lt;/b&gt;")

	counts := func(text string) string {
		return `<span class="gm-switcher__text gm-switcher__counts">` + text + `</span>`
	}
	if n := strings.Count(f.page("/"), counts("2 open · 0 closed")); n != 2 {
		t.Errorf("%d switcher rows count both tickets, want all projects and demo", n)
	}

	cliData[app.TicketDeleteResult](f, "ticket", "delete", "demo/ticket-002")
	for _, target := range []string{"/", "/?state=closed", "/projects/demo", "/projects/demo?state=closed"} {
		body := f.page(target)
		wantMissing(t, body, path)
		if n := strings.Count(body, counts("1 open · 0 closed")); n != 2 {
			t.Errorf("GET %s: %d switcher rows leave out the deleted ticket, want all projects and demo", target, n)
		}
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
		`<span class="sb-mono">implement</span>`, `<span class="sb-mono">test</span>`, `<span class="sb-mono">review</span>`)
	wantMissing(t, body, `<a class="gm-tap" href="`+firstRunPath+`">Run 001</a>`)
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
	f.holdDaemonLock()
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

	// The unreadable log makes the lamp of its project red and ringed, even with
	// a live daemon and the busy first run.
	head := "main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main"))
	wantEqual(t, "switcher", all(`<a class="gm-switcher__row"[^>]*>(.*?)</a>`, body), []string{
		"error, needs attention All projects 3 open · 0 closed",
		"error, needs attention demo 3 open · 0 closed " + head,
	})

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
		`<h1 class="sb-headline-md">Add &lt;feature&gt;</h1>`, `aria-label="Breadcrumb"`, `href="` + firstTicketPath + `">001</a>`,
		`<span aria-current="page">001</span>`, `<span class="sb-badge sb-badge--attention">failed</span>`, "1 evaluator · 1 finding",
		">Run</h2>", ">Timeline</h2>", ">Validation</h2>", `<details class="gm-round" open>`, "Round 1",
		`<h3 class="gm-verdict__title">test <span class="sb-badge sb-badge--attention">fail</span></h3>`,
		`<p class="gm-text">`,
		`<p class="gm-finding__severity"><span class="sb-tag">blocker</span></p>`, `<p class="gm-text">`,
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
