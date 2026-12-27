package web

import (
	"bytes"
	"regexp"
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
		blue  = bulb + `#2c63e6"/>`
		green = bulb + `#2fbf5a"/>`
		red   = bulb + `#d94040"/>`
		ring  = `<circle class="gm-lamp__ring" cx="32" cy="32" r="29" fill="none" stroke="#f08a24" stroke-width="6"/>`
		g     = `<path class="gm-lamp__g" transform="translate(32 32) scale(0.15) translate(-128 -128)" d="M228 92L228 72L182 26L74 26L28 72L28 184L74 230L182 230L228 184L228 134L150 134L150 166L196 166L196 198L60 198L60 58L196 58L196 92Z" fill="#F6F3F2"/></svg>`
		sheen = `<defs><clipPath id="gm-sheen-clip"><circle cx="32" cy="32" r="24"/></clipPath>` +
			`<linearGradient id="gm-sheen-grad" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ffffff" stop-opacity="0"/><stop offset="0.5" stop-color="#ffffff" stop-opacity="0.45"/><stop offset="1" stop-color="#ffffff" stop-opacity="0"/></linearGradient></defs>` +
			`<g clip-path="url(#gm-sheen-clip)"><g transform="rotate(-45 32 32)"><rect class="gm-lamp__sheen" x="-16" y="-8" width="96" height="14" fill="url(#gm-sheen-grad)"/></g>` +
			`<circle class="gm-lamp__rim" cx="32" cy="32" r="23" fill="none" stroke="#ffffff" stroke-width="1.5" opacity="0"/></g>`
		brand = `<a class="sb-navbar__brand gm-brand" href="/"><svg class="gm-lamp gm-lamp--brand" viewBox="0 0 64 64" aria-hidden="true" focusable="false">`
	)
	// Red outranks green, green outranks blue, and the ring is independent.
	// Only a green brand lamp carries the sheen, between the bulb and the G.
	for _, c := range []struct {
		overall app.Overall
		bulb    string
	}{
		{app.Overall{}, blue},
		{app.Overall{NeedsAttention: true}, blue},
		{app.Overall{Running: true}, green},
		{app.Overall{Running: true, NeedsAttention: true}, green},
		{app.Overall{Error: true}, red},
		{app.Overall{Error: true, NeedsAttention: true}, red},
		{app.Overall{Error: true, Running: true}, red},
		{app.Overall{Error: true, Running: true, NeedsAttention: true}, red},
	} {
		var page strings.Builder
		if err := templates[c.overall].ExecuteTemplate(&page, "head", "Title"); err != nil {
			t.Fatal(err)
		}
		body := page.String()
		lamp := c.bulb
		if c.overall.NeedsAttention {
			lamp = ring + lamp
		}
		shiny := c.bulb == green
		if shiny {
			lamp += sheen
		}
		if want := brand + lamp + g + "Gitomat</a>"; !strings.Contains(body, want) {
			t.Errorf("%+v: missing %q in\n%s", c.overall, want, body)
		}
		if strings.Contains(body, "gm-lamp__sheen") != shiny || strings.Contains(body, "gm-lamp__rim") != shiny {
			t.Errorf("%+v: sheen shown %t in\n%s", c.overall, !shiny, body)
		}
		if strings.Contains(c.bulb, "stroke") {
			t.Errorf("%+v: the bulb has a stroke: %s", c.overall, c.bulb)
		}
		for _, b := range []string{blue, green, red} {
			if b != c.bulb && strings.Contains(body, b) {
				t.Errorf("%+v: unexpected %q in\n%s", c.overall, b, body)
			}
		}
		if strings.Contains(body, ring) != c.overall.NeedsAttention {
			t.Errorf("%+v: ring shown %t in\n%s", c.overall, !c.overall.NeedsAttention, body)
		}
		// The ring is the only stroked lamp circle, apart from the sheen's rim.
		svg := body[strings.Index(body, "<svg"):strings.Index(body, "</svg>")]
		strokes := strings.Count(svg, "stroke=")
		if shiny {
			strokes--
		}
		want := 0
		if c.overall.NeedsAttention {
			want = 1
		}
		if strokes != want {
			t.Errorf("%+v: %d stroked lamp circles, want %d:\n%s", c.overall, strokes, want, svg)
		}
	}
}

// TestLampPalette checks that every lamp colour in the rendered lamps is one
// of the five of the palette.
func TestLampPalette(t *testing.T) {
	palette := []string{"#2c63e6", "#2fbf5a", "#d94040", "#f08a24", "#F6F3F2"}
	part := regexp.MustCompile(`<[a-z]+ class="gm-lamp__(?:bulb|ring|g)"[^>]*>`)
	colour := regexp.MustCompile(`#[0-9a-fA-F]{6}`)
	for _, o := range []app.Overall{{}, {Running: true}, {Error: true, NeedsAttention: true}} {
		var page strings.Builder
		if err := templates[o].ExecuteTemplate(&page, "dashboard.html", newTicketListPage([]app.ProjectHead{{Project: "p", Overall: o}}, "", openTab, app.TicketListResult{})); err != nil {
			t.Fatal(err)
		}
		parts := part.FindAllString(page.String(), -1)
		if len(parts) == 0 {
			t.Fatalf("%+v: no lamps found", o)
		}
		for _, p := range parts {
			for _, c := range colour.FindAllString(p, -1) {
				if !slices.Contains(palette, c) {
					t.Errorf("%+v: lamp colour %s is not in the palette: %s", o, c, p)
				}
			}
		}
	}
}

// checkStaticLamp checks that a project switcher row's lamp has the G and,
// whatever its colour, no sheen.
func checkStaticLamp(t *testing.T, row string) {
	t.Helper()
	if !strings.Contains(row, `class="gm-lamp__g"`) {
		t.Errorf("a switcher lamp lacks the G:\n%s", row)
	}
	for _, shine := range []string{"gm-lamp--brand", "gm-lamp__sheen", "gm-lamp__rim", "gm-sheen-"} {
		if strings.Contains(row, shine) {
			t.Errorf("a switcher lamp has %s:\n%s", shine, row)
		}
	}
}

// TestSheenCSS checks that the sheen sweeps once a minute and keeps still
// for readers who ask for reduced motion.
func TestSheenCSS(t *testing.T) {
	css := strings.Join(strings.Fields(string(gmCSS)), " ")
	for _, want := range []string{
		".gm-lamp__sheen{animation:gm-sheen 60s ease-in-out infinite}",
		".gm-lamp__rim{animation:gm-rim 60s ease-in-out infinite}",
		"@keyframes gm-sheen{",
		"@keyframes gm-rim{",
		"@media (prefers-reduced-motion: reduce){.gm-lamp__sheen,.gm-lamp__rim{animation:none}}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("gm.css lacks %q", want)
		}
	}
}

// TestCrumbSeparatorCSS checks that breadcrumb items are separated by a
// muted slash with space on both sides, as in "demo / 001 / 001".
func TestCrumbSeparatorCSS(t *testing.T) {
	css := strings.Join(strings.Fields(string(gmCSS)), " ")
	want := `.gm-crumbs__item + .gm-crumbs__item::before{content:"/";padding:0 var(--space-2);color:var(--text-muted)}`
	if !strings.Contains(css, want) {
		t.Errorf("gm.css lacks %q", want)
	}
}

// TestSwitcherLampsAndCounts checks the lamp, its screen-reader text, and the
// ticket counts of every project switcher row. The All projects row has the
// header's lamp and no totals while a project cannot be counted, and the
// totals once every project can.
func TestSwitcherLampsAndCounts(t *testing.T) {
	const (
		blue  = `fill="#2c63e6"`
		green = `fill="#2fbf5a"`
		red   = `fill="#d94040"`
		ring  = `class="gm-lamp__ring"`
	)
	projects := []app.ProjectHead{
		{Project: "busy", Overall: app.Overall{Running: true}, Open: 3, Closed: 12, Counted: true},
		{Project: "quiet", Closed: 1, Counted: true},
		{Project: "stuck", Overall: app.Overall{NeedsAttention: true}, Open: 1, Counted: true},
		{Project: "both", Overall: app.Overall{Running: true, NeedsAttention: true}, Open: 2, Counted: true},
		{Project: "faulty", Overall: app.Overall{Error: true, Running: true}, Open: 1, Counted: true},
		{Project: "broken", Overall: app.Overall{Error: true, NeedsAttention: true}},
	}
	var page strings.Builder
	header := app.Overall{Running: true}
	if err := templates[header].ExecuteTemplate(&page, "dashboard.html", newTicketListPage(projects, "", openTab, app.TicketListResult{})); err != nil {
		t.Fatal(err)
	}
	body := page.String()
	summary := body[strings.Index(body, "<summary>"):strings.Index(body, "</summary>")]
	if strings.Contains(summary, "<svg") || strings.Contains(summary, "open ·") {
		t.Errorf("the closed switcher shows a lamp or counts: %s", summary)
	}

	_, list, _ := strings.Cut(body, `<nav aria-label="Projects">`)
	list, _, _ = strings.Cut(list, "</nav>")
	rows := strings.Split(list, `<a class="gm-switcher__row"`)[1:]
	for i, want := range []struct {
		colour, text, counts string
		ringed               bool
	}{
		{green, "running", "", false},
		{green, "running", "3 open · 12 closed", false},
		{blue, "idle", "0 open · 1 closed", false},
		{blue, "idle, needs attention", "1 open · 0 closed", true},
		{green, "running, needs attention", "2 open · 0 closed", true},
		{red, "error", "1 open · 0 closed", false},
		{red, "error, needs attention", "", true},
	} {
		if i >= len(rows) {
			t.Fatalf("%d rows, want 7:\n%s", len(rows), list)
		}
		row := rows[i]
		wrong := !strings.Contains(row, want.colour) || strings.Contains(row, ring) != want.ringed
		for _, other := range []string{blue, green, red} {
			if other != want.colour && strings.Contains(row, other) {
				wrong = true
			}
		}
		if wrong {
			t.Errorf("row %d has the wrong lamp, want %s ringed %t:\n%s", i, want.colour, want.ringed, row)
		}
		checkStaticLamp(t, row)
		if !strings.Contains(row, `<span class="gm-sr">`+want.text+`</span>`) {
			t.Errorf("row %d lacks the screen-reader text %q:\n%s", i, want.text, row)
		}
		counts := `<span class="gm-switcher__text gm-switcher__counts">`
		if want.counts == "" {
			if strings.Contains(row, counts) {
				t.Errorf("row %d shows counts of unreadable tickets:\n%s", i, row)
			}
		} else if !strings.Contains(row, counts+want.counts+`</span>`) {
			t.Errorf("row %d lacks the counts %q:\n%s", i, want.counts, row)
		}
	}

	_, choices := projectChoices(projects[:4], "", openTab)
	if got, want := choices[0].Counts, "6 open · 13 closed"; got != want {
		t.Errorf("All projects counts = %q, want %q once every project is counted", got, want)
	}
}

// milestoneList is a list of all projects with tickets of every phase and
// several milestones.
func milestoneList() app.TicketListResult {
	early := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	res := app.TicketListResult{Projects: []app.TicketProject{{Project: "a"}, {Project: "b"}}}
	for _, c := range []struct {
		project, number, phase, milestone string
		updated                           time.Time
	}{
		{"a", "001", runstate.NotStarted, "", late},
		{"a", "002", runstate.NeedsYou, "v1", early},
		{"a", "999", runstate.NeedsYou, "", early},
		{"a", "1000", runstate.NeedsYou, "", early},
		{"a", "004", runstate.Closed, "v1", early},
		{"a", "005", runstate.InProgress, "v1", early},
		{"a", "006", runstate.NotStarted, "v1", late},
		{"a", "007", runstate.NotStarted, "v0.10", early},
		{"b", "001", runstate.NeedsYou, "", early},
		{"b", "002", runstate.NeedsYou, "", late},
		{"b", "003", runstate.InProgress, "v1", early},
		{"b", "004", runstate.Closed, "", late},
		{"b", "005", runstate.NotStarted, "v0.9", early},
	} {
		res.Tickets = append(res.Tickets, app.TicketDetail{
			Ticket: app.Ticket{Project: c.project, TicketID: "ticket-" + c.number, Title: "T" + c.project + c.number, Milestone: c.milestone},
			Phase:  c.phase, UpdatedAt: c.updated,
			Problems: []string{c.project + "/" + c.number},
		})
	}
	return res
}

// projectList keeps the tickets of one project of list, as gm ticket list
// <project> returns them.
func projectList(list app.TicketListResult, project string) app.TicketListResult {
	res := app.TicketListResult{Projects: []app.TicketProject{{Project: project}}}
	for _, t := range list.Tickets {
		if t.Project == project {
			res.Tickets = append(res.Tickets, t)
		}
	}
	return res
}

func TestTicketListGroupsAndOrder(t *testing.T) {
	all := milestoneList()
	heads := []app.ProjectHead{{Project: "a"}, {Project: "b"}}
	cases := []struct {
		project, tab string
		tabs         [2]string
		want         []string
	}{
		{"", openTab, [2]string{"Open (11)", "Closed (2)"}, []string{
			"Needs you: b/002 a/1000 a/999 a/002 b/001",
			"Open: a/005 b/003 a/006 a/001 a/007 b/005",
		}},
		{"", closedTab, [2]string{"Open (11)", "Closed (2)"}, []string{"Closed: b/004 a/004"}},
		{"a", openTab, [2]string{"Open (7)", "Closed (1)"}, []string{
			"Needs you: a/1000 a/999 a/002",
			"v0.10 folding: a/007",
			"v1 folding: a/005 a/006",
			"No milestone folding: a/001",
		}},
		{"b", openTab, [2]string{"Open (4)", "Closed (1)"}, []string{
			"Needs you: b/002 b/001",
			"v0.9 folding: b/005",
			"v1 folding: b/003",
		}},
	}
	for _, c := range cases {
		res := all
		if c.project != "" {
			res = projectList(all, c.project)
		}
		page := newTicketListPage(heads, c.project, c.tab, res)
		var got []string
		listed := 0
		for _, g := range page.Groups {
			line := g.Title
			if g.Folding {
				line += " folding"
			}
			line += ":"
			for _, row := range g.Tickets {
				line += " " + row.Handle()
				listed++
			}
			got = append(got, line)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q %s tab = %q, want %q", c.project, c.tab, got, c.want)
		}
		if len(page.Problems) != listed {
			t.Errorf("%q %s tab: problems = %q, want those of its %d tickets", c.project, c.tab, page.Problems, listed)
		}
		if page.Tabs[0].Label != c.tabs[0] || page.Tabs[1].Label != c.tabs[1] {
			t.Errorf("%q tabs = %+v", c.project, page.Tabs)
		}
	}
}

// TestMilestoneGroupsMarkup checks the HTML of the Open tab: on all projects,
// Needs you and one flat Open list with no <details>; on a project page,
// Needs you outside any <details>, then every milestone group and No milestone
// as <details open> with its count; the milestone after the title of every row
// that has one, on both tabs; and no JavaScript.
func TestMilestoneGroupsMarkup(t *testing.T) {
	heads := []app.ProjectHead{{Project: "a"}, {Project: "b"}}
	render := func(project, tab string) string {
		res := milestoneList()
		if project != "" {
			res = projectList(res, project)
		}
		var page strings.Builder
		if err := templates[app.Overall{}].ExecuteTemplate(&page, "dashboard.html", newTicketListPage(heads, project, tab, res)); err != nil {
			t.Fatal(err)
		}
		return page.String()
	}
	inOrder := func(name, body string, wants []string) {
		t.Helper()
		last := -1
		for _, want := range wants {
			i := strings.Index(body, want)
			if i < 0 {
				t.Errorf("%s: missing %q in\n%s", name, want, body)
				continue
			}
			if i < last {
				t.Errorf("%s: %q is out of order", name, want)
			}
			last = i
		}
	}
	const header = `<div class="sb-card__header"><h2 class="sb-card__title">`
	const summary = `<summary class="sb-card__header gm-group__summary"><h2 class="sb-card__title">`

	body := render("", openTab)
	inOrder("/", body, []string{
		`<section class="sb-card">` + "\n" + header + `Needs you</h2></div>`,
		`<section class="sb-card">` + "\n" + header + `Open</h2></div>`,
	})
	if strings.Contains(body, "<details class=\"gm-group\"") {
		t.Errorf("/ has milestone groups:\n%s", body)
	}

	project := render("a", openTab)
	inOrder("/projects/a", project, []string{
		`<section class="sb-card">` + "\n" + header + `Needs you</h2></div>`,
		`<details class="gm-group" open>` + "\n" + summary + `v0.10 (1)</h2></summary>`,
		`<details class="gm-group" open>` + "\n" + summary + `v1 (2)</h2></summary>`,
		`<details class="gm-group" open>` + "\n" + summary + `No milestone (1)</h2></summary>`,
	})
	if n, open := strings.Count(project, `<details class="gm-group"`), strings.Count(project, `<details class="gm-group" open>`); n != 3 || open != 3 {
		t.Errorf("/projects/a: %d groups, %d open; want 3 open", n, open)
	}
	needsYou, _, _ := strings.Cut(project[strings.Index(project, ">Needs you<"):], "</section>")
	if strings.Contains(needsYou, "<details class=\"gm-group\"") || strings.Contains(needsYou, "<summary") {
		t.Errorf("Needs you is inside a group:\n%s", needsYou)
	}
	for _, want := range []string{
		`<span class="gm-ticket__title">Ta002 <small class="gm-ticket__milestone">v1</small></span>`,
		`<span class="gm-ticket__title">Ta005 <small class="gm-ticket__milestone">v1</small></span>`,
		`<span class="gm-ticket__title">Tb005 <small class="gm-ticket__milestone">v0.9</small></span>`,
		`<span class="gm-ticket__title">Ta001</span>`,
		`<span class="gm-ticket__title">Ta999</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing row title %q", want)
		}
	}

	closed := render("", closedTab)
	for _, want := range []string{
		`<div class="sb-card__header"><h2 class="sb-card__title">Closed</h2></div>`,
		`<span class="gm-ticket__title">Ta004 <small class="gm-ticket__milestone">v1</small></span>`,
		`<span class="gm-ticket__title">Tb004</span>`,
	} {
		if !strings.Contains(closed, want) {
			t.Errorf("closed tab lacks %q in\n%s", want, closed)
		}
	}
	if strings.Contains(closed, `class="gm-group"`) {
		t.Error("the closed tab has milestone groups")
	}

	jsAttr := regexp.MustCompile(`(?i)\son[a-z]+=|javascript:`)
	for _, page := range []string{body, project, closed} {
		if strings.Contains(page, "<script") || jsAttr.MatchString(page) {
			t.Errorf("page has JavaScript:\n%s", page)
		}
	}
}

// TestGroupSummaryCSS checks that group summaries are at least 48 px high and
// take their colours from the theme variables, so light and dark both apply.
func TestGroupSummaryCSS(t *testing.T) {
	css := string(gmCSS)
	rule := regexp.MustCompile(`\.gm-group__summary\{([^}]*)\}`).FindStringSubmatch(css)
	if rule == nil || !strings.Contains(rule[1], "min-height:48px") {
		t.Errorf("gm.css lacks a 48 px group summary: %q", rule)
	}
	for _, m := range regexp.MustCompile(`(?m)^\.gm-(?:group|ticket__milestone)[^{]*\{([^}]*)\}`).FindAllStringSubmatch(css, -1) {
		if regexp.MustCompile(`#[0-9a-fA-F]{3,6}|rgb|hsl`).MatchString(m[1]) {
			t.Errorf("rule %q sets a colour without a theme variable", m[0])
		}
	}
}

// TestGroupSummaryStaysOneRow checks that the milestone group summary keeps its
// chevron beside the title on narrow cards: gm.css follows s-bahn.css in the
// stylesheet, so its summary rule outranks the narrow-card column of
// .sb-card__header, which other card headers keep.
func TestGroupSummaryStaysOneRow(t *testing.T) {
	if !bytes.HasSuffix(stylesheet, gmCSS) {
		t.Fatal("gm.css is not the last part of the stylesheet")
	}
	sbahn := strings.Join(strings.Fields(string(sbahnCSS)), " ")
	if !strings.Contains(sbahn, ".sb-card__header{flex-direction:column;") {
		t.Error("narrow .sb-card__header no longer stacks; other card headers changed")
	}
	css := strings.Join(strings.Fields(string(gmCSS)), " ")
	rule := func(selector string) string {
		m := regexp.MustCompile(`(?:^|[}/])\s*` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("gm.css lacks a %s rule", selector)
		}
		return m[1]
	}
	summary := rule(".gm-group__summary")
	for _, want := range []string{"display:flex", "flex-direction:row", "flex-wrap:nowrap", "align-items:center", "min-height:48px"} {
		if !strings.Contains(summary, want) {
			t.Errorf(".gm-group__summary lacks %q: %q", want, summary)
		}
	}
	chevron := rule(".gm-group__summary::before")
	for _, want := range []string{"flex:none", "width:12px", "height:12px", "margin:4px", "rotate(-45deg)"} {
		if !strings.Contains(chevron, want) {
			t.Errorf("closed chevron lacks %q: %q", want, chevron)
		}
	}
	if open := rule(".gm-group[open] > .gm-group__summary::before"); !strings.Contains(open, "rotate(45deg)") {
		t.Errorf("open chevron does not point down: %q", open)
	}
	if title := rule(".gm-group__summary .sb-card__title"); !strings.Contains(title, "min-width:0") || !strings.Contains(title, "overflow-wrap:anywhere") {
		t.Errorf("group title cannot wrap beside the chevron: %q", title)
	}
	if strings.Contains(css, ".sb-card__header{") {
		t.Error("gm.css restyles every card header instead of only group summaries")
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
		ticket("001", runstate.Waiting, early.Add(4*time.Hour)),
		ticket("002", runstate.Working, early),
		ticket("003", runstate.Waiting, early.Add(3*time.Hour)),
		ticket("004", runstate.Validating, early.Add(time.Hour)),
		ticket("005", runstate.Waiting, early.Add(2*time.Hour)),
	}}
	page := newTicketListPage([]app.ProjectHead{{Project: "a"}}, "a", openTab, res)
	var got []string
	for _, row := range page.Groups[0].Tickets {
		got = append(got, row.Handle())
	}
	want := []string{"a/004", "a/002", "a/001", "a/003", "a/005"}
	if page.Groups[0].Title != "No milestone" || !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", page.Groups[0].Title, got, want)
	}
}

func TestNestedRuns(t *testing.T) {
	run := func(number string) app.RunSummary {
		return app.RunSummary{RunID: "ticket-001-run-" + number, State: runstate.Passed}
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
	if got := nested(runstate.Closed); !slices.Equal(got, []string{"ticket-001-run-1000 passed"}) {
		t.Errorf("closed ticket nests %q, want its newest run", got)
	}
	got := nested(runstate.NeedsYou, "ticket-001-run-999", "ticket-001-run-002", "ticket-001-run-001")
	want := []string{"ticket-001-run-999 passed", "ticket-001-run-002 unreadable", "ticket-001-run-001 passed"}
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
		Runs:     []app.RunSummary{{Project: "demo", TicketID: "ticket-001", RunID: runID, State: runstate.Validating, Step: "review", QueuedAt: queuedAt, UpdatedAt: updatedAt}},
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
	_, laterRow, _ := strings.Cut(body, ">Later<")
	if laterRow, _, _ = strings.Cut(laterRow, "</li>"); strings.Contains(laterRow, "gm-steps") {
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
	if strings.Contains(block, "gm-steps__run") {
		t.Errorf("the nested run is repeated below its steps in\n%s", block)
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

// TestStepProgressNamesUnlistedRun checks that the steps block names its run
// only when no nested run row shows it.
func TestStepProgressNamesUnlistedRun(t *testing.T) {
	const runID = "ticket-001-run-001"
	queuedAt := time.Now().Add(-2 * time.Hour)
	failed := app.TicketDetail{
		Ticket:   app.Ticket{Project: "demo", TicketID: "ticket-001", Title: "Failed"},
		Phase:    runstate.InProgress,
		Runs:     []app.RunSummary{{Project: "demo", TicketID: "ticket-001", RunID: runID, State: runstate.Failed, QueuedAt: queuedAt}},
		Progress: &app.RunProgress{RunID: runID, Steps: []runstate.StepProgress{{Step: "implement", Status: runstate.StepFail, Round: 1}}},
	}
	row := newTicketRow(failed)
	if len(row.Nested) != 0 || row.Latest == nil || row.Latest.RunID != runID {
		t.Fatalf("row nests %v with latest %v, want no nested runs and latest %s", row.Nested, row.Latest, runID)
	}
	var page strings.Builder
	res := app.TicketListResult{Tickets: []app.TicketDetail{failed}}
	if err := templates[app.Overall{}].ExecuteTemplate(&page, "dashboard.html", newTicketListPage([]app.ProjectHead{{Project: "demo"}}, "demo", openTab, res)); err != nil {
		t.Fatal(err)
	}
	_, block, _ := strings.Cut(page.String(), `<details class="gm-steps">`)
	block, _, _ = strings.Cut(block, `</details>`)
	for _, want := range []string{
		`<a class="gm-tap" href="/projects/demo/runs/` + runID + `">Run 001</a>`,
		`queued <time class="gm-ago" datetime="` + queuedAt.UTC().Format(time.RFC3339) + `" title="` + queuedAt.UTC().Format("2006-01-02 15:04 UTC") + `">2h ago</time>`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("missing %q in\n%s", want, block)
		}
	}
	if strings.Contains(block, " UTC</span>") {
		t.Errorf("raw UTC queued time in\n%s", block)
	}

	failed.Phase = runstate.Closed
	if row := newTicketRow(failed); len(row.Nested) != 1 || row.Latest != nil {
		t.Errorf("closed row nests %v with latest %v, want the run nested and no latest", row.Nested, row.Latest)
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

// renderRun renders the run page of d.
func renderRun(t *testing.T, d app.RunDetail) string {
	t.Helper()
	var page strings.Builder
	if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(d, "")); err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"<script", " style=", " onclick=", "http-equiv"} {
		if strings.Contains(page.String(), banned) {
			t.Errorf("page contains %q", banned)
		}
	}
	return page.String()
}

// cardOf returns the card of page with the title, or "" if it has none.
func cardOf(page, title string) string {
	_, card, found := strings.Cut(page, `<h2 class="sb-card__title">`+title+`</h2>`)
	card, _, closed := strings.Cut(card, `</section>`)
	if !found || !closed {
		return ""
	}
	return card
}

// validationCard renders the run page of d and returns its Validation card.
func validationCard(t *testing.T, d app.RunDetail) string {
	t.Helper()
	page := renderRun(t, d)
	card := cardOf(page, "Validation")
	if card == "" {
		t.Fatalf("no validation card in\n%s", page)
	}
	return card
}

// inOrder fails unless every part is in s, in order.
func inOrder(t *testing.T, s string, parts ...string) {
	t.Helper()
	rest := s
	for _, part := range parts {
		_, after, ok := strings.Cut(rest, part)
		if !ok {
			t.Fatalf("%q is missing or out of order in\n%s", part, s)
		}
		rest = after
	}
}

func square(name, status, class string) string {
	return `<span class="sb-led ` + class + `" title="` + name + `: ` + status + `"><span class="sb-led__dot" role="img" aria-label="` + name + `: ` + status + `"></span></span>`
}

func stageLine(name, status, class, duration string) string {
	return `<li class="gm-stage">` + square(name, status, class) + ` <span class="gm-stage__name">` + name + `</span> <span class="gm-duration">` + duration + `</span></li>`
}

func TestTimelineCard(t *testing.T) {
	page := renderRun(t, app.RunDetail{Trace: []runstate.Span{
		{Kind: runstate.SpanQueue, Status: runstate.Waiting, DurationMS: 5000},
		{Kind: runstate.SpanChange, Step: "implement", Round: 1, Status: runstate.StepPassed, DurationMS: 61_000},
		{Kind: runstate.SpanEvaluator, Step: "review", Evaluator: "codex", Round: 1, Status: runstate.StepFail, DurationMS: 30_000},
		{Kind: runstate.SpanChange, Step: "implement", Round: 2, Status: runstate.StepPassed, DurationMS: 20_000},
		{Kind: runstate.SpanEvaluator, Step: "review", Evaluator: "codex", Round: 2, Status: runstate.StepError, DurationMS: 10_000},
		{Kind: runstate.SpanOutcome, State: runstate.Unvalidated, Status: runstate.Unvalidated, DurationMS: 7_200_000, Live: true},
	}})
	timeline := cardOf(page, "Timeline")
	if timeline == "" {
		t.Fatalf("no timeline card in\n%s", page)
	}
	inOrder(t, page, ">Run</h2>", ">Timeline</h2>", ">Validation</h2>")
	inOrder(t, timeline,
		`<span class="sb-card__meta">2h 02m so far</span>`,
		stageLine("waiting", "waiting", "sb-led--inactive", "5s"),
		`<details class="gm-round">`, `<summary class="gm-round__line"><span class="gm-round__name">Round 1</span>`,
		`<span class="gm-squares">`+square("implement", "passed", "sb-led--ok")+square("review / codex", "failed", "sb-led--error")+`</span>`,
		`<span class="gm-duration">1m 31s</span></summary>`,
		stageLine("implement", "passed", "sb-led--ok", "1m 01s"),
		stageLine("review / codex", "failed", "sb-led--error", "30s"),
		"</details>",
		`<details class="gm-round">`, `<span class="gm-round__name">Round 2</span>`,
		square("review / codex", "error", "sb-led--error"), `<span class="gm-duration">30s</span></summary>`,
		stageLine("implement", "passed", "sb-led--ok", "20s"),
		"</details>",
		stageLine("unvalidated", "unvalidated", "sb-led--pending", "2h 00m so far"),
	)
	if strings.Contains(timeline, " open>") {
		t.Errorf("a round of the timeline starts open:\n%s", timeline)
	}
	if cardOf(renderRun(t, app.RunDetail{}), "Timeline") != "" {
		t.Error("a run without a trace has a timeline card")
	}
}

func TestNewTimeline(t *testing.T) {
	span := func(kind, step string, round int, status string, seconds int64) runstate.Span {
		sp := runstate.Span{Kind: kind, Step: step, Round: round, Status: status, DurationMS: seconds * 1000}
		if kind == runstate.SpanOutcome {
			sp.State = status
		}
		return sp
	}
	names := func(stages []stage) []string {
		res := []string{}
		for _, s := range stages {
			res = append(res, s.Name+" "+s.Status+" "+s.Duration)
		}
		return res
	}
	if newTimeline(nil) != nil {
		t.Error("an empty trace has a timeline")
	}

	waiting := newTimeline([]runstate.Span{{Kind: runstate.SpanQueue, Status: runstate.Waiting, DurationMS: 3000, Live: true}})
	if waiting.Total != "3s so far" || len(waiting.Rounds) != 0 || !slices.Equal(names(waiting.Before), []string{"waiting waiting 3s so far"}) {
		t.Errorf("waiting run: %+v", waiting)
	}

	// The run errored in round 1, was resumed, and stopped in round 2.
	resumed := newTimeline([]runstate.Span{
		span(runstate.SpanQueue, "", 0, runstate.Waiting, 1),
		span(runstate.SpanChange, "implement", 1, runstate.StepError, 2),
		span(runstate.SpanOutcome, "", 0, runstate.Error, 3),
		span(runstate.SpanQueue, "", 0, runstate.Waiting, 4),
		span(runstate.SpanChange, "implement", 1, runstate.StepPassed, 5),
		span(runstate.SpanChange, "implement", 2, runstate.StepSkipped, 6),
	})
	if resumed.Total != "21s" || len(resumed.After) != 0 || len(resumed.Rounds) != 2 {
		t.Fatalf("resumed run: %+v", resumed)
	}
	if got, want := names(resumed.Rounds[0].Stages), []string{
		"implement error 2s", "error error 3s", "waiting waiting 4s", "implement passed 5s",
	}; !slices.Equal(got, want) {
		t.Errorf("round 1 = %q, want %q", got, want)
	}
	if r := resumed.Rounds[1]; r.Number != 2 || r.Duration() != "6s" || len(r.Stages) != 1 {
		t.Errorf("round 2 = %+v", r)
	}
}

func TestValidationCard(t *testing.T) {
	long := strings.Repeat("A long summary. ", 20)
	card := validationCard(t, app.RunDetail{
		Trace: []runstate.Span{
			{Kind: runstate.SpanChange, Step: "implement", Round: 1, Status: runstate.StepPassed, DurationMS: 60_000},
			{Kind: runstate.SpanEvaluator, Step: "test", Evaluator: "test", Round: 1, Status: runstate.StepPassed, DurationMS: 4000},
			{Kind: runstate.SpanEvaluator, Step: "review", Evaluator: "codex", Round: 1, Status: runstate.StepFail, DurationMS: 50_000},
			{Kind: runstate.SpanChange, Step: "implement", Round: 2, Status: runstate.StepPassed, DurationMS: 60_000},
			{Kind: runstate.SpanEvaluator, Step: "test", Evaluator: "test", Round: 2, Status: runstate.StepPassed, DurationMS: 5000},
			{Kind: runstate.SpanEvaluator, Step: "review", Evaluator: "codex", Round: 2, Status: runstate.StepRunning, DurationMS: 2000, Live: true},
		},
		Findings: []verdict.Finding{{Severity: "major"}},
		Verdicts: []app.EvaluatorVerdict{
			{Step: "test", Evaluator: "test", Round: 1, Outcome: workflow.Pass, Stale: true},
			{Step: "review", Evaluator: "codex", Runner: "codex", Round: 1, Outcome: workflow.Fail, Stale: true, Summary: long,
				Findings: []verdict.Finding{{Severity: "major", File: "a.go", Line: 3, Message: "old finding"}}},
			{Step: "test", Evaluator: "test", Round: 2, Outcome: workflow.Pass, Summary: "ok"},
		},
	})
	inOrder(t, card,
		`<details class="gm-round">`, `<span class="gm-round__name">Round 1</span>`,
		square("test", "passed", "sb-led--ok")+square("review / codex", "failed", "sb-led--error"),
		`<span class="gm-duration">54s</span></summary>`,
		stageLine("test", "passed", "sb-led--ok", "4s"),
		stageLine("review / codex", "failed", "sb-led--error", "50s"),
		`<h3 class="gm-verdict__title">test <span class="sb-badge">pass</span></h3>`,
		`<h3 class="gm-verdict__title">review / codex <span class="sb-badge">fail</span></h3>`,
		`<div class="gm-long">`, "A long summary.", `<details class="gm-more"><summary><span class="gm-more__label">show more</span></summary></details>`,
		`<div class="gm-finding">`, `<p class="gm-finding__severity"><span class="sb-tag">major</span></p>`,
		`<p class="gm-finding__where sb-mono">a.go:3</p>`, `<div class="gm-md"><p>old finding</p>`,
		"</details>",
		`<details class="gm-round" open>`, `<span class="gm-round__name">Round 2</span>`,
		square("review / codex", "running", "sb-led--running"), `<span class="gm-duration">7s so far</span></summary>`,
		`<h3 class="gm-verdict__title">test <span class="sb-badge sb-badge--ok">pass</span></h3>`,
		`<p class="gm-text">ok</p>`,
		"</details>",
	)
	if strings.Count(card, " open>") != 1 {
		t.Errorf("only the latest round starts open:\n%s", card)
	}
	if strings.Contains(card, "implement") {
		t.Errorf("the validation card lists a change step:\n%s", card)
	}
	if strings.Contains(card, `<p class="gm-text">ok</p>`+"\n<details") {
		t.Errorf("a short summary is cut:\n%s", card)
	}
}

func TestValidationCardHeading(t *testing.T) {
	for _, state := range []string{runstate.Failed, runstate.Passed, runstate.Waiting} {
		page := renderRun(t, app.RunDetail{RunSummary: app.RunSummary{State: state}, Findings: make([]verdict.Finding, 2)})
		if !strings.Contains(page, `<h2 class="sb-card__title">Validation</h2></div>`) {
			t.Errorf("%s run: the validation heading is not plain in\n%s", state, page)
		}
		if card := cardOf(page, "Validation"); !strings.Contains(card, `<p class="gm-empty">No checks or reviews yet.</p>`) {
			t.Errorf("%s run without verdicts: %s", state, card)
		}
	}
}

func TestNewText(t *testing.T) {
	for _, c := range []struct {
		text string
		long bool
	}{
		{"short", false},
		{strings.Repeat("x", longTextRunes), false},
		{strings.Repeat("x", longTextRunes+1), true},
		{strings.Repeat("ü", longTextRunes), false},
		{"a\nb\nc", false},
		{"a\nb\nc\nd", true},
		{"  padded \n\n\n\n", false},
	} {
		if got := newText(c.text, false); got.Long != c.long {
			t.Errorf("newText(%q).Long = %t, want %t", c.text, got.Long, c.long)
		}
	}
}

// TestIndentedCodeIsKept checks that an indented code block in an agent's text
// stays code instead of becoming raw HTML that the renderer omits.
func TestIndentedCodeIsKept(t *testing.T) {
	const code = "    <div>"
	if got := newText(code, true).Text; got != code {
		t.Errorf("newText(%q).Text = %q", code, got)
	}
	card := validationCard(t, app.RunDetail{Verdicts: []app.EvaluatorVerdict{{
		Evaluator: "review", Runner: "claude", Outcome: workflow.Fail, Summary: code,
		Findings: []verdict.Finding{{Severity: "major", Message: code}},
	}}})
	if n := strings.Count(card, "&lt;div&gt;"); n != 2 {
		t.Errorf("the indented code shows %d times, want 2, in\n%s", n, card)
	}
}

func TestBlankSummaryIsOmitted(t *testing.T) {
	for _, summary := range []string{"", " \n\t"} {
		block := validationCard(t, app.RunDetail{
			Verdicts: []app.EvaluatorVerdict{
				{Evaluator: "command", Outcome: workflow.Pass, Summary: summary},
				{Evaluator: "agent", Runner: "claude", Outcome: workflow.Pass, Summary: summary},
				{Evaluator: "earlier", Outcome: workflow.Pass, Summary: summary, Stale: true},
			},
		})
		for _, element := range []string{`class="gm-text"`, `class="gm-md"`} {
			if strings.Contains(block, element) {
				t.Errorf("summary %q renders %s in\n%s", summary, element, block)
			}
		}
	}
}

// TestStateBadges checks that every badge shows the same word as the CLI and
// JSON, and its colour.
func TestStateBadges(t *testing.T) {
	for _, c := range []struct {
		state, reason, label, want string
	}{
		{runstate.Waiting, "", "waiting", `<span class="sb-badge gm-badge--waiting">waiting</span>`},
		{runstate.Working, "", "working", `<span class="sb-badge sb-badge--info">working</span>`},
		{runstate.Validating, "", "validating", `<span class="sb-badge sb-badge--info">validating</span>`},
		{runstate.Merging, "", "merging", `<span class="sb-badge sb-badge--info">merging</span>`},
		{runstate.Passed, "", "passed", `<span class="sb-badge sb-badge--ok">passed</span>`},
		{runstate.Failed, "", "failed", `<span class="sb-badge sb-badge--attention">failed</span>`},
		{runstate.Unvalidated, "", "unvalidated", `<span class="sb-badge sb-badge--attention">unvalidated</span>`},
		{runstate.Error, "", "error", `<span class="sb-badge sb-badge--error">error</span>`},
		{runstate.Merged, "", "merged", `<span class="sb-badge">merged</span>`},
		{runstate.Cancelled, runstate.Superseded, "superseded", `<span class="sb-badge">superseded</span>`},
		{runstate.Cancelled, runstate.Stopped, "cancelled", `<span class="sb-badge">cancelled</span>`},
		{unreadable, "", "unreadable", `<span class="sb-badge sb-badge--error">unreadable</span>`},
		{"accepted", "", "accepted", `<span class="sb-badge">accepted</span>`},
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
		{runstate.Error, runstate.Interrupted, every,
			"Interrupted when the gm service restarted. Tap Resume to pick up where it left off."},
		{runstate.Error, runstate.Interrupted, []string{gate.Stop},
			"Interrupted when the gm service restarted. Tap Cancel to close this run."},
		{runstate.Error, runstate.RunnerError, every,
			"A step could not finish because of an error. Tap Resume to try again, " +
				"or Comment & revise to start a new run with your instructions, or Cancel to close this run."},
		{runstate.Error, runstate.Timeout, []string{gate.Resume, gate.Stop},
			"A step ran longer than its time limit. Tap Resume to try again, or Cancel to close this run."},
		{runstate.Error, runstate.WorkflowInvalid, []string{gate.Stop},
			"The workflow file of this run is invalid. Tap Cancel to close this run."},
		{runstate.Error, "new_reason", []string{gate.Stop},
			"The run stopped because of an error. Tap Cancel to close this run."},
		{runstate.Error, runstate.Interrupted, nil,
			"Interrupted when the gm service restarted. No action is available for this run."},
		{runstate.Failed, "", every, ""},
		{runstate.Cancelled, runstate.Stopped, nil, ""},
	} {
		if got := pageOffering(c.state, c.reason, c.actions...).FailureNotice(); got != c.want {
			t.Errorf("%s run (%s) offering %v:\n got %q\nwant %q", c.state, c.reason, c.actions, got, c.want)
		}
	}
}

func TestStaleNotice(t *testing.T) {
	const moved = "Target branch moved since this run started."
	if got, want := pageOffering(runstate.Passed, "", gate.Update).StaleNotice(), moved+" Tap Update & re-check to rebase and re-check."; got != want {
		t.Errorf("with update: %q, want %q", got, want)
	}
	if got := pageOffering(runstate.Passed, "", gate.Stop).StaleNotice(); got != moved {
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
		Findings:   []verdict.Finding{{Message: text}},
		Verdicts:   []app.EvaluatorVerdict{{Summary: text, Findings: []verdict.Finding{{Message: text}}}},
	}
	hideWorktree(&d, path)
	for _, got := range []string{
		d.Message, d.Findings[0].Message,
		d.Verdicts[0].Summary, d.Verdicts[0].Findings[0].Message,
	} {
		if want := "in (worktree): a.go:3"; got != want {
			t.Errorf("text = %q, want %q", got, want)
		}
	}
}

// TestFindingFilesHideWorktree covers reviewers that name files by absolute
// path.
func TestFindingFilesHideWorktree(t *testing.T) {
	const path = "/state/worktrees/ticket-001-run-001"
	findings := []verdict.Finding{
		{Severity: "major", Message: "inside", File: path + "/docs/a.go", Line: 3},
		{Severity: "major", Message: "root", File: path},
		{Severity: "major", Message: "relative", File: "b.go"},
	}
	d := app.RunDetail{Verdicts: []app.EvaluatorVerdict{{Evaluator: "review", Findings: findings}}}
	hideWorktree(&d, path)
	var page strings.Builder
	if err := templates[app.Overall{}].ExecuteTemplate(&page, "run.html", newRunPage(d, "")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page.String(), path) {
		t.Error("page shows the worktree path")
	}
	for _, file := range []string{"docs/a.go:3", "(worktree)", "b.go"} {
		if want := `<p class="gm-finding__where sb-mono">` + file + `</p>`; !strings.Contains(page.String(), want) {
			t.Errorf("page lacks %s", want)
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
