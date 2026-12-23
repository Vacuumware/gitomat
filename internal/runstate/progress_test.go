package runstate

import (
	"strconv"
	"strings"
	"testing"
)

// progressText writes each step as "name:status", with "@round" if it has one.
func progressText(steps []StepProgress) string {
	var parts []string
	for _, p := range steps {
		text := p.Step + ":" + p.Status
		if p.Round > 0 {
			text += "@" + strconv.Itoa(p.Round)
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " ")
}

func TestProgress(t *testing.T) {
	steps := []string{"implement", "test", "review"}
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	validating := seq(changed, evalStarted("test", "unit", 1, "b"))
	tested := seq(validating, evalFinished("test", "unit", 1, "b", "pass"), decision("test", 1, "b", advance("review", 1)))
	reviewing := seq(tested, evalStarted("review", "codex", 1, "b"))
	passed := seq(reviewing, evalFinished("review", "codex", 1, "b", "pass"), decision("review", 1, "b", endBy("all_accepted", Passed)))
	failed := seq(validating, evalFinished("test", "unit", 1, "b", "fail"), decision("test", 1, "b", endBy("no_on_reject", Failed)))
	evalError := seq(reviewing, evalFinished("review", "codex", 1, "b", "error"), decision("review", 1, "b", endBy("any_error", Error)))
	changeError := []Event{queued(), changeStarted(1, "a"), ended(Error, RunnerError)}
	looped := seq(reviewing, evalFinished("review", "codex", 1, "b", "fail"), decision("review", 1, "b", loopBack("implement", 2)), changeStarted(2, "b"))
	request := Event{Event: LandRequested, CommitSHA: "b"}
	merged := seq(passed, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"})

	for _, c := range []struct {
		name   string
		events []Event
		steps  []string
		want   string
	}{
		{"no events", nil, steps, "implement:waiting test:waiting review:waiting"},
		{"waiting", []Event{queued()}, steps, "implement:waiting test:waiting review:waiting"},
		{"working", changed[:2], steps, "implement:running@1 test:waiting review:waiting"},
		{"validating", validating, steps, "implement:passed@1 test:running@1 review:waiting"},
		{"second check", reviewing, steps, "implement:passed@1 test:passed@1 review:running@1"},
		{"passed", passed, steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"merging", seq(passed, request), steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"merged", merged, steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"unvalidated", seq(changed, ended(Unvalidated, "")), []string{"implement"}, "implement:passed@1"},
		{"failed", failed, steps, "implement:passed@1 test:failed@1 review:skipped"},
		{"failed then stopped", seq(failed, Event{Event: RunStopped}), steps, "implement:passed@1 test:failed@1 review:skipped"},
		{"evaluator error", evalError, steps, "implement:passed@1 test:passed@1 review:failed@1"},
		{"change error", changeError, steps, "implement:failed@1 test:waiting review:waiting"},
		{"resumed", seq(changeError, Event{Event: RunResumed}), steps, "implement:waiting test:waiting review:waiting"},
		{"error before any step", []Event{queued(), ended(Error, Interrupted)}, steps, "implement:waiting test:waiting review:waiting"},
		{"loop back decided", looped[:len(looped)-1], steps, "implement:passed@1 test:passed@1 review:failed@1"},
		{"loop back", looped, steps, "implement:running@2 test:waiting review:waiting"},
		{"stopped while working", seq(changed[:2], Event{Event: RunStopped}), steps, "implement:skipped@1 test:skipped review:skipped"},
		{"stopped while waiting", []Event{queued(), {Event: RunStopped}}, steps, "implement:skipped test:skipped review:skipped"},
		{"no workflow", validating, nil, "implement:passed@1 test:running@1"},
		{"step outside workflow", validating, []string{"implement"}, "implement:passed@1 test:running@1"},
		{"damaged log stops at the bad event", seq(validating, changeFinished(1, "c"), evalFinished("test", "unit", 1, "b", "pass")), steps,
			"implement:passed@1 test:running@1 review:waiting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := progressText(Progress(c.events, c.steps)); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}
