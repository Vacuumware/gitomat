package runstate

import (
	"testing"
	"time"
)

func TestLastActivity(t *testing.T) {
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	checking := seq(changed, evalStarted("test", "unit", 1, "b"))
	tested := seq(checking, evalFinished("test", "unit", 1, "b", "pass"))
	advanced := seq(tested, decision("test", 1, "b", advance("review", 1)))
	accepted := seq(tested, decision("test", 1, "b", endBy("all_accepted", Accepted)))
	merged := seq(accepted, Event{Event: LandRequested, CommitSHA: "b"}, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"})
	rejected := seq(checking, evalFinished("test", "unit", 1, "b", "fail"), decision("test", 1, "b", endBy("no_on_reject", Rejected)))
	errored := seq(changed[:2], ended(Errored, RunnerError))

	// Each event happens ten seconds after the one before it, so the index of
	// the latest activity is in its time.
	at := func(events []Event) []Event {
		seconds := make([]int, len(events))
		for i := range seconds {
			seconds[i] = 10 * i
		}
		return timed(events, seconds...)
	}
	for _, c := range []struct {
		name   string
		events []Event
		want   int
	}{
		{"queued", at([]Event{queued()}), 0},
		{"change started", at(changed[:2]), 10},
		{"change finished", at(changed), 20},
		{"evaluator started", at(checking), 30},
		{"evaluator finished", at(tested), 40},
		{"decision that moves on to the next check", at(advanced), 40},
		{"accepted", at(accepted), 50},
		{"merged", at(merged), 70},
		{"rejected", at(rejected), 50},
		{"errored", at(errored), 20},
		{"cancelled", at(seq(rejected, Event{Event: RunStopped})), 60},
		{"events after the run is final", at(seq(merged, Event{Event: RunStopped})), 70},
		{"damaged log stops at the bad event", at(seq(checking, changeFinished(1, "c"))), 30},
		{"v0.1 step", at([]Event{queued(), {Event: RunStarted}, {Event: StepStarted, Step: "implement"}}), 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := t0.Add(time.Duration(c.want) * time.Second)
			if got := LastActivity(c.events); !got.Equal(want) {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}

	if got := LastActivity(nil); !got.IsZero() {
		t.Errorf("no events: got %s", got)
	}
	if got := LastActivity([]Event{queued()}); !got.IsZero() {
		t.Errorf("event without a time: got %s", got)
	}
}

func TestProgressChangedAt(t *testing.T) {
	steps := []string{"implement", "test", "review"}
	checking := timed([]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), evalStarted("test", "unit", 1, "b")}, 0, 10, 20, 30)
	got := Progress(checking, steps)
	for i, want := range []time.Time{t0.Add(20 * time.Second), t0.Add(30 * time.Second), {}} {
		if !got[i].ChangedAt.Equal(want) {
			t.Errorf("%s changed at %s, want %s", got[i].Step, got[i].ChangedAt, want)
		}
	}

	looped := timed([]Event{
		queued(), changeStarted(1, "a"), changeFinished(1, "b"),
		evalStarted("test", "unit", 1, "b"), evalFinished("test", "unit", 1, "b", "fail"),
		decision("test", 1, "b", loopBack("implement", 2)), changeStarted(2, "b"),
	}, 0, 10, 20, 30, 40, 50, 60)
	got = Progress(looped, steps)
	if got[0].Status != StepRunning || !got[0].ChangedAt.Equal(t0.Add(60*time.Second)) || !got[1].ChangedAt.IsZero() {
		t.Errorf("after loop back: %+v", got)
	}
}

func TestProgressSkippedAt(t *testing.T) {
	steps := []string{"implement", "test", "review"}
	rejected := timed([]Event{
		queued(), changeStarted(1, "a"), changeFinished(1, "b"),
		evalStarted("test", "unit", 1, "b"), evalFinished("test", "unit", 1, "b", "fail"),
		decision("test", 1, "b", endBy("no_on_reject", Rejected)),
	}, 0, 10, 20, 30, 40, 50)
	got := Progress(rejected, steps)
	if got[2].Status != StepSkipped || !got[2].ChangedAt.Equal(t0.Add(50*time.Second)) {
		t.Errorf("rejected: review = %+v, want skipped at 50s", got[2])
	}

	cancelled := append(rejected, Event{Event: RunStopped, TS: t0.Add(90 * time.Second)})
	got = Progress(cancelled, steps)
	if got[2].Status != StepSkipped || !got[2].ChangedAt.Equal(t0.Add(50*time.Second)) {
		t.Errorf("rejected then cancelled: review = %+v, want skipped at 50s", got[2])
	}

	stopped := timed([]Event{queued(), changeStarted(1, "a"), {Event: RunStopped}}, 0, 10, 20)
	for _, p := range Progress(stopped, steps) {
		if p.Status != StepSkipped || !p.ChangedAt.Equal(t0.Add(20*time.Second)) {
			t.Errorf("stopped while changing: %s = %+v, want skipped at 20s", p.Step, p)
		}
	}
}
