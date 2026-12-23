package runstate

import (
	"fmt"
	"slices"
	"time"
)

// Kinds of trace spans. A queue span is the time a run is waiting; an outcome
// span is the time it waits on people after its steps ended.
const (
	SpanQueue     = "queue"
	SpanChange    = "change"
	SpanEvaluator = "evaluator"
	SpanOutcome   = "outcome"
)

// Span is one stage of a run in the duration trace. State is the run state an
// outcome span started in; the span lasts through any merge attempts until the
// run is merged, stopped, superseded, or resumed. A live span has not ended:
// its duration runs up to the time the trace was taken, and EndedAt is zero.
type Span struct {
	Kind       string    `json:"kind"`
	Step       string    `json:"step,omitempty"`
	Evaluator  string    `json:"evaluator,omitempty"`
	Round      int       `json:"round,omitempty"`
	State      string    `json:"state,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at,omitzero"`
	DurationMS int64     `json:"duration_ms"`
	Live       bool      `json:"live"`
}

// Trace derives the stages of a run from its events alone. now ends the spans
// that are still live. Events after the first one that does not replay are
// ignored, and the spans they would have ended are dropped, so a damaged log
// shows what is known instead of a made-up duration. A clock that went
// backwards yields a zero duration, never a negative one.
func Trace(events []Event, now time.Time) []Span {
	spans := []Span{}
	var s State
	// step and phase index the open spans, or are -1. An open span is Live
	// until it ends.
	step, phase := -1, -1
	open := func(sp Span) int {
		sp.Live = true
		spans = append(spans, sp)
		return len(spans) - 1
	}
	end := func(i *int, at time.Time) {
		if *i < 0 {
			return
		}
		sp := &spans[*i]
		sp.EndedAt, sp.Live = at, false
		sp.DurationMS = elapsed(sp.StartedAt, at).Milliseconds()
		*i = -1
	}
	for _, e := range events {
		if s.Final() {
			break
		}
		before := s.Status
		if err := s.Apply(e); err != nil {
			return slices.DeleteFunc(spans, func(sp Span) bool { return sp.Live })
		}
		// A step span ends with the next event of any kind: its own finish, or
		// whatever ended or interrupted it.
		end(&step, e.TS)
		if s.Status != before && (phase < 0 || !continues(spans[phase].Kind, s.Status)) {
			end(&phase, e.TS)
			if kind := phaseKind(s.Status); kind != "" && !e.TS.IsZero() {
				sp := Span{Kind: kind, StartedAt: e.TS}
				if kind == SpanOutcome {
					sp.State = s.Status
				}
				phase = open(sp)
			}
		}
		kind := stepKind(e.Event)
		if kind != "" {
			end(&phase, e.TS)
		}
		if kind != "" && !e.TS.IsZero() {
			sp := Span{Kind: kind, Step: e.Step, Round: e.Round, StartedAt: e.TS}
			if kind == SpanEvaluator {
				d, _ := decodeDetail(e)
				sp.Evaluator = d.Evaluator
			}
			step = open(sp)
		}
	}
	for i := range spans {
		if spans[i].Live {
			spans[i].DurationMS = elapsed(spans[i].StartedAt, now).Milliseconds()
		}
	}
	return spans
}

func elapsed(from, to time.Time) time.Duration {
	if from.IsZero() || to.IsZero() || to.Before(from) {
		return 0
	}
	return to.Sub(from)
}

// phaseKind names the span a run starts in status, or is "" for the statuses
// that step spans cover or that end the run.
func phaseKind(status string) string {
	switch status {
	case Waiting:
		return SpanQueue
	case Passed, Unvalidated, Failed, Error:
		return SpanOutcome
	}
	return ""
}

// continues reports whether an open span of kind lasts into status. An outcome
// span lasts through merging and a blocked merge, because the run waits on
// people until it is merged, stopped, superseded, or resumed.
func continues(kind, status string) bool {
	return kind == SpanOutcome && (status == Merging || phaseKind(status) == SpanOutcome)
}

func stepKind(event string) string {
	switch event {
	case ChangeStarted:
		return SpanChange
	case EvaluatorStarted:
		return SpanEvaluator
	}
	return ""
}

// Label names the stage for people, such as "review / review-codex · round 2",
// "waiting", or the state of an outcome span, such as "passed".
func (sp Span) Label() string {
	switch sp.Kind {
	case SpanQueue:
		return Waiting
	case SpanOutcome:
		return sp.State
	case SpanChange, SpanEvaluator:
		name := sp.Step
		if sp.Evaluator != "" && sp.Evaluator != sp.Step {
			name += " / " + sp.Evaluator
		}
		if sp.Round > 0 {
			name += fmt.Sprintf(" · round %d", sp.Round)
		}
		return name
	}
	return sp.Kind
}

// DurationText is the duration in at most two units, such as "3m 12s", with
// "so far" after it while the span is live.
func (sp Span) DurationText() string {
	text := formatDuration(time.Duration(sp.DurationMS) * time.Millisecond)
	if sp.Live {
		text += " so far"
	}
	return text
}

func formatDuration(d time.Duration) string {
	d = d.Truncate(time.Second)
	days, hours := int(d/(24*time.Hour)), int(d/time.Hour)%24
	minutes, seconds := int(d/time.Minute)%60, int(d/time.Second)%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %02dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm %02ds", minutes, seconds)
	}
	return fmt.Sprintf("%ds", seconds)
}
