package web_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/cli"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
)

// cli runs a gm command with --json on the fixture's state directory and
// returns its payload, or the error code if it fails.
func (f *fixture) cli(args ...string) (data json.RawMessage, errCode string) {
	f.t.Helper()
	var stdout, stderr bytes.Buffer
	exit := cli.Main(append(args, "--json"), strings.NewReader(""), &stdout, &stderr, func(k string) (string, bool) {
		if k == "GM_STATE_DIR" {
			return f.st.Root, true
		}
		v := f.getenv(k)
		return v, v != ""
	})
	var res struct {
		OK    bool
		Data  json.RawMessage
		Error struct{ Code string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil || res.OK != (exit == 0) || res.OK != (res.Error.Code == "") {
		f.t.Fatalf("gm %v: exit %d, %v\n%s%s", args, exit, err, &stdout, &stderr)
	}
	return res.Data, res.Error.Code
}

// cliData decodes the payload of a gm command that must succeed.
func cliData[T any](f *fixture, args ...string) T {
	f.t.Helper()
	var v T
	data, errCode := f.cli(args...)
	if errCode != "" {
		f.t.Fatalf("gm %v: %s", args, errCode)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) newRun(title string) string {
	f.t.Helper()
	ticket := cliData[app.Ticket](f, "ticket", "new", "demo", "--title", title, "--actor", "alice").TicketID
	return cliData[app.RunNewResult](f, "run", "new", "demo/"+ticket, "--actor", "alice").RunID
}

func pathOf(runID string) string { return "/projects/demo/runs/" + runID }

func short(sha string) string { return sha[:7] }

func utc(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

var tagPattern = regexp.MustCompile(`<[^>]*>`)

// verbatim returns the text of an HTML fragment including its whitespace.
func verbatim(fragment string) string {
	return html.UnescapeString(tagPattern.ReplaceAllString(fragment, ""))
}

// visible returns the text of an HTML fragment with whitespace collapsed.
func visible(fragment string) string {
	return collapse(html.UnescapeString(tagPattern.ReplaceAllString(fragment, " ")))
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// all returns the visible text of the first group of every match of pattern.
func all(pattern, body string) []string {
	var found []string
	for _, m := range regexp.MustCompile("(?s)"+pattern).FindAllStringSubmatch(body, -1) {
		found = append(found, visible(m[1]))
	}
	return found
}

// cards returns the sections of a page in order.
func cards(body string) []string {
	return regexp.MustCompile(`(?s)<section class="sb-card">.*?</section>`).FindAllString(body, -1)
}

// card returns the section with the given title, or "" if there is none.
func card(body, title string) string {
	for _, c := range cards(body) {
		if strings.Contains(c, `<h2 class="sb-card__title">`+title+`</h2>`) {
			return c
		}
	}
	return ""
}

const headerPattern = `<div class="sb-card__header">(.*?)</div>`

func wantEqual(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\npage %q\nJSON %q", what, got, want)
	}
}

var phaseTitles = map[string]string{
	"needs_you": "Needs you", "in_progress": "In progress", "not_started": "Not started", "closed": "Closed",
}

// listedTickets returns the rows of a ticket list, sorted: each ticket after the
// title of its group, and each nested run after its ticket.
func listedTickets(body string) []string {
	pattern := regexp.MustCompile(`(?s)<h2 class="sb-card__title">(.*?)</h2>|<a class="(gm-ticket__link|gm-run)" href="([^"]*)">(.*?)</a>`)
	var rows []string
	group, ticket := "", ""
	for _, m := range pattern.FindAllStringSubmatch(body, -1) {
		switch m[2] {
		case "":
			group = visible(m[1])
		case "gm-ticket__link":
			ticket = m[3]
			rows = append(rows, group+": "+m[3]+" "+visible(m[4]))
		default:
			rows = append(rows, ticket+" > "+m[3]+" "+visible(m[4]))
		}
	}
	slices.Sort(rows)
	return rows
}

// wantListedTickets returns what listedTickets must find for tickets, all of
// whose runs are readable.
func wantListedTickets(tickets []app.TicketDetail) []string {
	var rows []string
	for _, t := range tickets {
		path := "/projects/" + t.Project + "/tickets/" + t.TicketID
		plural := "s"
		if len(t.Runs) == 1 {
			plural = ""
		}
		rows = append(rows, fmt.Sprintf("%s: %s %s %s · %d run%s", phaseTitles[t.Phase], path, collapse(t.Title), t.Handle(), len(t.Runs), plural))
		for i, r := range t.Runs {
			if nested := slices.Contains(t.OpenRuns, r.RunID) || t.Phase == runstate.Closed && i == 0; !nested {
				continue
			}
			row := path + " > " + pathOf(r.RunID) + " " + runText(r)
			if (r.State == "changing" || r.State == "checking" || r.State == "running") && r.Step != "" {
				row += " " + r.Step
			}
			if r.Stale {
				row += " stale"
			}
			if !r.UpdatedAt.IsZero() {
				row += " · " + app.TimeAgo(r.UpdatedAt, time.Now())
			}
			rows = append(rows, row)
		}
	}
	slices.Sort(rows)
	return rows
}

var ticketLinkPattern = regexp.MustCompile(`<a class="gm-ticket__link" href="([^"]*)"`)

// listedSteps returns the workflow steps that a ticket list shows below each
// ticket, by ticket path.
func listedSteps(body string) map[string][]string {
	steps := map[string][]string{}
	for _, row := range strings.Split(body, `<li class="gm-ticket">`)[1:] {
		link := ticketLinkPattern.FindStringSubmatch(row)
		if shown := all(`<li class="gm-step">(.*?)</li>`, row); link != nil && shown != nil {
			steps[link[1]] = shown
		}
	}
	return steps
}

// wantListedSteps returns what listedSteps must find for tickets.
func wantListedSteps(tickets []app.TicketDetail) map[string][]string {
	steps := map[string][]string{}
	for _, t := range tickets {
		if t.Progress == nil || len(t.Progress.Steps) == 0 {
			continue
		}
		var shown []string
		for _, s := range t.Progress.Steps {
			text := s.Step
			if s.Round > 1 {
				text += fmt.Sprintf(" round %d", s.Round)
			}
			if !s.ChangedAt.IsZero() {
				text += " " + app.TimeAgo(s.ChangedAt, time.Now())
			}
			shown = append(shown, text+" "+s.Status)
		}
		steps["/projects/"+t.Project+"/tickets/"+t.TicketID] = shown
	}
	return steps
}

// webLabels holds the state labels that the pages word differently from the CLI.
var webLabels = map[string]string{
	"accepted": "ready to merge", "rejected": "review failed", "unchecked": "review needed",
	"errored": "error", "changing": "working", "checking": "reviewing",
}

func webLabel(label string) string {
	if text, ok := webLabels[label]; ok {
		return text
	}
	return label
}

// runText returns the number, label, and lineage that every list shows for r.
func runText(r app.RunSummary) string {
	return collapse(strings.Join([]string{ids.RunNumber(r.RunID), webLabel(r.Label()), r.Lineage(), r.Replacement()}, " "))
}

// checkTicketLists compares the ticket lists of all projects and of each one
// with gm ticket list --json, and their project switcher with gm status --json.
func (f *fixture) checkTicketLists() app.TicketListResult {
	f.t.Helper()
	everything := cliData[app.TicketListResult](f, "ticket", "list")
	status := cliData[app.StatusResult](f, "status")
	if len(status.Projects) != len(everything.Projects) {
		f.t.Fatalf("%d projects in status, %d in ticket list", len(status.Projects), len(everything.Projects))
	}
	choices := []string{"All projects"}
	for _, p := range status.Projects {
		choices = append(choices, p.Project+" "+p.Branch+" @ "+short(p.BranchSHA))
	}

	check := func(path, selected string, list app.TicketListResult) {
		f.t.Helper()
		var open, closed []app.TicketDetail
		for _, t := range list.Tickets {
			if t.Phase == runstate.Closed {
				closed = append(closed, t)
			} else {
				open = append(open, t)
			}
		}
		tabs := []string{fmt.Sprintf("Open (%d)", len(open)), fmt.Sprintf("Closed (%d)", len(closed))}
		for target, tickets := range map[string][]app.TicketDetail{path: open, path + "?state=closed": closed} {
			body := f.page(target)
			wantEqual(f.t, target+" tabs", all(`<a class="gm-tab"[^>]*>(.*?)</a>`, body), tabs)
			wantEqual(f.t, target+" tickets", listedTickets(body), wantListedTickets(tickets))
			if got, want := listedSteps(body), wantListedSteps(tickets); !maps.EqualFunc(got, want, slices.Equal[[]string]) {
				f.t.Errorf("%s steps:\npage %q\nJSON %q", target, got, want)
			}
			wantEqual(f.t, target+" switcher", all(`<details class="gm-switcher">\s*<summary>(.*?)</summary>`, body), []string{selected + " ▾"})
			wantEqual(f.t, target+" projects", all(`<a class="gm-switcher__row"[^>]*>(.*?)</a>`, body), choices)
		}
	}
	check("/", "All projects", everything)
	for _, p := range everything.Projects {
		check("/projects/"+p.Project, p.Project+" · "+p.Branch+" @ "+short(p.BranchSHA), cliData[app.TicketListResult](f, "ticket", "list", p.Project))
	}
	return everything
}

// checkTicketPage compares the ticket page with gm ticket show --json.
func (f *fixture) checkTicketPage(ticketID string) {
	f.t.Helper()
	d := cliData[app.TicketDetail](f, "ticket", "show", "demo/"+ticketID)
	body := f.page("/projects/demo/tickets/" + ticketID)
	wantEqual(f.t, ticketID+" title", all(`<h1 class="sb-headline-md">(.*?)</h1>`, body), []string{collapse(d.Title)})
	wantEqual(f.t, ticketID+" phase", all(`<p class="gm-meta">(.*?)</p>`, body), []string{d.Handle() + " " + phaseTitles[d.Phase]})

	var links, runs []string
	for _, r := range d.Runs {
		links = append(links, pathOf(r.RunID))
		row := fmt.Sprintf("%s %s %s → %s · queued %s", ids.RunNumber(r.RunID), webLabel(r.Label()), short(r.BaseSHA), short(r.HeadSHA), utc(r.QueuedAt))
		if r.MergedSHA != "" {
			row += " · merged as " + short(r.MergedSHA)
		}
		for _, other := range []struct{ runID, text string }{{r.ParentRunID, r.Lineage()}, {r.SupersededBy, r.Replacement()}} {
			if other.runID != "" {
				links = append(links, pathOf(other.runID))
				row += " " + other.text
			}
		}
		runs = append(runs, row)
	}
	section := card(body, "Runs")
	wantEqual(f.t, ticketID+" runs", all(`<li class="gm-run-item">(.*?)</li>`, section), runs)
	wantEqual(f.t, ticketID+" links", all(`href="([^"]*)"`, section), links)
}

// checkRunPage compares the run page with gm status <run> --json and its diff
// with gm status <run> --diff --json.
func (f *fixture) checkRunPage(runID string) app.RunDetail {
	f.t.Helper()
	d := cliData[app.RunDetail](f, "status", "demo/"+runID)
	body := f.page(pathOf(runID))
	check := func(what string, got, want []string) {
		f.t.Helper()
		wantEqual(f.t, runID+" "+what, got, want)
	}

	check("title", all(`<h1 class="sb-headline-md">(.*?)</h1>`, body), []string{collapse(d.Title)})
	check("state", all(`<p class="gm-meta">(.*?)</p>`, body),
		[]string{collapse(strings.Join([]string{ids.Ref{Project: d.Project, ID: d.TicketID}.Handle(), d.Handle(), webLabel(d.Label()), d.Lineage(), d.Replacement(), app.TimeAgo(d.UpdatedAt, time.Now())}, " "))})
	if got := strings.Contains(body, "Target branch moved since this run started."); got != d.Stale {
		f.t.Errorf("%s: stale warning shown = %t, stale = %t", runID, got, d.Stale)
	}
	checkFacts(f.t, body, d)
	var message []string
	if d.Message != "" {
		message = []string{collapse(d.Message)}
	}
	check("failure message", all(`<p class="gm-text gm-notice__detail">(.*?)</p>`, body), message)
	wantMissing(f.t, body, f.st.WorktreePath("demo", runID))

	var conflict []string
	if c := d.UpdateConflict; c != nil {
		conflict = append([]string{short(c.LatestBranchSHA)}, c.ConflictFiles...)
		conflict = append(conflict, c.ArchivedRef)
	}
	check("update conflict", all(`<(?:span class="sb-card__meta"|li class="sb-mono"|code)>(.*?)</(?:span|li|code)>`, card(body, "Update conflict")), conflict)

	const resultPattern = `<div class="gm-result">(.*?)</div>`
	var reviews, actions []string
	for _, r := range d.Reviews {
		reviews = append(reviews, collapse(fmt.Sprintf("%s %s Round %d %s", r.Step, r.Verdict, r.Round, r.Summary)))
	}
	var findings []string
	var current, earlier []app.EvaluatorVerdict
	for _, v := range d.Verdicts {
		if v.Stale {
			earlier = append(earlier, v)
		} else {
			current = append(current, v)
		}
	}
	for _, v := range slices.Concat(current, earlier) {
		reviews = append(reviews, collapse(fmt.Sprintf("%s %s Step %s · round %d %s", v.Evaluator, v.Outcome, v.Step, v.Round, v.Summary)))
		for _, finding := range v.Findings {
			row := finding.Severity + " " + finding.File
			if finding.Line > 0 {
				row += fmt.Sprintf(":%d", finding.Line)
			}
			findings = append(findings, collapse(row+" "+finding.Message))
		}
	}
	review := regexp.MustCompile(`(?s)<details class="sb-card gm-review"( open)?>\s*<summary>(.*?)</summary>(.*?)</details>\s*<section`).FindStringSubmatch(body)
	if review == nil {
		f.t.Fatalf("%s: no review block in\n%s", runID, body)
	}
	if open := review[1] != ""; open != (d.State == runstate.Rejected) {
		f.t.Errorf("%s is %s: review block open = %t", runID, d.State, open)
	}
	plural := "s"
	if len(d.Findings) == 1 {
		plural = ""
	}
	check("review summary", []string{review[2]}, []string{fmt.Sprintf("Review · %d finding%s", len(d.Findings), plural)})
	check("findings", all(`<div class="gm-finding">(.*?)</div>`, review[3]), findings)
	check("reviews", all(resultPattern, review[3]), reviews)
	check("artifacts", all(`<span>(.*?)</span>`, card(body, "Artifacts")), d.Artifacts)

	if len(d.Trace) == 0 {
		f.t.Errorf("%s has no trace", runID)
	}
	var stages, shown []string
	for _, sp := range d.Trace {
		stages = append(stages, steadyStage(sp.Label()+" "+sp.DurationText()))
	}
	for _, m := range regexp.MustCompile(`(?s)<dt>(.*?)</dt><dd>(.*?)</dd>`).FindAllStringSubmatch(card(body, "Timing"), -1) {
		shown = append(shown, steadyStage(visible(m[1])+" "+visible(m[2])))
	}
	check("trace", shown, stages)

	for _, a := range d.Actions {
		s := pathOf(runID) + "/" + a.Action
		if a.Action != "stop" && a.Action != "resume" {
			s += " " + d.HeadSHA
		}
		if a.Blocked != "" {
			s += " disabled"
		}
		actions = append(actions, s)
	}
	check("actions", actionForms(body), actions)

	f.checkDiff(runID, card(body, "Diff"))
	return d
}

// liveDuration matches the duration of a live stage, which grows between the
// read of gm status and that of the page.
var liveDuration = regexp.MustCompile(`(\d+[dhms] )?\d+[dhms] so far$`)

// steadyStage drops the duration of a live stage from its text.
func steadyStage(text string) string {
	return liveDuration.ReplaceAllString(collapse(text), "so far")
}

// checkFacts compares the fact list of the run page with d.
func checkFacts(t *testing.T, body string, d app.RunDetail) {
	t.Helper()
	got := map[string]string{}
	for _, m := range regexp.MustCompile(`(?s)<dt>(.*?)</dt><dd[^>]*>(.*?)</dd>`).FindAllStringSubmatch(card(body, "Run"), -1) {
		got[m[1]] = visible(m[2])
	}
	want := map[string]string{
		"Commits":       short(d.BaseSHA) + " → " + short(d.HeadSHA),
		"Reason":        d.Reason,
		"Superseded by": ids.RunNumber(d.SupersededBy),
		"Parent run":    ids.RunNumber(d.ParentRunID),
		"Step":          d.Step,
		"Workflow":      d.Workflow,
		"Queued":        utc(d.QueuedAt),
	}
	if d.MergedSHA != "" {
		want["Merged as"] = short(d.MergedSHA)
	}
	maps.DeleteFunc(want, func(_, v string) bool { return v == "" })
	if !maps.Equal(got, want) {
		t.Errorf("%s facts:\npage %q\nJSON %q", d.RunID, got, want)
	}
}

// actionForms returns the target, hidden SHA, and disabled state of each form.
func actionForms(body string) []string {
	sha := regexp.MustCompile(`name="sha" value="([^"]*)"`)
	var forms []string
	for _, m := range regexp.MustCompile(`(?s)<form method="post" action="([^"]*)">(.*?)</form>`).FindAllStringSubmatch(body, -1) {
		s := m[1]
		if hidden := sha.FindStringSubmatch(m[2]); hidden != nil {
			s += " " + hidden[1]
		}
		if strings.Contains(m[2], " disabled>") {
			s += " disabled"
		}
		forms = append(forms, s)
	}
	return forms
}

func (f *fixture) checkDiff(runID, section string) {
	f.t.Helper()
	diff := cliData[app.RunDiffResult](f, "status", "demo/"+runID, "--diff")
	var want []string
	added, deleted := 0, 0
	for _, file := range diff.Files {
		added += file.Added
		deleted += file.Deleted
		want = append(want, fmt.Sprintf("%s +%d −%d\n%s", file.Path, file.Added, file.Deleted, file.Patch))
	}
	var got []string
	filePattern := regexp.MustCompile(`(?s)<summary>(.*?)</summary>\s*(?:<p class="gm-preview">.*?</p>\s*)?<pre class="gm-diff">(.*?)</pre>`)
	for _, m := range filePattern.FindAllStringSubmatch(section, -1) {
		got = append(got, visible(m[1])+"\n"+verbatim(m[2]))
	}
	wantEqual(f.t, runID+" diff", got, want)

	plural := "s"
	if len(diff.Files) == 1 {
		plural = ""
	}
	wantEqual(f.t, runID+" diffstat", all(headerPattern, section),
		[]string{fmt.Sprintf("Diff %d file%s +%d −%d", len(diff.Files), plural, added, deleted)})
}

// TestStatusParity compares the pages with the --json output of gm status for
// runs in every state an operator has to tell apart.
func TestStatusParity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cliData[app.InitResult](f, "init", gittest.NewRepo(t, "other", "main"))
	failed, conflicted, stale := f.newRun("Break it"), f.newRun("Clash"), f.newRun("Write notes")
	stopDaemon := f.startDaemon(func(req runner.Request) error {
		switch {
		case strings.Contains(req.Prompt, "Break it"):
			return errors.New("usage limit <5h>\nTry later.")
		case strings.Contains(req.Prompt, "Clash"):
			gittest.WriteFile(t, req.Worktree, "feature.txt", "clash\n")
			return nil
		case strings.Contains(req.Prompt, "Write notes"):
			gittest.WriteFile(t, req.Worktree, "README.md", "see notes\n")
			gittest.WriteFile(t, req.Worktree, "docs/a & b.txt", "one\n-- two\n")
			return nil
		}
		return writeFeature(req)
	})

	// Landing the revision of the first run makes the other waiting runs stale.
	head := f.waitFor(firstRun, runstate.Accepted).HeadSHA
	merged := cliData[app.RunChildResult](f, "run", "revise", "demo/"+firstRun, "--sha", head, "--comment", "Say goodbye.", "--actor", "alice").RunID
	f.waitFor(failed, runstate.Errored)
	f.waitFor(stale, runstate.Accepted)
	clashHead := f.waitFor(conflicted, runstate.Accepted).HeadSHA
	head = f.waitFor(merged, runstate.Accepted).HeadSHA
	cliData[app.RunApproveResult](f, "run", "approve", "demo/"+merged, "--sha", head, "--actor", "alice")
	if _, code := f.cli("run", "update", "demo/"+conflicted, "--sha", clashHead, "--actor", "alice"); code != app.CodeMergeConflict {
		t.Fatalf("update = %q, want a merge conflict", code)
	}
	fresh := f.newRun("Write notes")
	f.waitFor(fresh, runstate.Accepted)
	stopDaemon()
	queued := f.newRun("Later")
	gittest.WriteFile(t, f.st.ArtifactsDir("demo", fresh), "notes.txt", "notes")
	gittest.WriteFile(t, f.st.ArtifactsDir("demo", fresh), "shot.png", png)

	list := f.checkTicketLists()
	if demo := list.Projects[0]; demo.Project != "demo" || demo.FailedWorktrees != 1 || len(list.Tickets) != 6 {
		t.Errorf("ticket list = %+v", list)
	}
	for _, ticket := range list.Tickets {
		f.checkTicketPage(ticket.TicketID)
	}
	for _, c := range []struct {
		name, run string
		holds     func(app.RunDetail) bool
	}{
		{"waiting", fresh, func(d app.RunDetail) bool {
			return d.State == runstate.Accepted && !d.Stale && !d.WorktreePresent && len(d.Artifacts) == 2
		}},
		{"stale", stale, func(d app.RunDetail) bool {
			return d.State == runstate.Accepted && d.Stale && !d.WorktreePresent && d.UpdateConflict == nil
		}},
		{"update conflict", conflicted, func(d app.RunDetail) bool {
			return d.State == runstate.Accepted && d.Stale && d.UpdateConflict != nil && len(d.UpdateConflict.ConflictFiles) == 1
		}},
		{"failed", failed, func(d app.RunDetail) bool {
			return d.State == runstate.Errored && d.WorktreePresent && d.WorktreeCleanup != ""
		}},
		{"merged", merged, func(d app.RunDetail) bool {
			live := slices.ContainsFunc(d.Trace, func(sp runstate.Span) bool { return sp.Live })
			return d.State == runstate.Merged && d.MergedSHA != "" && !d.WorktreePresent &&
				len(d.Trace) > 0 && d.Trace[len(d.Trace)-1].Kind == runstate.SpanWaiting && !live
		}},
		{"superseded", firstRun, func(d app.RunDetail) bool {
			return d.State == runstate.Cancelled && d.SupersededBy == merged && !d.WorktreePresent
		}},
		{"queued", queued, func(d app.RunDetail) bool {
			return d.State == runstate.Queued && !d.WorktreePresent &&
				len(d.Trace) == 1 && d.Trace[0].Kind == runstate.SpanQueue && d.Trace[0].Live
		}},
	} {
		if d := f.checkRunPage(c.run); !c.holds(d) {
			t.Errorf("%s run = %+v", c.name, d)
		}
	}

	gittest.Git(t, f.repo, "worktree", "remove", "--force", f.st.WorktreePath("demo", failed))
	if n := f.checkTicketLists().Projects[0].FailedWorktrees; n != 0 {
		t.Errorf("failed_worktrees = %d after removing the worktree", n)
	}
	if d := f.checkRunPage(failed); d.WorktreePresent {
		t.Error("worktree_present is set after removing the worktree")
	}
}

// actionOutcome is what an action on the first run did: the error code it
// reported, the run it leads to, and the events it appended to any run.
type actionOutcome struct {
	code, run  string
	eventNames []string
	events     []string
}

// actOnFreshGate brings a new fixture to its gate, optionally commits
// branchFile to the target branch, and lets act perform an action as actor.
// No daemon is running then, so every new event is the action's own.
func actOnFreshGate(t *testing.T, branchFile, actor string, act func(f *fixture, head string) (code, run string)) actionOutcome {
	t.Helper()
	f := newFixture(t)
	stopDaemon := f.startDaemon(writeFeature)
	head := f.waitFor(firstRun, runstate.Accepted).HeadSHA
	stopDaemon()
	if branchFile != "" {
		f.commit(branchFile, "changed on main\n")
	}
	before := len(f.events(firstRun))
	var res actionOutcome
	res.code, res.run = act(f, head)

	runIDs, err := f.st.ListRunIDs("demo")
	if err != nil {
		t.Fatal(err)
	}
	label := f.commitLabels()
	for _, id := range runIDs {
		for i, e := range f.events(id) {
			e.Seq, e.TS = 0, time.Time{}
			if e.Actor == actor {
				e.Actor = "the operator"
			}
			line, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			labelled := label(string(line))
			if id != firstRun || i >= before {
				res.eventNames = append(res.eventNames, e.Event)
				res.events = append(res.events, labelled)
			}
		}
	}
	return res
}

// commitLabels returns a function that replaces commit SHAs, which depend on
// the commit time, by the order they first appear in and their tree.
func (f *fixture) commitLabels() func(string) string {
	sha := regexp.MustCompile(`\b[0-9a-f]{40}\b`)
	labels := map[string]string{}
	return func(line string) string {
		return sha.ReplaceAllStringFunc(line, func(commit string) string {
			if labels[commit] == "" {
				labels[commit] = fmt.Sprintf("commit %d (tree %s)", len(labels)+1, gittest.Git(f.t, f.repo, "rev-parse", commit+"^{tree}"))
			}
			return labels[commit]
		})
	}
}

// TestActionParity performs each action through the CLI and through the web
// on identical fixtures and expects the same events or the same error code.
func TestActionParity(t *testing.T) {
	t.Parallel()
	const childRun = "ticket-001-run-002"
	for _, c := range []struct {
		name, action string
		// sha overrides the candidate the action names.
		sha, comment string
		branchFile   string
		wantCode     string
		wantRun      string
		wantEvents   []string
	}{
		{name: "approve", action: "approve", wantRun: firstRun,
			wantEvents: []string{runstate.LandRequested, runstate.Merged}},
		{name: "revise", action: "revise", comment: "Say goodbye.\nThanks.", wantRun: childRun,
			wantEvents: []string{runstate.RunSuperseded, runstate.RunQueued}},
		{name: "update", action: "update", branchFile: "other.txt", wantRun: childRun,
			wantEvents: []string{runstate.RunSuperseded, runstate.RunQueued}},
		{name: "stop", action: "stop", wantRun: firstRun,
			wantEvents: []string{runstate.RunStopped}},
		{name: "approve stale", action: "approve", branchFile: "other.txt", wantCode: app.CodeStaleBranch, wantRun: firstRun,
			wantEvents: []string{runstate.LandBlocked}},
		{name: "update conflict", action: "update", branchFile: "feature.txt", wantCode: app.CodeMergeConflict, wantRun: firstRun,
			wantEvents: []string{runstate.UpdateConflict}},
		{name: "revise other candidate", action: "revise", sha: strings.Repeat("0", 40), comment: "Say goodbye.",
			wantCode: app.CodeStaleSHA, wantRun: firstRun},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			viaCLI := actOnFreshGate(t, c.branchFile, "alice", func(f *fixture, head string) (code, run string) {
				args := []string{"run", c.action, "demo/" + firstRun, "--actor", "alice"}
				if c.sha != "" {
					head = c.sha
				}
				if c.action != "stop" {
					args = append(args, "--sha", head)
				}
				if c.comment != "" {
					args = append(args, "--comment", c.comment)
				}
				data, code := f.cli(args...)
				if code != "" {
					return code, firstRun
				}
				var res struct {
					RunID string `json:"run_id"`
				}
				if err := json.Unmarshal(data, &res); err != nil {
					t.Fatal(err)
				}
				return "", res.RunID
			})
			viaWeb := actOnFreshGate(t, c.branchFile, "web", func(f *fixture, head string) (code, run string) {
				form := url.Values{}
				if c.sha != "" {
					head = c.sha
				}
				if c.action != "stop" {
					form.Set("sha", head)
				}
				if c.comment != "" {
					// Browsers submit line breaks as CRLF.
					form.Set("comment", strings.ReplaceAll(c.comment, "\n", "\r\n"))
				}
				loc, err := url.Parse(f.post(firstRunPath+"/"+c.action, form))
				if err != nil {
					t.Fatal(err)
				}
				return loc.Query().Get("err"), path.Base(loc.Path)
			})

			if viaCLI.code != c.wantCode || viaCLI.run != c.wantRun || !slices.Equal(viaCLI.eventNames, c.wantEvents) {
				t.Errorf("CLI: code %q, run %s, events %v", viaCLI.code, viaCLI.run, viaCLI.eventNames)
			}
			if viaWeb.code != viaCLI.code || viaWeb.run != viaCLI.run {
				t.Errorf("web: code %q, run %s; CLI: code %q, run %s", viaWeb.code, viaWeb.run, viaCLI.code, viaCLI.run)
			}
			if !slices.Equal(viaWeb.events, viaCLI.events) {
				t.Errorf("events differ\nweb:\n%s\nCLI:\n%s", strings.Join(viaWeb.events, "\n"), strings.Join(viaCLI.events, "\n"))
			}
		})
	}
}

func TestHistoricalParity(t *testing.T) {
	f := newFixture(t)
	head := f.status(firstRun).HeadSHA
	lock, err := f.st.LockRun("demo", firstRun)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := os.WriteFile(f.st.WorkflowSnapshotPath("demo", firstRun), []byte("---\nschema_version: 1\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, e := range []runstate.Event{{Event: runstate.RunStarted}, {Event: runstate.GateWaiting, CommitSHA: head, HeadSHA: head}} {
		e.Project, e.TicketID, e.RunID = "demo", "ticket-001", firstRun
		if _, _, err := f.st.AppendEvent("demo", firstRun, e); err != nil {
			t.Fatal(err)
		}
	}
	d := f.checkRunPage(firstRun)
	if d.State != runstate.WaitingGate || len(d.Actions) != 0 {
		t.Fatal(d)
	}
}

func TestReviewParity(t *testing.T) {
	f := workflowFixture(t, `---
schema_version: 2
name: default
steps:
  - name: inspect
    check:
      - {id: test, run: ["false"]}
      - {id: review, runner: claude}
---

## review
Inspect.
`)
	f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Rejected)
	f.checkRunPage(firstRun)
	page := f.page(firstRunPath)
	wantContains(t, page, "2 evaluators · 2 findings")
	for _, bad := range []string{"/merge", "/revise", "waiting_gate", "role=\"alert\""} {
		if strings.Contains(page, bad) {
			t.Error(bad)
		}
	}
}

func TestStaleVerdictParity(t *testing.T) {
	f := workflowFixture(t, `---
schema_version: 2
name: default
max_rounds: 2
steps:
  - {name: implement, change: {runner: codex}}
  - {name: test, check: [{run: ["false"]}], on_reject: implement}
---

## implement
Write.
`)
	round := 0
	f.startDaemon(func(req runner.Request) error {
		round++
		return os.WriteFile(req.Worktree+"/feature.txt", []byte(fmt.Sprint(round)), 0644)
	})
	f.waitFor(firstRun, runstate.Rejected)
	d := f.checkRunPage(firstRun)
	if len(d.Verdicts) != 2 || !d.Verdicts[0].Stale || d.Verdicts[1].Stale {
		t.Fatal(d.Verdicts)
	}
}
