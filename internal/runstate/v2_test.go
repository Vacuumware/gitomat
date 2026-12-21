package runstate

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

func TestHistoricalLogs(t *testing.T) {
	for _, c := range []struct {
		file     string
		statuses []string
		want     State
	}{
		{"v1_merged", []string{Queued, Running, Running, Running, Running, Running, Running, Running, Running, Running, WaitingGate, Landing, WaitingGate, Landing, Merged},
			State{Status: Merged, BaseSHA: "aaa", HeadSHA: "ddd", CandidateSHA: "ddd", MergedSHA: "eee", Step: "approve", Round: 2, LastSeq: 15, Legacy: true}},
		{"v1_superseded", []string{Queued, Running, Running, WaitingGate, WaitingGate, Cancelled},
			State{Status: Cancelled, Reason: Superseded, SupersededBy: "ticket-002-run-002", BaseSHA: "aaa", HeadSHA: "bbb", CandidateSHA: "bbb", Step: "approve", Round: 1, LastSeq: 6, Legacy: true}},
		{"v1_failed", []string{Queued, Running, Running, Running, Failed},
			State{Status: Failed, Reason: ProtectedPath, BaseSHA: "aaa", HeadSHA: "bbb", Step: "implement", Round: 1, LastSeq: 5, Legacy: true}},
	} {
		data, err := os.ReadFile("testdata/" + c.file + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		var events []Event
		var statuses []string
		var s State
		for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
			var e Event
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatal(err)
			}
			events = append(events, e)
			if s, err = Replay(events); err != nil {
				t.Fatalf("%s: %v", c.file, err)
			}
			statuses = append(statuses, s.Status)
		}
		if !slices.Equal(statuses, c.statuses) {
			t.Errorf("%s: %v", c.file, statuses)
		}
		if !reflect.DeepEqual(s, c.want) {
			t.Errorf("%s: %+v", c.file, s)
		}
	}
}

func TestPredicates(t *testing.T) {
	for status, want := range map[string][3]bool{
		"":     {},
		Queued: {false, true, false}, Changing: {true, true, false}, Checking: {true, true, false}, Running: {true, true, false},
		WaitingGate: {false, true, false}, Landing: {false, true, false},
		Accepted: {}, Rejected: {}, Unchecked: {}, Errored: {},
		Merged: {false, false, true}, Cancelled: {false, false, true}, Failed: {false, false, true},
	} {
		s := State{Status: status}
		if got := [3]bool{s.Executing(), s.Busy(), s.Final()}; got != want || s.Terminal() != s.Final() {
			t.Errorf("%q: %v", status, got)
		}
		s.Legacy = true
		if s.Busy() {
			t.Errorf("legacy %q run is busy", status)
		}
	}
}

func TestLegacy(t *testing.T) {
	startStep := queued()
	startStep.Detail["start_step"] = "implement"
	for name, c := range map[string]struct {
		events []Event
		want   bool
	}{
		"queued":               {[]Event{queued()}, false},
		"stopped while queued": {[]Event{queued(), {Event: RunStopped}}, false},
		"v2":                   {[]Event{queued(), changeStarted(1, "a")}, false},
		"start step":           {[]Event{startStep}, true},
		"running":              {[]Event{queued(), {Event: RunStarted}}, true},
		"waiting":              {[]Event{queued(), {Event: RunStarted}, {Event: GateWaiting, CommitSHA: "a"}}, true},
	} {
		if s := replay(t, c.events...); s.Legacy != c.want {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// The helpers below build the events of a run whose steps are implement,
// test, and review.

func queued() Event {
	return Event{Event: RunQueued, BaseSHA: "a", HeadSHA: "a", Detail: map[string]any{"workflow": "default"}}
}

func changeStarted(round int, sha string) Event {
	return Event{Event: ChangeStarted, Step: "implement", Round: round, CommitSHA: sha}
}

func changeFinished(round int, head string) Event {
	return Event{Event: ChangeFinished, Step: "implement", Round: round, HeadSHA: head}
}

func evalStarted(step, id string, round int, sha string) Event {
	return Event{Event: EvaluatorStarted, Step: step, Round: round, CommitSHA: sha, Detail: map[string]any{"evaluator": id, "attempt": 1}}
}

func evalFinished(step, id string, round int, sha, outcome string) Event {
	return Event{Event: EvaluatorFinished, Step: step, Round: round, CommitSHA: sha, Detail: map[string]any{
		"evaluator": id, "outcome": outcome, "summary": "seen", "findings": []verdict.Finding{{Severity: "nit", Message: "m"}},
	}}
}

func decision(step string, round int, sha string, detail map[string]any) Event {
	return Event{Event: Decision, Step: step, Round: round, CommitSHA: sha, Detail: detail}
}

func ended(outcome, reason string) Event {
	return Event{Event: RunEnded, Reason: reason, Detail: map[string]any{"outcome": outcome}}
}

func advance(next string, round int) map[string]any {
	return map[string]any{"rule": "all_accepted", "next_step": next, "next_round": round}
}

func loopBack(next string, round int) map[string]any {
	return map[string]any{"rule": "loop_back", "next_step": next, "next_round": round, "feedback": "fix it"}
}

func endBy(rule, outcome string) map[string]any {
	return map[string]any{"rule": rule, "outcome": outcome}
}

// replay checks that applying events in memory and replaying them from their
// JSON form agree, and returns the state.
func replay(t *testing.T, events ...Event) State {
	t.Helper()
	var live State
	var decoded []Event
	for i, e := range events {
		e.Seq = i + 1
		if err := live.Apply(e); err != nil {
			t.Fatalf("seq %d %s: %v", e.Seq, e.Event, err)
		}
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var d Event
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatal(err)
		}
		decoded = append(decoded, d)
	}
	s, err := Replay(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, live) {
		t.Fatalf("replayed %+v\nlive %+v", s, live)
	}
	return s
}

func seq(prefix []Event, more ...Event) []Event { return append(slices.Clip(prefix), more...) }

func TestV2Cursor(t *testing.T) {
	first := queued()
	first.Detail["initial_context"] = "please revise"
	type cursor struct {
		status, step, head, accepted, feedback string
		index, round, verdicts                 int
	}
	var events []Event
	for _, c := range []struct {
		e    Event
		want cursor
	}{
		{first, cursor{Queued, "", "a", "", "please revise", 0, 1, 0}},
		{changeStarted(1, "a"), cursor{Changing, "implement", "a", "", "please revise", 0, 1, 0}},
		{changeFinished(1, "b"), cursor{Changing, "implement", "b", "", "", 1, 1, 0}},
		{evalStarted("test", "test", 1, "b"), cursor{Checking, "test", "b", "", "", 1, 1, 0}},
		{evalFinished("test", "test", 1, "b", "pass"), cursor{Checking, "test", "b", "", "", 1, 1, 1}},
		{decision("test", 1, "b", advance("review", 1)), cursor{Checking, "review", "b", "b", "", 2, 1, 0}},
		{evalStarted("review", "r1", 1, "b"), cursor{Checking, "review", "b", "b", "", 2, 1, 0}},
		{evalFinished("review", "r1", 1, "b", "pass"), cursor{Checking, "review", "b", "b", "", 2, 1, 1}},
		{evalStarted("review", "r2", 1, "b"), cursor{Checking, "review", "b", "b", "", 2, 1, 1}},
		{evalFinished("review", "r2", 1, "b", "fail"), cursor{Checking, "review", "b", "b", "", 2, 1, 2}},
		{decision("review", 1, "b", loopBack("implement", 2)), cursor{Checking, "implement", "b", "b", "fix it", 0, 2, 0}},
		{changeStarted(2, "b"), cursor{Changing, "implement", "b", "b", "fix it", 0, 2, 0}},
		{changeFinished(2, "c"), cursor{Changing, "implement", "c", "b", "", 1, 2, 0}},
		{evalStarted("test", "test", 2, "c"), cursor{Checking, "test", "c", "b", "", 1, 2, 0}},
		{evalFinished("test", "test", 2, "c", "pass"), cursor{Checking, "test", "c", "b", "", 1, 2, 1}},
		{decision("test", 2, "c", advance("review", 2)), cursor{Checking, "review", "c", "c", "", 2, 2, 0}},
		{evalStarted("review", "r1", 2, "c"), cursor{Checking, "review", "c", "c", "", 2, 2, 0}},
		{evalFinished("review", "r1", 2, "c", "pass"), cursor{Checking, "review", "c", "c", "", 2, 2, 1}},
		{decision("review", 2, "c", endBy("all_accepted", Accepted)), cursor{Accepted, "review", "c", "c", "", 3, 2, 0}},
	} {
		events = append(events, c.e)
		s := replay(t, events...)
		got := cursor{s.Status, s.Step, s.HeadSHA, s.AcceptedSHA, s.PendingFeedback, s.StepIndex, s.Round, len(s.CompletedVerdicts)}
		if got != c.want || s.BaseSHA != "a" || s.LastSeq != len(events) || s.V2 != (len(events) > 1) {
			t.Fatalf("seq %d %s: %+v, want %+v", len(events), c.e.Event, got, c.want)
		}
	}
}

func TestCompletedVerdicts(t *testing.T) {
	events := []Event{queued(), evalStarted("test", "r1", 1, "a"), evalFinished("test", "r1", 1, "a", "pass")}
	before := replay(t, events...)
	want := workflow.EvalOutcome{Evaluator: "r1", Outcome: "pass", Summary: "seen", Findings: []verdict.Finding{{Severity: "nit", Message: "m"}}}
	if !reflect.DeepEqual(before.CompletedVerdicts["r1"], want) {
		t.Fatalf("%+v", before.CompletedVerdicts)
	}
	after := before
	finish := func(id, outcome string) {
		t.Helper()
		for _, e := range []Event{evalStarted("test", id, 1, "a"), evalFinished("test", id, 1, "a", outcome)} {
			if err := after.Apply(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	finish("r2", "fail")
	if len(before.CompletedVerdicts) != 1 || len(after.CompletedVerdicts) != 2 {
		t.Error("a copied state shares its verdict map")
	}
	finish("r3", "error")
	if len(after.CompletedVerdicts) != 2 {
		t.Error("an error outcome is not reusable")
	}
}

func TestReplayWithWorkflow(t *testing.T) {
	wf := &workflow.Workflow{Name: "default", Steps: []workflow.Step{
		{Name: "implement", Change: &workflow.Change{}},
		{Name: "review", Check: []workflow.Evaluator{{ID: "r1"}, {ID: "r2"}}},
	}}
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	r1 := func(outcome string) []Event {
		return seq(changed, evalStarted("review", "r1", 1, "b"), evalFinished("review", "r1", 1, "b", outcome))
	}
	accept := decision("review", 1, "b", endBy("all_accepted", Accepted))
	for name, c := range map[string]struct {
		events []Event
		// status is empty if the workflow rules the log out.
		status string
	}{
		"complete":            {seq(r1("pass"), evalStarted("review", "r2", 1, "b"), evalFinished("review", "r2", 1, "b", "pass"), accept), Accepted},
		"any error":           {seq(r1("error"), decision("review", 1, "b", endBy("any_error", Errored))), Errored},
		"accepted without r2": {seq(r1("pass"), accept), ""},
		"rejected without r2": {seq(r1("fail"), decision("review", 1, "b", endBy("no_on_reject", Rejected))), ""},
		"unknown step": {seq(changed, evalStarted("other", "r1", 1, "b"), evalFinished("other", "r1", 1, "b", "pass"),
			decision("other", 1, "b", endBy("all_accepted", Accepted))), ""},
		"unchecked before review": {seq(changed, ended(Unchecked, "")), ""},
		"errored before review":   {seq(changed, ended(Errored, Interrupted)), Errored},
		"review replayed as change": {seq(changed, Event{Event: ChangeStarted, Step: "review", Round: 1, CommitSHA: "b"},
			Event{Event: ChangeFinished, Step: "review", Round: 1, HeadSHA: "b"}, ended(Unchecked, "")), ""},
	} {
		t.Run(name, func(t *testing.T) {
			replay(t, c.events...)
			s, err := ReplayWithWorkflow(c.events, wf)
			if (err != nil) != (c.status == "") || s.Status != c.status {
				t.Errorf("%+v, %v", s, err)
			}
		})
	}
}

func TestReplayWithWorkflowRequiresEveryStep(t *testing.T) {
	wf := &workflow.Workflow{Name: "default", MaxRounds: 2, Steps: []workflow.Step{
		{Name: "implement", Change: &workflow.Change{}},
		{Name: "test", Check: []workflow.Evaluator{{ID: "test"}}, OnReject: "implement"},
		{Name: "review", Check: []workflow.Evaluator{{ID: "r1"}}},
		{Name: "polish", Change: &workflow.Change{}},
	}}
	judged := func(before []Event, step, id string, round int, outcome string) []Event {
		return seq(before, evalStarted(step, id, round, "b"), evalFinished(step, id, round, "b", outcome))
	}
	polish := func(before []Event, head string) []Event {
		return seq(before, Event{Event: ChangeStarted, Step: "polish", Round: 1, CommitSHA: "b"},
			Event{Event: ChangeFinished, Step: "polish", Round: 1, HeadSHA: head})
	}
	changed := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	tested := judged(changed, "test", "test", 1, "pass")
	reviewed := judged(seq(tested, decision("test", 1, "b", advance("review", 1))), "review", "r1", 1, "pass")
	accepted := seq(reviewed, decision("review", 1, "b", advance("polish", 1)))
	failed := judged(changed, "test", "test", 1, "fail")
	failedTwice := judged(seq(failed, decision("test", 1, "b", loopBack("implement", 2)),
		changeStarted(2, "b"), changeFinished(2, "b")), "test", "test", 2, "fail")
	for name, c := range map[string]struct {
		events []Event
		// status is empty if the workflow rules the log out.
		status string
	}{
		"accepted after every step":  {seq(polish(accepted, "b"), ended(Accepted, "")), Accepted},
		"unchecked after every step": {seq(polish(accepted, "c"), ended(Unchecked, "")), Unchecked},
		"accepted before review":     {seq(tested, decision("test", 1, "b", endBy("all_accepted", Accepted))), ""},
		"accepted before polish":     {seq(reviewed, decision("review", 1, "b", endBy("all_accepted", Accepted))), ""},
		"review skipped":             {seq(tested, decision("test", 1, "b", advance("polish", 1))), ""},
		"budget exhausted":           {seq(failedTwice, decision("test", 2, "b", endBy("budget_exhausted", Rejected))), Rejected},
		"loop back over budget":      {seq(failedTwice, decision("test", 2, "b", loopBack("implement", 3))), ""},
		"rejected within budget":     {seq(failed, decision("test", 1, "b", endBy("no_on_reject", Rejected))), ""},
	} {
		t.Run(name, func(t *testing.T) {
			replay(t, c.events...)
			s, err := ReplayWithWorkflow(c.events, wf)
			if (err != nil) != (c.status == "") || s.Status != c.status {
				t.Errorf("%+v, %v", s, err)
			}
		})
	}
}

func TestReplayWithoutWorkflow(t *testing.T) {
	passed := []Event{queued(), evalStarted("test", "test", 1, "a"), evalFinished("test", "test", 1, "a", "pass")}
	advanced := seq(passed, decision("test", 1, "a", advance("implement", 1)), changeStarted(1, "a"))
	for name, c := range map[string]struct {
		events []Event
		// status is empty if the run cannot be verified.
		status string
	}{
		"accepted by decision": {seq(passed, decision("test", 1, "a", endBy("all_accepted", Accepted))), ""},
		"accepted at the end":  {seq(advanced, changeFinished(1, "a"), ended(Accepted, "")), ""},
		"unchecked":            {[]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), ended(Unchecked, "")}, ""},
		"resumed":              {seq(advanced, ended(Errored, Interrupted), Event{Event: RunResumed}), Queued},
		"invalid workflow":     {[]Event{queued(), ended(Errored, WorkflowInvalid)}, Errored},
		"legacy":               {[]Event{queued(), {Event: RunStarted}, {Event: GateWaiting, CommitSHA: "a"}}, WaitingGate},
	} {
		t.Run(name, func(t *testing.T) {
			replay(t, c.events...)
			s, err := ReplayWithWorkflow(c.events, nil)
			if (err != nil) != (c.status == "") || s.Status != c.status {
				t.Errorf("%+v, %v", s, err)
			}
		})
	}
}

func TestV2Endings(t *testing.T) {
	change := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	check := []Event{queued(), evalStarted("test", "test", 1, "a")}
	accepted := seq(check, evalFinished("test", "test", 1, "a", "pass"), decision("test", 1, "a", advance("implement", 1)), changeStarted(1, "a"))
	for name, c := range map[string]struct {
		events         []Event
		status, reason string
	}{
		"no check":          {seq(change, ended(Unchecked, "")), Unchecked, ""},
		"accepted, no edit": {seq(accepted, changeFinished(1, "a"), ended(Accepted, "")), Accepted, ""},
		"edit after accept": {seq(accepted, changeFinished(1, "b"), ended(Unchecked, "")), Unchecked, ""},
		"change error":      {[]Event{queued(), changeStarted(1, "a"), ended(Errored, ProtectedPath)}, Errored, ProtectedPath},
		"invalid workflow":  {[]Event{queued(), ended(Errored, WorkflowInvalid)}, Errored, WorkflowInvalid},
		"interrupted check": {seq(check, ended(Errored, Interrupted)), Errored, Interrupted},
		"any_error":         {seq(check, evalFinished("test", "test", 1, "a", "error"), decision("test", 1, "a", endBy("any_error", Errored))), Errored, ""},
		"no_on_reject":      {seq(check, evalFinished("test", "test", 1, "a", "fail"), decision("test", 1, "a", endBy("no_on_reject", Rejected))), Rejected, ""},
		"budget_exhausted":  {seq(check, evalFinished("test", "test", 1, "a", "fail"), decision("test", 1, "a", endBy("budget_exhausted", Rejected))), Rejected, ""},
		"stopped queued":    {[]Event{queued(), {Event: RunStopped}}, Cancelled, Stopped},
		"stopped changing":  {[]Event{queued(), changeStarted(1, "a"), {Event: RunStopped}}, Cancelled, Stopped},
		"stopped checking":  {seq(check, Event{Event: RunStopped}), Cancelled, Stopped},
	} {
		t.Run(name, func(t *testing.T) {
			if s := replay(t, c.events...); s.Status != c.status || s.Reason != c.reason {
				t.Errorf("%+v", s)
			}
		})
	}
}

func TestResume(t *testing.T) {
	resumed := Event{Event: RunResumed, Actor: "alice"}
	loop := []Event{
		queued(), changeStarted(1, "a"), changeFinished(1, "b"),
		evalStarted("review", "r1", 1, "b"), evalFinished("review", "r1", 1, "b", "fail"),
		decision("review", 1, "b", loopBack("implement", 2)),
	}
	inReview := seq(loop, changeStarted(2, "b"), changeFinished(2, "c"), evalStarted("review", "r1", 2, "c"), evalFinished("review", "r1", 2, "c", "pass"))
	interrupted := ended(Errored, Interrupted)
	for name, c := range map[string]struct {
		before []Event
		cause  Event
		// next continues the resumed run and must end in status.
		next   []Event
		status string
	}{
		"before first step": {[]Event{queued()}, interrupted, []Event{changeStarted(1, "a")}, Changing},
		"during change":     {seq(loop, changeStarted(2, "b")), interrupted, []Event{changeStarted(2, "b"), changeFinished(2, "c")}, Changing},
		"after change":      {seq(loop, changeStarted(2, "b"), changeFinished(2, "c")), interrupted, []Event{evalStarted("review", "r1", 2, "c")}, Checking},
		"after last change": {[]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}, interrupted, []Event{ended(Unchecked, "")}, Unchecked},
		"after loop back":   {loop, interrupted, []Event{changeStarted(2, "b")}, Changing},
		"group incomplete": {seq(inReview, evalStarted("review", "r2", 2, "c")), interrupted,
			[]Event{evalStarted("review", "r2", 2, "c"), evalFinished("review", "r2", 2, "c", "pass"), decision("review", 2, "c", endBy("all_accepted", Accepted))}, Accepted},
		"group settled": {inReview, interrupted, []Event{decision("review", 2, "c", endBy("all_accepted", Accepted))}, Accepted},
		"evaluator error": {seq(inReview, evalStarted("review", "r2", 2, "c"), evalFinished("review", "r2", 2, "c", "error")),
			decision("review", 2, "c", endBy("any_error", Errored)), []Event{evalStarted("review", "r2", 2, "c")}, Checking},
	} {
		t.Run(name, func(t *testing.T) {
			before := replay(t, c.before...)
			events := seq(c.before, c.cause, resumed)
			want := before
			want.erroredEvaluators, want.activeEvaluator = nil, ""
			want.Status, want.V2, want.LastSeq = Queued, true, len(events)
			if got := replay(t, events...); !reflect.DeepEqual(got, want) {
				t.Fatalf("resumed %+v\nwant %+v", got, want)
			}
			if got := replay(t, seq(events, c.next...)...); got.Status != c.status {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestV2Landing(t *testing.T) {
	unchecked := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), ended(Unchecked, "")}
	accepted := []Event{
		queued(), changeStarted(1, "a"), changeFinished(1, "b"), evalStarted("test", "test", 1, "b"),
		evalFinished("test", "test", 1, "b", "pass"), decision("test", 1, "b", endBy("all_accepted", Accepted)),
	}
	request := Event{Event: LandRequested, CommitSHA: "b"}
	blocked := Event{Event: LandBlocked, Reason: StaleBranch}
	for status, events := range map[string][]Event{Unchecked: unchecked, Accepted: accepted} {
		if s := replay(t, seq(events, request)...); s.Status != Landing || s.PreLandingStatus != status {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, request, blocked)...); s.Status != status || s.PreLandingStatus != "" {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, blocked, Event{Event: UpdateConflict})...); s.Status != status {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, request, Event{Event: Merged, CommitSHA: "b", MergedSHA: "m"}, Event{Event: RunStopped})...); s.Status != Merged || s.MergedSHA != "m" {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, Event{Event: RunSuperseded, SupersededBy: "child"})...); s.Status != Cancelled || s.Reason != Superseded || s.SupersededBy != "child" {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, Event{Event: RunStopped})...); s.Status != Cancelled || s.Reason != Stopped {
			t.Errorf("%+v", s)
		}
	}
}

func TestV2Invalid(t *testing.T) {
	fresh := []Event{queued()}
	changing := seq(fresh, changeStarted(1, "a"))
	changed := seq(changing, changeFinished(1, "b"))
	checking := seq(changed, evalStarted("test", "test", 1, "b"))
	passed := seq(checking, evalFinished("test", "test", 1, "b", "pass"))
	failed := seq(checking, evalFinished("test", "test", 1, "b", "fail"))
	accepted := seq(passed, decision("test", 1, "b", endBy("all_accepted", Accepted)))
	rejected := seq(failed, decision("test", 1, "b", endBy("no_on_reject", Rejected)))
	landing := seq(accepted, Event{Event: LandRequested, CommitSHA: "b"})
	waiting := []Event{queued(), {Event: RunStarted}, {Event: GateWaiting, CommitSHA: "a"}}
	fractional := loopBack("implement", 2)
	fractional["next_round"] = 2.5
	for name, c := range map[string]struct {
		before []Event
		e      Event
	}{
		"change on wrong commit":        {fresh, changeStarted(1, "x")},
		"change without commit":         {fresh, changeStarted(1, "")},
		"change in wrong round":         {fresh, changeStarted(2, "a")},
		"change without step":           {fresh, Event{Event: ChangeStarted, Round: 1, CommitSHA: "a"}},
		"change finished without start": {fresh, changeFinished(1, "b")},
		"change finished without head":  {changing, changeFinished(1, "")},
		"change finished twice":         {changed, changeFinished(1, "c")},
		"check during change":           {changing, evalStarted("test", "test", 1, "a")},
		"step entered twice":            {changed, changeStarted(1, "b")},
		"evaluator without id":          {changed, evalStarted("test", "", 1, "b")},
		"result without id":             {checking, evalFinished("test", "", 1, "b", "pass")},
		"result for wrong commit":       {checking, evalFinished("test", "test", 1, "a", "pass")},
		"result for wrong step":         {checking, evalFinished("review", "test", 1, "b", "pass")},
		"result without start":          {passed, evalFinished("test", "lint", 1, "b", "pass")},
		"result of other evaluator":     {checking, evalFinished("test", "lint", 1, "b", "pass")},
		"result twice":                  {passed, evalFinished("test", "test", 1, "b", "pass")},
		"verdict overwritten":           {seq(failed, evalStarted("test", "test", 1, "b")), evalFinished("test", "test", 1, "b", "pass")},
		"result from before resume":     {seq(checking, ended(Errored, Interrupted), Event{Event: RunResumed}, evalStarted("test", "lint", 1, "b")), evalFinished("test", "test", 1, "b", "pass")},
		"unknown evaluator outcome":     {checking, evalFinished("test", "test", 1, "b", "maybe")},
		"decision without verdicts":     {checking, decision("test", 1, "b", endBy("all_accepted", Accepted))},
		"decision before any check":     {fresh, decision("test", 1, "a", endBy("any_error", Errored))},
		"decision on wrong commit":      {passed, decision("test", 1, "a", endBy("all_accepted", Accepted))},
		"accept despite error":          {seq(passed, evalStarted("test", "lint", 1, "b"), evalFinished("test", "lint", 1, "b", "error")), decision("test", 1, "b", endBy("all_accepted", Accepted))},
		"accept despite failure":        {failed, decision("test", 1, "b", endBy("all_accepted", Accepted))},
		"reject despite pass":           {passed, decision("test", 1, "b", endBy("no_on_reject", Rejected))},
		"unknown rule":                  {passed, decision("test", 1, "b", endBy("whatever", Accepted))},
		"rule with wrong outcome":       {passed, decision("test", 1, "b", endBy("all_accepted", Unchecked))},
		"advance changes round":         {passed, decision("test", 1, "b", advance("review", 2))},
		"advance to earlier step":       {passed, decision("test", 1, "b", advance("implement", 1))},
		"loop keeps round":              {failed, decision("test", 1, "b", loopBack("implement", 1))},
		"loop to unknown step":          {failed, decision("test", 1, "b", loopBack("review", 2))},
		"loop to itself":                {failed, decision("test", 1, "b", loopBack("test", 2))},
		"fractional round":              {failed, decision("test", 1, "b", fractional)},
		"end of queued run":             {fresh, ended(Unchecked, "")},
		"end during change":             {changing, ended(Unchecked, "")},
		"end during check":              {checking, ended(Unchecked, "")},
		"end as accepted unchecked":     {changed, ended(Accepted, "")},
		"end as rejected":               {changed, ended(Rejected, "")},
		"end without outcome":           {changed, ended("", "")},
		"resume accepted":               {accepted, Event{Event: RunResumed}},
		"resume rejected":               {rejected, Event{Event: RunResumed}},
		"resume invalid workflow":       {seq(fresh, ended(Errored, WorkflowInvalid)), Event{Event: RunResumed}},
		"land rejected":                 {rejected, Event{Event: LandRequested, CommitSHA: "b"}},
		"land wrong commit":             {accepted, Event{Event: LandRequested, CommitSHA: "a"}},
		"merge wrong commit":            {landing, Event{Event: Merged, CommitSHA: "a"}},
		"stop landing":                  {landing, Event{Event: RunStopped}},
		"supersede while checking":      {checking, Event{Event: RunSuperseded}},
		"v0.1 event in v2 run":          {changing, Event{Event: StepStarted}},
		"v0.1 start of resumed run":     {seq(changing, ended(Errored, Interrupted), Event{Event: RunResumed}), Event{Event: RunStarted}},
		"v2 event in running v0.1 run":  {[]Event{queued(), {Event: RunStarted}}, changeStarted(1, "a")},
		"resume waiting v0.1 run":       {waiting, Event{Event: RunResumed}},
	} {
		t.Run(name, func(t *testing.T) {
			s := replay(t, c.before...)
			before := s
			if err := s.Apply(c.e); err == nil {
				t.Errorf("accepted: %+v", s)
			}
			if !reflect.DeepEqual(s, before) {
				t.Errorf("state changed: %+v", s)
			}
		})
	}
}
