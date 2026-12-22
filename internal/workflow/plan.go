package workflow

import (
	"slices"
	"time"
)

const fallbackStepTimeout = 15 * time.Minute

// Defaults are the configured values that apply where a workflow is silent.
type Defaults struct {
	Runner      string
	Model       string
	StepTimeout time.Duration
}

// Resolve returns a copy of w with every model and timeout filled in. A model
// left empty means the runner CLI's own default.
func (w Workflow) Resolve(d Defaults) Workflow {
	w.Steps = slices.Clone(w.Steps)
	for i := range w.Steps {
		s := &w.Steps[i]
		if s.Change != nil {
			c := *s.Change
			c.Model, c.Timeout = d.model(c.Runner, c.Model), d.timeout(c.Timeout)
			s.Change = &c
		}
		s.Check = slices.Clone(s.Check)
		for j := range s.Check {
			ev := &s.Check[j]
			ev.Model, ev.Timeout = d.model(ev.Runner, ev.Model), d.timeout(ev.Timeout)
			ev.Run = slices.Clone(ev.Run)
		}
	}
	return w
}

// model applies the default model only to the runner it was configured for,
// because model names are not portable between runners.
func (d Defaults) model(runner, model string) string {
	if model == "" && runner != "" && runner == d.Runner {
		return d.Model
	}
	return model
}

func (d Defaults) timeout(t time.Duration) time.Duration {
	switch {
	case t > 0:
		return t
	case d.StepTimeout > 0:
		return d.StepTimeout
	}
	return fallbackStepTimeout
}

// Plan is the printable form of a resolved workflow.
type Plan struct {
	Name                string     `json:"name"`
	MaxRounds           int        `json:"max_rounds"`
	AllowProtectedPaths []string   `json:"allow_protected_paths,omitempty"`
	Steps               []PlanStep `json:"steps"`
	Rules               []PlanRule `json:"rules"`
}

// PlanStep is one step; a change step has a single invocation.
type PlanStep struct {
	Name        string           `json:"name"`
	Kind        string           `json:"kind"`
	Invocations []PlanInvocation `json:"invocations"`
	OnReject    string           `json:"on_reject,omitempty"`
}

// PlanInvocation is one agent or command launch. Prompt is the agent's
// "## <id>" section of the workflow file.
type PlanInvocation struct {
	ID      string   `json:"id"`
	Runner  string   `json:"runner,omitempty"`
	Model   string   `json:"model,omitempty"`
	Run     []string `json:"run,omitempty"`
	Timeout string   `json:"timeout"`
	Prompt  string   `json:"prompt,omitempty"`
}

// PlanRule describes one rule of the decision core.
type PlanRule struct {
	Rule string `json:"rule"`
	When string `json:"when"`
	Then string `json:"then"`
}

// Explain describes the resolved workflow and the rules that drive it.
func (w Workflow) Explain(d Defaults) Plan {
	w = w.Resolve(d)
	p := Plan{Name: w.Name, MaxRounds: w.MaxRounds, AllowProtectedPaths: slices.Clone(w.AllowProtectedPaths), Rules: slices.Clone(decisionRules)}
	for _, s := range w.Steps {
		step := PlanStep{Name: s.Name, Kind: "check", OnReject: s.OnReject}
		if c := s.Change; c != nil {
			step.Kind = "change"
			step.Invocations = []PlanInvocation{{ID: s.Name, Runner: c.Runner, Model: c.Model, Timeout: c.Timeout.String(), Prompt: c.Prompt}}
		}
		for _, ev := range s.Check {
			step.Invocations = append(step.Invocations, PlanInvocation{
				ID: ev.ID, Runner: ev.Runner, Model: ev.Model, Run: ev.Run, Timeout: ev.Timeout.String(), Prompt: ev.Prompt,
			})
		}
		p.Steps = append(p.Steps, step)
	}
	return p
}
