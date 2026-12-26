package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/verdict"
)

func (f *runFixture) status(project string, all bool) StatusResult {
	f.t.Helper()
	res, err := Status(context.Background(), f.st, f.getenv, project, all)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *runFixture) runStatus(runID string) RunDetail {
	f.t.Helper()
	d, err := RunStatus(context.Background(), f.st, f.getenv, "demo/"+runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

// checkTrace checks that the trace of d is the one derived from events, and
// that it starts with the queue and ends live in the stage named last.
func checkTrace(t *testing.T, d RunDetail, events []runstate.Event, last string) {
	t.Helper()
	got := slices.Clone(d.Trace)
	want := runstate.Trace(events, time.Time{})
	for i := range got {
		if got[i].Live {
			got[i].DurationMS = 0
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("trace:\ngot  %+v\nwant %+v", got, want)
	}
	if n := len(got); n < 2 || got[0].Kind != runstate.SpanQueue || got[n-1].Label() != last || !got[n-1].Live {
		t.Fatalf("trace = %+v", got)
	}
}

func runIDsOf(runs []RunSummary) []string {
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.RunID)
	}
	return ids
}

func TestStatusWithoutProjects(t *testing.T) {
	st, getenv := newStore(t)
	res, err := Status(context.Background(), st, getenv, "", false)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh install has no daemon, which is an error.
	if data, _ := json.Marshal(res); string(data) != `{"projects":[],"overall":{"running":false,"needs_attention":false,"error":true},"daemon":{"running":false,"draining":false,"executing_runs":0}}` {
		t.Fatalf("status = %s", data)
	}
	if _, err := os.Stat(st.Root); !os.IsNotExist(err) {
		t.Fatal("status must not create the state directory")
	}
	_, err = Status(context.Background(), st, getenv, "demo", false)
	wantCode(t, err, CodeNotFound)
}

func TestStatusListsRuns(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	stuck := f.runNew(f.newTicket("Stuck"))
	f.appendEvents(stuck, runstate.Event{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: f.load(stuck).state.HeadSHA},
		runstate.Event{Event: runstate.RunEnded, Reason: runstate.RunnerError, Detail: map[string]any{"outcome": runstate.Error, "message": "usage limit"}})
	f.addWorktree(stuck)
	waiting := f.runNew(f.newTicket("Waiting"))
	other := gittest.NewRepo(t, "aaa", "trunk")
	if _, err := Init(context.Background(), f.st, f.getenv, InitRequest{Path: other}); err != nil {
		t.Fatal(err)
	}

	res := f.status("", false)
	if len(res.Projects) != 2 || res.Projects[0].Project != "aaa" || res.Projects[0].Branch != "trunk" ||
		res.Projects[0].Runs == nil || len(res.Projects[0].Workflows) != 0 {
		t.Fatalf("projects = %+v", res.Projects)
	}
	p := f.status("demo", false).Projects[0]
	base := f.git("rev-parse", "main")
	if p.BranchSHA != base || p.RepoPath != f.repo || p.FailedWorktrees != 1 || len(p.Problems) != 0 ||
		!slices.Equal(p.Workflows, []WorkflowRef{{Name: "default", Path: ".gitomat/workflows/default.md"}}) {
		t.Fatalf("project = %+v", p)
	}
	if ids := runIDsOf(p.Runs); !slices.Equal(ids, []string{waiting, stuck, testRun}) {
		t.Fatalf("active runs = %v", ids)
	}
	if r := p.Runs[2]; r.State != "passed" || r.HeadSHA != head || r.BaseSHA != base || r.Stale ||
		r.WorktreePresent || r.WorktreePath != "" || r.Workflow != "default" {
		t.Fatalf("run = %+v", r)
	}
	if r := p.Runs[1]; r.State != "error" || r.Reason != "runner_error" || r.Message != "usage limit" || !r.WorktreePresent {
		t.Fatalf("run in state error = %+v", r)
	}
	if r := p.Runs[0]; r.State != "waiting" || r.WorktreePresent || r.WorktreePath != "" {
		t.Fatalf("waiting run = %+v", r)
	}

	if _, err := f.stop(waiting); err != nil {
		t.Fatal(err)
	}
	all := f.status("demo", true).Projects[0]
	if ids := runIDsOf(all.Runs); !slices.Equal(ids, []string{waiting, stuck, testRun}) {
		t.Fatalf("all runs = %v", ids)
	}
	if ids := runIDsOf(f.status("demo", false).Projects[0].Runs); !slices.Equal(ids, []string{stuck, testRun}) {
		t.Fatalf("active runs = %v", ids)
	}

	f.commitOnMain("x.txt", "x\n")
	if p := f.status("demo", false).Projects[0]; !p.Runs[1].Stale || p.Runs[0].Stale {
		t.Fatalf("stale = %+v", p.Runs)
	}
}

func TestOverallLampRules(t *testing.T) {
	t.Parallel()
	const a, b = "aaaaaaa", "bbbbbbb"
	for _, c := range []struct {
		state, base, head string
		stale, unread     bool
		want              Overall
	}{
		{state: runstate.Waiting, want: Overall{Running: true}},
		{state: runstate.Working, want: Overall{Running: true}},
		{state: runstate.Validating, want: Overall{Running: true}},
		{state: runstate.Merging, want: Overall{Running: true}},
		{state: runstate.Merged},
		{state: runstate.Cancelled},
		{state: runstate.Superseded},
		{state: runstate.Passed, base: a, head: a},
		{state: runstate.Unvalidated, base: a, head: a},
		{state: runstate.Passed, base: a, head: b, want: Overall{NeedsAttention: true}},
		{state: runstate.Unvalidated, base: a, head: b, want: Overall{NeedsAttention: true}},
		{state: runstate.Passed, base: a, head: a, stale: true, want: Overall{NeedsAttention: true}},
		{state: runstate.Failed, base: a, head: b, want: Overall{NeedsAttention: true}},
		{state: runstate.Failed, base: a, head: a, want: Overall{NeedsAttention: true}},
		{state: runstate.Error, want: Overall{NeedsAttention: true, Error: true}},
		{state: "accepted", base: a, head: a, want: Overall{NeedsAttention: true}},
		{state: "mystery", want: Overall{NeedsAttention: true}},
		{unread: true, want: Overall{NeedsAttention: true, Error: true}},
	} {
		r := runView{summary: RunSummary{State: c.state, BaseSHA: c.base, HeadSHA: c.head, Stale: c.stale}}
		if c.unread {
			r = runView{err: errors.New("corrupt log")}
		}
		var got Overall
		got.add(r)
		if got != c.want {
			t.Errorf("%+v: overall = %+v, want %+v", c, got, c.want)
		}
	}

	var both Overall
	both.add(runView{summary: RunSummary{State: runstate.Error}})
	both.add(runView{summary: RunSummary{State: runstate.Working}})
	if want := (Overall{Running: true, NeedsAttention: true, Error: true}); both != want {
		t.Errorf("error and busy run: overall = %+v, want %+v", both, want)
	}
}

func TestOverallFaults(t *testing.T) {
	t.Parallel()
	running := DaemonStatus{Running: true}
	problem := ProjectStatus{Problems: []string{"branch gone"}}
	for _, c := range []struct {
		name     string
		projects []ProjectStatus
		daemon   DaemonStatus
		want     bool
	}{
		{"daemon running", []ProjectStatus{{}}, running, false},
		{"daemon draining", nil, DaemonStatus{Running: true, Draining: true}, false},
		{"no daemon", []ProjectStatus{{}}, DaemonStatus{}, true},
		{"project problem", []ProjectStatus{{}, problem}, running, true},
	} {
		var got Overall
		got.addFaults(c.projects, c.daemon)
		if want := (Overall{Error: c.want}); got != want {
			t.Errorf("%s: overall = %+v, want %+v", c.name, got, want)
		}
	}
}

// holdDaemon takes daemon.lock for the rest of the test, as a live gm up does.
func (f *runFixture) holdDaemon() {
	f.t.Helper()
	l, err := store.TryLock(f.st.DaemonLockPath())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { l.Release() })
}

func TestStatusOverall(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	check := func(want Overall) {
		t.Helper()
		for _, project := range []string{"", "demo"} {
			if got := f.status(project, false).Overall; got != want {
				t.Fatalf("status %q: overall = %+v, want %+v", project, got, want)
			}
		}
	}
	check(Overall{Error: true})
	f.holdDaemon()
	check(Overall{})

	waiting := f.runNew("ticket-001")
	check(Overall{Running: true})
	if _, err := f.stop(waiting); err != nil {
		t.Fatal(err)
	}
	check(Overall{})

	settled := f.runNew(f.newTicket("Nothing to merge"))
	f.accept(settled, f.load(settled).state.HeadSHA)
	check(Overall{})

	failed := f.runNew(f.newTicket("Failed"))
	f.fail(failed)
	if s := f.load(failed).state.Status; s != runstate.Failed {
		t.Fatalf("state = %q, want %q", s, runstate.Failed)
	}
	if ids := runIDsOf(f.status("demo", false).Projects[0].Runs); !slices.Contains(ids, failed) {
		t.Fatalf("default listing leaves out the failed run: %v", ids)
	}
	check(Overall{NeedsAttention: true})
	if _, err := f.stop(failed); err != nil {
		t.Fatal(err)
	}
	check(Overall{})

	stuck := f.runNew(f.newTicket("Stuck"))
	f.appendEvents(stuck, runstate.Event{Event: runstate.RunEnded, Reason: runstate.Interrupted, Detail: map[string]any{"outcome": runstate.Error}})
	check(Overall{NeedsAttention: true, Error: true})
	busy := f.runNew(f.newTicket("Busy"))
	check(Overall{Running: true, NeedsAttention: true, Error: true})
	for _, id := range []string{stuck, busy} {
		if _, err := f.stop(id); err != nil {
			t.Fatal(err)
		}
	}
	check(Overall{})

	broken := f.runNew(f.newTicket("Broken"))
	if err := os.WriteFile(f.st.EventsPath("demo", broken), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(Overall{NeedsAttention: true, Error: true})
}

func TestStatusOverallOfDaemon(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	if res := f.status("", false); res.Daemon.Running || !res.Overall.Error {
		t.Fatalf("without a daemon: %+v", res)
	}
	f.holdDaemon()
	if res := f.status("", false); !res.Daemon.Running || res.Overall.Error {
		t.Fatalf("with a daemon: %+v", res)
	}
	if err := os.WriteFile(f.st.DaemonDrainPath(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := f.status("", false); !res.Daemon.Draining || res.Overall.Error {
		t.Fatalf("with a draining daemon: %+v", res)
	}
}

func TestStatusOverallOfProblem(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.holdDaemon()
	f.setConfig(func(c *store.Config) {
		p := c.Projects["demo"]
		p.Branch = "gone"
		c.Projects["demo"] = p
	})
	res := f.status("demo", false)
	if len(res.Projects[0].Problems) != 1 || len(res.Projects[0].Runs) != 0 {
		t.Fatalf("project = %+v", res.Projects[0])
	}
	if want := (Overall{Error: true}); res.Overall != want {
		t.Fatalf("overall = %+v, want %+v", res.Overall, want)
	}
}

// TestProjectHeadsOverall checks that every project's Overall is that of
// gm status <project>, and that a project whose status fails is an error that
// needs attention without changing the others.
func TestProjectHeadsOverall(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	ctx := context.Background()
	for _, name := range []string{"aaa", "gone", "zzz"} {
		if _, err := Init(ctx, f.st, f.getenv, InitRequest{Path: gittest.NewRepo(t, name, "main")}); err != nil {
			t.Fatal(err)
		}
	}
	f.setConfig(func(c *store.Config) {
		p := c.Projects["gone"]
		p.Branch = "gone"
		c.Projects["gone"] = p
	})
	check := func(want map[string]Overall) {
		t.Helper()
		res, err := ProjectHeads(ctx, f.st, f.getenv)
		if err != nil {
			t.Fatal(err)
		}
		heads := res.Projects
		if len(heads) != 4 {
			t.Fatalf("heads = %+v", heads)
		}
		// The overall of all heads is the status lamp, which is unreadable
		// when gm status fails.
		all, statusErr := Status(ctx, f.st, f.getenv, "", false)
		lamp, lampErr := StatusOverall(ctx, f.st, f.getenv)
		if statusErr != nil {
			all.Overall = unreadable
			lamp = unreadable
		}
		if (lampErr != nil) != (statusErr != nil) || res.Overall != all.Overall || lamp != all.Overall {
			t.Errorf("heads overall = %+v, lamp = %+v, %v; status overall = %+v, %v", res.Overall, lamp, lampErr, all.Overall, statusErr)
		}
		for _, h := range heads {
			own, err := Status(ctx, f.st, f.getenv, h.Project, false)
			if err == nil && h.Overall != own.Overall {
				t.Errorf("%s: head overall = %+v, status overall = %+v", h.Project, h.Overall, own.Overall)
			}
			if w, ok := want[h.Project]; ok && h.Overall != w {
				t.Errorf("%s: overall = %+v, want %+v", h.Project, h.Overall, w)
			}
		}
	}
	check(map[string]Overall{"aaa": {Error: true}, "demo": {Error: true}, "gone": {Error: true}})
	f.holdDaemon()
	check(map[string]Overall{"aaa": {}, "demo": {}, "gone": {Error: true}})

	failed := f.runNew("ticket-001")
	f.fail(failed)
	check(map[string]Overall{"demo": {NeedsAttention: true}})

	stuck := f.runNew(f.newTicket("Stuck"))
	f.appendEvents(stuck, runstate.Event{Event: runstate.RunEnded, Reason: runstate.Interrupted, Detail: map[string]any{"outcome": runstate.Error}})
	check(map[string]Overall{"demo": {NeedsAttention: true, Error: true}})
	for _, id := range []string{failed, stuck} {
		if _, err := f.stop(id); err != nil {
			t.Fatal(err)
		}
	}
	check(map[string]Overall{"demo": {}})

	broken := f.runNew(f.newTicket("Broken"))
	if err := os.WriteFile(f.st.EventsPath("demo", broken), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(map[string]Overall{"aaa": {}, "demo": {NeedsAttention: true, Error: true}, "gone": {Error: true}})

	runs := f.st.RunsDir("zzz")
	if err := os.RemoveAll(runs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runs, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Status(ctx, f.st, f.getenv, "zzz", false); err == nil {
		t.Fatal("status of a project whose runs cannot be listed succeeded")
	}
	check(map[string]Overall{"aaa": {}, "demo": {NeedsAttention: true, Error: true}, "gone": {Error: true},
		"zzz": {NeedsAttention: true, Error: true}})
}

func TestStatusReportsProblemsWithoutHidingRuns(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	broken := f.runNew(f.newTicket("Broken"))
	if err := os.WriteFile(f.st.EventsPath("demo", broken), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CreateRunDir("demo", "ticket-001-run-005"); err != nil {
		t.Fatal(err)
	}
	f.setConfig(func(c *store.Config) {
		p := c.Projects["demo"]
		p.Branch = "gone"
		c.Projects["demo"] = p
	})
	p := f.status("", false).Projects[0]
	if len(p.Problems) != 2 || !strings.Contains(p.Problems[0], "gone") || !strings.Contains(p.Problems[1], broken) {
		t.Fatalf("problems = %q", p.Problems)
	}
	if ids := runIDsOf(p.Runs); !slices.Equal(ids, []string{testRun}) || p.Runs[0].Stale {
		t.Fatalf("runs = %+v", p.Runs)
	}
	ctx := context.Background()
	_, err := RunStatus(ctx, f.st, f.getenv, "demo/"+broken)
	wantCode(t, err, CodeCorruptLog)
	_, err = RunLog(f.st, "demo/ticket-001-run-005")
	wantCode(t, err, CodeNotFound)
	_, err = RunDiff(ctx, f.st, f.getenv, "demo/../x")
	wantCode(t, err, CodeUsage)
}

func TestRunStatusDiffAndLog(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	reviews := 0
	r := f.execute(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		name := "a.txt"
		if reviews > 0 {
			name = "b.txt"
		}
		gittest.WriteFile(t, req.Worktree, name, "content\n")
		gittest.WriteFile(t, req.ArtifactsDir, "shot.png", "png")
		return runner.Result{}, nil
	}, func(context.Context, runner.Request) (runner.Result, error) {
		reviews++
		if reviews == 1 {
			return runner.Result{FinalMessage: `{"verdict":"fail","summary":"No.","findings":[{"severity":"major","message":"addressed later"}]}`}, nil
		}
		return runner.Result{FinalMessage: `{"verdict":"pass","summary":"Good.","findings":[{"severity":"nit","file":"b.txt","line":1,"message":"typo"}]}`}, nil
	}))
	if r.state.Status != runstate.Passed {
		t.Fatalf("state = %+v", r.state)
	}
	d := f.runStatus(testRun)
	if !slices.Equal(d.Findings, []verdict.Finding{{Severity: "nit", File: "b.txt", Line: 1, Message: "typo"}}) {
		t.Fatalf("findings = %+v", d.Findings)
	}
	if !slices.Equal(d.Artifacts, []string{"shot.png"}) || d.UpdateConflict != nil || d.WorktreePresent || d.HeadSHA != r.state.HeadSHA {
		t.Fatalf("detail = %+v", d)
	}
	if d.Title != "Add feature" || d.Body != "The ticket body." || d.WorktreeCleanup != "" ||
		len(d.Verdicts) != 4 || !d.Verdicts[1].Stale || d.Verdicts[3].Stale || len(d.Decisions) != 4 {
		t.Fatal(d)
	}
	if d.Verdicts[0].Runner != "" || d.Verdicts[1].Runner != "claude" {
		t.Fatalf("runners = %q, %q", d.Verdicts[0].Runner, d.Verdicts[1].Runner)
	}
	checkTrace(t, d, f.load(testRun).events, "passed")
	diff, err := RunDiff(context.Background(), f.st, f.getenv, "demo/"+testRun)
	if err != nil || len(diff.Files) != 2 || diff.Files[0].Path != "a.txt" || !strings.Contains(diff.Files[1].Patch, "+++ b/b.txt") {
		t.Fatalf("diff = %+v, %v", diff, err)
	}
	log, err := RunLog(f.st, "demo/"+testRun)
	if err != nil || len(log.Events) != len(r.events) || log.Events[0].Event != runstate.RunQueued {
		t.Fatalf("log = %+v, %v", log, err)
	}
}

func TestRunLabelAndLineage(t *testing.T) {
	for _, c := range []struct {
		run                         RunSummary
		label, lineage, replacement string
	}{
		{RunSummary{State: runstate.Passed}, "passed", "", ""},
		{RunSummary{State: runstate.Cancelled, Reason: runstate.Stopped}, "cancelled", "", ""},
		{RunSummary{State: runstate.Cancelled, Reason: runstate.Superseded, SupersededBy: "ticket-001-run-003"}, "superseded", "", "→ 003"},
		{RunSummary{State: runstate.Waiting, ParentRunID: "ticket-001-run-002", ParentKind: "revise"}, "waiting", "← 002 (revise)", ""},
		{RunSummary{State: runstate.Merged, ParentRunID: "ticket-001-run-1000", ParentKind: "update"}, "merged", "← 1000 (update)", ""},
		{RunSummary{State: runstate.Failed, ParentRunID: "ticket-001-run-002"}, "failed", "← 002", ""},
	} {
		if r := c.run; r.Label() != c.label || r.Lineage() != c.lineage || r.Replacement() != c.replacement {
			t.Errorf("%+v: %q, %q, %q", r, r.Label(), r.Lineage(), r.Replacement())
		}
	}
}

func TestCurrentStep(t *testing.T) {
	for state, want := range map[string]string{
		runstate.Waiting: "", runstate.Working: "test", runstate.Validating: "test",
		runstate.Merging: "", runstate.Passed: "", runstate.Error: "",
	} {
		if got := (RunSummary{State: state, Step: "test"}).CurrentStep(); got != want {
			t.Errorf("%s: current step %q, want %q", state, got, want)
		}
	}
}

func TestRunStatusOfFailedChecks(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["false"]`))
	r := f.execute(fakes(writes(t, "a.txt", "content\n"), say(passVerdict)))
	d := f.runStatus(testRun)
	if r.state.Status != runstate.Failed || len(d.Verdicts) != 2 || d.Verdicts[1].Outcome != "fail" || d.WorktreePresent {
		t.Fatal(d)
	}
}

func TestRunStatusListsProtectedPaths(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	r := f.execute(fakes(writes(t, ".gitomat/evil.md", "x\n"), say(passVerdict)))
	wantFailed(t, r, runstate.ProtectedPath)
	checks := f.runStatus(testRun).Checks
	if len(checks) != 1 || checks[0].Name != GuardsCheck || checks[0].Passed || checks[0].Reason != runstate.ProtectedPath ||
		!slices.Equal(checks[0].Paths, []string{".gitomat/evil.md"}) {
		t.Fatalf("checks = %+v", checks)
	}
}

func TestRunStatusActions(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	want := func(runID string, opts ...ActionOption) {
		t.Helper()
		if got := f.runStatus(runID).Actions; !slices.Equal(got, opts) {
			t.Fatalf("actions of %s = %+v, want %+v", runID, got, opts)
		}
	}
	want(testRun, ActionOption{Action: "merge"}, ActionOption{Action: "revise"},
		ActionOption{Action: "stop"})

	f.commitOnMain("x.txt", "x\n")
	want(testRun, ActionOption{Action: "revise"},
		ActionOption{Action: "update"}, ActionOption{Action: "stop"})

	f.commitOnMain(".gitomat/workflows/default.md", workflowWithCmd(`["false"]`))
	want(testRun, ActionOption{Action: "revise"},
		ActionOption{Action: "stop"})

	waiting := f.runNew(f.newTicket("Waiting"))
	want(waiting, ActionOption{Action: "stop"})
	if _, err := f.stop(waiting); err != nil {
		t.Fatal(err)
	}
	want(waiting)

	failed := f.runNew(f.newTicket("Failed"))
	f.fail(failed)
	want(failed, ActionOption{Action: "revise"}, ActionOption{Action: "stop"})
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/home/me/repo-1.x": "/home/me/repo-1.x",
		"/my repo":          "'/my repo'",
		"/it's;$x":          `'/it'\''s;$x'`,
		"":                  "''",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestRunWithOldStateNameIsUnreadable(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	ticket := f.newTicket("Old")
	old := f.runNew(ticket)
	line, err := json.Marshal(runstate.Event{Seq: 2, TS: time.Now().UTC(), Event: runstate.RunEnded, Project: "demo",
		TicketID: ticket, RunID: old, Reason: runstate.Interrupted, Detail: map[string]any{"outcome": "errored"}})
	if err != nil {
		t.Fatal(err)
	}
	events, err := os.OpenFile(f.st.EventsPath("demo", old), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := events.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := events.Close(); err != nil {
		t.Fatal(err)
	}

	res := f.status("", false)
	p := res.Projects[0]
	if len(p.Problems) != 1 || !strings.Contains(p.Problems[0], old) || !strings.Contains(p.Problems[0], `old run state name "errored"`) {
		t.Fatalf("problems = %q", p.Problems)
	}
	if ids := runIDsOf(p.Runs); !slices.Equal(ids, []string{testRun}) {
		t.Fatalf("runs = %v", ids)
	}
	if !res.Overall.NeedsAttention {
		t.Fatal("an unreadable run must need attention")
	}
	_, err = RunStatus(context.Background(), f.st, f.getenv, "demo/"+old)
	wantCode(t, err, CodeCorruptLog)
}
