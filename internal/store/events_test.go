package store

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/runstate"
)

func newRunStore(t *testing.T) (*Store, string) {
	t.Helper()
	st := New(t.TempDir(), func(string) string { return "" })
	const runID = "ticket-001-run-001"
	if err := st.CreateRunDir("demo", runID); err != nil {
		t.Fatal(err)
	}
	return st, runID
}

func appendOK(t *testing.T, st *Store, runID string, e runstate.Event) runstate.State {
	t.Helper()
	e.Project, e.TicketID, e.RunID = "demo", "ticket-001", runID
	l, err := st.LockRun("demo", runID)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	_, s, err := st.AppendEvent("demo", runID, e)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestReplayChecksFrozenWorkflow(t *testing.T) {
	st, runID := newRunStore(t)
	detail := map[string]any{"evaluator": "unit", "outcome": "pass"}
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a", Detail: map[string]any{"workflow": "default"}})
	appendOK(t, st, runID, runstate.Event{Event: runstate.EvaluatorStarted, Step: "test", Round: 1, CommitSHA: "a", Detail: detail})
	appendOK(t, st, runID, runstate.Event{Event: runstate.EvaluatorFinished, Step: "test", Round: 1, CommitSHA: "a", Detail: detail})

	snapshot := func(content string) {
		t.Helper()
		if err := os.WriteFile(st.WorkflowSnapshotPath("demo", runID), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const wf = `---
schema_version: 2
name: default
steps:
  - name: test
    check:
      - {id: unit, run: ["true"]}
      - {id: lint, run: ["true"]}
---
`
	accept := runstate.Event{Event: runstate.Decision, Step: "test", Round: 1, CommitSHA: "a", Detail: map[string]any{"rule": "all_accepted", "outcome": "passed"}}
	wantUnacceptable := func(name string) {
		t.Helper()
		if _, _, err := st.AppendEvent("demo", runID, accept); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("%s: append err = %v, want ErrInvalidTransition", name, err)
		}
		events, err := st.ReadEvents("demo", runID)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := st.ReplayEvents("demo", runID, events); err != nil || s.Status != runstate.Validating {
			t.Errorf("%s: unfinished run = %+v, %v", name, s, err)
		}
		if _, err := st.ReplayEvents("demo", runID, append(events, accept)); !errors.Is(err, ErrCorruptLog) {
			t.Errorf("%s: replay err = %v, want ErrCorruptLog", name, err)
		}
	}
	wantUnacceptable("missing snapshot")
	snapshot("broken")
	wantUnacceptable("invalid snapshot")
	snapshot("---\nschema_version: 1\n---\n")
	wantUnacceptable("v0.1 snapshot")
	snapshot(wf)
	wantUnacceptable("missing evaluator")

	detail = map[string]any{"evaluator": "lint", "outcome": "pass"}
	appendOK(t, st, runID, runstate.Event{Event: runstate.EvaluatorStarted, Step: "test", Round: 1, CommitSHA: "a", Detail: detail})
	appendOK(t, st, runID, runstate.Event{Event: runstate.EvaluatorFinished, Step: "test", Round: 1, CommitSHA: "a", Detail: detail})
	if s := appendOK(t, st, runID, accept); s.Status != runstate.Passed {
		t.Fatalf("state = %+v", s)
	}
}

// changeStarted starts the first change step of a run queued at commit "a".
var changeStarted = runstate.Event{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: "a"}

func TestReplayReportsOldStateName(t *testing.T) {
	st, runID := newRunStore(t)
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a"})
	f, err := os.OpenFile(st.EventsPath("demo", runID), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"seq":2,"ts":"2026-12-01T10:00:00Z","event":"run_ended","project":"demo","ticket_id":"ticket-001","run_id":"ticket-001-run-001","reason":"interrupted","detail":{"outcome":"errored"}}` + "\n")
	f.Close()

	events, err := st.ReadEvents("demo", runID)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	_, err = st.ReplayEvents("demo", runID, events)
	if !errors.Is(err, ErrCorruptLog) || !strings.Contains(err.Error(), `old run state name "errored"`) {
		t.Fatalf("err = %v, want ErrCorruptLog naming errored", err)
	}
}

func TestAppendEventAssignsSeqAndVerifiesTransitions(t *testing.T) {
	st, runID := newRunStore(t)
	s := appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a"})
	if s.Status != runstate.Waiting {
		t.Fatalf("state = %+v", s)
	}
	appendOK(t, st, runID, changeStarted)

	_, _, err := st.AppendEvent("demo", runID, runstate.Event{Event: runstate.Merged})
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v, want ErrInvalidTransition", err)
	}
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunStopped, Reason: runstate.Stopped})
	_, _, err = st.AppendEvent("demo", runID, changeStarted)
	if !errors.Is(err, ErrRunTerminal) {
		t.Fatalf("err = %v, want ErrRunTerminal", err)
	}

	events, err := st.ReadEvents("demo", runID)
	if err != nil || len(events) != 3 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	for i, e := range events {
		if e.Seq != i+1 || e.TS.IsZero() || e.RunID != runID {
			t.Fatalf("event %d = %+v", i, e)
		}
	}
	data, _ := os.ReadFile(st.EventsPath("demo", runID))
	if strings.Count(string(data), "\n") != 3 || !strings.HasSuffix(string(data), "\n") {
		t.Fatalf("log = %q", data)
	}
}

func TestAppendEventTruncatesPartialTail(t *testing.T) {
	st, runID := newRunStore(t)
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a"})
	f, err := os.OpenFile(st.EventsPath("demo", runID), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"seq":2,"event":"run_sta`)
	f.Close()

	events, err := st.ReadEvents("demo", runID)
	if err != nil || len(events) != 1 {
		t.Fatalf("partial tail must be ignored on read: %+v, %v", events, err)
	}
	s := appendOK(t, st, runID, changeStarted)
	if s.Status != runstate.Working || s.LastSeq != 2 {
		t.Fatalf("state = %+v", s)
	}
	data, _ := os.ReadFile(st.EventsPath("demo", runID))
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 || strings.Contains(string(data), "run_sta\"") || !strings.Contains(lines[1], `"seq":2`) {
		t.Fatalf("log = %q", data)
	}
}

func TestAppendEventTruncatesPartialOnlyLine(t *testing.T) {
	st, runID := newRunStore(t)
	if err := os.WriteFile(st.EventsPath("demo", runID), []byte(`{"seq":1,"ev`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a"})
	if s.Status != runstate.Waiting || s.LastSeq != 1 {
		t.Fatalf("state = %+v", s)
	}
}

func TestReadEventsLongLines(t *testing.T) {
	st, runID := newRunStore(t)
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a",
		Detail: map[string]any{"comment": strings.Repeat("x", 200*1024)}})
	appendOK(t, st, runID, changeStarted)
	events, err := st.ReadEvents("demo", runID)
	if err != nil || len(events) != 2 || len(events[0].Detail["comment"].(string)) != 200*1024 {
		t.Fatalf("long line not read: %d events, %v", len(events), err)
	}
}

func TestReadEventsCorruptLine(t *testing.T) {
	st, runID := newRunStore(t)
	appendOK(t, st, runID, runstate.Event{Event: runstate.RunQueued, BaseSHA: "a", HeadSHA: "a"})
	f, _ := os.OpenFile(st.EventsPath("demo", runID), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("not json\n")
	f.Close()

	if _, err := st.ReadEvents("demo", runID); !errors.Is(err, ErrCorruptLog) {
		t.Fatalf("err = %v, want ErrCorruptLog", err)
	}
	l, _ := st.LockRun("demo", runID)
	defer l.Release()
	if _, _, err := st.AppendEvent("demo", runID, changeStarted); !errors.Is(err, ErrCorruptLog) {
		t.Fatalf("append err = %v, want ErrCorruptLog", err)
	}
}

func TestReadEventsMissingLog(t *testing.T) {
	st, runID := newRunStore(t)
	events, err := st.ReadEvents("demo", runID)
	if err != nil || len(events) != 0 {
		t.Fatalf("events = %v, %v", events, err)
	}
}

func TestNextRunIDNeverReuses(t *testing.T) {
	st := New(t.TempDir(), func(string) string { return "" })
	if id, err := st.NextRunID("demo", "ticket-001"); err != nil || id != "ticket-001-run-001" {
		t.Fatalf("id = %q, %v", id, err)
	}
	for _, id := range []string{"ticket-001-run-001", "ticket-001-run-002", "ticket-002-run-007", "ticket-010-run-001"} {
		if err := st.CreateRunDir("demo", id); err != nil {
			t.Fatal(err)
		}
	}
	if id, _ := st.NextRunID("demo", "ticket-001"); id != "ticket-001-run-003" {
		t.Fatalf("id = %q", id)
	}
	if id, _ := st.NextRunID("demo", "ticket-002"); id != "ticket-002-run-008" {
		t.Fatalf("id = %q", id)
	}
	ids, err := st.ListRunIDs("demo")
	if err != nil || strings.Join(ids, ",") != "ticket-001-run-001,ticket-001-run-002,ticket-002-run-007,ticket-010-run-001" {
		t.Fatalf("ids = %v, %v", ids, err)
	}
	if TicketOfRun("ticket-010-run-001") != "ticket-010" {
		t.Fatal("TicketOfRun")
	}
}
