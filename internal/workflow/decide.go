package workflow

import (
	"slices"

	"github.com/vacuumware/gitomat/internal/verdict"
)

// Evaluator outcomes.
const (
	Pass  = "pass"
	Fail  = "fail"
	Error = "error"
)

// Run outcomes, which are also run states. RunError is the state of a run that
// can be resumed; Error is the check result of one evaluator.
const (
	RunPassed      = "passed"
	RunFailed      = "failed"
	RunUnvalidated = "unvalidated"
	RunError       = "error"
)

// Decision rules, in order of precedence.
const (
	RuleAnyError        = "any_error"
	RuleAllAccepted     = "all_accepted"
	RuleNoOnReject      = "no_on_reject"
	RuleBudgetExhausted = "budget_exhausted"
	RuleLoopBack        = "loop_back"
)

var decisionRules = []PlanRule{
	{RuleAnyError, "any evaluator errors", "end the run in state error"},
	{RuleAllAccepted, "every evaluator passes", "accept the commit and continue with the next step; after the last step, end the run as passed"},
	{RuleNoOnReject, "an evaluator fails and the check has no on_reject", "end the run as failed"},
	{RuleBudgetExhausted, "an evaluator fails in round max_rounds", "end the run as failed"},
	{RuleLoopBack, "an evaluator fails otherwise", "start the next round at the on_reject step with every report of the check as feedback"},
}

// EvalOutcome is the settled result of one evaluator.
type EvalOutcome struct {
	Evaluator string            `json:"evaluator"`
	Outcome   string            `json:"outcome"`
	Summary   string            `json:"summary,omitempty"`
	Findings  []verdict.Finding `json:"findings,omitempty"`
}

// CheckDecision is the transition after a check group settled. Outcome is set
// if the run ends; otherwise it continues at NextStep in NextRound.
type CheckDecision struct {
	Rule      string
	Outcome   string
	NextStep  int
	NextRound int
	// AcceptedSHA is the commit accepted by RuleAllAccepted.
	AcceptedSHA string
	// Feedback holds the reports of the whole group for RuleLoopBack.
	Feedback []EvalOutcome
}

// DecideCheck applies the first matching decision rule to the outcomes of the
// check at stepIdx on headSHA. An evaluator without a pass or fail outcome
// counts as an error, so an incomplete group is never accepted.
func DecideCheck(wf Workflow, stepIdx, round int, headSHA string, outcomes []EvalOutcome) CheckDecision {
	step := wf.Steps[stepIdx]
	settled, failed := groupResult(step.Check, outcomes)
	switch {
	case !settled:
		return CheckDecision{Rule: RuleAnyError, Outcome: RunError}
	case !failed:
		d := CheckDecision{Rule: RuleAllAccepted, AcceptedSHA: headSHA}
		if stepIdx+1 == len(wf.Steps) {
			d.Outcome = EndOutcome(headSHA, headSHA)
		} else {
			d.NextStep, d.NextRound = stepIdx+1, round
		}
		return d
	case step.OnReject == "":
		return CheckDecision{Rule: RuleNoOnReject, Outcome: RunFailed}
	case round >= wf.MaxRounds:
		return CheckDecision{Rule: RuleBudgetExhausted, Outcome: RunFailed}
	}
	return CheckDecision{
		Rule: RuleLoopBack, NextRound: round + 1, Feedback: slices.Clone(outcomes),
		NextStep: slices.IndexFunc(wf.Steps, func(s Step) bool { return s.Name == step.OnReject }),
	}
}

func groupResult(group []Evaluator, outcomes []EvalOutcome) (settled, failed bool) {
	seen := map[string]bool{}
	for _, o := range outcomes {
		if o.Outcome != Pass && o.Outcome != Fail {
			return false, false
		}
		seen[o.Evaluator] = true
		failed = failed || o.Outcome == Fail
	}
	for _, ev := range group {
		if !seen[ev.ID] {
			return false, false
		}
	}
	return true, failed
}

// EndOutcome is the outcome of a run that has no steps left. It is unvalidated
// unless a whole check group passed the final head.
func EndOutcome(headSHA, acceptedSHA string) string {
	if acceptedSHA != "" && acceptedSHA == headSHA {
		return RunPassed
	}
	return RunUnvalidated
}
