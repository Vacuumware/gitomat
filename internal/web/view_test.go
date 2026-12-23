package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

func TestLampLooks(t *testing.T) {
	const (
		bulb  = `<circle class="gm-lamp__bulb" cx="32" cy="32" r="24" fill="`
		green = bulb + `#2fbf5a"/>`
		red   = bulb + `#d94040"/>`
		ring  = `<circle class="gm-lamp__ring" cx="32" cy="32" r="29" fill="none" stroke="#f08a24" stroke-width="6"/>`
		g     = `<path class="gm-lamp__g" transform="translate(32 32) scale(0.15) translate(-128 -128)" d="M228 92L228 72L182 26L74 26L28 72L28 184L74 230L182 230L228 184L228 134L150 134L150 166L196 166L196 198L60 198L60 58L196 58L196 92Z" fill="#F6F3F2"/></svg>`
	)
	for _, c := range []struct {
		overall app.Overall
		want    []string
		banned  []string
	}{
		{app.Overall{Running: true}, []string{green}, []string{red, ring}},
		{app.Overall{}, []string{red}, []string{green, ring}},
		{app.Overall{Running: true, NeedsAttention: true}, []string{ring + green}, []string{red}},
		{app.Overall{NeedsAttention: true}, []string{ring + red}, []string{green}},
	} {
		var page strings.Builder
		if err := templates[c.overall].ExecuteTemplate(&page, "head", "Title"); err != nil {
			t.Fatal(err)
		}
		body := page.String()
		for _, want := range append(c.want, g, `<a class="sb-navbar__brand gm-brand" href="/"><svg class="gm-lamp"`, "</svg>Gitomat</a>") {
			if !strings.Contains(body, want) {
				t.Errorf("%+v: missing %q in\n%s", c.overall, want, body)
			}
		}
		for _, b := range c.banned {
			if strings.Contains(body, b) {
				t.Errorf("%+v: unexpected %q in\n%s", c.overall, b, body)
			}
		}
		// The lamp is the svg, the optional ring, the bulb, and the G: no tile, no text.
		lamp := body[strings.Index(body, "<svg"):strings.Index(body, "</svg>")]
		elements := 3
		if c.overall.NeedsAttention {
			elements = 4
		}
		if n := strings.Count(lamp, "<"); n != elements {
			t.Errorf("%+v: lamp has %d elements:\n%s", c.overall, n, lamp)
		}
	}
}

func TestTicketListGroupsAndOrder(t *testing.T) {
	early := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	var res app.TicketListResult
	for _, c := range []struct {
		project, number, phase string
		updated                time.Time
	}{
		{"a", "001", runstate.NotStarted, late},
		{"a", "002", runstate.NeedsYou, early},
		{"a", "999", runstate.NeedsYou, early},
		{"a", "1000", runstate.NeedsYou, early},
		{"a", "004", runstate.Closed, early},
		{"b", "001", runstate.NeedsYou, early},
		{"b", "002", runstate.NeedsYou, late},
		{"b", "003", runstate.InProgress, early},
		{"b", "004", runstate.Closed, late},
	} {
		res.Tickets = append(res.Tickets, app.TicketDetail{
			Ticket: app.Ticket{Project: c.project, TicketID: "ticket-" + c.number}, Phase: c.phase, UpdatedAt: c.updated,
			Problems: []string{c.project + "/" + c.number},
		})
	}
	for tab, want := range map[string][]string{
		openTab:   {"Needs you: b/002 a/1000 a/999 a/002 b/001", "In progress: b/003", "Not started: a/001"},
		closedTab: {"Closed: b/004 a/004"},
	} {
		page := newTicketListPage([]app.ProjectHead{{Project: "a"}, {Project: "b"}}, "", tab, res)
		var got []string
		listed := 0
		for _, g := range page.Groups {
			line := g.Title + ":"
			for _, row := range g.Tickets {
				line += " " + row.Handle()
				listed++
			}
			got = append(got, line)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s tab = %q, want %q", tab, got, want)
		}
		if len(page.Problems) != listed {
			t.Errorf("%s tab: problems = %q, want those of its %d tickets", tab, page.Problems, listed)
		}
		if page.Tabs[0].Label != "Open (7)" || page.Tabs[1].Label != "Closed (2)" {
			t.Errorf("tabs = %+v", page.Tabs)
		}
	}
}

func TestInProgressPutsExecutingAheadOfQueued(t *testing.T) {
	early := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ticket := func(number, state string, updated time.Time) app.TicketDetail {
		id := "ticket-" + number
		runID := id + "-run-001"
		return app.TicketDetail{
			Ticket: app.Ticket{Project: "a", TicketID: id}, Phase: runstate.InProgress, UpdatedAt: updated,
			Runs:     []app.RunSummary{{Project: "a", TicketID: id, RunID: runID, State: state}},
			OpenRuns: []string{runID},
		}
	}
	res := app.TicketListResult{Tickets: []app.TicketDetail{
		ticket("001", runstate.Queued, early.Add(4*time.Hour)),
		ticket("002", runstate.Changing, early),
		ticket("003", runstate.Queued, early.Add(3*time.Hour)),
		ticket("004", runstate.Checking, early.Add(time.Hour)),
		ticket("005", runstate.Queued, early.Add(2*time.Hour)),
	}}
	page := newTicketListPage([]app.ProjectHead{{Project: "a"}}, "a", openTab, res)
	var got []string
	for _, row := range page.Groups[0].Tickets {
		got = append(got, row.Handle())
	}
	want := []string{"a/004", "a/002", "a/001", "a/003", "a/005"}
	if page.Groups[0].Title != "In progress" || !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", page.Groups[0].Title, got, want)
	}
}

func TestNestedRuns(t *testing.T) {
	run := func(number string) app.RunSummary {
		return app.RunSummary{RunID: "ticket-001-run-" + number, State: runstate.Accepted}
	}
	ticket := app.TicketDetail{
		Ticket: app.Ticket{Project: "demo", TicketID: "ticket-001"},
		Runs:   []app.RunSummary{run("1000"), run("999"), run("001")},
	}
	nested := func(phase string, open ...string) []string {
		ticket.Phase, ticket.OpenRuns = phase, open
		row := newTicketRow(ticket)
		var got []string
		for _, r := range row.Nested {
			got = append(got, r.RunID+" "+r.Label())
		}
		return got
	}
	if got := nested(runstate.Closed); !slices.Equal(got, []string{"ticket-001-run-1000 accepted"}) {
		t.Errorf("closed ticket nests %q, want its newest run", got)
	}
	got := nested(runstate.NeedsYou, "ticket-001-run-999", "ticket-001-run-002", "ticket-001-run-001")
	want := []string{"ticket-001-run-999 accepted", "ticket-001-run-002 unreadable", "ticket-001-run-001 accepted"}
	if !slices.Equal(got, want) {
		t.Errorf("open ticket nests %q, want its open runs %q", got, want)
	}
	if row := newTicketRow(ticket); row.RunCount != 4 {
		t.Errorf("run count = %d, want the unreadable run included", row.RunCount)
	}
	ticket.Runs = nil
	if got := nested(runstate.Closed); len(got) != 0 {
		t.Errorf("ticket without readable runs nests %q", got)
	}
}

func TestStepProgressInTicketRows(t *testing.T) {
	const runID = "ticket-001-run-002"
	queuedAt := time.Date(2026, 12, 22, 9, 30, 0, 0, time.UTC)
	updatedAt := time.Now().Add(-3*time.Minute - 10*time.Second)
	progress := &app.RunProgress{RunID: runID, Steps: []runstate.StepProgress{
		{Step: "implement", Status: runstate.StepPassed, Round: 2, ChangedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)},
		{Step: "test", Status: runstate.StepFail, Round: 1},
		{Step: `<script>alert("x")</script>`, Status: runstate.StepRunning, Round: 1},
		{Step: "review", Status: runstate.StepWaiting},
		{Step: "docs", Status: runstate.StepSkipped},
	}}
	busy := app.TicketDetail{
		Ticket:   app.Ticket{Project: "demo", TicketID: "ticket-001", Title: "Busy"},
		Phase:    runstate.InProgress,
		Runs:     []app.RunSummary{{Project: "demo", TicketID: "ticket-001", RunID: runID, State: runstate.Checking, Step: "review", QueuedAt: queuedAt, UpdatedAt: updatedAt}},
		OpenRuns: []string{runID},
		Progress: progress,
	}
	later := app.TicketDetail{Ticket: app.Ticket{Project: "demo", TicketID: "ticket-002", Title: "Later"}, Phase: runstate.NotStarted}
	res := app.TicketListResult{Tickets: []app.TicketDetail{busy, later}}
	var page strings.Builder
	if err := templates[app.Overall{}].ExecuteTemplate(&page, "dashboard.html", newTicketListPage([]app.ProjectHead{{Project: "demo"}}, "demo", openTab, res)); err != nil {
		t.Fatal(err)
	}
	body := page.String()

	_, block, found := strings.Cut(body, `<details class="gm-steps">`)
	block, _, closed := strings.Cut(block, `</details>`)
	if !found || !closed {
		t.Fatalf("no step progress in\n%s", body)
	}
	if n := strings.Count(body, `<details class="gm-steps"`); n != 1 {
		t.Errorf("%d step blocks, want one for the ticket with a run", n)
	}
	if strings.Index(body, ">Later<") < strings.LastIndex(body, "</details>") {
		t.Error("the ticket without runs has a step block")
	}
	led := func(class, label string) string {
		return `<span class="sb-led ` + class + `"><span class="sb-led__dot" aria-hidden="true"></span><span class="sb-led__label">` + label + `</span></span>`
	}
	wants := []string{
		`<summary>Steps <span class="gm-note">run 002 · 1 of 5 passed</span></summary>`,
		`<span class="sb-mono">implement</span> <span class="gm-note">round 2</span>`,
		`<time class="gm-ago" datetime="2025-01-02T03:04:05Z" title="2025-01-02 03:04 UTC">Jan 2, 2025</time>`, led("sb-led--ok", "passed"),
		`<span class="sb-mono">test</span></span>`, led("sb-led--error", "failed"),
		`<span class="sb-mono">&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;</span>`, led("sb-led--running", "running"),
		`<span class="sb-mono">review</span>`, led("sb-led--inactive", "waiting"),
		`<span class="sb-mono">docs</span>`, led("sb-led--inactive", "skipped"),
		`<a class="gm-tap" href="/projects/demo/runs/` + runID + `">Run 002</a> <span class="sb-badge sb-badge--info">reviewing</span>`,
		"queued 2026-12-22 09:30 UTC",
	}
	last := -1
	for _, want := range wants {
		i := strings.Index(block, want)
		if i < 0 {
			t.Errorf("missing %q in\n%s", want, block)
			continue
		}
		if i < last {
			t.Errorf("%q is out of order", want)
		}
		last = i
	}
	if n := strings.Count(block, "<time "); n != 1 {
		t.Errorf("%d step times, want one for the only step with a change", n)
	}
	if !strings.Contains(body, `<span class="gm-note">· <time class="gm-ago" datetime="`) || !strings.Contains(body, `">3m ago</time></span>`) {
		t.Errorf("no relative time on the nested run in\n%s", body)
	}
	for _, banned := range []string{"<script", " style=", " onclick=", "http-equiv"} {
		if strings.Contains(body, banned) {
			t.Errorf("page contains %q", banned)
		}
	}
}

// TestOnlyAgentTextIsRendered checks which summaries and findings of a run page
// are Markdown.
func TestOnlyAgentTextIsRendered(t *testing.T) {
	findings := []verdict.Finding{{Severity: "nit", Message: "**message**"}}
	const (
		renderedSummary = `<div class="gm-md"><p><strong>summary</strong></p>`
		renderedMessage = `<div class="gm-md"><p><strong>message</strong></p>`
		plainSummary    = `<p class="gm-text">**summary**</p>`
		plainMessage    = `<p class="gm-text">**message**</p>`
	)
	evaluator := func(runner, outcome string) app.RunDetail {
		return app.RunDetail{Verdicts: []app.EvaluatorVerdict{
			{Evaluator: "review", Runner: runner, Outcome: outcome, Summary: "**summary**", Findings: findings},
		}}
	}
	for _, c := range []struct {
		name   string
		detail app.RunDetail
		want   []string
	}{
		{"agent", evaluator("claude", workflow.Fail), []string{renderedSummary, renderedMessage}},
		{"failed agent", evaluator("claude", workflow.Error), []string{plainSummary, plainMessage}},
		{"command", evaluator("", workflow.Fail), []string{plainSummary, plainMessage}},
		{"v0.1 review", app.RunDetail{
			Reviews: []app.Review{{Verdict: "fail", Summary: "**summary**"}}, Findings: findings,
		}, []string{renderedSummary, renderedMessage}},
	} {
		var page strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(c.detail, "")); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{renderedSummary, renderedMessage, plainSummary, plainMessage} {
			if got, want := strings.Contains(page.String(), s), slices.Contains(c.want, s); got != want {
				t.Errorf("%s: page contains %q = %t, want %t", c.name, s, got, want)
			}
		}
	}
}

// reviewBlock renders the run page of d and returns its Review block.
func reviewBlock(t *testing.T, d app.RunDetail) string {
	t.Helper()
	var page strings.Builder
	if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(d, "")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page.String(), "<script") {
		t.Error("page has a script")
	}
	_, block, found := strings.Cut(page.String(), `<details class="sb-card gm-review"`)
	block, _, closed := strings.Cut(block, `<section`)
	if !found || !closed {
		t.Fatalf("no review block in\n%s", page.String())
	}
	return block
}

func TestTimingCard(t *testing.T) {
	render := func(d app.RunDetail) string {
		t.Helper()
		var page strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(d, "")); err != nil {
			t.Fatal(err)
		}
		return page.String()
	}
	page := render(app.RunDetail{Trace: []runstate.Span{
		{Kind: runstate.SpanQueue, DurationMS: 5000},
		{Kind: runstate.SpanChange, Step: "implement", Round: 1, DurationMS: 61_000},
		{Kind: runstate.SpanWaiting, State: runstate.Accepted, DurationMS: 7_200_000, Live: true},
	}})
	_, timing, found := strings.Cut(page, `<h2 class="sb-card__title">Timing</h2>`)
	timing, _, closed := strings.Cut(timing, `</section>`)
	if !found || !closed {
		t.Fatalf("no timing card in\n%s", page)
	}
	for _, want := range []string{
		`<dl class="gm-facts gm-trace">`,
		"<dt>queued</dt><dd>5s</dd>",
		"<dt>implement · round 1</dt><dd>1m 01s</dd>",
		"<dt>waiting (accepted)</dt><dd>2h 00m so far</dd>",
	} {
		if !strings.Contains(timing, want) {
			t.Errorf("missing %q in\n%s", want, timing)
		}
	}
	if i, j := strings.Index(page, ">Timing</h2>"), strings.Index(page, `gm-review"`); i > j {
		t.Error("the timing card follows the review block")
	}
	for _, banned := range []string{"<script", " style=", " onclick=", "http-equiv"} {
		if strings.Contains(page, banned) {
			t.Errorf("page contains %q", banned)
		}
	}
	if strings.Contains(render(app.RunDetail{}), ">Timing</h2>") {
		t.Error("a run without a trace has a timing card")
	}
}

func TestReviewShowsCurrentResultsFirst(t *testing.T) {
	old := []verdict.Finding{{Severity: "major", Message: "old finding"}}
	block := reviewBlock(t, app.RunDetail{Verdicts: []app.EvaluatorVerdict{
		{Evaluator: "old-a", Round: 1, Outcome: workflow.Fail, Stale: true, Findings: old},
		{Evaluator: "old-b", Round: 1, Outcome: workflow.Pass, Stale: true},
		{Evaluator: "old-c", Round: 2, Outcome: workflow.Error, Stale: true},
		{Evaluator: "new-a", Round: 3, Outcome: workflow.Pass},
		{Evaluator: "new-b", Round: 3, Outcome: workflow.Fail, Findings: []verdict.Finding{{Severity: "major", Message: "new finding"}}},
		{Evaluator: "new-c", Round: 3, Outcome: workflow.Error},
		{Evaluator: "new-d", Round: 3, Outcome: "other"},
	}})
	rest := block
	for _, part := range []string{
		`new-a <span class="sb-badge sb-badge--ok">pass</span>`,
		`new-b <span class="sb-badge sb-badge--attention">fail</span>`, "new finding",
		`new-c <span class="sb-badge sb-badge--error">error</span>`,
		`new-d <span class="sb-badge">other</span>`,
		`<details class="gm-earlier">`, "<summary>Earlier rounds (2)</summary>",
		`old-a <span class="sb-badge">fail</span>`, "old finding",
		`old-b <span class="sb-badge">pass</span>`,
		`old-c <span class="sb-badge">error</span>`,
		"</details>", "</details>",
	} {
		_, after, ok := strings.Cut(rest, part)
		if !ok {
			t.Fatalf("%q is missing or out of order in\n%s", part, block)
		}
		rest = after
	}
	if strings.Contains(block, "stale") {
		t.Errorf("review block has a stale marker:\n%s", block)
	}
}

func TestReviewWithoutEarlierRounds(t *testing.T) {
	block := reviewBlock(t, app.RunDetail{Verdicts: []app.EvaluatorVerdict{{Evaluator: "test", Outcome: workflow.Pass}}})
	if strings.Contains(block, "gm-earlier") {
		t.Errorf("review block has earlier rounds:\n%s", block)
	}
}

func TestBlankSummaryIsOmitted(t *testing.T) {
	for _, summary := range []string{"", " \n\t"} {
		block := reviewBlock(t, app.RunDetail{
			Verdicts: []app.EvaluatorVerdict{
				{Evaluator: "command", Outcome: workflow.Pass, Summary: summary},
				{Evaluator: "agent", Runner: "claude", Outcome: workflow.Pass, Summary: summary},
				{Evaluator: "earlier", Outcome: workflow.Pass, Summary: summary, Stale: true},
			},
			Reviews: []app.Review{{Verdict: "pass", Summary: summary}},
		})
		for _, element := range []string{`class="gm-text"`, `class="gm-md"`} {
			if strings.Contains(block, element) {
				t.Errorf("summary %q renders %s in\n%s", summary, element, block)
			}
		}
	}
}

func TestLegacyReviewBadges(t *testing.T) {
	for outcome, want := range map[string]string{
		"pass": `<span class="sb-badge sb-badge--ok">pass</span>`,
		"fail": `<span class="sb-badge sb-badge--attention">fail</span>`,
	} {
		block := reviewBlock(t, app.RunDetail{Reviews: []app.Review{{Verdict: outcome}}})
		if !strings.Contains(block, want) {
			t.Errorf("review block lacks %s in\n%s", want, block)
		}
	}
}

// TestStateBadges checks the words and colours of the pages, and that the
// labels shared with the CLI keep theirs.
func TestStateBadges(t *testing.T) {
	for _, c := range []struct {
		state, reason, label, want string
	}{
		{runstate.Accepted, "", "accepted", `<span class="sb-badge sb-badge--ok">ready to merge</span>`},
		{runstate.Rejected, "", "rejected", `<span class="sb-badge sb-badge--attention">review failed</span>`},
		{runstate.Unchecked, "", "unchecked", `<span class="sb-badge sb-badge--attention">review needed</span>`},
		{runstate.Errored, "", "errored", `<span class="sb-badge sb-badge--error">error</span>`},
		{runstate.Changing, "", "changing", `<span class="sb-badge sb-badge--info">working</span>`},
		{runstate.Checking, "", "checking", `<span class="sb-badge sb-badge--info">reviewing</span>`},
		{runstate.Queued, "", "queued", `<span class="sb-badge gm-badge--queued">queued</span>`},
		{runstate.Merged, "", "merged", `<span class="sb-badge">merged</span>`},
		{runstate.Cancelled, runstate.Superseded, "superseded", `<span class="sb-badge">superseded</span>`},
		{runstate.Cancelled, runstate.Stopped, "cancelled", `<span class="sb-badge">cancelled</span>`},
		{runstate.Landing, "", "landing", `<span class="sb-badge sb-badge--info">landing</span>`},
		{runstate.Running, "", "running", `<span class="sb-badge sb-badge--info">running</span>`},
		{runstate.WaitingGate, "", "waiting_gate", `<span class="sb-badge sb-badge--attention">waiting_gate</span>`},
		{runstate.Failed, "", "failed", `<span class="sb-badge sb-badge--error">failed</span>`},
		{unreadable, "", "unreadable", `<span class="sb-badge sb-badge--error">unreadable</span>`},
	} {
		label := app.RunSummary{State: c.state, Reason: c.reason}.Label()
		if label != c.label {
			t.Errorf("shared label of %s = %q, want %q", c.state, label, c.label)
		}
		var got strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&got, "state", label); err != nil {
			t.Fatal(err)
		}
		if got.String() != c.want {
			t.Errorf("badge of %s = %s, want %s", label, &got, c.want)
		}
	}
}

func TestReviewBlock(t *testing.T) {
	for _, c := range []struct {
		state    string
		findings int
		want     string
	}{
		{runstate.Rejected, 0, "<details class=\"sb-card gm-review\" open>\n<summary>Review · 0 findings</summary>"},
		{runstate.Rejected, 2, "<details class=\"sb-card gm-review\" open>\n<summary>Review · 2 findings</summary>"},
		{runstate.Accepted, 1, "<details class=\"sb-card gm-review\">\n<summary>Review · 1 finding</summary>"},
		{runstate.Errored, 2, "<details class=\"sb-card gm-review\">\n<summary>Review · 2 findings</summary>"},
		{runstate.Queued, 0, "<details class=\"sb-card gm-review\">\n<summary>Review · 0 findings</summary>"},
	} {
		detail := app.RunDetail{RunSummary: app.RunSummary{State: c.state}, Findings: make([]verdict.Finding, c.findings)}
		var page strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(detail, "")); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page.String(), c.want) {
			t.Errorf("%s run with %d findings: missing %q in\n%s", c.state, c.findings, c.want, &page)
		}
	}
}

// pageOffering returns the page of a run that offers actions.
func pageOffering(state, reason string, actions ...string) *runPage {
	d := app.RunDetail{RunSummary: app.RunSummary{State: state, Reason: reason}}
	for _, action := range actions {
		d.Actions = append(d.Actions, app.ActionOption{Action: action})
	}
	return newRunPage(d, "")
}

func TestFailureNotice(t *testing.T) {
	every := []string{gate.Revise, gate.Resume, gate.Stop}
	for _, c := range []struct {
		state, reason string
		actions       []string
		want          string
	}{
		{runstate.Errored, runstate.Interrupted, every,
			"Interrupted when the gm service restarted. Tap Resume to pick up where it left off."},
		{runstate.Errored, runstate.Interrupted, []string{gate.Stop},
			"Interrupted when the gm service restarted. Tap Cancel to close this run."},
		{runstate.Errored, runstate.RunnerError, every,
			"A step could not finish because of an error. Tap Resume to try again, " +
				"or Comment & revise to start a new run with your instructions, or Cancel to close this run."},
		{runstate.Errored, runstate.Timeout, []string{gate.Resume, gate.Stop},
			"A step ran longer than its time limit. Tap Resume to try again, or Cancel to close this run."},
		{runstate.Errored, runstate.WorkflowInvalid, []string{gate.Stop},
			"The workflow file of this run is invalid. Tap Cancel to close this run."},
		{runstate.Errored, "new_reason", []string{gate.Stop},
			"The run stopped because of an error. Tap Cancel to close this run."},
		{runstate.Failed, runstate.RoundsExhausted, nil,
			"The run used up all its rounds without passing review. No action is available for this run."},
		{runstate.Failed, runstate.Interrupted, nil,
			"Interrupted when the gm service restarted. No action is available for this run."},
		{runstate.Rejected, "", every, ""},
		{runstate.Cancelled, runstate.Stopped, nil, ""},
	} {
		if got := pageOffering(c.state, c.reason, c.actions...).FailureNotice(); got != c.want {
			t.Errorf("%s run (%s) offering %v:\n got %q\nwant %q", c.state, c.reason, c.actions, got, c.want)
		}
	}
}

func TestStaleNotice(t *testing.T) {
	const moved = "Target branch moved since this run started."
	if got, want := pageOffering(runstate.Accepted, "", gate.Update).StaleNotice(), moved+" Tap Update & re-check to rebase and re-check."; got != want {
		t.Errorf("with update: %q, want %q", got, want)
	}
	if got := pageOffering(runstate.Accepted, "", gate.Stop).StaleNotice(); got != moved {
		t.Errorf("without update: %q, want %q", got, moved)
	}
}

func TestHideWorktree(t *testing.T) {
	const (
		path = "/state/worktrees/ticket-001-run-001"
		text = "in " + path + ": " + path + "/a.go:3"
	)
	d := app.RunDetail{
		RunSummary: app.RunSummary{Message: text},
		Reviews:    []app.Review{{Summary: text}},
		Findings:   []verdict.Finding{{Message: text}},
		Verdicts:   []app.EvaluatorVerdict{{Summary: text, Findings: []verdict.Finding{{Message: text}}}},
	}
	hideWorktree(&d, path)
	for _, got := range []string{
		d.Message, d.Reviews[0].Summary, d.Findings[0].Message,
		d.Verdicts[0].Summary, d.Verdicts[0].Findings[0].Message,
	} {
		if want := "in (worktree): a.go:3"; got != want {
			t.Errorf("text = %q, want %q", got, want)
		}
	}
}

// TestFindingFilesHideWorktree covers reviewers that name files by absolute
// path, in both places where the run page shows findings.
func TestFindingFilesHideWorktree(t *testing.T) {
	const path = "/state/worktrees/ticket-001-run-001"
	findings := func() []verdict.Finding {
		return []verdict.Finding{
			{Severity: "major", Message: "inside", File: path + "/docs/a.go", Line: 3},
			{Severity: "major", Message: "root", File: path},
			{Severity: "major", Message: "relative", File: "b.go"},
		}
	}
	for name, d := range map[string]app.RunDetail{
		"evaluator verdict": {Verdicts: []app.EvaluatorVerdict{{Evaluator: "review", Findings: findings()}}},
		"v0.1 findings":     {Findings: findings()},
	} {
		hideWorktree(&d, path)
		var page strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(d, "")); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(page.String(), path) {
			t.Errorf("%s: page shows the worktree path", name)
		}
		for _, file := range []string{"docs/a.go:3", "(worktree)", "b.go"} {
			if want := `<span class="sb-mono">` + file + `</span>`; !strings.Contains(page.String(), want) {
				t.Errorf("%s: page lacks %s", name, want)
			}
		}
	}
}

func TestErrorMessages(t *testing.T) {
	for code, want := range map[string]string{
		app.CodeTicketBusy:      "Another run is active on this ticket. Wait for it to finish or cancel it first.",
		app.CodeStopped:         "This run was cancelled.",
		app.CodeWorkflowChanged: "Cancel this run and start a new one.",
		"no_changes":            "no candidate changes",
		"no_change_step":        "no change step",
		"<unknown>":             "The action failed.",
	} {
		if got := errorMessage(code); !strings.Contains(got, want) {
			t.Errorf("errorMessage(%q) = %q, want it to contain %q", code, got, want)
		}
	}
}

func TestOriginOf(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:8787":            "http://127.0.0.1:8787",
		"http://127.0.0.1:80":              "http://127.0.0.1",
		"https://Gitomat.Example:443/path": "https://gitomat.example",
		"https://gitomat.example:80":       "https://gitomat.example:80",
		"http://[::1]:8787/":               "http://[::1]:8787",
		"":                                 "",
		"null":                             "",
		"ftp://127.0.0.1":                  "",
		"//127.0.0.1:8787":                 "",
	} {
		if got := originOf(raw); got != want {
			t.Errorf("originOf(%q) = %q, want %q", raw, got, want)
		}
	}
}
