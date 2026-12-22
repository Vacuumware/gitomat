package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/workflow"
)

var (
	// ErrCorruptLog matches a CorruptLogError.
	ErrCorruptLog = errors.New("corrupt run log")
	// ErrRunTerminal is returned by AppendEvent for a run in a terminal state.
	ErrRunTerminal = errors.New("run is in a terminal state")
	// ErrInvalidTransition is returned by AppendEvent when the event is not a
	// valid transition from the run's current state.
	ErrInvalidTransition = errors.New("invalid run state transition")
)

// CorruptLogError reports a complete events.jsonl line that is not a valid
// event, or a log whose events do not replay. Such a log is never skipped.
type CorruptLogError struct {
	Path string
	Line int
	Err  error
}

func (e *CorruptLogError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s: line %d: %v", e.Path, e.Line, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Path, e.Err)
}

func (e *CorruptLogError) Is(target error) bool { return target == ErrCorruptLog }

// ReadEvents returns the events of a run. A missing events.jsonl yields no
// events, and a trailing partial line without "\n" (an interrupted append) is
// ignored. Lines are read without a length cap.
func (s *Store) ReadEvents(project, runID string) ([]runstate.Event, error) {
	path := s.EventsPath(project, runID)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return decodeEvents(path, f)
}

func decodeEvents(path string, r io.Reader) ([]runstate.Event, error) {
	br := bufio.NewReader(r)
	var events []runstate.Event
	for n := 1; ; n++ {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return events, nil
		}
		if err != nil {
			return nil, err
		}
		var e runstate.Event
		d := json.NewDecoder(bytes.NewReader(line))
		if err := d.Decode(&e); err != nil {
			return nil, &CorruptLogError{Path: path, Line: n, Err: err}
		}
		if _, err := d.Token(); !errors.Is(err, io.EOF) {
			return nil, &CorruptLogError{Path: path, Line: n, Err: errors.New("trailing data after event")}
		}
		if e.Event == "" || e.Seq != len(events)+1 {
			return nil, &CorruptLogError{Path: path, Line: n, Err: fmt.Errorf("missing event or out-of-order seq %d", e.Seq)}
		}
		events = append(events, e)
	}
}

// ReplayEvents replays events into a run state and checks them against the
// run's frozen workflow, reporting a log that does not replay as corrupt.
func (s *Store) ReplayEvents(project, runID string, events []runstate.Event) (runstate.State, error) {
	wf, err := s.FrozenWorkflow(project, runID, events)
	if err != nil {
		return runstate.State{}, err
	}
	return s.replay(project, runID, events, wf)
}

func (s *Store) replay(project, runID string, events []runstate.Event, wf *workflow.Workflow) (runstate.State, error) {
	st, err := runstate.ReplayWithWorkflow(events, wf)
	if err != nil {
		return runstate.State{}, &CorruptLogError{Path: s.EventsPath(project, runID), Err: err}
	}
	return st, nil
}

// FrozenWorkflow returns the workflow a run was queued with, or nil if there is
// no valid v2 snapshot. That is not an error here, because v0.1 runs are
// history and the daemon has to load a queued run with a broken snapshot to end
// it. Replay rejects accepted and unchecked runs that have no workflow.
func (s *Store) FrozenWorkflow(project, runID string, events []runstate.Event) (*workflow.Workflow, error) {
	if len(events) == 0 {
		return nil, nil
	}
	data, err := os.ReadFile(s.WorkflowSnapshotPath(project, runID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	name, _ := events[0].Detail["workflow"].(string)
	wf, err := workflow.Parse(name+".md", data)
	if err != nil {
		return nil, nil
	}
	return &wf, nil
}

// AppendEvent appends e to the run's events.jsonl using the locked append
// protocol (spec §2.6). The caller must hold the run's run.lock. A partial
// tail left by a crash is truncated first; the log is then replayed, e gets
// seq = last seq + 1 (and the current time if TS is zero), and the new state
// is verified before the line is written with a single write and fsynced.
func (s *Store) AppendEvent(project, runID string, e runstate.Event) (runstate.Event, runstate.State, error) {
	path := s.EventsPath(project, runID)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return e, runstate.State{}, err
	}
	defer f.Close()

	size, err := truncatePartialTail(f)
	if err != nil {
		return e, runstate.State{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return e, runstate.State{}, err
	}
	events, err := decodeEvents(path, f)
	if err != nil {
		return e, runstate.State{}, err
	}
	wf, err := s.FrozenWorkflow(project, runID, events)
	if err != nil {
		return e, runstate.State{}, err
	}
	state, err := s.replay(project, runID, events, wf)
	if err != nil {
		return e, runstate.State{}, err
	}
	if state.Final() {
		return e, state, fmt.Errorf("%s is %s: %w", ids.Ref{Project: project, ID: runID}.Handle(), state.Status, ErrRunTerminal)
	}

	e.Seq = len(events) + 1
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	next := state
	if err := next.ApplyWithWorkflow(e, wf); err != nil {
		return e, state, fmt.Errorf("%s: %v: %w", ids.Ref{Project: project, ID: runID}.Handle(), err, ErrInvalidTransition)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return e, state, err
	}
	line = append(line, '\n')
	if _, err := f.WriteAt(line, size); err != nil {
		return e, state, err
	}
	if err := f.Sync(); err != nil {
		return e, state, err
	}
	if size == 0 {
		if err := syncDir(s.RunDir(project, runID)); err != nil {
			return e, state, err
		}
	}
	return e, next, nil
}

// truncatePartialTail cuts a file that does not end in "\n" back to its last
// "\n" (or to empty) and fsyncs it. It returns the resulting size.
func truncatePartialTail(f *os.File) (int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := fi.Size()
	if size == 0 {
		return 0, nil
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, size-1); err != nil {
		return 0, err
	}
	if last[0] == '\n' {
		return size, nil
	}
	keep, err := lastNewlineEnd(f, size)
	if err != nil {
		return 0, err
	}
	if err := f.Truncate(keep); err != nil {
		return 0, err
	}
	return keep, f.Sync()
}

// lastNewlineEnd returns the offset just past the last "\n" before size, or 0.
func lastNewlineEnd(f *os.File, size int64) (int64, error) {
	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	for end := size; end > 0; {
		start := max(end-chunk, 0)
		b := buf[:end-start]
		if _, err := f.ReadAt(b, start); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return 0, nil
}
