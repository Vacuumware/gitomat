package runstate

import (
	"bytes"
	"encoding/json"
	"os"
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
	checking := seq(changed, evalStarted("test", "unit", 1, "b"))
	tested := seq(checking, evalFinished("test", "unit", 1, "b", "pass"), decision("test", 1, "b", advance("review", 1)))
	reviewing := seq(tested, evalStarted("review", "codex", 1, "b"))
	accepted := seq(reviewing, evalFinished("review", "codex", 1, "b", "pass"), decision("review", 1, "b", endBy("all_accepted", Accepted)))
	rejected := seq(checking, evalFinished("test", "unit", 1, "b", "fail"), decision("test", 1, "b", endBy("no_on_reject", Rejected)))
	evalError := seq(reviewing, evalFinished("review", "codex", 1, "b", "error"), decision("review", 1, "b", endBy("any_error", Errored)))
	changeError := []Event{queued(), changeStarted(1, "a"), ended(Errored, RunnerError)}
	looped := seq(reviewing, evalFinished("review", "codex", 1, "b", "fail"), decision("review", 1, "b", loopBack("implement", 2)), changeStarted(2, "b"))
	request := Event{Event: LandRequested, CommitSHA: "b"}
	merged := seq(accepted, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"})

	for _, c := range []struct {
		name   string
		events []Event
		steps  []string
		want   string
	}{
		{"no events", nil, steps, "implement:waiting test:waiting review:waiting"},
		{"queued", []Event{queued()}, steps, "implement:waiting test:waiting review:waiting"},
		{"changing", changed[:2], steps, "implement:running@1 test:waiting review:waiting"},
		{"checking", checking, steps, "implement:passed@1 test:running@1 review:waiting"},
		{"second check", reviewing, steps, "implement:passed@1 test:passed@1 review:running@1"},
		{"accepted", accepted, steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"landing", seq(accepted, request), steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"merged", merged, steps, "implement:passed@1 test:passed@1 review:passed@1"},
		{"unchecked", seq(changed, ended(Unchecked, "")), []string{"implement"}, "implement:passed@1"},
		{"rejected", rejected, steps, "implement:passed@1 test:failed@1 review:skipped"},
		{"rejected then stopped", seq(rejected, Event{Event: RunStopped}), steps, "implement:passed@1 test:failed@1 review:skipped"},
		{"evaluator error", evalError, steps, "implement:passed@1 test:passed@1 review:failed@1"},
		{"change error", changeError, steps, "implement:failed@1 test:waiting review:waiting"},
		{"resumed", seq(changeError, Event{Event: RunResumed}), steps, "implement:waiting test:waiting review:waiting"},
		{"errored before any step", []Event{queued(), ended(Errored, Interrupted)}, steps, "implement:waiting test:waiting review:waiting"},
		{"loop back decided", looped[:len(looped)-1], steps, "implement:passed@1 test:passed@1 review:failed@1"},
		{"loop back", looped, steps, "implement:running@2 test:waiting review:waiting"},
		{"stopped while changing", seq(changed[:2], Event{Event: RunStopped}), steps, "implement:skipped@1 test:skipped review:skipped"},
		{"stopped while queued", []Event{queued(), {Event: RunStopped}}, steps, "implement:skipped test:skipped review:skipped"},
		{"no workflow", checking, nil, "implement:passed@1 test:running@1"},
		{"step outside workflow", checking, []string{"implement"}, "implement:passed@1 test:running@1"},
		{"damaged log stops at the bad event", seq(checking, changeFinished(1, "c"), evalFinished("test", "unit", 1, "b", "pass")), steps,
			"implement:passed@1 test:running@1 review:waiting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := progressText(Progress(c.events, c.steps)); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestProgressHistoricalLogs(t *testing.T) {
	for file, want := range map[string]string{
		// The review failed and looped back; implement finished again and the
		// run was approved without another review.
		"v1_merged.jsonl":     "implement:passed@2 review:skipped",
		"v1_failed.jsonl":     "implement:passed@1",
		"v1_superseded.jsonl": "implement:passed@1",
	} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + file)
			if err != nil {
				t.Fatal(err)
			}
			var events []Event
			for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
				var e Event
				if err := json.Unmarshal(line, &e); err != nil {
					t.Fatal(err)
				}
				events = append(events, e)
			}
			if got := progressText(Progress(events, nil)); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
		})
	}
}
