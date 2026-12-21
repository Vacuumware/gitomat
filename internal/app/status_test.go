package app

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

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
	if data, _ := json.Marshal(res); string(data) != `{"projects":[]}` {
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
	if r := p.Runs[1]; r.State != "waiting_gate" || r.HeadSHA != head || r.BaseSHA != base || r.Stale ||
		!r.WorktreePresent || r.WorktreePath != f.st.WorktreePath("demo", testRun) || r.Workflow != "default" {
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
	if r.state.Status != runstate.WaitingGate {
		t.Fatalf("state = %+v", r.state)
	}
	d := f.runStatus(testRun)
	if !slices.Equal(d.Findings, []verdict.Finding{{Severity: "nit", File: "b.txt", Line: 1, Message: "typo"}}) {
		t.Fatalf("findings = %+v", d.Findings)
	}
	if !slices.Equal(d.Artifacts, []string{"shot.png"}) || d.UpdateConflict != nil || !d.WorktreePresent || d.HeadSHA != r.state.CandidateSHA {
		t.Fatalf("detail = %+v", d)
	}
	if d.Title != "Add feature" || d.Body != "The ticket body." || d.WorktreeCleanup != "" ||
		!slices.Equal(d.Reviews, []Review{{Step: "review", Round: 2, Verdict: "pass", Summary: "Good."}}) {
		t.Fatalf("detail = %+v", d)
	}
	if want := []Check{{Name: "test", Round: 2, Passed: true}, {Name: GuardsCheck, Passed: true}}; !reflect.DeepEqual(d.Checks, want) {
		t.Fatalf("checks = %+v, want %+v", d.Checks, want)
	}
	diff, err := RunDiff(context.Background(), f.st, f.getenv, "demo/"+testRun)
	if err != nil || len(diff.Files) != 2 || diff.Files[0].Path != "a.txt" || !strings.Contains(diff.Files[1].Patch, "+++ b/b.txt") {
		t.Fatalf("diff = %+v, %v", diff, err)
	}
	log, err := RunLog(f.st, "demo/"+testRun)
	if err != nil || len(log.Events) != len(r.events) || log.Events[0].Event != runstate.RunQueued {
		t.Fatalf("log = %+v, %v", log, err)
	}
}

func TestRunStatusOfFailedChecks(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["false"]`))
	r := f.execute(fakes(writes(t, "a.txt", "content\n"), say(passVerdict)))
	wantFailed(t, r, runstate.RoundsExhausted)
	d := f.runStatus(testRun)
	i := slices.IndexFunc(d.Checks, func(c Check) bool { return c.Name == "test" })
	if i < 0 || d.Checks[i].Passed || d.Checks[i].Round != 2 || d.Checks[i].Reason != runstate.CheckFailed ||
		d.Checks[i].Message != "step test exited with status 1" {
		t.Fatalf("checks = %+v", d.Checks)
	}
	if len(d.Actions) != 0 || d.WorktreeCleanup != "git -C "+f.repo+" worktree remove --force "+d.WorktreePath {
		t.Fatalf("detail = %+v", d)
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
	want(testRun, ActionOption{Action: "approve"}, ActionOption{Action: "revise"},
		ActionOption{Action: "update", Blocked: CodeNotStale}, ActionOption{Action: "stop"})

	f.commitOnMain("x.txt", "x\n")
	want(testRun, ActionOption{Action: "approve", Blocked: CodeStaleBranch}, ActionOption{Action: "revise"},
		ActionOption{Action: "update"}, ActionOption{Action: "stop"})

	f.commitOnMain(".gitomat/workflows/default.md", workflowWithCmd(`["false"]`))
	want(testRun, ActionOption{Action: "approve", Blocked: CodeStaleBranch}, ActionOption{Action: "revise"},
		ActionOption{Action: "update", Blocked: CodeWorkflowChanged}, ActionOption{Action: "stop"})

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
