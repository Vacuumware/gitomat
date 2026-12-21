package runstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

// v2 states.
const (
	Changing  = "changing"
	Checking  = "checking"
	Accepted  = workflow.Accepted
	Rejected  = workflow.Rejected
	Unchecked = workflow.Unchecked
	Errored   = workflow.Errored
)

// v2 events.
const (
	ChangeStarted     = "change_started"
	ChangeFinished    = "change_finished"
	EvaluatorStarted  = "evaluator_started"
	EvaluatorFinished = "evaluator_finished"
	Decision          = "decision"
	RunEnded          = "run_ended"
	RunResumed        = "run_resumed"
)

// Executing reports whether the run is working through its steps.
func (s State) Executing() bool {
	switch s.Status {
	case Changing, Checking, Running:
		return true
	}
	return false
}

// Busy reports whether the run occupies its ticket.
func (s State) Busy() bool {
	switch s.Status {
	case Queued, Landing, WaitingGate:
		return true
	}
	return s.Executing()
}

// Final reports whether the run accepts no further events.
func (s State) Final() bool {
	switch s.Status {
	case Merged, Cancelled, Failed:
		return true
	}
	return false
}

func v2Only(event string) bool {
	switch event {
	case ChangeStarted, ChangeFinished, EvaluatorStarted, EvaluatorFinished, Decision, RunEnded, RunResumed:
		return true
	}
	return false
}

// v2From lists the states each event may occur in. A resumed run is queued
// with its cursor kept, so it can decide or end without launching anything.
var v2From = map[string][]string{
	ChangeStarted:     {Queued, Changing, Checking},
	ChangeFinished:    {Changing},
	EvaluatorStarted:  {Queued, Changing, Checking},
	EvaluatorFinished: {Checking},
	Decision:          {Queued, Checking},
	RunEnded:          {Queued, Changing, Checking},
	RunResumed:        {Errored},
	LandRequested:     {Accepted, Unchecked},
	LandBlocked:       {Landing, Accepted, Unchecked},
	UpdateConflict:    {Accepted, Unchecked},
	Merged:            {Landing},
	RunStopped:        {Queued, Changing, Checking, Accepted, Rejected, Unchecked, Errored},
	RunSuperseded:     {Accepted, Rejected, Unchecked, Errored},
}

// eventDetail holds the detail fields that replay depends on.
type eventDetail struct {
	InitialContext string            `json:"initial_context"`
	Evaluator      string            `json:"evaluator"`
	Outcome        string            `json:"outcome"`
	Summary        string            `json:"summary"`
	Findings       []verdict.Finding `json:"findings"`
	Rule           string            `json:"rule"`
	NextStep       string            `json:"next_step"`
	NextRound      int               `json:"next_round"`
	Feedback       string            `json:"feedback"`
}

// decodeDetail goes through JSON because a detail holds Go values before its
// event is written and generic JSON values after it is read back.
func decodeDetail(e Event) (eventDetail, error) {
	var d eventDetail
	data, err := json.Marshal(e.Detail)
	if err == nil {
		err = json.Unmarshal(data, &d)
	}
	if err != nil {
		return d, fmt.Errorf("%s detail: %w", e.Event, err)
	}
	return d, nil
}

func (s *State) applyV2(e Event) error {
	if !slices.Contains(v2From[e.Event], s.Status) {
		return fmt.Errorf("invalid %s in %q (reason %q)", e.Event, s.Status, e.Reason)
	}
	d, err := decodeDetail(e)
	if err != nil {
		return err
	}
	s.V2 = true
	switch e.Event {
	case ChangeStarted:
		return s.startStep(e, Changing)
	case ChangeFinished:
		return s.finishChange(e)
	case EvaluatorStarted:
		if d.Evaluator == "" {
			return errors.New("evaluator required")
		}
		return s.startStep(e, Checking)
	case EvaluatorFinished:
		return s.finishEvaluator(e, d)
	case Decision:
		return s.decide(e, d)
	case RunEnded:
		return s.end(e, d)
	case RunResumed:
		if s.Reason == WorkflowInvalid {
			return errors.New("cannot resume a run with an invalid workflow")
		}
		s.Status, s.Reason = Queued, ""
		s.erroredEvaluators = nil
	case LandRequested:
		if err := s.checkHead(e.CommitSHA); err != nil {
			return err
		}
		s.Status, s.PreLandingStatus = Landing, s.Status
	case LandBlocked:
		if s.Status == Landing {
			s.Status, s.PreLandingStatus = s.PreLandingStatus, ""
		}
	case Merged:
		if err := s.checkHead(e.CommitSHA); err != nil {
			return err
		}
		s.Status, s.MergedSHA = Merged, e.MergedSHA
	case RunStopped:
		s.Status, s.Reason = Cancelled, Stopped
	case RunSuperseded:
		s.Status, s.Reason, s.SupersededBy = Cancelled, Superseded, e.SupersededBy
	}
	return nil
}

func (s *State) startStep(e Event, status string) error {
	if err := s.checkHead(e.CommitSHA); err != nil {
		return err
	}
	if err := s.checkRound(e.Round); err != nil {
		return err
	}
	if err := s.enterStep(e.Step); err != nil {
		return err
	}
	s.Status = status
	return nil
}

func (s *State) finishChange(e Event) error {
	if err := s.checkCurrent(e); err != nil {
		return err
	}
	if e.HeadSHA == "" {
		return errors.New("head_sha required")
	}
	s.HeadSHA = e.HeadSHA
	s.PendingFeedback = ""
	s.moveTo(s.StepIndex + 1)
	return nil
}

func (s *State) finishEvaluator(e Event, d eventDetail) error {
	if err := s.checkCurrent(e); err != nil {
		return err
	}
	if err := s.checkHead(e.CommitSHA); err != nil {
		return err
	}
	if d.Evaluator == "" {
		return errors.New("evaluator required")
	}
	switch d.Outcome {
	case workflow.Pass, workflow.Fail:
		// Copies of a State share the map, so it is replaced, never modified.
		verdicts := maps.Clone(s.CompletedVerdicts)
		if verdicts == nil {
			verdicts = map[string]workflow.EvalOutcome{}
		}
		verdicts[d.Evaluator] = workflow.EvalOutcome{
			Evaluator: d.Evaluator, Outcome: d.Outcome, Summary: d.Summary, Findings: d.Findings,
		}
		s.CompletedVerdicts = verdicts
		if s.erroredEvaluators[d.Evaluator] {
			s.erroredEvaluators = maps.Clone(s.erroredEvaluators)
			delete(s.erroredEvaluators, d.Evaluator)
		}
	case workflow.Error:
		failures := maps.Clone(s.erroredEvaluators)
		if failures == nil {
			failures = make(map[string]bool)
		}
		failures[d.Evaluator] = true
		s.erroredEvaluators = failures
	default:
		return fmt.Errorf("invalid evaluator outcome %q", d.Outcome)
	}
	return nil
}

func (s *State) decide(e Event, d eventDetail) error {
	if err := s.checkCurrent(e); err != nil {
		return err
	}
	if err := s.checkHead(e.CommitSHA); err != nil {
		return err
	}
	if err := s.checkRule(d); err != nil {
		return err
	}
	switch d.Rule {
	case workflow.RuleAllAccepted:
		s.AcceptedSHA = s.HeadSHA
		s.moveTo(s.StepIndex + 1)
	case workflow.RuleLoopBack:
		target := slices.Index(s.stepNames[:s.StepIndex], d.NextStep)
		if target < 0 {
			return fmt.Errorf("loop_back to %q, which is not an earlier step", d.NextStep)
		}
		s.Round = d.NextRound
		s.PendingFeedback = d.Feedback
		s.moveTo(target)
	}
	if d.Outcome != "" {
		s.Status, s.Reason = d.Outcome, e.Reason
		return nil
	}
	s.Status = Checking
	return s.enterStep(d.NextStep)
}

// checkRule verifies that a decision's rule agrees with the recorded verdicts
// and with the transition it announces.
func (s *State) checkRule(d eventDetail) error {
	if len(s.erroredEvaluators) > 0 && d.Rule != workflow.RuleAnyError {
		return errors.New("unresolved evaluator errors require any_error")
	}
	rejected := false
	for _, v := range s.CompletedVerdicts {
		rejected = rejected || v.Outcome == workflow.Fail
	}
	var supported bool
	var outcome string
	var nextRound int
	switch d.Rule {
	case workflow.RuleAnyError:
		supported, outcome = s.Status == Checking, Errored
	case workflow.RuleAllAccepted:
		supported, outcome = len(s.CompletedVerdicts) > 0 && !rejected, Accepted
		if d.NextStep != "" {
			outcome, nextRound = "", s.Round
		}
	case workflow.RuleNoOnReject, workflow.RuleBudgetExhausted:
		supported, outcome = rejected, Rejected
	case workflow.RuleLoopBack:
		supported, nextRound = rejected, s.Round+1
	default:
		return fmt.Errorf("unknown decision rule %q", d.Rule)
	}
	if !supported {
		return fmt.Errorf("%s contradicts the recorded verdicts", d.Rule)
	}
	if d.Outcome != outcome || d.NextRound != nextRound || (d.NextStep == "") != (outcome != "") {
		return fmt.Errorf("%s cannot lead to outcome %q, step %q, round %d", d.Rule, d.Outcome, d.NextStep, d.NextRound)
	}
	return nil
}

func (s *State) end(e Event, d eventDetail) error {
	if d.Outcome != Errored {
		if s.StepIndex == 0 || s.atStep(s.Step) {
			return errors.New("run ended before its current step finished")
		}
		if want := workflow.EndOutcome(s.HeadSHA, s.AcceptedSHA); d.Outcome != want {
			return fmt.Errorf("run ended as %q, want %q", d.Outcome, want)
		}
	}
	s.Status, s.Reason = d.Outcome, e.Reason
	return nil
}

// moveTo changes the step that runs next. Verdicts only apply to the step they
// were given in.
func (s *State) moveTo(index int) {
	s.StepIndex = index
	s.CompletedVerdicts = nil
	s.erroredEvaluators = nil
}

// enterStep names the step at the cursor, which must keep the name it had in
// earlier rounds.
func (s *State) enterStep(name string) error {
	if name == "" {
		return errors.New("step required")
	}
	if s.StepIndex == len(s.stepNames) && !slices.Contains(s.stepNames, name) {
		s.stepNames = append(slices.Clip(s.stepNames), name)
	}
	if !s.atStep(name) {
		return fmt.Errorf("step %q is not at index %d", name, s.StepIndex)
	}
	s.Step = name
	return nil
}

func (s *State) atStep(name string) bool {
	return s.StepIndex < len(s.stepNames) && s.stepNames[s.StepIndex] == name
}

func (s *State) checkCurrent(e Event) error {
	if !s.atStep(e.Step) {
		return fmt.Errorf("step %q is not the current step", e.Step)
	}
	return s.checkRound(e.Round)
}

func (s *State) checkRound(round int) error {
	if round != s.Round {
		return fmt.Errorf("round %d is not the current round %d", round, s.Round)
	}
	return nil
}

func (s *State) checkHead(sha string) error {
	if sha == "" || sha != s.HeadSHA {
		return fmt.Errorf("commit %q is not the run's head %q", sha, s.HeadSHA)
	}
	return nil
}
