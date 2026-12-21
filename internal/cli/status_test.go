package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/verdict"
)

func TestStatusUsageErrors(t *testing.T) {
	h := newRunHarness(t)
	h.run("run", "new", "demo/ticket-001")
	const runRef = "demo/ticket-001-run-001"
	for _, c := range []struct {
		args []string
		code string
	}{
		{[]string{"status", runRef, "--diff", "--log"}, "usage_error"},
		{[]string{"status", runRef, "--all"}, "usage_error"},
		{[]string{"status", "demo", "--diff"}, "usage_error"},
		{[]string{"status", "--log"}, "usage_error"},
		{[]string{"status", "ticket-001-run-001/"}, "usage_error"},
		{[]string{"status", "demo/ticket-001"}, "usage_error"},
		{[]string{"status", "nope"}, "not_found"},
		{[]string{"status", "demo/ticket-001-run-009"}, "not_found"},
		{[]string{"run", "approve", runRef}, "usage_error"},
		{[]string{"run", "update", runRef}, "usage_error"},
		{[]string{"run", "revise", runRef, "--comment", "x"}, "usage_error"},
		{[]string{"run", "approve", runRef, "--sha", "ABCDEF1"}, "usage_error"},
	} {
		if r := h.run(append(c.args, "--json")...); r.code != 1 || r.errorCode(t) != c.code {
			t.Errorf("%v: exit %d %s", c.args, r.code, r.stdout)
		}
	}
}

func TestStatusPlainList(t *testing.T) {
	h := newRunHarness(t)
	project := h.run("status", "demo", "--json").data(t)["projects"].([]any)[0].(map[string]any)
	repo := project["repo_path"].(string)
	base := gittest.Git(t, repo, "rev-parse", "main")
	if project["branch_sha"] != base || len(project) != 7 {
		t.Fatalf("project = %v", project)
	}

	want := "project           demo\nbranch            main (" + base[:7] + ")\nworkflows         quick\nfailed_worktrees  0\n"
	if r := h.run("status"); r.code != 0 || r.stdout != want+"(no active runs)\n" {
		t.Fatalf("stdout = %q", r.stdout)
	}
	h.run("run", "new", "demo/ticket-001")
	r := h.run("status")
	if !strings.HasPrefix(r.stdout, want+"RUN ") || !strings.Contains(r.stdout, "demo/ticket-001-run-001  queued  quick     "+base[:7]) {
		t.Fatalf("stdout = %s", r.stdout)
	}
	h.run("run", "stop", "demo/ticket-001-run-001")
	if r := h.run("status", "demo"); !strings.Contains(r.stdout, "repo_path         "+repo+"\n") ||
		!strings.Contains(r.stdout, "workflows         .gitomat/workflows/quick.md\n") || !strings.HasSuffix(r.stdout, "(no active runs)\n") {
		t.Fatalf("stdout = %s", r.stdout)
	}
	if r := h.run("status", "--all"); !strings.Contains(r.stdout, "cancelled") || !strings.Contains(r.stdout, "stopped") {
		t.Fatalf("stdout = %s", r.stdout)
	}
	if r := newHarness(t).run("status"); r.code != 0 || r.stdout != "(no projects)\n" {
		t.Fatalf("exit %d %q", r.code, r.stdout)
	}
}

func TestPlainRunRendering(t *testing.T) {
	text := runText(app.RunDetail{
		RunSummary: app.RunSummary{
			Project: "demo", TicketID: "ticket-001", RunID: "ticket-001-run-001", State: "waiting_gate",
			HeadSHA: strings.Repeat("a", 40), Stale: true,
		},
		Findings:       []verdict.Finding{{Severity: "major", File: "a.go", Line: 3, Message: "bad\n\x1b[31mred"}},
		UpdateConflict: &app.Conflict{LatestBranchSHA: strings.Repeat("b", 40), ConflictFiles: []string{"a.go"}, ArchivedRef: "refs/gm/runs/x"},
	})
	for _, want := range []string{
		"head_sha         aaaaaaa\n", "stale            yes\n", "  [major] a.go:3: bad [31mred\n",
		"with bbbbbbb in a.go; commits stay at refs/gm/runs/x\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}

	log := logText(app.RunLogResult{Events: []runstate.Event{
		{Seq: 1, TS: time.Unix(0, 0), Event: "run_queued", Actor: "assistant", Detail: map[string]any{"comment": "two\nlines"}},
		{Seq: 2, TS: time.Unix(1, 0), Event: "step_started", Step: "test", Round: 1},
	}})
	want := "1 1970-01-01T00:00:00Z run_queued actor=assistant comment=\"two\\nlines\"\n" +
		"2 1970-01-01T00:00:01Z step_started step=test round=1\n"
	if log != want {
		t.Errorf("log = %q", log)
	}
}

func TestUpdateAndConflictCLI(t *testing.T) {
	h := newRunHarness(t)
	repo := h.run("status", "--json").data(t)["projects"].([]any)[0].(map[string]any)["repo_path"].(string)
	_, stop := h.startUp("echo feature > feature.txt", passingReview)
	defer stop()
	h.run("run", "new", "demo/ticket-001")
	const run = "demo/ticket-001-run-001"
	head := h.waitRun("ticket-001-run-001", "accepted")["head_sha"].(string)

	if r := h.run("run", "update", run, "--sha", head, "--json"); r.code != 2 || r.errorCode(t) != "not_stale" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	gittest.WriteFile(t, repo, "feature.txt", "conflicting\n")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "conflict")
	if r := h.run("run", "approve", run, "--sha", head, "--json"); r.code != 2 || r.errorCode(t) != "stale_branch" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	r := h.run("run", "update", run, "--sha", head, "--json")
	if r.code != 2 || r.errorCode(t) != "merge_conflict" || !strings.Contains(r.stdout, `"conflict_files":["feature.txt"]`) ||
		!strings.Contains(r.stdout, `"archived_ref":"refs/gm/runs/ticket-001-run-001"`) {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	gittest.Git(t, repo, "rm", "--quiet", "feature.txt")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "resolve")
	if r := h.run("run", "update", run, "--sha", head); r.code != 0 || r.stdout != "queued demo/ticket-001-run-002\n" {
		t.Fatalf("exit %d %q %s", r.code, r.stdout, r.stderr)
	}
	head = h.waitRun("ticket-001-run-002", "accepted")["head_sha"].(string)
	r = h.run("run", "approve", "demo/ticket-001-run-002", "--sha", head)
	if want := "merged demo/ticket-001-run-002 as " + gittest.Git(t, repo, "rev-parse", "main")[:7] + "\n"; r.stdout != want {
		t.Fatalf("exit %d %q, want %q %s", r.code, r.stdout, want, r.stderr)
	}
}

func TestVerdictAndDecisionText(t *testing.T) {
	e := runstate.Event{Event: runstate.Decision, Step: "review", Round: 1, Detail: map[string]any{"rule": "loop_back", "next_step": "write", "next_round": 2}}
	detail := runText(app.RunDetail{Verdicts: []app.EvaluatorVerdict{{Step: "review", Round: 1, Evaluator: "audit", Outcome: "fail", Stale: true}}, Decisions: []runstate.Event{e}})
	log := logText(app.RunLogResult{Events: []runstate.Event{{Seq: 1, Event: runstate.EvaluatorFinished, Detail: map[string]any{"evaluator": "audit", "outcome": "fail"}}, e}, StaleVerdicts: map[int]bool{1: true}})
	for _, text := range []string{detail, log} {
		for _, want := range []string{"review", "audit", "fail", "stale", "loop_back", "write", "2"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %s in %s", want, text)
			}
		}
	}
}
