package runstate

import (
	"bytes"
	"encoding/json"
	"os"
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
	accepted := seq(changed,
		evalStarted("review", "review", 1, "b"), evalFinished("review", "review", 1, "b", "pass"),
		decision("review", 1, "b", endBy("all_accepted", Accepted)))
	rejected := seq(changed,
		evalStarted("review", "review", 1, "b"), evalFinished("review", "review", 1, "b", "fail"),
		decision("review", 1, "b", endBy("no_on_reject", Rejected)))
	loop := seq(changed,
		evalStarted("review", "codex", 1, "b"), evalFinished("review", "codex", 1, "b", "fail"),
		decision("review", 1, "b", loopBack("implement", 2)),
		changeStarted(2, "b"), changeFinished(2, "c"),
		evalStarted("review", "codex", 2, "c"), evalFinished("review", "codex", 2, "c", "pass"),
		decision("review", 2, "c", endBy("all_accepted", Accepted)))
	request := Event{Event: LandRequested, CommitSHA: "b"}
	reviewed := []string{"queued 5s", "implement · round 1 1m 00s", "review · round 1 1m 00s"}

	for _, c := range []struct {
		name   string
		events []Event
		now    int
		want   []string
	}{
		{"no events", nil, 10, []string{}},
		{"queued", timed([]Event{queued()}, 0), 90, []string{"queued 1m 30s so far"}},
		{"running change", timed(changed[:2], 0, 10), 70, []string{
			"queued 10s", "implement · round 1 1m 00s so far"}},
		{"running evaluator", timed(seq(changed, evalStarted("review", "codex", 1, "b")), 0, 5, 65, 66), 96, []string{
			"queued 5s", "implement · round 1 1m 00s", "review / codex · round 1 30s so far"}},
		{"multi-round loop waiting on human", timed(loop, 0, 5, 65, 66, 126, 126, 130, 190, 191, 251, 251), 251 + 3600, []string{
			"queued 5s", "implement · round 1 1m 00s", "review / codex · round 1 1m 00s",
			"implement · round 2 1m 00s", "review / codex · round 2 1m 00s", "waiting (accepted) 1h 00m so far"}},
		{"unchecked waiting on human", timed(seq(changed, ended(Unchecked, "")), 0, 5, 65, 65), 65 + 2*86400 + 3*3600, []string{
			"queued 5s", "implement · round 1 1m 00s", "waiting (unchecked) 2d 3h so far"}},
		{"merged", timed(seq(accepted, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"}), 0, 5, 65, 66, 126, 126, 726, 728), 9999,
			append(slices.Clone(reviewed), "waiting (accepted) 10m 02s")},
		{"landing", timed(seq(accepted, request), 0, 5, 65, 66, 126, 126, 726), 730,
			append(slices.Clone(reviewed), "waiting (accepted) 10m 04s so far")},
		{"land blocked", timed(seq(accepted, request, Event{Event: LandBlocked, Reason: StaleBranch}), 0, 5, 65, 66, 126, 126, 726, 727), 787,
			append(slices.Clone(reviewed), "waiting (accepted) 11m 01s so far")},
		{"land blocked then merged", timed(seq(accepted, request, Event{Event: LandBlocked, Reason: StaleBranch}, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"}), 0, 5, 65, 66, 126, 126, 726, 727, 786, 788), 9999,
			append(slices.Clone(reviewed), "waiting (accepted) 11m 02s")},
		{"update conflict keeps waiting", timed(seq(accepted, Event{Event: UpdateConflict}), 0, 5, 65, 66, 126, 126, 186), 246,
			append(slices.Clone(reviewed), "waiting (accepted) 2m 00s so far")},
		{"rejected then stopped", timed(seq(rejected, Event{Event: RunStopped}), 0, 5, 65, 66, 126, 126, 3726), 9999,
			append(slices.Clone(reviewed), "waiting (rejected) 1h 00m")},
		{"superseded", timed(seq(accepted, Event{Event: RunSuperseded, SupersededBy: "child"}), 0, 5, 65, 66, 126, 126, 186), 9999,
			append(slices.Clone(reviewed), "waiting (accepted) 1m 00s")},
		{"stopped while queued", timed([]Event{queued(), {Event: RunStopped}}, 0, 30), 9999, []string{"queued 30s"}},
		{"stopped while changing", timed(seq(changed[:2], Event{Event: RunStopped}), 0, 5, 50), 9999, []string{
			"queued 5s", "implement · round 1 45s"}},
		{"interrupted and resumed", timed(seq(changed[:2], ended(Errored, Interrupted), Event{Event: RunResumed}, changeStarted(1, "a")), 0, 5, 20, 80, 82), 92, []string{
			"queued 5s", "implement · round 1 15s", "waiting (errored) 1m 00s", "queued 2s", "implement · round 1 10s so far"}},
		{"clock went backwards", timed(changed[:2], 100, 50), 40, []string{
			"queued 0s", "implement · round 1 0s so far"}},
		{"damaged log drops what it would have ended", timed(seq(changed[:2], evalFinished("review", "codex", 1, "a", "pass")), 0, 10, 80), 9999, []string{
			"queued 10s"}},
		{"partial v0.1 log", timed([]Event{queued(), {Event: RunStarted}, {Event: StepStarted, Step: "implement", StepType: "agent", Round: 1}}, 0, 1, 2), 62, []string{
			"queued 2s", "implement · round 1 1m 00s so far"}},
		{"v0.1 started without a step", timed([]Event{queued(), {Event: RunStarted}}, 0, 1), 30, []string{
			"queued 30s so far"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := traceText(Trace(c.events, t0.Add(time.Duration(c.now)*time.Second)))
			if !slices.Equal(got, c.want) {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestTraceHistoricalLog(t *testing.T) {
	data, err := os.ReadFile("testdata/v1_merged.jsonl")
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
	spans := Trace(events, time.Now())
	want := []string{
		"queued 2s", "implement · round 1 4m 58s", "review · round 1 1m 58s",
		"waiting (waiting_gate) 51m 01s",
	}
	if got := traceText(spans); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if spans[1].Kind != SpanStep {
		t.Errorf("v0.1 step kind = %q", spans[1].Kind)
	}
}

func TestTraceSpanFields(t *testing.T) {
	events := timed([]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), evalStarted("test", "unit", 1, "b")}, 0, 2, 5, 6)
	got := Trace(events, t0.Add(9*time.Second))
	want := []Span{
		{Kind: SpanQueue, StartedAt: t0, EndedAt: t0.Add(2 * time.Second), DurationMS: 2000},
		{Kind: SpanChange, Step: "implement", Round: 1, StartedAt: t0.Add(2 * time.Second), EndedAt: t0.Add(5 * time.Second), DurationMS: 3000},
		{Kind: SpanEvaluator, Step: "test", Evaluator: "unit", Round: 1, StartedAt: t0.Add(6 * time.Second), DurationMS: 3000, Live: true},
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
