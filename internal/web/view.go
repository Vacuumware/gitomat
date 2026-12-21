package web

import (
	"html/template"
	"net/url"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/runstate"
)

// maxRecentFinished bounds the finished runs listed per project.
const maxRecentFinished = 10

var templateFuncs = template.FuncMap{
	"runPath": runPath,
	"short": func(sha string) string {
		return sha[:min(7, len(sha))]
	},
	"utc":        func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
	"message":    errorMessage,
	"badge":      func(state string) string { return stateBadges[state] },
	"actionForm": func(action string) actionForm { return actionForms[action] },
}

func runPath(project, runID string) string {
	return "/projects/" + project + "/runs/" + runID
}

// stateBadges maps run states to badge modifiers of the stylesheet.
var stateBadges = map[string]string{
	runstate.Changing:    "sb-badge--info",
	runstate.Checking:    "sb-badge--info",
	runstate.Errored:     "sb-badge--error",
	runstate.Accepted:    "sb-badge--ok",
	runstate.Rejected:    "sb-badge--attention",
	runstate.Unchecked:   "sb-badge--attention",
	runstate.Cancelled:   "",
	runstate.WaitingGate: "sb-badge--attention",
	runstate.Landing:     "sb-badge--info",
	runstate.Running:     "sb-badge--info",
	runstate.Merged:      "sb-badge--ok",
	runstate.Failed:      "sb-badge--error",
}

type actionForm struct {
	Label, Button string
}

var actionForms = map[string]actionForm{
	gate.Merge: {"Merge", "sb-btn--primary"}, gate.Resume: {"Resume", "sb-btn--secondary"},
	gate.Approve: {"Approve & merge", "sb-btn--primary"},
	gate.Revise:  {"Comment & revise", "sb-btn--secondary"},
	gate.Update:  {"Update & re-check", "sb-btn--secondary"},
	gate.Stop:    {"Stop", "sb-btn--danger"},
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
	app.CodeTicketBusy:        "Another run is active on this ticket. Wait for it to finish or stop it first.",
	app.CodeInvalidState:      "The run is not in a state that allows this action.",
	app.CodeSuperseded:        "This run was superseded by a newer run.",
	app.CodeStopped:           "This run was stopped.",
	app.CodeGateDecided:       "This run was already approved.",
	app.CodeStaleSHA:          "The candidate is not the one you were shown. Review it again.",
	app.CodeRefMismatch:       "The archived commits of this run no longer match its candidate.",
	app.CodeCommentRequired:   "A comment is required.",
	app.CodeNotStale:          "The target branch has not moved, so there is nothing to update.",
	app.CodeWorkflowChanged:   "The workflow changed on the target branch. Stop this run and start a new one.",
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

type runGroup struct {
	Title string
	Runs  []app.RunSummary
}

type projectView struct {
	app.ProjectStatus
	Groups []runGroup
}

// newDashboard arranges the runs of each project by what they need from the
// operator.
func newDashboard(res app.StatusResult) []projectView {
	views := make([]projectView, 0, len(res.Projects))
	for _, p := range res.Projects {
		byState := map[string][]app.RunSummary{}
		var ready, finished []app.RunSummary
		for _, r := range p.Runs {
			switch r.State {
			case runstate.Accepted, runstate.Unchecked:
				if r.HeadSHA != r.BaseSHA {
					ready = append(ready, r)
				} else {
					finished = append(finished, r)
				}
			case runstate.Changing, runstate.Checking:
				byState[runstate.Running] = append(byState[runstate.Running], r)
			case runstate.Landing, runstate.Running, runstate.Queued:
				byState[r.State] = append(byState[r.State], r)
			default:
				finished = append(finished, r)
			}
		}
		v := projectView{ProjectStatus: p}
		for _, g := range []runGroup{
			{"Ready to merge", ready},
			{"Landing", byState[runstate.Landing]},
			{"Running", byState[runstate.Running]},
			{"Queued", byState[runstate.Queued]},
			{"Recently finished", finished[:min(maxRecentFinished, len(finished))]},
		} {
			if len(g.Runs) > 0 {
				v.Groups = append(v.Groups, g)
			}
		}
		views = append(views, v)
	}
	return views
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

func (p *runPage) setDiff(diff app.RunDiffResult) {
	p.DiffAvailable, p.Diff = true, diff
	for _, f := range diff.Files {
		p.Added += f.Added
		p.Deleted += f.Deleted
	}
}
