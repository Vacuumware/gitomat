package app

import (
	"context"
	"encoding/json"
	"os"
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
	diff, err := RunDiff(context.Background(), f.st, f.getenv, "demo/"+testRun)
	if err != nil || len(diff.Files) != 2 || diff.Files[0].Path != "a.txt" || !strings.Contains(diff.Files[1].Patch, "+++ b/b.txt") {
		t.Fatalf("diff = %+v, %v", diff, err)
	}
	log, err := RunLog(f.st, "demo/"+testRun)
	if err != nil || len(log.Events) != len(r.events) || log.Events[0].Event != runstate.RunQueued {
		t.Fatalf("log = %+v, %v", log, err)
	}
}
