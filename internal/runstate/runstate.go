package runstate

import (
	"fmt"
	"time"

	"github.com/vacuumware/gitomat/internal/workflow"
)

// Run states. CLI text, --json, and the web UI all use these names.
const (
	Waiting     = "waiting"
	Working     = "working"
	Validating  = "validating"
	Merging     = "merging"
	Passed      = workflow.RunPassed
	Failed      = workflow.RunFailed
	Unvalidated = workflow.RunUnvalidated
	Error       = workflow.RunError
	Merged      = "merged"
	Cancelled   = "cancelled"
)

// Events. Merged is both an event and the state it leads to.
const (
	RunQueued         = "run_queued"
	ChangeStarted     = "change_started"
	ChangeFinished    = "change_finished"
	EvaluatorStarted  = "evaluator_started"
	EvaluatorFinished = "evaluator_finished"
	Decision          = "decision"
	RunEnded          = "run_ended"
	RunResumed        = "run_resumed"
	LandRequested     = "land_requested"
	LandBlocked       = "land_blocked"
	UpdateConflict    = "update_conflict"
	RunSuperseded     = "run_superseded"
	RunStopped        = "run_stopped"
)

// Reasons.
const (
	WorkflowInvalid   = "workflow_invalid"
	ProtectedPath     = "protected_path"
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

// State is the replayed state of a run.
type State struct {
	Status, Reason, SupersededBy string
	BaseSHA, HeadSHA, MergedSHA  string
	// Step is the step last named by an event. StepIndex, not Step, says where
	// the run continues.
	Step           string
	Round, LastSeq int

	// StepIndex is the step that is running or runs next. It equals the number
	// of steps once all of them are done.
	StepIndex int
	// AcceptedSHA is the commit last accepted by a whole check group.
	AcceptedSHA string
	// PreMergingStatus is the status a blocked merge returns to.
	PreMergingStatus string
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
	return (s.Status == Passed || s.Status == Unvalidated) && branch != s.BaseSHA
}

// Replay replays events, checking only that the log is consistent in itself.
func Replay(events []Event) (State, error) {
	return replayEach(events, (*State).Apply)
}

// ReplayWithWorkflow replays events and also checks every event against the
// run's frozen workflow. A nil wf means that workflow is unavailable; the run
// then cannot become passed or unvalidated, because its steps cannot be
// verified.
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
	if wf == nil && (next.Status == Passed || next.Status == Unvalidated) {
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
	if err := next.apply(e); err != nil {
		return err
	}
	next.LastSeq = e.Seq
	*s = next
	return nil
}
