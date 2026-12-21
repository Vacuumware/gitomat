package runstate

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReplay(t *testing.T) {
	events := []Event{{Event: RunQueued, BaseSHA: "a", HeadSHA: "a"}, {Event: RunStarted}, {Event: StepStarted, Step: "write"}, {Event: StepFailed}, {Event: LoopBack, Round: 2}, {Event: StepFinished, HeadSHA: "b"}, {Event: ReviewVerdict}, {Event: CheckFailed}, {Event: CheckPassed}, {Event: GateWaiting, CommitSHA: "b"}, {Event: UpdateConflict}, {Event: LandBlocked}, {Event: LandRequested}, {Event: LandBlocked}, {Event: LandRequested}, {Event: Merged, MergedSHA: "c"}, {Event: RunStopped}}
	want := []string{Queued, Running, Running, Running, Running, Running, Running, Running, Running, WaitingGate, WaitingGate, WaitingGate, Landing, WaitingGate, Landing, Merged, Merged}
	for i := range events {
		events[i].Seq = i + 1
		s, err := Replay(events[:i+1])
		if err != nil || s.Status != want[i] {
			t.Fatalf("%d: %+v %v", i, s, err)
		}
		if i == len(events)-1 && (s.LastSeq != 16 || s.BaseSHA != "a" || s.HeadSHA != "b" || s.CandidateSHA != "b" || s.MergedSHA != "c" || s.Round != 2) {
			t.Error(s)
		}
	}
}

func TestTerminal(t *testing.T) {
	for _, c := range []struct{ from, event, status, reason string }{
		{Queued, RunStopped, Cancelled, Stopped}, {Running, RunStopped, Cancelled, Stopped}, {WaitingGate, RunStopped, Cancelled, Stopped}, {WaitingGate, RunSuperseded, Cancelled, Superseded}, {Queued, RunFailed, Failed, WorkflowInvalid}, {Running, RunInterrupted, Failed, Interrupted},
	} {
		checkTerminal(t, c.from, c.event, c.status, c.reason)
	}
	for _, reason := range []string{WorkflowInvalid, ProtectedPath, CheckFailed, RoundsExhausted, InvalidVerdict, ReadonlyViolation, Timeout, RunnerError, AncestryViolation, Interrupted} {
		checkTerminal(t, Running, RunFailed, Failed, reason)
	}
}

func checkTerminal(t *testing.T, from, event, status, reason string) {
	t.Helper()
	s := State{Status: from}
	e := Event{Event: event, Reason: reason}
	if event == RunSuperseded {
		e.SupersededBy = "child"
	}
	if err := s.Apply(e); err != nil || s.Status != status || s.Reason != reason || s.SupersededBy != e.SupersededBy {
		t.Fatal(e, s, err)
	}
	before := s
	if err := s.Apply(Event{Event: Merged, MergedSHA: "x"}); err != nil || !reflect.DeepEqual(s, before) {
		t.Error(s, err)
	}
}

func TestInvalid(t *testing.T) {
	for _, c := range [][2]string{{"", RunStarted}, {Queued, RunFailed}, {Running, RunFailed}, {Landing, RunStopped}, {Running, Merged}, {WaitingGate, GateWaiting}, {Running, GateWaiting}, {WaitingGate, LandRequested}, {Running, "unknown"}} {
		s := State{Status: c[0], HeadSHA: "a"}
		if s.Status == WaitingGate {
			s.CandidateSHA = "a"
		}
		before := s
		if err := s.Apply(Event{Event: c[1], CommitSHA: "b", Reason: "bad"}); err == nil || !reflect.DeepEqual(s, before) {
			t.Error(c)
		}
	}
}

func TestEnvelope(t *testing.T) {
	data, err := json.Marshal(Event{Seq: 1, Event: RunStarted})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), `":`) != 6 || !strings.Contains(string(data), `"event":"run_started"`) {
		t.Error(string(data))
	}
}
