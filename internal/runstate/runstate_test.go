package runstate

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTerminal(t *testing.T) {
	for _, c := range []struct{ from, event, status, reason string }{
		{Waiting, RunStopped, Cancelled, Stopped}, {Working, RunStopped, Cancelled, Stopped},
		{Failed, RunStopped, Cancelled, Stopped}, {Passed, RunSuperseded, Cancelled, Superseded},
	} {
		checkTerminal(t, c.from, c.event, c.status, c.reason)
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
	for _, c := range [][2]string{{"", RunStopped}, {Waiting, RunQueued}, {Merging, RunStopped}, {Working, Merged}, {Failed, LandRequested}, {Working, "unknown"}} {
		s := State{Status: c[0], HeadSHA: "a"}
		before := s
		if err := s.Apply(Event{Event: c[1], CommitSHA: "b", Reason: "bad"}); err == nil || !reflect.DeepEqual(s, before) {
			t.Error(c)
		}
	}
}

func TestEnvelope(t *testing.T) {
	data, err := json.Marshal(Event{Seq: 1, Event: RunQueued})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), `":`) != 6 || !strings.Contains(string(data), `"event":"run_queued"`) {
		t.Error(string(data))
	}
}
