package runstate

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

func TestPredicates(t *testing.T) {
	// want is whether the run is executing, busy, and final.
	for _, c := range []struct {
		status string
		want   [3]bool
	}{
		{"", [3]bool{}},
		{Waiting, [3]bool{false, true, false}},
		{Working, [3]bool{true, true, false}},
		{Validating, [3]bool{true, true, false}},
		{Merging, [3]bool{false, true, false}},
		{Passed, [3]bool{}},
		{Failed, [3]bool{}},
		{Unvalidated, [3]bool{}},
		{Error, [3]bool{}},
		{Merged, [3]bool{false, false, true}},
		{Cancelled, [3]bool{false, false, true}},
	} {
		s := State{Status: c.status}
		if got := [3]bool{s.Executing(), s.Busy(), s.Final()}; got != c.want {
			t.Errorf("%q: %v", c.status, got)
		}
	}
}

func TestStateNames(t *testing.T) {
	got := []string{Waiting, Working, Validating, Merging, Passed, Failed, Unvalidated, Error, Merged, Cancelled}
	want := []string{"waiting", "working", "validating", "merging", "passed", "failed", "unvalidated", "error", "merged", "cancelled"}
	if !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// A log that still holds an old state name is unreadable, and the error names
// the word. Nothing translates it.
func TestRetiredStateNames(t *testing.T) {
	checkOnly := &workflow.Workflow{Name: "default", Steps: []workflow.Step{{Name: "test", Check: []workflow.Evaluator{{ID: "test"}}}}}
	changeOnly := &workflow.Workflow{Name: "default", Steps: []workflow.Step{{Name: "implement", Change: &workflow.Change{}}}}
	check := []Event{queued(), evalStarted("test", "test", 1, "a"), evalFinished("test", "test", 1, "a", "pass")}
	failed := []Event{queued(), evalStarted("test", "test", 1, "a"), evalFinished("test", "test", 1, "a", "fail")}
	for _, c := range []struct {
		events []Event
		wf     *workflow.Workflow
		old    string
	}{
		{seq(check, decision("test", 1, "a", endBy("all_accepted", "accepted"))), checkOnly, "accepted"},
		{seq(failed, decision("test", 1, "a", endBy("no_on_reject", "rejected"))), checkOnly, "rejected"},
		{[]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), ended("unchecked", "")}, changeOnly, "unchecked"},
		{[]Event{queued(), ended("errored", Interrupted)}, changeOnly, "errored"},
	} {
		for i := range c.events {
			c.events[i].Seq = i + 1
		}
		_, plain := Replay(c.events)
		_, checked := ReplayWithWorkflow(c.events, c.wf)
		for _, err := range []error{plain, checked} {
			if err == nil || !strings.Contains(err.Error(), `old run state name "`+c.old+`"`) {
				t.Errorf("%s: %v", c.old, err)
			}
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

func TestCursor(t *testing.T) {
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
		{first, cursor{Waiting, "", "a", "", "please revise", 0, 1, 0}},
		{changeStarted(1, "a"), cursor{Working, "implement", "a", "", "please revise", 0, 1, 0}},
		{changeFinished(1, "b"), cursor{Working, "implement", "b", "", "", 1, 1, 0}},
		{evalStarted("test", "test", 1, "b"), cursor{Validating, "test", "b", "", "", 1, 1, 0}},
		{evalFinished("test", "test", 1, "b", "pass"), cursor{Validating, "test", "b", "", "", 1, 1, 1}},
		{decision("test", 1, "b", advance("review", 1)), cursor{Validating, "review", "b", "b", "", 2, 1, 0}},
		{evalStarted("review", "r1", 1, "b"), cursor{Validating, "review", "b", "b", "", 2, 1, 0}},
		{evalFinished("review", "r1", 1, "b", "pass"), cursor{Validating, "review", "b", "b", "", 2, 1, 1}},
		{evalStarted("review", "r2", 1, "b"), cursor{Validating, "review", "b", "b", "", 2, 1, 1}},
		{evalFinished("review", "r2", 1, "b", "fail"), cursor{Validating, "review", "b", "b", "", 2, 1, 2}},
		{decision("review", 1, "b", loopBack("implement", 2)), cursor{Validating, "implement", "b", "b", "fix it", 0, 2, 0}},
		{changeStarted(2, "b"), cursor{Working, "implement", "b", "b", "fix it", 0, 2, 0}},
		{changeFinished(2, "c"), cursor{Working, "implement", "c", "b", "", 1, 2, 0}},
		{evalStarted("test", "test", 2, "c"), cursor{Validating, "test", "c", "b", "", 1, 2, 0}},
		{evalFinished("test", "test", 2, "c", "pass"), cursor{Validating, "test", "c", "b", "", 1, 2, 1}},
		{decision("test", 2, "c", advance("review", 2)), cursor{Validating, "review", "c", "c", "", 2, 2, 0}},
		{evalStarted("review", "r1", 2, "c"), cursor{Validating, "review", "c", "c", "", 2, 2, 0}},
		{evalFinished("review", "r1", 2, "c", "pass"), cursor{Validating, "review", "c", "c", "", 2, 2, 1}},
		{decision("review", 2, "c", endBy("all_accepted", Passed)), cursor{Passed, "review", "c", "c", "", 3, 2, 0}},
	} {
		events = append(events, c.e)
		s := replay(t, events...)
		got := cursor{s.Status, s.Step, s.HeadSHA, s.AcceptedSHA, s.PendingFeedback, s.StepIndex, s.Round, len(s.CompletedVerdicts)}
		if got != c.want || s.BaseSHA != "a" || s.LastSeq != len(events) {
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
	pass := decision("review", 1, "b", endBy("all_accepted", Passed))
	for name, c := range map[string]struct {
		events []Event
		// status is empty if the workflow rules the log out.
		status string
	}{
		"complete":          {seq(r1("pass"), evalStarted("review", "r2", 1, "b"), evalFinished("review", "r2", 1, "b", "pass"), pass), Passed},
		"any error":         {seq(r1("error"), decision("review", 1, "b", endBy("any_error", Error))), Error},
		"passed without r2": {seq(r1("pass"), pass), ""},
		"failed without r2": {seq(r1("fail"), decision("review", 1, "b", endBy("no_on_reject", Failed))), ""},
		"unknown step": {seq(changed, evalStarted("other", "r1", 1, "b"), evalFinished("other", "r1", 1, "b", "pass"),
			decision("other", 1, "b", endBy("all_accepted", Passed))), ""},
		"unvalidated before review": {seq(changed, ended(Unvalidated, "")), ""},
		"error before review":       {seq(changed, ended(Error, Interrupted)), Error},
		"review replayed as change": {seq(changed, Event{Event: ChangeStarted, Step: "review", Round: 1, CommitSHA: "b"},
			Event{Event: ChangeFinished, Step: "review", Round: 1, HeadSHA: "b"}, ended(Unvalidated, "")), ""},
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
		"passed after every step":      {seq(polish(accepted, "b"), ended(Passed, "")), Passed},
		"unvalidated after every step": {seq(polish(accepted, "c"), ended(Unvalidated, "")), Unvalidated},
		"passed before review":         {seq(tested, decision("test", 1, "b", endBy("all_accepted", Passed))), ""},
		"passed before polish":         {seq(reviewed, decision("review", 1, "b", endBy("all_accepted", Passed))), ""},
		"review skipped":               {seq(tested, decision("test", 1, "b", advance("polish", 1))), ""},
		"budget exhausted":             {seq(failedTwice, decision("test", 2, "b", endBy("budget_exhausted", Failed))), Failed},
		"loop back over budget":        {seq(failedTwice, decision("test", 2, "b", loopBack("implement", 3))), ""},
		"failed within budget":         {seq(failed, decision("test", 1, "b", endBy("no_on_reject", Failed))), ""},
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
		"passed by decision": {seq(passed, decision("test", 1, "a", endBy("all_accepted", Passed))), ""},
		"passed at the end":  {seq(advanced, changeFinished(1, "a"), ended(Passed, "")), ""},
		"unvalidated":        {[]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), ended(Unvalidated, "")}, ""},
		"resumed":            {seq(advanced, ended(Error, Interrupted), Event{Event: RunResumed}), Waiting},
		"invalid workflow":   {[]Event{queued(), ended(Error, WorkflowInvalid)}, Error},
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

func TestEndings(t *testing.T) {
	change := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}
	check := []Event{queued(), evalStarted("test", "test", 1, "a")}
	accepted := seq(check, evalFinished("test", "test", 1, "a", "pass"), decision("test", 1, "a", advance("implement", 1)), changeStarted(1, "a"))
	for name, c := range map[string]struct {
		events         []Event
		status, reason string
	}{
		"no check":           {seq(change, ended(Unvalidated, "")), Unvalidated, ""},
		"passed, no edit":    {seq(accepted, changeFinished(1, "a"), ended(Passed, "")), Passed, ""},
		"edit after passing": {seq(accepted, changeFinished(1, "b"), ended(Unvalidated, "")), Unvalidated, ""},
		"change error":       {[]Event{queued(), changeStarted(1, "a"), ended(Error, ProtectedPath)}, Error, ProtectedPath},
		"invalid workflow":   {[]Event{queued(), ended(Error, WorkflowInvalid)}, Error, WorkflowInvalid},
		"interrupted check":  {seq(check, ended(Error, Interrupted)), Error, Interrupted},
		"any_error":          {seq(check, evalFinished("test", "test", 1, "a", "error"), decision("test", 1, "a", endBy("any_error", Error))), Error, ""},
		"no_on_reject":       {seq(check, evalFinished("test", "test", 1, "a", "fail"), decision("test", 1, "a", endBy("no_on_reject", Failed))), Failed, ""},
		"budget_exhausted":   {seq(check, evalFinished("test", "test", 1, "a", "fail"), decision("test", 1, "a", endBy("budget_exhausted", Failed))), Failed, ""},
		"stopped waiting":    {[]Event{queued(), {Event: RunStopped}}, Cancelled, Stopped},
		"stopped working":    {[]Event{queued(), changeStarted(1, "a"), {Event: RunStopped}}, Cancelled, Stopped},
		"stopped validating": {seq(check, Event{Event: RunStopped}), Cancelled, Stopped},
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
	interrupted := ended(Error, Interrupted)
	for name, c := range map[string]struct {
		before []Event
		cause  Event
		// next continues the resumed run and must end in status.
		next   []Event
		status string
	}{
		"before first step": {[]Event{queued()}, interrupted, []Event{changeStarted(1, "a")}, Working},
		"during change":     {seq(loop, changeStarted(2, "b")), interrupted, []Event{changeStarted(2, "b"), changeFinished(2, "c")}, Working},
		"after change":      {seq(loop, changeStarted(2, "b"), changeFinished(2, "c")), interrupted, []Event{evalStarted("review", "r1", 2, "c")}, Validating},
		"after last change": {[]Event{queued(), changeStarted(1, "a"), changeFinished(1, "b")}, interrupted, []Event{ended(Unvalidated, "")}, Unvalidated},
		"after loop back":   {loop, interrupted, []Event{changeStarted(2, "b")}, Working},
		"group incomplete": {seq(inReview, evalStarted("review", "r2", 2, "c")), interrupted,
			[]Event{evalStarted("review", "r2", 2, "c"), evalFinished("review", "r2", 2, "c", "pass"), decision("review", 2, "c", endBy("all_accepted", Passed))}, Passed},
		"group settled": {inReview, interrupted, []Event{decision("review", 2, "c", endBy("all_accepted", Passed))}, Passed},
		"evaluator error": {seq(inReview, evalStarted("review", "r2", 2, "c"), evalFinished("review", "r2", 2, "c", "error")),
			decision("review", 2, "c", endBy("any_error", Error)), []Event{evalStarted("review", "r2", 2, "c")}, Validating},
	} {
		t.Run(name, func(t *testing.T) {
			before := replay(t, c.before...)
			events := seq(c.before, c.cause, resumed)
			want := before
			want.erroredEvaluators, want.activeEvaluator = nil, ""
			want.Status, want.LastSeq = Waiting, len(events)
			if got := replay(t, events...); !reflect.DeepEqual(got, want) {
				t.Fatalf("resumed %+v\nwant %+v", got, want)
			}
			if got := replay(t, seq(events, c.next...)...); got.Status != c.status {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestMerging(t *testing.T) {
	unvalidated := []Event{queued(), changeStarted(1, "a"), changeFinished(1, "b"), ended(Unvalidated, "")}
	passed := []Event{
		queued(), changeStarted(1, "a"), changeFinished(1, "b"), evalStarted("test", "test", 1, "b"),
		evalFinished("test", "test", 1, "b", "pass"), decision("test", 1, "b", endBy("all_accepted", Passed)),
	}
	request := Event{Event: LandRequested, CommitSHA: "b"}
	blocked := Event{Event: LandBlocked, Reason: StaleBranch}
	for status, events := range map[string][]Event{Unvalidated: unvalidated, Passed: passed} {
		if s := replay(t, seq(events, request)...); s.Status != Merging || s.PreMergingStatus != status {
			t.Errorf("%+v", s)
		}
		if s := replay(t, seq(events, request, blocked)...); s.Status != status || s.PreMergingStatus != "" {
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

func TestInvalidEvents(t *testing.T) {
	fresh := []Event{queued()}
	working := seq(fresh, changeStarted(1, "a"))
	changed := seq(working, changeFinished(1, "b"))
	validating := seq(changed, evalStarted("test", "test", 1, "b"))
	passed := seq(validating, evalFinished("test", "test", 1, "b", "pass"))
	failed := seq(validating, evalFinished("test", "test", 1, "b", "fail"))
	passedRun := seq(passed, decision("test", 1, "b", endBy("all_accepted", Passed)))
	failedRun := seq(failed, decision("test", 1, "b", endBy("no_on_reject", Failed)))
	merging := seq(passedRun, Event{Event: LandRequested, CommitSHA: "b"})
	fractional := loopBack("implement", 2)
	fractional["next_round"] = 2.5
	for name, c := range map[string]struct {
		before []Event
		e      Event
	}{
		"run_queued twice":              {fresh, queued()},
		"change on wrong commit":        {fresh, changeStarted(1, "x")},
		"change without commit":         {fresh, changeStarted(1, "")},
		"change in wrong round":         {fresh, changeStarted(2, "a")},
		"change without step":           {fresh, Event{Event: ChangeStarted, Round: 1, CommitSHA: "a"}},
		"change finished without start": {fresh, changeFinished(1, "b")},
		"change finished without head":  {working, changeFinished(1, "")},
		"change finished twice":         {changed, changeFinished(1, "c")},
		"check during change":           {working, evalStarted("test", "test", 1, "a")},
		"step entered twice":            {changed, changeStarted(1, "b")},
		"evaluator without id":          {changed, evalStarted("test", "", 1, "b")},
		"result without id":             {validating, evalFinished("test", "", 1, "b", "pass")},
		"result for wrong commit":       {validating, evalFinished("test", "test", 1, "a", "pass")},
		"result for wrong step":         {validating, evalFinished("review", "test", 1, "b", "pass")},
		"result without start":          {passed, evalFinished("test", "lint", 1, "b", "pass")},
		"result of other evaluator":     {validating, evalFinished("test", "lint", 1, "b", "pass")},
		"result twice":                  {passed, evalFinished("test", "test", 1, "b", "pass")},
		"verdict overwritten":           {seq(failed, evalStarted("test", "test", 1, "b")), evalFinished("test", "test", 1, "b", "pass")},
		"result from before resume":     {seq(validating, ended(Error, Interrupted), Event{Event: RunResumed}, evalStarted("test", "lint", 1, "b")), evalFinished("test", "test", 1, "b", "pass")},
		"unknown evaluator outcome":     {validating, evalFinished("test", "test", 1, "b", "maybe")},
		"decision without verdicts":     {validating, decision("test", 1, "b", endBy("all_accepted", Passed))},
		"decision before any check":     {fresh, decision("test", 1, "a", endBy("any_error", Error))},
		"decision on wrong commit":      {passed, decision("test", 1, "a", endBy("all_accepted", Passed))},
		"pass despite error":            {seq(passed, evalStarted("test", "lint", 1, "b"), evalFinished("test", "lint", 1, "b", "error")), decision("test", 1, "b", endBy("all_accepted", Passed))},
		"pass despite failure":          {failed, decision("test", 1, "b", endBy("all_accepted", Passed))},
		"fail despite pass":             {passed, decision("test", 1, "b", endBy("no_on_reject", Failed))},
		"unknown rule":                  {passed, decision("test", 1, "b", endBy("whatever", Passed))},
		"rule with wrong outcome":       {passed, decision("test", 1, "b", endBy("all_accepted", Unvalidated))},
		"advance changes round":         {passed, decision("test", 1, "b", advance("review", 2))},
		"advance to earlier step":       {passed, decision("test", 1, "b", advance("implement", 1))},
		"loop keeps round":              {failed, decision("test", 1, "b", loopBack("implement", 1))},
		"loop to unknown step":          {failed, decision("test", 1, "b", loopBack("review", 2))},
		"loop to itself":                {failed, decision("test", 1, "b", loopBack("test", 2))},
		"fractional round":              {failed, decision("test", 1, "b", fractional)},
		"end of waiting run":            {fresh, ended(Unvalidated, "")},
		"end during change":             {working, ended(Unvalidated, "")},
		"end during check":              {validating, ended(Unvalidated, "")},
		"end as passed unvalidated":     {changed, ended(Passed, "")},
		"end as failed":                 {changed, ended(Failed, "")},
		"end without outcome":           {changed, ended("", "")},
		"end with old state name":       {changed, ended("unchecked", "")},
		"resume passed":                 {passedRun, Event{Event: RunResumed}},
		"resume failed":                 {failedRun, Event{Event: RunResumed}},
		"resume invalid workflow":       {seq(fresh, ended(Error, WorkflowInvalid)), Event{Event: RunResumed}},
		"merge failed":                  {failedRun, Event{Event: LandRequested, CommitSHA: "b"}},
		"merge wrong commit":            {passedRun, Event{Event: LandRequested, CommitSHA: "a"}},
		"merged wrong commit":           {merging, Event{Event: Merged, CommitSHA: "a"}},
		"stop merging":                  {merging, Event{Event: RunStopped}},
		"supersede while validating":    {validating, Event{Event: RunSuperseded}},
		"unknown event":                 {working, Event{Event: "step_started"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := replay(t, c.before...)
			before := s
			if err := s.Apply(c.e); err == nil {
				t.Errorf("applied: %+v", s)
			}
			if !reflect.DeepEqual(s, before) {
				t.Errorf("state changed: %+v", s)
			}
		})
	}
}
