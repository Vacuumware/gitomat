package web

import (
	"cmp"
	"fmt"
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"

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

func workflowsPath(project string) string { return projectPath(project) + "/workflows" }

func workflowPath(project, name string) string {
	return workflowsPath(project) + "/" + name
}

// badge is how the pages show a run state. Class is a badge modifier of the
// stylesheet, or "" for the plain grey badge.
type badge struct {
	Label, Class string
}

// stateBadges maps the run state labels, whose words the CLI prints, to the
// plain-English badges of the pages.
var stateBadges = map[string]badge{
	runstate.Queued:      {"queued", "gm-badge--queued"},
	runstate.Changing:    {"working", "sb-badge--info"},
	runstate.Checking:    {"reviewing", "sb-badge--info"},
	runstate.Accepted:    {"ready to merge", "sb-badge--ok"},
	runstate.Rejected:    {"review failed", "sb-badge--attention"},
	runstate.Unchecked:   {"review needed", "sb-badge--attention"},
	runstate.Errored:     {"error", "sb-badge--error"},
	runstate.Landing:     {"landing", "sb-badge--info"},
	runstate.Running:     {"running", "sb-badge--info"},
	runstate.WaitingGate: {"waiting_gate", "sb-badge--attention"},
	runstate.Failed:      {"failed", "sb-badge--error"},
	unreadable:           {unreadable, "sb-badge--error"},
}

// stateBadge returns the badge of a run state label. Labels without an entry,
// such as merged, keep their text on the plain badge.
func stateBadge(label string) badge {
	if b, ok := stateBadges[label]; ok {
		return b
	}
	return badge{Label: label}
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

// The values of the state parameter of the ticket lists.
const (
	openTab   = "open"
	closedTab = "closed"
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
// commit of the project, or "" for all projects.
type projectChoice struct {
	navLink
	Head string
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

// stepLeds maps step statuses to the status LEDs of the stylesheet. The LED
// carries the status as text too, so it is never told by colour alone.
var stepLeds = map[string]string{
	runstate.StepRunning: "sb-led--running",
	runstate.StepPassed:  "sb-led--ok",
	runstate.StepFail:    "sb-led--error",
	runstate.StepWaiting: "sb-led--inactive",
	runstate.StepSkipped: "sb-led--inactive",
}

type ticketGroup struct {
	Title   string
	Tickets []ticketRow
}

type ticketListPage struct {
	Title string
	// Selected describes the current choice of Projects.
	Selected string
	// Projects is empty if no project is registered.
	Projects []projectChoice
	Tabs     []navLink
	Problems []string
	Groups   []ticketGroup
	// Tab is the selected tab, openTab or closedTab.
	Tab string
	// WorkflowsPath lists the workflows of the selected project, or is "" for
	// all projects.
	WorkflowsPath string
}

// newTicketListPage arranges the tickets of project, or of all projects if it
// is empty, by what they need from the operator. projects holds every
// registered project.
func newTicketListPage(projects []app.ProjectHead, project, tab string, res app.TicketListResult) ticketListPage {
	p := ticketListPage{Title: "Tickets", Tab: tab}
	if project != "" {
		p.Title, p.WorkflowsPath = project, workflowsPath(project)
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
	p.Tabs = []navLink{
		{Label: fmt.Sprintf("Open (%d)", len(tickets)-closed), Path: listPath(project, openTab), Current: tab == openTab},
		{Label: fmt.Sprintf("Closed (%d)", closed), Path: listPath(project, closedTab), Current: tab == closedTab},
	}
	for _, phase := range []string{runstate.NeedsYou, runstate.InProgress, runstate.NotStarted, runstate.Closed} {
		if rows := byPhase[phase]; len(rows) > 0 {
			p.Groups = append(p.Groups, ticketGroup{Title: phaseTitles[phase], Tickets: rows})
		}
	}
	return p
}

// executingRank is 0 for a ticket with an open run that is working through its
// steps and 1 otherwise, so that what runs right now tops the In progress group
// above queued work. Only an In progress ticket can have such a run.
func executingRank(t app.TicketDetail) int {
	for _, r := range t.Runs {
		if slices.Contains(t.OpenRuns, r.RunID) && (runstate.State{Status: r.State}).Executing() {
			return 0
		}
	}
	return 1
}

// projectChoices returns the rows of the project switcher and the text of the
// selected one. Each row keeps the tab.
func projectChoices(projects []app.ProjectHead, project, tab string) (selected string, choices []projectChoice) {
	if len(projects) == 0 {
		return "", nil
	}
	selected = "All projects"
	choices = []projectChoice{{navLink: navLink{Label: selected, Path: listPath("", tab), Current: project == ""}}}
	for _, p := range projects {
		head := p.Branch
		if p.BranchSHA != "" {
			head += " @ " + shortSHA(p.BranchSHA)
		}
		current := p.Project == project
		if current {
			selected = p.Project + " · " + head
		}
		choices = append(choices, projectChoice{navLink{Label: p.Project, Path: listPath(p.Project, tab), Current: current}, head})
	}
	return selected, choices
}

// listPath returns the address of a ticket list. The open tab is the default
// and needs no parameter.
func listPath(project, tab string) string {
	path := "/"
	if project != "" {
		path = projectPath(project)
	}
	if tab == closedTab {
		path += "?state=" + closedTab
	}
	return path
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

// EarlierRounds counts the distinct rounds with verdicts on earlier commits.
func (p *runPage) EarlierRounds() int {
	rounds := map[int]bool{}
	for _, v := range p.Verdicts {
		if v.Stale {
			rounds[v.Round] = true
		}
	}
	return len(rounds)
}

func (p *runPage) setDiff(diff app.RunDiffResult) {
	p.DiffAvailable, p.Diff = true, diff
	for _, f := range diff.Files {
		p.Added += f.Added
		p.Deleted += f.Deleted
	}
}
