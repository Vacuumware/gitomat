package runstate

import (
	"slices"
	"time"

	"github.com/vacuumware/gitomat/internal/workflow"
)

// Statuses of a step in a run's progress.
const (
	StepWaiting = "waiting"
	StepRunning = "running"
	StepPassed  = "passed"
	StepFail    = "failed"
	StepSkipped = "skipped"
)

// StepProgress is where one workflow step of a run stands. Round is the round
// the step last started in, or 0 while it has not started in the current pass.
// ChangedAt is when the step last started, passed, failed, or was skipped in
// the current pass, or zero while it waits.
type StepProgress struct {
	Step      string    `json:"step"`
	Status    string    `json:"status"`
	Round     int       `json:"round,omitempty"`
	ChangedAt time.Time `json:"changed_at,omitzero"`
}

// Progress derives the status of each step of a run from its events alone.
// steps names the steps of the run's frozen workflow in order; it is nil when
// that workflow is unavailable, as for v0.1 runs. Steps that only the events
// name are appended in the order they first appear.
//
// A step that starts or finishes again, as after a loop back, sends the steps
// after it back to waiting, because they have not seen its new result. Steps
// that a rejected or ended run did not finish are skipped; those of an errored
// run keep waiting, because it can be resumed. Events after the first one that
// does not replay are ignored, so a damaged log shows what is known.
func Progress(events []Event, steps []string) []StepProgress {
	res := make([]StepProgress, 0, len(steps))
	index := func(step string) int {
		if step == "" {
			return -1
		}
		i := slices.IndexFunc(res, func(p StepProgress) bool { return p.Step == step })
		if i < 0 {
			res = append(res, StepProgress{Step: step, Status: StepWaiting})
			i = len(res) - 1
		}
		return i
	}
	for _, step := range steps {
		index(step)
	}

	// current is the step last named by a step event, or -1.
	current := -1
	set := func(status string, round int, at time.Time, resetLater bool) {
		if current < 0 {
			return
		}
		res[current].Status, res[current].ChangedAt = status, at
		if round > 0 {
			res[current].Round = round
		}
		if resetLater {
			for i := current + 1; i < len(res); i++ {
				res[i] = StepProgress{Step: res[i].Step, Status: StepWaiting}
			}
		}
	}
	var s State
	// skippedAt is when the run first became rejected or ended, which is when
	// its unfinished steps were skipped; a later cancellation does not move it.
	var skippedAt time.Time
	for _, e := range events {
		if s.Final() || s.Apply(e) != nil {
			break
		}
		if skippedAt.IsZero() && (s.Final() || s.Status == Rejected) {
			skippedAt = e.TS
		}
		switch e.Event {
		case ChangeStarted, EvaluatorStarted, StepStarted:
			current = index(e.Step)
			set(StepRunning, e.Round, e.TS, true)
		case ChangeFinished, StepFinished:
			current = index(e.Step)
			set(StepPassed, e.Round, e.TS, true)
		case StepFailed:
			current = index(e.Step)
			set(StepFail, e.Round, e.TS, false)
		case Decision:
			current = index(e.Step)
			if d, _ := decodeDetail(e); d.Rule == workflow.RuleAllAccepted {
				set(StepPassed, 0, e.TS, false)
			} else {
				set(StepFail, 0, e.TS, false)
			}
		case RunEnded, RunFailed, RunInterrupted:
			if current >= 0 && res[current].Status == StepRunning {
				set(StepFail, 0, e.TS, false)
			}
		case RunResumed:
			if current >= 0 && res[current].Status == StepFail {
				res[current] = StepProgress{Step: res[current].Step, Status: StepWaiting}
			}
		}
	}

	if s.Final() || s.Status == Rejected {
		for i, p := range res {
			if p.Status == StepWaiting || p.Status == StepRunning {
				res[i].Status, res[i].ChangedAt = StepSkipped, skippedAt
			}
		}
	}
	return res
}
