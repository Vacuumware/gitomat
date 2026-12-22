package runstate

import "time"

// LastActivity is the time of the last event that changed the status of a run
// or started or finished one of its stages, or zero if there is none. Other
// events, such as verdicts and checks, happen within a stage and do not count.
// Events after the first one that does not replay are ignored, like those
// after the run is final.
func LastActivity(events []Event) time.Time {
	var s State
	var last time.Time
	for _, e := range events {
		if s.Final() {
			break
		}
		before := s.Status
		if s.Apply(e) != nil {
			break
		}
		if (s.Status != before || stageEvent(e.Event)) && !e.TS.IsZero() {
			last = e.TS
		}
	}
	return last
}

func stageEvent(event string) bool {
	switch event {
	case ChangeStarted, ChangeFinished, EvaluatorStarted, EvaluatorFinished, StepStarted, StepFinished, StepFailed:
		return true
	}
	return false
}
