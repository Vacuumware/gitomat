package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// notifyOn configures a hook that appends its stdin to the returned file.
func (f *runFixture) notifyOn(states ...string) (out string) {
	f.t.Helper()
	out = filepath.Join(f.t.TempDir(), "events")
	f.setNotify(store.Notify{Command: []string{"sh", "-c", `cat >> "$1"`, "sh", out}, On: states})
	return out
}

func (f *runFixture) setNotify(n store.Notify) {
	f.t.Helper()
	f.setConfig(func(c *store.Config) { c.Notify = n })
}

// syncBuffer is a daemon log that tests read while notifications write it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// watcher starts a daemon that polls only when poll is called. poll returns
// once the runs it claimed have stopped and its notifications have been sent.
func (f *runFixture) watcher(runners map[string]runner.Runner) (log *syncBuffer, poll func()) {
	f.t.Helper()
	log = &syncBuffer{}
	d, err := StartDaemon(context.Background(), f.st, f.getenv, DaemonOptions{Runners: runners, Log: log})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { d.Close() })
	return log, func() {
		var wg sync.WaitGroup
		d.schedule(context.Background(), &wg)
		wg.Wait()
		d.notifier.wait()
	}
}

// liveDaemon is startDaemon with a log.
func (f *runFixture) liveDaemon(runners map[string]runner.Runner) *syncBuffer {
	f.t.Helper()
	log := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	d, err := StartDaemon(ctx, f.st, f.getenv, DaemonOptions{Runners: runners, PollInterval: 10 * time.Millisecond, Log: log})
	if err != nil {
		f.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Run(ctx)
	}()
	f.t.Cleanup(func() {
		cancel()
		<-done
		d.Close()
	})
	return log
}

// notified returns the payloads the hook of notifyOn received, one per line.
func notified(t *testing.T, out string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var events []map[string]any
	for line := range strings.Lines(string(data)) {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil || !strings.HasSuffix(line, "\n") {
			t.Fatalf("payload %q: %v", line, err)
		}
		events = append(events, e)
	}
	return events
}

func notifiedStates(t *testing.T, out string) []string {
	t.Helper()
	var states []string
	for _, e := range notified(t, out) {
		states = append(states, e["handle"].(string)+" "+e["state"].(string)+" "+e["reason"].(string))
	}
	return states
}

// wantNotifiedOnce waits until the hook has received want, then checks that
// later polls of a live daemon send nothing more.
func wantNotifiedOnce(t *testing.T, out string, want ...string) {
	t.Helper()
	eventually(t, "notifications", func() bool { return len(notified(t, out)) >= len(want) })
	time.Sleep(100 * time.Millisecond)
	if got := notifiedStates(t, out); !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
	}
}

// payload is the notification for the run entering its current state with
// its last event.
func payload(r *run) map[string]any {
	return map[string]any{
		"schema_version": 1.0, "ts": lastOf(r).TS.UTC().Format(time.RFC3339Nano),
		"project": "demo", "ticket_id": r.ticketID(), "run_id": r.id, "handle": r.handle(),
		"title": "Add feature", "workflow": "default", "state": r.state.Status, "reason": r.state.Reason,
		"base_sha": r.state.BaseSHA, "head_sha": r.state.HeadSHA,
	}
}

func wantPayload(t *testing.T, out string, r *run) {
	t.Helper()
	if got, want := notified(t, out), payload(r); len(got) != 1 || !maps.Equal(got[0], want) {
		t.Fatalf("payloads = %v\nwant one %v", got, want)
	}
}

func TestNotifyDaemonOutcomes(t *testing.T) {
	t.Parallel()
	changeOnly := `---
schema_version: 2
name: default
steps:
  - name: edit
    change: {runner: codex}
---
## edit
Edit.
`
	feature := func(t *testing.T) map[string]runner.Runner {
		return fakes(writes(t, "feature.txt", "x\n"), say(passVerdict))
	}
	cases := map[string]struct {
		workflow string
		runners  func(t *testing.T) map[string]runner.Runner
		prepare  func(f *runFixture)
		want     string
	}{
		"accepted": {workflow: workflowWithCmd(`["true"]`), want: runstate.Accepted, runners: feature},
		"rejected": {workflow: workflowWithCmd(`["false"]`), want: runstate.Rejected, runners: feature},
		"unchecked": {workflow: changeOnly, want: runstate.Unchecked,
			runners: func(t *testing.T) map[string]runner.Runner { return fakes(writes(t, "ok", "yes"), nil) }},
		"errored": {workflow: workflowWithCmd(`["true"]`), want: runstate.Errored, runners: feature,
			prepare: func(f *runFixture) {
				if err := os.WriteFile(f.st.WorkflowSnapshotPath("demo", testRun), []byte("broken"), 0o644); err != nil {
					f.t.Fatal(err)
				}
			}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, tc.workflow)
			out := f.notifyOn()
			f.runNew("ticket-001")
			if tc.prepare != nil {
				tc.prepare(f)
			}
			f.liveDaemon(tc.runners(t))
			r := f.waitSettled(testRun)
			if r.state.Status != tc.want {
				t.Fatalf("status = %s, want %s", r.state.Status, tc.want)
			}
			wantNotifiedOnce(t, out, "demo/001-001 "+r.state.Status+" "+r.state.Reason)
			wantPayload(t, out, r)
		})
	}
}

func TestNotifyOperatorTransitions(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		act  func(f *runFixture, head string) error
		want string
	}{
		"merge": {func(f *runFixture, head string) error { _, err := f.approve(testRun, head); return err }, "demo/001-001 merged "},
		"stop":  {func(f *runFixture, _ string) error { _, err := f.stop(testRun); return err }, "demo/001-001 cancelled stopped"},
		"revise": {func(f *runFixture, head string) error { _, err := f.revise(testRun, head, "More."); return err },
			"demo/001-001 cancelled superseded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, head := waitingFixture(t)
			out := f.notifyOn(runstate.Merged, runstate.Cancelled)
			_, poll := f.watcher(fakes(say(""), say(passVerdict)))
			if err := tc.act(f, head); err != nil {
				t.Fatal(err)
			}
			if got := notified(t, out); len(got) != 0 {
				t.Fatalf("the action notified %v itself", got)
			}
			poll()
			poll()
			if got := notifiedStates(t, out); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("notified %q, want %q", got, tc.want)
			}
			wantPayload(t, out, f.load(testRun))
		})
	}
}

func TestNotifyStartupSnapshotIsHistory(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	if _, err := f.approve(testRun, head); err != nil {
		t.Fatal(err)
	}
	f.newTicket("Add feature")
	if _, err := f.stop(f.runNew("ticket-002")); err != nil {
		t.Fatal(err)
	}
	f.newTicket("Add feature")
	accepted := f.runNew("ticket-003")
	head = f.candidate(accepted, map[string]string{"other.txt": "other\n"})
	f.newTicket("Add feature")
	interrupted := f.runNew("ticket-004")
	f.appendEvents(interrupted, runstate.Event{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: f.load(interrupted).state.HeadSHA})
	out := f.notifyOn(store.NotifyStates...)

	_, poll := f.watcher(nil)
	if s := f.load(interrupted).state.Status; s != runstate.Errored {
		t.Fatalf("interrupted run is %s", s)
	}
	poll()
	if got := notified(t, out); len(got) != 0 {
		t.Fatalf("notified history %v", got)
	}
	if _, err := f.approve(accepted, head); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	if got := notifiedStates(t, out); !slices.Equal(got, []string{"demo/003-001 merged "}) {
		t.Fatalf("notified %q", got)
	}
}

func TestNotifyStartupSnapshotSurvivesReadErrors(t *testing.T) {
	t.Parallel()
	cases := map[string]func(f *runFixture) (restore func()){
		"unreadable run": func(f *runFixture) func() {
			path := f.st.EventsPath("demo", testRun)
			data, err := os.ReadFile(path)
			if err != nil {
				f.t.Fatal(err)
			}
			if err := os.WriteFile(path, append([]byte("{broken\n"), data...), 0o644); err != nil {
				f.t.Fatal(err)
			}
			return func() {
				if err := os.WriteFile(path, data, 0o644); err != nil {
					f.t.Fatal(err)
				}
			}
		},
		"unlisted project": func(f *runFixture) func() {
			runs := f.st.RunsDir("demo")
			if err := os.Rename(runs, runs+".away"); err != nil {
				f.t.Fatal(err)
			}
			if err := os.WriteFile(runs, nil, 0o644); err != nil {
				f.t.Fatal(err)
			}
			return func() {
				if err := os.Remove(runs); err != nil {
					f.t.Fatal(err)
				}
				if err := os.Rename(runs+".away", runs); err != nil {
					f.t.Fatal(err)
				}
			}
		},
	}
	for name, hide := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := waitingFixture(t)
			out := f.notifyOn(runstate.Accepted, runstate.Cancelled)
			restore := hide(f)
			log, poll := f.watcher(nil)
			poll()
			if log.String() == "" {
				t.Fatal("the read error was not reported")
			}
			restore()
			poll()
			poll()
			if got := notified(t, out); len(got) != 0 {
				t.Fatalf("notified history %v", got)
			}
			if _, err := f.stop(testRun); err != nil {
				t.Fatal(err)
			}
			poll()
			if got := notifiedStates(t, out); !slices.Equal(got, []string{"demo/001-001 cancelled stopped"}) {
				t.Fatalf("notified %q", got)
			}
		})
	}
}

func TestNotifyEveryChangeOnce(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	out := f.notifyOn(runstate.Accepted, runstate.Cancelled)
	_, poll := f.watcher(nil)
	f.appendEvents(testRun,
		runstate.Event{Event: runstate.LandRequested, CommitSHA: head},
		runstate.Event{Event: runstate.LandBlocked, Reason: runstate.StaleBranch})
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	poll()
	// Both changes are sent by the same poll, each from its own goroutine, so
	// the hook may receive them in either order.
	want := []string{"demo/001-001 accepted ", "demo/001-001 cancelled stopped"}
	got := notifiedStates(t, out)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
	}
}

func TestNotifyOnlyOnChangeIntoState(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	out := f.notifyOn(runstate.Accepted)
	_, poll := f.watcher(nil)
	blocked := runstate.Event{Event: runstate.LandBlocked, Reason: runstate.StaleBranch}

	f.appendEvents(testRun, blocked)
	poll()
	if got := notified(t, out); len(got) != 0 {
		t.Fatalf("notified %v although the run stayed accepted", got)
	}
	f.appendEvents(testRun, runstate.Event{Event: runstate.LandRequested, CommitSHA: head}, blocked)
	poll()
	if got := notifiedStates(t, out); !slices.Equal(got, []string{"demo/001-001 accepted "}) {
		t.Fatalf("notified %q after a blocked landing", got)
	}
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	poll()
	if got := notified(t, out); len(got) != 1 {
		t.Fatalf("notified for a state that is not listed: %v", got)
	}
}

func TestNotifyDoesNotBlock(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	f.newTicket("Add feature")
	other := f.runNew("ticket-002")
	f.candidate(other, map[string]string{"other.txt": "other\n"})
	out := filepath.Join(t.TempDir(), "events")
	f.setNotify(store.Notify{
		Command: []string{"sh", "-c", `cat >> "$1"; sleep 2`, "sh", out},
		On:      []string{runstate.Merged, runstate.Cancelled},
		Timeout: store.Duration(5 * time.Second),
	})
	log := f.liveDaemon(nil)

	const fast = 1500 * time.Millisecond
	begin := time.Now()
	if _, err := f.approve(testRun, head); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begin); d > fast {
		t.Fatalf("merge took %s", d)
	}
	eventually(t, "merged notification", func() bool { return len(notified(t, out)) == 1 })
	begin = time.Now()
	if _, err := f.stop(other); err != nil {
		t.Fatal(err)
	}
	eventually(t, "cancelled notification", func() bool { return len(notified(t, out)) == 2 })
	if d := time.Since(begin); d > fast {
		t.Fatalf("stop and the next notification took %s while the previous hook was running", d)
	}
	if got := log.String(); got != "" {
		t.Fatalf("log = %q", got)
	}
}

func TestNotifyPassesArgumentsLiterally(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	out := filepath.Join(t.TempDir(), "args")
	args := []string{"$HOME", "a; touch b", "$(id)", "*"}
	f.setNotify(store.Notify{
		Command: append([]string{"sh", "-c", `out=$1; shift; printf '%s\n' "$@" > "$out"`, "sh", out}, args...),
		On:      []string{runstate.Cancelled},
	})
	_, poll := f.watcher(nil)
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	poll()
	data, err := os.ReadFile(out)
	if err != nil || string(data) != strings.Join(args, "\n")+"\n" {
		t.Fatalf("arguments = %q, %v", data, err)
	}
}

func TestNotifyFailureIsOnlyLogged(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		command []string
		timeout time.Duration
		want    string
	}{
		"exit status":  {[]string{"false"}, 0, "exit status 1\n"},
		"cannot start": {[]string{"/nonexistent/hook"}, 0, "no such file or directory\n"},
		"timeout":      {[]string{"sh", "-c", "sleep 60; true"}, 100 * time.Millisecond, "timed out after 100ms\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, head := waitingFixture(t)
			f.setNotify(store.Notify{Command: tc.command, On: []string{runstate.Merged}, Timeout: store.Duration(tc.timeout)})
			log, poll := f.watcher(nil)
			res, err := f.approve(testRun, head)
			if err != nil || res.State != runstate.Merged {
				t.Fatalf("approve = %+v, %v", res, err)
			}
			poll()
			poll()
			if s := f.load(testRun).state.Status; s != runstate.Merged {
				t.Fatalf("status = %s", s)
			}
			line := log.String()
			if !strings.HasPrefix(line, "gm: notify demo/001-001 merged: ") || !strings.HasSuffix(line, tc.want) || strings.Count(line, "\n") != 1 {
				t.Fatalf("log = %q, want one line ending in %q", line, tc.want)
			}
		})
	}
}

func TestNotifySkippedOnBrokenConfig(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	out := f.notifyOn()
	log, poll := f.watcher(nil)
	if err := os.WriteFile(f.st.ConfigPath(), []byte("schema_version: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.accept(testRun, f.load(testRun).state.HeadSHA)
	poll()
	poll()
	if s := f.load(testRun).state.Status; s != runstate.Accepted {
		t.Fatalf("status = %s", s)
	}
	if got := notified(t, out); len(got) != 0 {
		t.Fatalf("notified %v", got)
	}
	if want := "gm: config: invalid config.yaml: schema_version must be 1, got 9\n"; log.String() != want {
		t.Fatalf("log = %q, want %q", log.String(), want)
	}
}
