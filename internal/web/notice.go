package web

import (
	"slices"
	"strings"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/verdict"
)

// failureSummaries says in plain English what the reason codes of a failed run
// mean.
var failureSummaries = map[string]string{
	runstate.Interrupted:       "Interrupted when the gm service restarted.",
	runstate.RunnerError:       "A step could not finish because of an error.",
	runstate.Timeout:           "A step ran longer than its time limit.",
	runstate.WorkflowInvalid:   "The workflow file of this run is invalid.",
	runstate.RoundsExhausted:   "The run used up all its rounds without passing review.",
	runstate.CheckFailed:       "A required check failed.",
	runstate.InvalidVerdict:    "A reviewer gave an answer that gm could not read.",
	runstate.ProtectedPath:     "The run changed files that are protected.",
	runstate.ReadonlyViolation: "An agent changed something it must not change.",
	runstate.AncestryViolation: "An agent rewrote the commit history of the run.",
}

// failureRemedies says what each action does for a failed run.
var failureRemedies = []struct{ action, effect string }{
	{gate.Resume, "try again"},
	{gate.Revise, "start a new run with your instructions"},
	{gate.Stop, "close this run"},
}

// Offers reports whether the page has an enabled button for action.
func (p *runPage) Offers(action string) bool {
	return slices.Contains(p.Actions, app.ActionOption{Action: action})
}

// FailureNotice explains why the run failed and what the operator can do now.
// It is "" for a run that did not fail.
func (p *runPage) FailureNotice() string {
	if p.State != runstate.Errored && p.State != runstate.Failed {
		return ""
	}
	summary, ok := failureSummaries[p.Reason]
	if !ok {
		summary = "The run stopped because of an error."
	}
	if p.Reason == runstate.Interrupted && p.Offers(gate.Resume) {
		return summary + " Tap Resume to pick up where it left off."
	}
	var remedies []string
	for _, r := range failureRemedies {
		if p.Offers(r.action) {
			remedies = append(remedies, actionForms[r.action].Label+" to "+r.effect)
		}
	}
	if len(remedies) == 0 {
		return summary + " No action is available for this run."
	}
	return summary + " Tap " + strings.Join(remedies, ", or ") + "."
}

// StaleNotice explains that the target branch moved.
func (p *runPage) StaleNotice() string {
	notice := "Target branch moved since this run started."
	if p.Offers(gate.Update) {
		notice += " Tap Update & re-check to rebase and re-check."
	}
	return notice
}

// hideWorktree removes the path of the run's worktree from the texts and file
// names in d that come from Git, commands, and agents. Paths of files inside
// the worktree become relative to it.
func hideWorktree(d *app.RunDetail, path string) {
	hide := strings.NewReplacer(path+"/", "", path, "(worktree)").Replace
	hideFindings := func(findings []verdict.Finding) {
		for i := range findings {
			findings[i].File = hide(findings[i].File)
			findings[i].Message = hide(findings[i].Message)
		}
	}
	d.Message = hide(d.Message)
	for i := range d.Checks {
		d.Checks[i].Message = hide(d.Checks[i].Message)
	}
	for i := range d.Reviews {
		d.Reviews[i].Summary = hide(d.Reviews[i].Summary)
	}
	hideFindings(d.Findings)
	for i := range d.Verdicts {
		v := &d.Verdicts[i]
		v.Summary = hide(v.Summary)
		hideFindings(v.Findings)
	}
}
