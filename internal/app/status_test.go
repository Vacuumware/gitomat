package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	if data, _ := json.Marshal(res); string(data) != `{"projects":[],"overall":{"running":false,"needs_attention":false}}` {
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
	failed := f.runNew(f.newTicket("Failed"))
	f.appendEvents(failed, runstate.Event{Event: runstate.RunStarted},
		runstate.Event{Event: runstate.RunFailed, Reason: runstate.RunnerError, Detail: map[string]any{"message": "usage limit"}})
	f.addWorktree(failed)
	queued := f.runNew(f.newTicket("Queued"))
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
	if ids := runIDsOf(p.Runs); !slices.Equal(ids, []string{queued, testRun}) {
		t.Fatalf("active runs = %v", ids)
	}
	if r := p.Runs[1]; r.State != "accepted" || r.HeadSHA != head || r.BaseSHA != base || r.Stale ||
		r.WorktreePresent || r.WorktreePath != "" || r.Workflow != "default" {
		t.Fatalf("run = %+v", r)
	}
	if r := p.Runs[0]; r.WorktreePresent || r.WorktreePath != "" {
		t.Fatalf("queued run = %+v", r)
	}

	all := f.status("demo", true).Projects[0]
	if ids := runIDsOf(all.Runs); !slices.Equal(ids, []string{queued, failed, testRun}) {
		t.Fatalf("all runs = %v", ids)
	}
	if r := all.Runs[1]; r.Reason != "runner_error" || r.Message != "usage limit" || !r.WorktreePresent {
		t.Fatalf("failed run = %+v", r)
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
		{state: runstate.Queued, want: Overall{Running: true}},
		{state: runstate.Changing, want: Overall{Running: true}},
		{state: runstate.Checking, want: Overall{Running: true}},
		{state: runstate.Landing, want: Overall{Running: true}},
		{state: runstate.Running, want: Overall{Running: true}},
		{state: runstate.WaitingGate, want: Overall{Running: true, NeedsAttention: true}},
		{state: runstate.Merged},
		{state: runstate.Cancelled},
		{state: runstate.Superseded},
		{state: runstate.Accepted, base: a, head: a},
		{state: runstate.Unchecked, base: a, head: a},
		{state: runstate.Accepted, base: a, head: b, want: Overall{NeedsAttention: true}},
		{state: runstate.Unchecked, base: a, head: b, want: Overall{NeedsAttention: true}},
		{state: runstate.Accepted, base: a, head: a, stale: true, want: Overall{NeedsAttention: true}},
		{state: runstate.Rejected, want: Overall{NeedsAttention: true}},
		{state: runstate.Errored, want: Overall{NeedsAttention: true}},
		{state: runstate.Failed},
		{state: "mystery", want: Overall{NeedsAttention: true}},
		{unread: true, want: Overall{NeedsAttention: true}},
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
}

func TestStatusOverall(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	check := func(running, attention bool) {
		t.Helper()
		want := Overall{Running: running, NeedsAttention: attention}
		for _, project := range []string{"", "demo"} {
			if got := f.status(project, false).Overall; got != want {
				t.Fatalf("status %q: overall = %+v, want %+v", project, got, want)
			}
		}
	}
	check(false, false)

	queued := f.runNew("ticket-001")
	check(true, false)
	if _, err := f.stop(queued); err != nil {
		t.Fatal(err)
	}
	check(false, false)

	settled := f.runNew(f.newTicket("Nothing to merge"))
	f.accept(settled, f.load(settled).state.HeadSHA)
	check(false, false)

	failed := f.runNew(f.newTicket("Failed"))
	f.appendEvents(failed, runstate.Event{Event: runstate.RunStarted},
		runstate.Event{Event: runstate.RunFailed, Reason: runstate.RunnerError})
	if s := f.load(failed).state.Status; s != runstate.Failed {
		t.Fatalf("state = %q, want %q", s, runstate.Failed)
	}
	if ids := runIDsOf(f.status("demo", false).Projects[0].Runs); slices.Contains(ids, failed) {
		t.Fatalf("default listing includes the failed run: %v", ids)
	}
	check(false, false)

	broken := f.runNew(f.newTicket("Broken"))
	if err := os.WriteFile(f.st.EventsPath("demo", broken), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(false, true)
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
	if r.state.Status != runstate.Accepted {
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
	checkTrace(t, d, f.load(testRun).events, "waiting (accepted)")
	diff, err := RunDiff(context.Background(), f.st, f.getenv, "demo/"+testRun)
	if err != nil || len(diff.Files) != 2 || diff.Files[0].Path != "a.txt" || !strings.Contains(diff.Files[1].Patch, "+++ b/b.txt") {
		t.Fatalf("diff = %+v, %v", diff, err)
	}
	log, err := RunLog(f.st, "demo/"+testRun)
	if err != nil || len(log.Events) != len(r.events) || log.Events[0].Event != runstate.RunQueued {
		t.Fatalf("log = %+v, %v", log, err)
	}
}

func TestRunPreview(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	for _, name := range []string{"changed.md", "deleted.md", "unchanged.md", "replaced.md"} {
		f.commitOnMain(name, "old\n")
	}
	r := f.execute(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		for name, content := range map[string]string{
			"changed.md": "# New\n", "docs/a & ü.md": "# Added\n", "notes.txt": "x\n", "UPPER.MD": "x\n",
		} {
			gittest.WriteFile(t, req.Worktree, name, content)
		}
		for _, name := range []string{"deleted.md", "replaced.md"} {
			if err := os.Remove(filepath.Join(req.Worktree, name)); err != nil {
				return runner.Result{}, err
			}
		}
		for _, name := range []string{"link.md", "replaced.md"} {
			if err := os.Symlink("unchanged.md", filepath.Join(req.Worktree, name)); err != nil {
				return runner.Result{}, err
			}
		}
		return runner.Result{}, nil
	}, say(passVerdict)))
	if r.state.Status != runstate.Accepted {
		t.Fatalf("state = %+v", r.state)
	}
	// Neither the checkout nor a later commit may show through.
	f.commitOnMain("changed.md", "later\n")

	ctx := context.Background()
	want := map[string]string{"changed.md": "# New\n", "docs/a & ü.md": "# Added\n"}
	for name, text := range want {
		got, err := RunPreview(ctx, f.st, f.getenv, "demo/"+testRun, name)
		if err != nil || got != (RunPreviewResult{Project: "demo", TicketID: "ticket-001", RunID: testRun, Path: name, Text: text}) {
			t.Errorf("preview of %s = %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{
		"", "unchanged.md", "deleted.md", "notes.txt", "UPPER.MD", "link.md", "replaced.md", "missing.md", "docs",
		"./changed.md", "docs/../changed.md", "../changed.md", "/changed.md", filepath.Join(f.repo, "changed.md"),
	} {
		_, err := RunPreview(ctx, f.st, f.getenv, "demo/"+testRun, name)
		var appErr *Error
		if !errors.As(err, &appErr) || appErr.Code != CodeNotFound {
			t.Errorf("preview of %q: err = %v, want %s", name, err, CodeNotFound)
		}
	}

	diff, err := RunDiff(ctx, f.st, f.getenv, "demo/"+testRun)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range diff.Files {
		if _, previewed := want[file.Path]; file.IsMarkdown != previewed {
			t.Errorf("%s: IsMarkdown = %t, want %t", file.Path, file.IsMarkdown, previewed)
		}
	}
}

func TestRunLabelAndLineage(t *testing.T) {
	for _, c := range []struct {
		run                         RunSummary
		label, lineage, replacement string
	}{
		{RunSummary{State: runstate.Accepted}, "accepted", "", ""},
		{RunSummary{State: runstate.Cancelled, Reason: runstate.Stopped}, "cancelled", "", ""},
		{RunSummary{State: runstate.Cancelled, Reason: runstate.Superseded, SupersededBy: "ticket-001-run-003"}, "superseded", "", "→ 003"},
		{RunSummary{State: runstate.Queued, ParentRunID: "ticket-001-run-002", ParentKind: "revise"}, "queued", "← 002 (revise)", ""},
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
		runstate.Queued: "", runstate.Changing: "test", runstate.Checking: "test", runstate.Running: "test",
		runstate.Landing: "", runstate.Accepted: "", runstate.Errored: "",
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
	if r.state.Status != runstate.Rejected || len(d.Verdicts) != 2 || d.Verdicts[1].Outcome != "fail" || d.WorktreePresent {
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

	queued := f.runNew(f.newTicket("Queued"))
	want(queued, ActionOption{Action: "stop"})
	if _, err := f.stop(queued); err != nil {
		t.Fatal(err)
	}
	want(queued)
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

func TestLegacyRunDoesNotOccupyTicket(t *testing.T) {
	t.Parallel()
	for _, status := range []string{runstate.Running, runstate.WaitingGate} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			legacy := f.runNew("ticket-001")
			f.appendEvents(legacy, runstate.Event{Event: runstate.RunStarted})
			if status == runstate.WaitingGate {
				f.appendEvents(legacy, runstate.Event{Event: runstate.GateWaiting, CommitSHA: f.load(legacy).state.HeadSHA})
			}
			if s := f.load(legacy).state; s.Status != status || s.Busy() {
				t.Fatalf("state = %+v, busy = %t", s, s.Busy())
			}
			fresh := f.runNew("ticket-001")
			if _, err := f.stop(fresh); err != nil {
				t.Fatal(err)
			}
			if _, err := TicketDelete(context.Background(), f.st, f.getenv, "demo/ticket-001"); err != nil {
				t.Fatal(err)
			}
			if s := f.load(legacy).state.Status; s != status {
				t.Fatalf("legacy run changed to %s", s)
			}
		})
	}
}

func TestLegacyRunViewOnly(t *testing.T) {
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	id := f.runNew("ticket-001")
	if err := os.WriteFile(f.st.WorkflowSnapshotPath("demo", id), []byte("---\nschema_version: 1\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	head := f.load(id).state.HeadSHA
	f.appendEvents(id, runstate.Event{Event: runstate.RunStarted}, runstate.Event{Event: runstate.GateWaiting, CommitSHA: head, HeadSHA: head})
	d := f.runStatus(id)
	if d.State != runstate.WaitingGate || len(d.Actions) != 0 {
		t.Fatal(d)
	}
	checkTrace(t, d, f.load(id).events, "waiting (waiting_gate)")
	if len(d.Trace) != 2 || d.Trace[0].Label() != "queued" {
		t.Errorf("trace = %+v", d.Trace)
	}
	_, err := f.stop(id)
	wantCode(t, err, CodeInvalidState)
	if len(f.load(id).events) != 3 {
		t.Fatal("legacy log modified")
	}
}
