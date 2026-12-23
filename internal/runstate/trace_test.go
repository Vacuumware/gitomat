package runstate

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// timed numbers events and stamps each with t0 plus the seconds at its index.
func timed(events []Event, seconds ...int) []Event {
	if len(events) != len(seconds) {
		panic("one time per event")
	}
	out := make([]Event, len(events))
	for i, e := range events {
		e.Seq, e.TS = i+1, t0.Add(time.Duration(seconds[i])*time.Second)
		out[i] = e
	}
	return out
}

func traceText(spans []Span) []string {
	lines := []string{}
	for _, sp := range spans {
		lines = append(lines, sp.Label()+" "+sp.DurationText())
	}
	return lines
}

func TestTrace(t *testing.T) {
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	passed := seq(changed,
		evalStarted("review", "review", 1, "b"), evalFinished("review", "review", 1, "b", "pass"),
		decision("review", 1, "b", endBy("all_accepted", Passed)))
	failed := seq(changed,
		evalStarted("review", "review", 1, "b"), evalFinished("review", "review", 1, "b", "fail"),
		decision("review", 1, "b", endBy("no_on_reject", Failed)))
	loop := seq(changed,
		evalStarted("review", "codex", 1, "b"), evalFinished("review", "codex", 1, "b", "fail"),
		decision("review", 1, "b", loopBack("implement", 2)),
		changeStarted(2, "b"), changeFinished(2, "c"),
		evalStarted("review", "codex", 2, "c"), evalFinished("review", "codex", 2, "c", "pass"),
		decision("review", 2, "c", endBy("all_accepted", Passed)))
	request := Event{Event: LandRequested, CommitSHA: "b"}
	reviewed := []string{"waiting 5s", "implement · round 1 1m 00s", "review · round 1 1m 00s"}

	for _, c := range []struct {
		name   string
		events []Event
		now    int
		want   []string
	}{
		{"no events", nil, 10, []string{}},
		{"waiting", timed([]Event{queued()}, 0), 90, []string{"waiting 1m 30s so far"}},
		{"running change", timed(changed[:2], 0, 10), 70, []string{
			"waiting 10s", "implement · round 1 1m 00s so far"}},
		{"running evaluator", timed(seq(changed, evalStarted("review", "codex", 1, "b")), 0, 5, 65, 66), 96, []string{
			"waiting 5s", "implement · round 1 1m 00s", "review / codex · round 1 30s so far"}},
		{"multi-round loop waiting on human", timed(loop, 0, 5, 65, 66, 126, 126, 130, 190, 191, 251, 251), 251 + 3600, []string{
			"waiting 5s", "implement · round 1 1m 00s", "review / codex · round 1 1m 00s",
			"implement · round 2 1m 00s", "review / codex · round 2 1m 00s", "passed 1h 00m so far"}},
		{"unvalidated waiting on human", timed(seq(changed, ended(Unvalidated, "")), 0, 5, 65, 65), 65 + 2*86400 + 3*3600, []string{
			"waiting 5s", "implement · round 1 1m 00s", "unvalidated 2d 3h so far"}},
		{"merged", timed(seq(passed, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"}), 0, 5, 65, 66, 126, 126, 726, 728), 9999,
			append(slices.Clone(reviewed), "passed 10m 02s")},
		{"merging", timed(seq(passed, request), 0, 5, 65, 66, 126, 126, 726), 730,
			append(slices.Clone(reviewed), "passed 10m 04s so far")},
		{"merge blocked", timed(seq(passed, request, Event{Event: LandBlocked, Reason: StaleBranch}), 0, 5, 65, 66, 126, 126, 726, 727), 787,
			append(slices.Clone(reviewed), "passed 11m 01s so far")},
		{"merge blocked then merged", timed(seq(passed, request, Event{Event: LandBlocked, Reason: StaleBranch}, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"}), 0, 5, 65, 66, 126, 126, 726, 727, 786, 788), 9999,
			append(slices.Clone(reviewed), "passed 11m 02s")},
		{"update conflict keeps waiting", timed(seq(passed, Event{Event: UpdateConflict}), 0, 5, 65, 66, 126, 126, 186), 246,
			append(slices.Clone(reviewed), "passed 2m 00s so far")},
		{"failed then stopped", timed(seq(failed, Event{Event: RunStopped}), 0, 5, 65, 66, 126, 126, 3726), 9999,
			append(slices.Clone(reviewed), "failed 1h 00m")},
		{"superseded", timed(seq(passed, Event{Event: RunSuperseded, SupersededBy: "child"}), 0, 5, 65, 66, 126, 126, 186), 9999,
			append(slices.Clone(reviewed), "passed 1m 00s")},
		{"stopped while waiting", timed([]Event{queued(), {Event: RunStopped}}, 0, 30), 9999, []string{"waiting 30s"}},
		{"stopped while working", timed(seq(changed[:2], Event{Event: RunStopped}), 0, 5, 50), 9999, []string{
			"waiting 5s", "implement · round 1 45s"}},
		{"interrupted and resumed", timed(seq(changed[:2], ended(Error, Interrupted), Event{Event: RunResumed}, changeStarted(1, "a")), 0, 5, 20, 80, 82), 92, []string{
			"waiting 5s", "implement · round 1 15s", "error 1m 00s", "waiting 2s", "implement · round 1 10s so far"}},
		{"clock went backwards", timed(changed[:2], 100, 50), 40, []string{
			"waiting 0s", "implement · round 1 0s so far"}},
		{"damaged log drops what it would have ended", timed(seq(changed[:2], evalFinished("review", "codex", 1, "a", "pass")), 0, 10, 80), 9999, []string{
			"waiting 10s"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := traceText(Trace(c.events, t0.Add(time.Duration(c.now)*time.Second)))
			if !slices.Equal(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestTraceSpanFields(t *testing.T) {
	events := timed([]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), evalStarted("test", "unit", 1, "b")}, 0, 2, 5, 6)
	got := Trace(events, t0.Add(9*time.Second))
	want := []Span{
		{Kind: SpanQueue, Status: Waiting, StartedAt: t0, EndedAt: t0.Add(2 * time.Second), DurationMS: 2000},
		{Kind: SpanChange, Step: "implement", Round: 1, Status: StepPassed, StartedAt: t0.Add(2 * time.Second), EndedAt: t0.Add(5 * time.Second), DurationMS: 3000},
		{Kind: SpanEvaluator, Step: "test", Evaluator: "unit", Round: 1, Status: StepRunning, StartedAt: t0.Add(6 * time.Second), DurationMS: 3000, Live: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	data, err := json.Marshal(got[2])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("ended_at")) {
		t.Errorf("a live span has ended_at: %s", data)
	}
}

func TestTraceStatus(t *testing.T) {
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	status := func(spans []Span) []string {
		res := []string{}
		for _, sp := range spans {
			res = append(res, sp.Name()+" "+sp.Status)
		}
		return res
	}
	for _, c := range []struct {
		name   string
		events []Event
		want   []string
	}{
		{"waiting", []Event{queued()}, []string{"waiting waiting"}},
		{"running", changed[:2], []string{"waiting waiting", "implement running"}},
		{"evaluator outcomes", seq(changed,
			evalStarted("review", "a", 1, "b"), evalFinished("review", "a", 1, "b", "pass"),
			evalStarted("review", "b", 1, "b"), evalFinished("review", "b", 1, "b", "fail"),
			evalStarted("review", "c", 1, "b"), evalFinished("review", "c", 1, "b", "error"),
			ended(Error, RunnerError)), []string{
			"waiting waiting", "implement passed", "review / a passed", "review / b failed", "review / c error", "error error"}},
		{"failed", seq(changed,
			evalStarted("review", "review", 1, "b"), evalFinished("review", "review", 1, "b", "fail"),
			decision("review", 1, "b", endBy("no_on_reject", Failed))), []string{
			"waiting waiting", "implement passed", "review failed", "failed failed"}},
		{"interrupted", seq(changed[:2], ended(Error, Interrupted)), []string{
			"waiting waiting", "implement error", "error error"}},
		{"cancelled", seq(changed[:2], Event{Event: RunStopped}), []string{
			"waiting waiting", "implement skipped"}},
		{"unvalidated", seq(changed, ended(Unvalidated, "")), []string{
			"waiting waiting", "implement passed", "unvalidated unvalidated"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			seconds := make([]int, len(c.events))
			for i := range seconds {
				seconds[i] = i
			}
			got := status(Trace(timed(c.events, seconds...), t0.Add(time.Hour)))
			if !slices.Equal(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestTraceZeroTimestamp(t *testing.T) {
	events := []Event{queued(), changeStarted(1, "a")}
	events[1].TS = t0
	if got := traceText(Trace(events, t0.Add(time.Second))); !slices.Equal(got, []string{"implement · round 1 1s so far"}) {
		t.Errorf("%q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{999 * time.Millisecond, "0s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m 00s"},
		{time.Hour + 5*time.Minute + 59*time.Second, "1h 05m"},
		{49 * time.Hour, "2d 1h"},
	} {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("%v = %q, want %q", c.d, got, c.want)
		}
	}
}
