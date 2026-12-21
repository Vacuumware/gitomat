package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// notifyOn configures a hook that appends its stdin to the returned file.
func (f *runFixture) notifyOn(states ...string) (out string) {
	f.t.Helper()
	out = filepath.Join(f.t.TempDir(), "events")
	f.setConfig(func(c *store.Config) {
		c.Notify = store.Notify{Command: []string{"sh", "-c", `cat >> "$1"`, "sh", out}, On: states}
	})
	return out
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

func TestNotifyPayload(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	out := f.notifyOn()
	f.runNew("ticket-001")
	head := f.candidate(testRun, map[string]string{"feature.txt": "feature\n"})

	r := f.load(testRun)
	want := map[string]any{
		"schema_version": 1.0, "ts": lastOf(r).TS.Format(time.RFC3339Nano),
		"project": "demo", "ticket_id": "ticket-001", "run_id": testRun, "handle": "demo/001-001",
		"title": "Add feature", "workflow": "default", "state": "accepted", "reason": "",
		"base_sha": r.state.BaseSHA, "head_sha": head,
	}
	if got := notified(t, out); len(got) != 1 || !maps.Equal(got[0], want) {
		t.Fatalf("payloads = %v\nwant one %v", got, want)
	}
}

func TestNotifyFromDaemon(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["false"]`))
	out := f.notifyOn()
	r := f.execute(fakes(writes(t, "feature.txt", "x\n"), say(passVerdict)))
	want := []string{"demo/001-001 rejected " + r.state.Reason}
	if got := notifiedStates(t, out); !slices.Equal(got, want) {
		t.Fatalf("notified %q, want %q", got, want)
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
			if err := tc.act(f, head); err != nil {
				t.Fatal(err)
			}
			if got := notifiedStates(t, out); !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("notified %q when the action returned, want %q", got, tc.want)
			}
		})
	}
}

func TestNotifyOnlyOnChangeIntoState(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	out := f.notifyOn(runstate.Accepted)
	blocked := runstate.Event{Event: runstate.LandBlocked, Reason: runstate.StaleBranch}

	f.appendEvents(testRun, blocked)
	if got := notified(t, out); len(got) != 0 {
		t.Fatalf("notified %v although the run stayed accepted", got)
	}
	f.appendEvents(testRun, runstate.Event{Event: runstate.LandRequested, CommitSHA: head}, blocked)
	if got := notifiedStates(t, out); !slices.Equal(got, []string{"demo/001-001 accepted "}) {
		t.Fatalf("notified %q after a blocked landing", got)
	}
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	if got := notified(t, out); len(got) != 1 {
		t.Fatalf("notified for a state that is not listed: %v", got)
	}
}

func TestNotifyPassesArgumentsLiterally(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	out := filepath.Join(t.TempDir(), "args")
	args := []string{"$HOME", "a; touch b", "$(id)", "*"}
	f.setConfig(func(c *store.Config) {
		c.Notify = store.Notify{
			Command: append([]string{"sh", "-c", `out=$1; shift; printf '%s\n' "$@" > "$out"`, "sh", out}, args...),
			On:      []string{runstate.Cancelled},
		}
	})
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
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
			var log bytes.Buffer
			f.st.Log = &log
			f.setConfig(func(c *store.Config) {
				c.Notify = store.Notify{Command: tc.command, On: []string{runstate.Merged}, Timeout: store.Duration(tc.timeout)}
			})
			begin := time.Now()
			res, err := f.approve(testRun, head)
			if err != nil || res.State != runstate.Merged || f.load(testRun).state.Status != runstate.Merged {
				t.Fatalf("approve = %+v, %v", res, err)
			}
			if d := time.Since(begin); d > 20*time.Second {
				t.Fatalf("approve took %s", d)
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
	var log bytes.Buffer
	f.st.Log = &log
	if err := os.WriteFile(f.st.ConfigPath(), []byte("schema_version: 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.accept(testRun, f.load(testRun).state.HeadSHA)
	if s := f.load(testRun).state.Status; s != runstate.Accepted {
		t.Fatalf("status = %s", s)
	}
	if want := "gm: notify demo/001-001 accepted: invalid config.yaml: schema_version must be 1, got 9\n"; log.String() != want {
		t.Fatalf("log = %q, want %q", log.String(), want)
	}
}
