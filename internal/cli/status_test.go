package cli

import (
	"encoding/json"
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
		{[]string{"status", "demo/001"}, "usage_error"},
		{[]string{"status", "demo/001-1"}, "usage_error"},
		{[]string{"status", "demo/001-009"}, "not_found"},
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
	if !strings.HasPrefix(r.stdout, want+"RUN ") || !strings.Contains(r.stdout, "demo/001-001  waiting  quick     "+base[:7]) {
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

// TestStatusJSONBytes pins the exact --json encoding: one line, no HTML
// escaping, and a trailing newline.
func TestStatusJSONBytes(t *testing.T) {
	h := newHarness(t)
	if r := h.run("--json", "status"); r.code != 0 || r.stdout != `{"ok":true,"data":{"projects":[],"overall":{"running":false,"needs_attention":false,"error":true},"daemon":{"running":false,"draining":false,"executing_runs":0}}}`+"\n" {
		t.Errorf("exit %d %q", r.code, r.stdout)
	}
	want := `{"ok":false,"error":{"code":"usage_error","message":"invalid project name \"Bad<&>\""}}` + "\n"
	if r := h.run("--json", "status", "Bad<&>"); r.code != 1 || r.stdout != want {
		t.Errorf("exit %d %q", r.code, r.stdout)
	}
}

func TestPlainRunRendering(t *testing.T) {
	text := runText(app.RunDetail{
		RunSummary: app.RunSummary{
			Project: "demo", TicketID: "ticket-001", RunID: "ticket-001-run-001", State: "passed",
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
		{Seq: 2, TS: time.Unix(1, 0), Event: "change_started", Step: "implement", Round: 1},
	}})
	want := "1 1970-01-01T00:00:00Z run_queued actor=assistant comment=\"two\\nlines\"\n" +
		"2 1970-01-01T00:00:01Z change_started step=implement round=1\n"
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
	head := h.waitRun("ticket-001-run-001", "passed")["head_sha"].(string)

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
	if r := h.run("run", "update", run, "--sha", head); r.code != 0 || r.stdout != "queued demo/001-002\n" {
		t.Fatalf("exit %d %q %s", r.code, r.stdout, r.stderr)
	}
	if r := h.run("run", "merge", run, "--sha", head); r.stderr != "gm: superseded: cannot merge demo/001-001: run is superseded by demo/001-002\n" {
		t.Fatalf("exit %d %q", r.code, r.stderr)
	}
	head = h.waitRun("ticket-001-run-002", "passed")["head_sha"].(string)
	r = h.run("run", "approve", "demo/ticket-001-run-002", "--sha", head)
	merged := gittest.Git(t, repo, "rev-parse", "main")[:7]
	if want := "merged demo/001-002 as " + merged + "\n"; r.stdout != want {
		t.Fatalf("exit %d %q, want %q %s", r.code, r.stdout, want, r.stderr)
	}
	checkUpdatedTicket(t, h, merged)
}

// checkUpdatedTicket checks how the CLI presents a ticket whose first run was
// replaced by an update that merged.
func checkUpdatedTicket(t *testing.T, h *harness, merged string) {
	t.Helper()
	for _, c := range []struct {
		args  []string
		wants []string
	}{
		{[]string{"status", "--all"}, []string{
			"demo/001-001  superseded  quick ", "  → 002\n",
			"demo/001-002  merged      quick ", "  ← 001 (update); merged as " + merged + "\n",
		}},
		{[]string{"status", "demo/001-001"}, []string{
			"run              demo/001-001\n", "state            superseded\n", "superseded_by    → 002\n", "ticket           demo/001\n",
		}},
		{[]string{"status", "demo/001-002"}, []string{"parent_run       ← 001 (update)\n"}},
		{[]string{"ticket", "list"}, []string{"demo/001  closed             quick "}},
		{[]string{"ticket", "show", "demo/001"}, []string{
			"phase       closed\nsteps       002: implement passed, test passed, review passed\n", "\n\nRUN  STATE ", "\n002  merged      quick ", "\n001  superseded  quick ", "  ← 001 (update); merged as " + merged + "\n",
		}},
	} {
		r := h.run(c.args...)
		for _, want := range c.wants {
			if !strings.Contains(r.stdout, want) {
				t.Errorf("gm %v lacks %q:\n%s%s", c.args, want, r.stdout, r.stderr)
			}
		}
	}
	for _, args := range [][2]string{{"demo/001-002", "demo/ticket-001-run-002"}, {"demo/001-001", "demo/ticket-001-run-001"}} {
		for _, flags := range [][]string{nil, {"--json"}, {"--diff"}, {"--log"}} {
			short, long := h.run(append([]string{"status", args[0]}, flags...)...), h.run(append([]string{"status", args[1]}, flags...)...)
			if short != long || short.code != 0 {
				t.Errorf("status %v %v differ:\n%s\n%s", args, flags, short.stdout, long.stdout)
			}
		}
	}

	shown := h.run("ticket", "show", "demo/001", "--json").data(t)
	if shown["project"] != "demo" || shown["ticket_id"] != "ticket-001" || shown["phase"] != "closed" || len(shown["open_runs"].([]any)) != 0 {
		t.Fatalf("ticket show --json = %v", shown)
	}
	runs := shown["runs"].([]any)
	child, parent := runs[0].(map[string]any), runs[1].(map[string]any)
	if child["run_id"] != "ticket-001-run-002" || child["parent_run_id"] != "ticket-001-run-001" || child["parent_kind"] != "update" {
		t.Errorf("child = %v", child)
	}
	if parent["run_id"] != "ticket-001-run-001" || parent["state"] != "cancelled" || parent["reason"] != "superseded" || parent["superseded_by"] != "ticket-001-run-002" {
		t.Errorf("parent = %v", parent)
	}
	if log := h.run("status", "demo/001-002", "--log").stdout; !strings.Contains(log, "parent=ticket-001-run-001") {
		t.Errorf("--log must keep stored IDs:\n%s", log)
	}
}

func TestRunNote(t *testing.T) {
	child := app.RunSummary{State: runstate.Passed, ParentRunID: "ticket-001-run-002", ParentKind: "revise"}
	stale := child
	stale.Stale = true
	replaced := child
	replaced.State, replaced.Reason, replaced.SupersededBy = runstate.Cancelled, runstate.Superseded, "ticket-001-run-004"
	for _, c := range []struct {
		run  app.RunSummary
		want string
	}{
		{app.RunSummary{State: runstate.Passed}, ""},
		{app.RunSummary{State: runstate.Cancelled, Reason: runstate.Stopped}, "stopped"},
		{child, "← 002 (revise)"},
		{stale, "← 002 (revise); stale"},
		{replaced, "← 002 (revise); → 004"},
	} {
		if got := runNote(c.run); got != c.want {
			t.Errorf("runNote(%+v) = %q, want %q", c.run, got, c.want)
		}
	}
}

func TestTraceText(t *testing.T) {
	text := runText(app.RunDetail{Trace: []runstate.Span{
		{Kind: runstate.SpanQueue, DurationMS: 5000},
		{Kind: runstate.SpanEvaluator, Step: "review", Evaluator: "codex", Round: 2, DurationMS: 192_000},
		{Kind: runstate.SpanOutcome, State: runstate.Passed, DurationMS: 3_900_000, Live: true},
	}})
	for _, want := range []string{
		"stage            waiting  5s\n",
		"stage            review / codex · round 2  3m 12s\n",
		"stage            passed  1h 05m so far\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(runText(app.RunDetail{}), "stage") {
		t.Error("a run without a trace shows a stage")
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

func TestLogTextExplainsGuardsAndExecSteps(t *testing.T) {
	var events []runstate.Event
	for _, line := range []string{
		`{"seq":1,"event":"change_finished","step":"implement","round":1,"commit_sha":"aaaaaaaaaaaa","head_sha":"bbbbbbbbbbbb","detail":{"guards":["ancestry","protected_paths"]}}`,
		`{"seq":2,"event":"evaluator_started","step":"test","round":1,"detail":{"evaluator":"test","attempt":1,"cmd":["go","test","./..."]}}`,
		`{"seq":3,"event":"evaluator_finished","step":"test","round":1,"detail":{"evaluator":"test","outcome":"pass","summary":"","exit_code":0,"duration_ms":1500}}`,
	} {
		var e runstate.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	lines := strings.Split(logText(app.RunLogResult{Events: events}), "\n")
	for i, want := range []string{
		` change_finished step=implement round=1 commit=aaaaaaa head=bbbbbbb guards=ancestry,protected_paths`,
		` evaluator_started step=test round=1 cmd="go test ./..." evaluator="test"`,
		` evaluator_finished step=test round=1 exit_code=0 duration=1.5s evaluator="test" outcome="pass"`,
	} {
		if !strings.HasSuffix(lines[i], want) {
			t.Errorf("line %d = %q, want suffix %q", i+1, lines[i], want)
		}
	}
}
