package web

import (
	"cmp"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/markdown"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/workflow"
)

var templateFuncs = template.FuncMap{
	"projectPath":  projectPath,
	"ticketPath":   ticketPath,
	"runPath":      runPath,
	"workflowPath": workflowPath,
	"command":      app.ShellCommand,
	"runNumber":    ids.RunNumber,
	"short":        shortSHA,
	"utc":          func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
	"rfc3339":      func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
	"ago":          func(t time.Time) string { return app.TimeAgo(t, time.Now()) },
	"message":      errorMessage,
	"stylesheet":   func() string { return stylesheetPath },
	"stateBadge":   stateBadge,
	"stepLed":      func(status string) string { return stepLeds[status] },
	"outcomeClass": func(outcome string) string { return outcomeClasses[outcome] },
	"phaseTitle":   func(phase string) string { return phaseTitles[phase] },
	"actionForm":   func(action string) actionForm { return actionForms[action] },
	"markdown":     markdown.Render,
	"agentText":    agentText,
	"trim":         strings.TrimSpace,
	"text":         newText,
	"stepName":     stepName,
	"lampText":     lampText,
}

// lampText says what a status lamp shows, for readers who cannot see it.
func lampText(o app.Overall) string {
	text := "idle"
	switch {
	case o.Error:
		text = "error"
	case o.Running:
		text = "running"
	}
	if o.NeedsAttention {
		text += ", needs attention"
	}
	return text
}

// crumb is an item of the breadcrumbs. The last one is the current page and
// has no Path.
type crumb struct {
	Label, Path string
}

func projectCrumbs(project string) []crumb {
	return []crumb{{Label: project}}
}

func ticketCrumbs(project, ticketID string) []crumb {
	return []crumb{{Label: project, Path: projectPath(project)}, {Label: ids.TicketNumber(ticketID)}}
}

func runCrumbs(project, ticketID, runID string) []crumb {
	crumbs := ticketCrumbs(project, ticketID)
	crumbs[1].Path = ticketPath(project, ticketID)
	return append(crumbs, crumb{Label: ids.RunNumber(runID)})
}

// stepName names the evaluator of v as the trace names its stage.
func stepName(v app.EvaluatorVerdict) string {
	return runstate.Span{Kind: runstate.SpanEvaluator, Step: v.Step, Evaluator: v.Evaluator}.Name()
}

func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

// agentText reports whether an agent wrote the summary and findings of v. Those
// of a command, or of an evaluator that failed, hold program output, which is
// not Markdown.
func agentText(v app.EvaluatorVerdict) bool {
	return v.Runner != "" && v.Outcome != workflow.Error
}

func projectPath(project string) string { return "/projects/" + project }

func ticketPath(project, ticketID string) string {
	return projectPath(project) + "/tickets/" + ticketID
}

func runPath(project, runID string) string {
	return projectPath(project) + "/runs/" + runID
}

func projectFilesPath(project string) string { return projectPath(project) + "/files" }

func workflowsPath(project string) string { return projectPath(project) + "/workflows" }

func workflowPath(project, name string) string {
	return workflowsPath(project) + "/" + name
}

// badge is how the pages show a run state. Label is the state label as the CLI
// and --json show it. Class is a badge modifier of the stylesheet, or "" for
// the plain grey badge.
type badge struct {
	Label, Class string
}

// stateBadgeClasses maps run state labels to badge modifiers.
var stateBadgeClasses = map[string]string{
	runstate.Waiting:     "gm-badge--waiting",
	runstate.Working:     "sb-badge--info",
	runstate.Validating:  "sb-badge--info",
	runstate.Merging:     "sb-badge--info",
	runstate.Passed:      "sb-badge--ok",
	runstate.Failed:      "sb-badge--attention",
	runstate.Unvalidated: "sb-badge--attention",
	runstate.Error:       "sb-badge--error",
	unreadable:           "sb-badge--error",
}

// stateBadge returns the badge of a run state label. Labels without a class,
// such as merged, are on the plain badge.
func stateBadge(label string) badge {
	return badge{Label: label, Class: stateBadgeClasses[label]}
}

// outcomeClasses maps evaluator outcomes to badge modifiers. Any other outcome
// has the plain grey badge.
var outcomeClasses = map[string]string{
	workflow.Pass:  "sb-badge--ok",
	workflow.Fail:  "sb-badge--attention",
	workflow.Error: "sb-badge--error",
}

type actionForm struct {
	Label, Button string
}

var actionForms = map[string]actionForm{
	gate.Merge: {"Merge", "sb-btn--primary"}, gate.Resume: {"Resume", "sb-btn--secondary"},
	gate.Approve: {"Approve & merge", "sb-btn--primary"},
	gate.Revise:  {"Comment & revise", "sb-btn--secondary"},
	gate.Update:  {"Update & re-check", "sb-btn--secondary"},
	gate.Stop:    {"Cancel", "sb-btn--danger"},
}

// errorMessages explains the error codes an action can end with.
var errorMessages = map[string]string{
	app.CodeUsage:             "The request was malformed. Nothing was changed.",
	app.CodeNotFound:          "The run, its project, or the target branch was not found.",
	app.CodeValidation:        "A stored file of this run is invalid. Nothing was changed.",
	app.CodeInvalidConfig:     "The gm configuration is invalid. Nothing was changed.",
	app.CodeIO:                "A Git or disk operation failed. See the output of gm up.",
	app.CodeCorruptLog:        "The log of a run of this ticket is corrupt.",
	app.CodeStaleBranch:       "The target branch has moved since this run started. Use Update & re-check.",
	app.CodeRepoDirty:         "The registered repo has uncommitted changes on the target branch. Commit or discard them first.",
	app.CodeLandPending:       "Approved, but the landing has not finished yet. gm keeps retrying it.",
	app.CodeAncestryViolation: "The candidate is not based on the recorded base commit.",
	app.CodeProtectedPath:     "The candidate changes protected paths.",
	app.CodeTicketBusy:        "Another run is active on this ticket. Wait for it to finish or cancel it first.",
	app.CodeInvalidState:      "The run is not in a state that allows this action.",
	app.CodeSuperseded:        "This run was superseded by a newer run.",
	app.CodeStopped:           "This run was cancelled.",
	app.CodeGateDecided:       "This run was already approved.",
	app.CodeStaleSHA:          "The candidate is not the one you were shown. Review it again.",
	app.CodeRefMismatch:       "The archived commits of this run no longer match its candidate.",
	app.CodeCommentRequired:   "A comment is required.",
	app.CodeNotStale:          "The target branch has not moved, so there is nothing to update.",
	app.CodeWorkflowChanged:   "The workflow changed on the target branch. Cancel this run and start a new one.",
	"no_changes":              "The run has no candidate changes.",
	"no_change_step":          "The workflow has no change step, so its runs cannot be revised.",
	app.CodeMergeConflict:     "The candidate conflicts with the target branch. Nothing was changed.",
}

// errorMessage returns the fixed message of a code. Codes come from the URL,
// so an unknown one is never repeated.
func errorMessage(code string) string {
	if msg, ok := errorMessages[code]; ok {
		return msg
	}
	return "The action failed."
}

// The tabs of a project. Open and closed are the values of the state
// parameter of the ticket lists.
const (
	openTab   = "open"
	closedTab = "closed"
	filesTab  = "files"
)

// phaseTitles names the ticket phases for people.
var phaseTitles = map[string]string{
	runstate.NeedsYou:   "Needs you",
	runstate.InProgress: "In progress",
	runstate.NotStarted: "Not started",
	runstate.Closed:     "Closed",
}

// unreadable is shown in place of the state of a run whose log cannot be read.
const unreadable = "unreadable"

// navLink is a project choice or a tab.
type navLink struct {
	Label, Path string
	Current     bool
}

// projectChoice is a row of the project switcher. Head is the branch and
// commit of the project, or "" for all projects. Lamp is the status lamp of the
// project, or nil for all projects, whose lamp is the header's. Counts holds
// the open and closed tickets, or is "" if they cannot be read.
type projectChoice struct {
	navLink
	Head   string
	Lamp   *app.Overall
	Counts string
}

func ticketCounts(open, closed int) string {
	return fmt.Sprintf("%d open · %d closed", open, closed)
}

// ticketRow is a ticket as listed, with the runs that are nested below it.
// Latest is the run whose steps Progress shows, or nil without a summary.
type ticketRow struct {
	app.TicketDetail
	RunCount int
	Nested   []app.RunSummary
	Latest   *app.RunSummary
}

// PassedSteps counts the steps of the latest run that passed.
func (r ticketRow) PassedSteps() int {
	n := 0
	if r.Progress != nil {
		for _, s := range r.Progress.Steps {
			if s.Status == runstate.StepPassed {
				n++
			}
		}
	}
	return n
}

// stepLeds maps step and trace statuses to the status LEDs of the stylesheet.
// The LED carries the status as text too, so it is never told by colour alone.
// The final stage of a trace has the run state as its status.
var stepLeds = map[string]string{
	runstate.StepRunning: "sb-led--running",
	runstate.StepPassed:  "sb-led--ok",
	runstate.StepFail:    "sb-led--error",
	runstate.StepError:   "sb-led--error",
	runstate.StepWaiting: "sb-led--inactive",
	runstate.StepSkipped: "sb-led--inactive",
	runstate.Unvalidated: "sb-led--pending",
}

type ticketGroup struct {
	Title   string
	Tickets []ticketRow
}

// projectNav is the project switcher and the tabs below it.
type projectNav struct {
	// Selected describes the current choice of Projects.
	Selected string
	// Projects is empty if no project is registered.
	Projects []projectChoice
	Tabs     []navLink
}

type ticketListPage struct {
	Title string
	projectNav
	Problems []string
	Groups   []ticketGroup
	// Tab is the selected tab, openTab or closedTab.
	Tab string
	// WorkflowsPath lists the workflows of the selected project, or is "" for
	// all projects.
	WorkflowsPath string
	// Breadcrumbs names the selected project, or is nil for all projects.
	Breadcrumbs []crumb
}

// newTicketListPage arranges the tickets of project, or of all projects if it
// is empty, by what they need from the operator. projects holds every
// registered project.
func newTicketListPage(projects []app.ProjectHead, project, tab string, res app.TicketListResult) ticketListPage {
	p := ticketListPage{Title: "Tickets", Tab: tab}
	if project != "" {
		p.Title, p.WorkflowsPath, p.Breadcrumbs = project, workflowsPath(project), projectCrumbs(project)
	}
	p.Selected, p.Projects = projectChoices(projects, project, tab)
	for _, listed := range res.Projects {
		p.Problems = append(p.Problems, listed.Problems...)
	}

	tickets := slices.Clone(res.Tickets)
	slices.SortFunc(tickets, func(a, b app.TicketDetail) int {
		return cmp.Or(executingRank(a)-executingRank(b), b.UpdatedAt.Compare(a.UpdatedAt), strings.Compare(a.Project, b.Project), ids.CompareTickets(b.TicketID, a.TicketID))
	})
	closed := 0
	byPhase := map[string][]ticketRow{}
	for _, t := range tickets {
		ticketTab := openTab
		if t.Phase == runstate.Closed {
			ticketTab = closedTab
			closed++
		}
		if ticketTab == tab {
			p.Problems = append(p.Problems, t.Problems...)
			byPhase[t.Phase] = append(byPhase[t.Phase], newTicketRow(t))
		}
	}
	p.Tabs = projectTabs(project, tab, fmt.Sprintf(" (%d)", len(tickets)-closed), fmt.Sprintf(" (%d)", closed))
	for _, phase := range []string{runstate.NeedsYou, runstate.InProgress, runstate.NotStarted, runstate.Closed} {
		if rows := byPhase[phase]; len(rows) > 0 {
			p.Groups = append(p.Groups, ticketGroup{Title: phaseTitles[phase], Tickets: rows})
		}
	}
	return p
}

// executingRank is 0 for a ticket with an open run that is working through its
// steps and 1 otherwise, so that what runs right now tops the In progress group
// above waiting work. Only an In progress ticket can have such a run.
func executingRank(t app.TicketDetail) int {
	for _, r := range t.Runs {
		if slices.Contains(t.OpenRuns, r.RunID) && (runstate.State{Status: r.State}).Executing() {
			return 0
		}
	}
	return 1
}

// projectChoices returns the rows of the project switcher and the text of the
// selected one. Each row keeps the tab, except that All projects has no Files
// tab and leads to its open tab. The All projects row shows totals only
// when every project could be counted, as a partial sum would understate them.
func projectChoices(projects []app.ProjectHead, project, tab string) (selected string, choices []projectChoice) {
	if len(projects) == 0 {
		return "", nil
	}
	selected = "All projects"
	choices = []projectChoice{{navLink: navLink{Label: selected, Path: listPath("", tab), Current: project == ""}}}
	open, closed, complete := 0, 0, true
	for _, p := range projects {
		head := branchHead(p.Branch, p.BranchSHA)
		current := p.Project == project
		if current {
			selected = p.Project + " · " + head
		}
		choice := projectChoice{navLink: navLink{Label: p.Project, Path: listPath(p.Project, tab), Current: current}, Head: head, Lamp: &p.Overall}
		if p.Counted {
			choice.Counts = ticketCounts(p.Open, p.Closed)
			open, closed = open+p.Open, closed+p.Closed
		} else {
			complete = false
		}
		choices = append(choices, choice)
	}
	if complete {
		choices[0].Counts = ticketCounts(open, closed)
	}
	return selected, choices
}

// projectTabs returns the tabs of project, or of all projects if it is empty,
// with tab selected. openCount and closedCount follow the labels of the
// ticket tabs. Only a project has a Files tab.
func projectTabs(project, tab, openCount, closedCount string) []navLink {
	tabs := []navLink{
		{Label: "Open" + openCount, Path: listPath(project, openTab), Current: tab == openTab},
		{Label: "Closed" + closedCount, Path: listPath(project, closedTab), Current: tab == closedTab},
	}
	if project != "" {
		tabs = append(tabs, navLink{Label: "Files", Path: listPath(project, filesTab), Current: tab == filesTab})
	}
	return tabs
}

// listPath returns the address of a tab of project, or of all projects if it
// is empty. The open tab is the default and needs no parameter. All projects
// have no Files tab, so their Files address is their open tab.
func listPath(project, tab string) string {
	if project == "" {
		if tab == closedTab {
			return "/?state=" + closedTab
		}
		return "/"
	}
	switch tab {
	case closedTab:
		return projectPath(project) + "?state=" + closedTab
	case filesTab:
		return projectFilesPath(project)
	}
	return projectPath(project)
}

// newTicketRow nests the open runs of an open ticket, or the newest run of a
// closed one.
func newTicketRow(t app.TicketDetail) ticketRow {
	runs := allRuns(t)
	row := ticketRow{TicketDetail: t, RunCount: len(runs)}
	if t.Progress != nil {
		if i := slices.IndexFunc(t.Runs, func(r app.RunSummary) bool { return r.RunID == t.Progress.RunID }); i >= 0 {
			row.Latest = &t.Runs[i]
		}
	}
	if t.Phase == runstate.Closed {
		row.Nested = runs[:min(1, len(runs))]
		return row
	}
	for _, r := range runs {
		if slices.Contains(t.OpenRuns, r.RunID) {
			row.Nested = append(row.Nested, r)
		}
	}
	return row
}

// allRuns returns the runs of a ticket, newest first. It includes the open runs
// that have no summary because they cannot be read.
func allRuns(t app.TicketDetail) []app.RunSummary {
	runs := slices.Clone(t.Runs)
	for _, id := range t.OpenRuns {
		if !slices.ContainsFunc(t.Runs, func(r app.RunSummary) bool { return r.RunID == id }) {
			runs = append(runs, app.RunSummary{Project: t.Project, TicketID: t.TicketID, RunID: id, State: unreadable})
		}
	}
	slices.SortFunc(runs, func(a, b app.RunSummary) int { return ids.CompareRuns(b.RunID, a.RunID) })
	return runs
}

// ticketPage is a ticket with all its runs, including unreadable ones.
type ticketPage struct {
	app.TicketDetail
	AllRuns []app.RunSummary
}

func (p ticketPage) Breadcrumbs() []crumb { return ticketCrumbs(p.Project, p.TicketID) }

// workflowPage is a workflow definition with the way back to where it was
// opened from. Notice says why the workflow cannot be shown, or is "".
type workflowPage struct {
	app.WorkflowDefinition
	Back   navLink
	Notice string
	err    error
}

func newWorkflowPage(d app.WorkflowDefinition, back navLink, err error) workflowPage {
	p := workflowPage{WorkflowDefinition: d, Back: back, err: err}
	if err != nil {
		p.Notice = err.Error()
	}
	return p
}

func (p workflowPage) Title() string {
	if p.Name == "" {
		return "Workflow"
	}
	return "Workflow " + p.Name
}

type artifactView struct {
	Name string
	// Image is the path the artifact is served at, or "" if it is no image.
	Image string
}

type runPage struct {
	app.RunDetail
	// Error is the message of a failed action, or "".
	Error     string
	Artifacts []artifactView

	DiffAvailable  bool
	Diff           app.RunDiffResult
	Added, Deleted int
}

func newRunPage(d app.RunDetail, errCode string) *runPage {
	p := &runPage{RunDetail: d}
	if errCode != "" {
		p.Error = errorMessage(errCode)
	}
	for _, name := range d.Artifacts {
		a := artifactView{Name: name}
		if imageType(name) != "" {
			a.Image = runPath(d.Project, d.RunID) + "/artifacts/" + url.PathEscape(name)
		}
		p.Artifacts = append(p.Artifacts, a)
	}
	return p
}

// TicketHandle is the short display form of the ticket's qualified ID.
func (p *runPage) TicketHandle() string {
	return ids.Ref{Project: p.Project, ID: p.TicketID}.Handle()
}

func (p *runPage) Breadcrumbs() []crumb { return runCrumbs(p.Project, p.TicketID, p.RunID) }

// stage is a line of the Timeline or Validation card: a span of the run's
// trace with the square of its status.
type stage struct {
	Name, Status, Duration string
}

func newStage(sp runstate.Span) stage {
	return stage{Name: sp.Name(), Status: sp.Status, Duration: sp.DurationText()}
}

// round groups the stages of one round, and on the Validation card also the
// verdicts given in it. Open says whether the round starts unfolded.
type round struct {
	Number   int
	Stages   []stage
	Verdicts []app.EvaluatorVerdict
	Open     bool
	ms       int64
	live     bool
}

// Duration is the sum of the round's stages, or "" if it has none.
func (r round) Duration() string {
	if len(r.Stages) == 0 {
		return ""
	}
	return runstate.DurationText(r.ms, r.live)
}

// roundList keeps rounds in the order they were first named.
type roundList []round

func (rs *roundList) get(number int) *round {
	for i := range *rs {
		if (*rs)[i].Number == number {
			return &(*rs)[i]
		}
	}
	*rs = append(*rs, round{Number: number})
	return &(*rs)[len(*rs)-1]
}

func (r *round) add(sp runstate.Span) {
	r.Stages = append(r.Stages, newStage(sp))
	r.ms += sp.DurationMS
	r.live = r.live || sp.Live
}

// sorted returns the rounds with round 1 first.
func (rs roundList) sorted() []round {
	slices.SortStableFunc(rs, func(a, b round) int { return a.Number - b.Number })
	return rs
}

// timeline is the trace of a run as the Timeline card shows it: the waiting
// before the first step, the steps by round, and the stages after the last
// step, such as the final waiting on people.
type timeline struct {
	Total         string
	Before, After []stage
	Rounds        []round
}

func isStepSpan(sp runstate.Span) bool {
	return sp.Kind == runstate.SpanChange || sp.Kind == runstate.SpanEvaluator
}

// newTimeline arranges trace for the Timeline card, or returns nil for an empty
// trace. A stage between two steps, such as an error the run was resumed from,
// stays in the round of the step before it.
func newTimeline(trace []runstate.Span) *timeline {
	if len(trace) == 0 {
		return nil
	}
	var ms int64
	live := false
	for _, sp := range trace {
		ms += sp.DurationMS
		live = live || sp.Live
	}
	t := &timeline{Total: runstate.DurationText(ms, live)}
	first := slices.IndexFunc(trace, isStepSpan)
	if first < 0 {
		t.Before = stages(trace)
		return t
	}
	last := len(trace) - 1
	for !isStepSpan(trace[last]) {
		last--
	}
	t.Before, t.After = stages(trace[:first]), stages(trace[last+1:])
	var rounds roundList
	current := trace[first].Round
	for _, sp := range trace[first : last+1] {
		if isStepSpan(sp) {
			current = sp.Round
		}
		rounds.get(current).add(sp)
	}
	t.Rounds = rounds.sorted()
	return t
}

func stages(spans []runstate.Span) []stage {
	res := make([]stage, 0, len(spans))
	for _, sp := range spans {
		res = append(res, newStage(sp))
	}
	return res
}

// newValidation arranges the evaluator stages of trace and the verdicts by
// round for the Validation card. The latest round starts unfolded.
func newValidation(trace []runstate.Span, verdicts []app.EvaluatorVerdict) []round {
	var rounds roundList
	for _, sp := range trace {
		if sp.Kind == runstate.SpanEvaluator {
			rounds.get(sp.Round).add(sp)
		}
	}
	for _, v := range verdicts {
		r := rounds.get(v.Round)
		r.Verdicts = append(r.Verdicts, v)
	}
	res := rounds.sorted()
	if len(res) > 0 {
		res[len(res)-1].Open = true
	}
	return res
}

// Timeline is the Timeline card of the run, or nil without a trace.
func (p *runPage) Timeline() *timeline { return newTimeline(p.Trace) }

// Validation is the Validation card of the run, Round 1 first.
func (p *runPage) Validation() []round { return newValidation(p.Trace, p.Verdicts) }

// A summary or finding with more than longTextRunes characters, or with at
// least longTextLines line breaks, is cut at three lines until the reader
// unfolds it. Whether a text fills three lines depends on the screen, which
// only the browser knows, so shorter texts are never cut.
const (
	longTextRunes = 160
	longTextLines = 3
)

// text is a summary or finding as the Validation card shows it. Markdown says
// whether an agent wrote it; Long whether it is cut at first.
type text struct {
	Text           string
	Markdown, Long bool
}

func newText(s string, agent bool) text {
	// Leading indentation is Markdown syntax (an indented code block), so only
	// the measurement uses the trimmed text.
	trimmed := strings.TrimSpace(s)
	long := utf8.RuneCountInString(trimmed) > longTextRunes || strings.Count(trimmed, "\n") >= longTextLines
	return text{Text: s, Markdown: agent, Long: long}
}

func (p *runPage) setDiff(diff app.RunDiffResult) {
	p.DiffAvailable, p.Diff = true, diff
	for _, f := range diff.Files {
		p.Added += f.Added
		p.Deleted += f.Deleted
	}
}
