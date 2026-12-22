package runstate

import (
	"fmt"
	"time"

	"github.com/vacuumware/gitomat/internal/workflow"
)

const (
	Queued            = "queued"
	Running           = "running"
	WaitingGate       = "waiting_gate"
	Landing           = "landing"
	Merged            = "merged"
	Failed            = "failed"
	Cancelled         = "cancelled"
	RunQueued         = "run_queued"
	RunStarted        = "run_started"
	StepStarted       = "step_started"
	StepFinished      = "step_finished"
	StepFailed        = "step_failed"
	ReviewVerdict     = "review_verdict"
	CheckPassed       = "check_passed"
	CheckFailed       = "check_failed"
	LoopBack          = "loop_back"
	GateWaiting       = "gate_waiting"
	LandRequested     = "land_requested"
	LandBlocked       = "land_blocked"
	UpdateConflict    = "update_conflict"
	RunSuperseded     = "run_superseded"
	RunStopped        = "run_stopped"
	RunFailed         = "run_failed"
	RunInterrupted    = "run_interrupted"
	WorkflowInvalid   = "workflow_invalid"
	ProtectedPath     = "protected_path"
	RoundsExhausted   = "rounds_exhausted"
	InvalidVerdict    = "invalid_verdict"
	ReadonlyViolation = "readonly_violation"
	Timeout           = "timeout"
	RunnerError       = "runner_error"
	AncestryViolation = "ancestry_violation"
	Interrupted       = "interrupted"
	Stopped           = "stopped"
	Superseded        = "superseded"
	StaleBranch       = "stale_branch"
)

type Event struct {
	Seq          int            `json:"seq"`
	TS           time.Time      `json:"ts"`
	Event        string         `json:"event"`
	Project      string         `json:"project"`
	TicketID     string         `json:"ticket_id"`
	RunID        string         `json:"run_id"`
	ParentRunID  string         `json:"parent_run_id,omitempty"`
	ParentKind   string         `json:"parent_kind,omitempty"`
	Actor        string         `json:"actor,omitempty"`
	BaseSHA      string         `json:"base_sha,omitempty"`
	CommitSHA    string         `json:"commit_sha,omitempty"`
	HeadSHA      string         `json:"head_sha,omitempty"`
	Step         string         `json:"step,omitempty"`
	StepType     string         `json:"step_type,omitempty"`
	Round        int            `json:"round,omitempty"`
	Runner       string         `json:"runner,omitempty"`
	Model        string         `json:"model,omitempty"`
	MergedSHA    string         `json:"merged_sha,omitempty"`
	SupersededBy string         `json:"superseded_by,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Detail       map[string]any `json:"detail,omitempty"`
}

// State is the replayed state of a run. The fields from V2 on are only
// maintained for v2 runs.
type State struct {
	Status, Reason, SupersededBy              string
	BaseSHA, HeadSHA, CandidateSHA, MergedSHA string
	// Step is the step last named by an event. StepIndex, not Step, says where
	// a v2 run continues.
	Step           string
	Round, LastSeq int
	// Legacy is set for v0.1 runs, which are view-only history.
	Legacy bool

	// V2 is set by the first event that only v2 runs record, so a run that was
	// never claimed does not have it yet.
	V2 bool
	// StepIndex is the step that is running or runs next. It equals the number
	// of steps once all of them are done.
	StepIndex int
	// AcceptedSHA is the commit last accepted by a whole check group.
	AcceptedSHA string
	// PreLandingStatus is the status a blocked landing returns to.
	PreLandingStatus string
	// PendingFeedback is context for the next change step, kept until that
	// step finishes.
	PendingFeedback string
	// CompletedVerdicts holds the pass and fail outcomes by evaluator ID for
	// the current round, step, and head. Copies of a State share it, so it
	// must not be modified.
	CompletedVerdicts map[string]workflow.EvalOutcome
	erroredEvaluators map[string]bool
	// activeEvaluator is the evaluator that started but has not finished.
	activeEvaluator string

	// stepNames lists the names of the steps reached so far, by index.
	stepNames []string
}

func (s State) Stale(branch string) bool {
	return (s.Status == WaitingGate || s.Status == Accepted || s.Status == Unchecked) && branch != s.BaseSHA
}

// Replay replays events, checking only that the log is consistent in itself.
func Replay(events []Event) (State, error) {
	return replayEach(events, (*State).Apply)
}

// ReplayWithWorkflow replays events and also checks every event against the
// run's frozen workflow. A nil wf means that workflow is unavailable; the run
// then cannot be accepted or unchecked, because its steps cannot be verified.
func ReplayWithWorkflow(events []Event, wf *workflow.Workflow) (State, error) {
	return replayEach(events, func(s *State, e Event) error { return s.ApplyWithWorkflow(e, wf) })
}

func replayEach(events []Event, apply func(*State, Event) error) (State, error) {
	var s State
	for _, e := range events {
		if s.Final() {
			break
		}
		if err := apply(&s, e); err != nil {
			return State{}, fmt.Errorf("seq %d: %w", e.Seq, err)
		}
	}
	return s, nil
}

// ApplyWithWorkflow is Apply with the workflow check of ReplayWithWorkflow.
func (s *State) ApplyWithWorkflow(e Event, wf *workflow.Workflow) error {
	if s.Final() {
		return nil
	}
	if wf != nil {
		if err := s.checkWorkflow(e, *wf); err != nil {
			return err
		}
	}
	next := *s
	if err := next.Apply(e); err != nil {
		return err
	}
	if wf == nil && (next.Status == Accepted || next.Status == Unchecked) {
		return fmt.Errorf("run %s without a valid frozen workflow", next.Status)
	}
	*s = next
	return nil
}

// Apply applies one event. It leaves s unchanged if the event is invalid or
// the run is final.
func (s *State) Apply(e Event) error {
	if s.Final() {
		return nil
	}
	next := *s
	apply := next.applyV1
	if s.V2 || v2Only(e.Event) {
		apply = next.applyV2
	}
	if err := apply(e); err != nil {
		return err
	}
	next.LastSeq = e.Seq
	*s = next
	return nil
}

// applyV1 applies v0.1 events, including those that a v2 run shares before its
// first v2 event.
//
// v0.1 replay compatibility (applyV1, State.Legacy, and the v0.1 handling in
// progress and trace) stays through v0.x so existing run logs remain readable.
// It is eligible for removal in v1.0, once v0.1 runs are archived.
func (s *State) applyV1(e Event) error {
	next := transition(s.Status, e)
	if next == "" {
		return fmt.Errorf("invalid %s in %q (reason %q)", e.Event, s.Status, e.Reason)
	}
	if s.CandidateSHA != "" && (e.HeadSHA != "" && e.HeadSHA != s.CandidateSHA || e.CommitSHA != "" && e.CommitSHA != s.CandidateSHA) {
		return fmt.Errorf("candidate changed")
	}
	switch e.Event {
	case RunQueued:
		d, err := decodeDetail(e)
		if err != nil {
			return err
		}
		s.Legacy = d.StartStep != ""
		s.PendingFeedback = d.InitialContext
		s.BaseSHA = e.BaseSHA
		s.HeadSHA = e.HeadSHA
		s.Round = 1
	case StepFinished:
		if e.HeadSHA != "" {
			s.HeadSHA = e.HeadSHA
		}
	case GateWaiting:
		if e.CommitSHA == "" || e.CommitSHA != s.HeadSHA || e.HeadSHA != "" && e.HeadSHA != s.HeadSHA {
			return fmt.Errorf("gate candidate differs from head")
		}
		s.CandidateSHA = e.CommitSHA
	case Merged:
		s.MergedSHA = e.MergedSHA
	case RunFailed:
		s.Reason = e.Reason
	case RunInterrupted:
		s.Reason = Interrupted
	case RunStopped:
		s.Reason = Stopped
	case RunSuperseded:
		s.Reason = Superseded
		s.SupersededBy = e.SupersededBy
	}
	// Only queueing a run and stopping it while queued are common to v0.1 and v2.
	if e.Event != RunQueued && e.Event != RunStopped {
		s.Legacy = true
	}
	if e.Step != "" {
		s.Step = e.Step
	}
	if e.Round != 0 {
		s.Round = e.Round
	}
	s.Status = next
	return nil
}

func transition(from string, e Event) string {
	switch from {
	case "":
		if e.Event == RunQueued {
			return Queued
		}
	case Queued:
		switch e.Event {
		case RunStarted:
			return Running
		case RunStopped:
			return Cancelled
		case RunFailed:
			if e.Reason == WorkflowInvalid {
				return Failed
			}
		}
	case Running:
		switch e.Event {
		case StepStarted, StepFinished, StepFailed, ReviewVerdict, CheckPassed, CheckFailed, LoopBack:
			return Running
		case GateWaiting:
			return WaitingGate
		case RunStopped:
			return Cancelled
		case RunInterrupted:
			return Failed
		case RunFailed:
			switch e.Reason {
			case WorkflowInvalid, ProtectedPath, CheckFailed, RoundsExhausted, InvalidVerdict, ReadonlyViolation, Timeout, RunnerError, AncestryViolation, Interrupted:
				return Failed
			}
		}
	case WaitingGate:
		switch e.Event {
		case LandRequested:
			return Landing
		case LandBlocked, UpdateConflict:
			return WaitingGate
		case RunStopped, RunSuperseded:
			return Cancelled
		}
	case Landing:
		switch e.Event {
		case Merged:
			return Merged
		case LandBlocked:
			return WaitingGate
		}
	}
	return ""
}
