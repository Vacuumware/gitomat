package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
)

const cliWorkflow = `---
schema_version: 2
name: quick
steps:
  - {name: implement, change: {runner: codex}}
  - {name: test, check: [{run: ["test", "-f", "feature.txt"]}]}
  - {name: review, check: [{runner: claude}]}
---

## implement
Implement it.

## review
Review it.
`

func newRunHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.env["GM_ACTOR"] = "alice"
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/quick.md", cliWorkflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add workflow")
	for _, args := range [][]string{{"init", repo}, {"ticket", "new", "demo", "--title", "Feature", "--workflow", "quick"}} {
		if r := h.run(args...); r.code != 0 {
			t.Fatalf("%v: %s", args, r.stderr)
		}
	}
	return h
}

func TestRunNewAndStopCLI(t *testing.T) {
	h := newRunHarness(t)
	delete(h.env, "GM_ACTOR")
	for _, args := range [][]string{{"run", "new", "demo/ticket-001"}, {"run", "stop", "demo/ticket-001-run-001"}} {
		if r := h.run(append(args, "--json")...); r.code != 1 || r.errorCode(t) != "actor_required" {
			t.Fatalf("%v: exit %d %s", args, r.code, r.stdout)
		}
	}

	d := h.run("run", "new", "--actor", "assistant", "demo/ticket-001", "--json").data(t)
	if len(d) != 4 || d["project"] != "demo" || d["ticket_id"] != "ticket-001" || d["run_id"] != "ticket-001-run-001" || d["state"] != "waiting" {
		t.Fatalf("run new = %v", d)
	}
	if r := h.run("run", "new", "demo/ticket-001", "--actor", "a", "--json"); r.code != 2 || r.errorCode(t) != "ticket_busy" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	if r := h.run("run", "new", "demo/001", "--actor", "a"); r.stderr != "gm: ticket_busy: demo/001 has an active run demo/001-001 (waiting)\n" {
		t.Fatalf("exit %d %q", r.code, r.stderr)
	}
	if r := h.run("ticket", "delete", "demo/ticket-001", "--json"); r.code != 2 || r.errorCode(t) != "ticket_has_active_run" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	stop := []string{"run", "stop", "demo/ticket-001-run-001", "--actor", "a"}
	if r := h.run(stop...); r.code != 0 || r.stdout != "stopped demo/001-001\n" {
		t.Fatalf("exit %d %q %s", r.code, r.stdout, r.stderr)
	}
	d = h.run(append(stop, "--json")...).data(t)
	if len(d) != 3 || d["run_id"] != "ticket-001-run-001" || d["state"] != "cancelled" || d["idempotent"] != true {
		t.Fatalf("run stop = %v", d)
	}
	if r := h.run("run", "stop", "demo/001-001", "--actor", "a"); r.stdout != "stopped demo/001-001 (already stopped)\n" {
		t.Fatalf("exit %d %q %s", r.code, r.stdout, r.stderr)
	}
	if r := h.run("run", "new", "demo/001", "--actor", "a"); r.stdout != "queued demo/001-002\n" {
		t.Fatalf("stdout = %q %s", r.stdout, r.stderr)
	}
	if r := h.run("run", "stop", "ticket-001-run-001", "--actor", "a", "--json"); r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	if r := h.run("run", "stop", "demo/ticket-001-run-009", "--actor", "a", "--json"); r.code != 1 || r.errorCode(t) != "not_found" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	h.run(stop[0], stop[1], "demo/ticket-001-run-002", "--actor", "a")
	h.run("ticket", "delete", "demo/ticket-001")
	if r := h.run("run", "new", "demo/ticket-001", "--actor", "a", "--json"); r.code != 2 || r.errorCode(t) != "ticket_deleted" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
}

func TestCLINeverRunsNotifyCommand(t *testing.T) {
	h := newRunHarness(t)
	path := filepath.Join(h.state, "config.yaml")
	config, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	config = append(config, "notify:\n  command: [\"false\"]\n  on: [cancelled]\n"...)
	if err := os.WriteFile(path, config, 0o644); err != nil {
		t.Fatal(err)
	}
	h.run("run", "new", "demo/001")
	r := h.run("run", "stop", "demo/001-001", "--json")
	if r.code != 0 || r.data(t)["state"] != "cancelled" || r.stderr != "" {
		t.Fatalf("exit %d %s %q", r.code, r.stdout, r.stderr)
	}
}

func TestUpRejectsBadListenAddress(t *testing.T) {
	h := newHarness(t)
	if r := h.run("up", "--listen", "0.0.0.0:0", "--json"); r.code != 1 || r.errorCode(t) != "validation_error" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	h.env["GM_LISTEN"] = "192.0.2.1:80"
	if r := h.run("up", "--json"); r.code != 1 || r.errorCode(t) != "invalid_config" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
}

// passingReview prints what claude prints for a review that passes.
const passingReview = `cat >/dev/null; echo '{"type":"result","subtype":"success","is_error":false,"result":"{\"verdict\":\"pass\",\"summary\":\"Good.\",\"findings\":[{\"severity\":\"nit\",\"file\":\"feature.txt\",\"line\":1,\"message\":\"typo\"}]}"}'`

// harnessBin returns a directory with shell scripts standing in for the
// codex and claude CLIs.
func harnessBin(t *testing.T, codex, claude string) string {
	t.Helper()
	bin := t.TempDir()
	for name, script := range map[string]string{"codex": codex, "claude": claude} {
		body := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo " + name + " 1.0; exit; fi\n" + script + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

// startUp runs gm up with shell scripts standing in for the harness CLIs on
// PATH. The returned function stops it and returns its exit code and any
// stdout after the readiness line.
func (h *harness) startUp(codex, claude string) (ready upResult, stop func() (int, string)) {
	h.t.Helper()
	h.t.Setenv("PATH", harnessBin(h.t, codex, claude)+":"+os.Getenv("PATH"))

	pr, pw := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		code := Main([]string{"up", "--listen", "127.0.0.1:0", "--json"}, strings.NewReader(""), pw, io.Discard, func(k string) (string, bool) {
			v, ok := h.env[k]
			return v, ok
		})
		pw.Close()
		exit <- code
	}()
	out := bufio.NewReader(pr)
	line, err := out.ReadString('\n')
	if err != nil {
		h.t.Fatal(err)
	}
	var env struct {
		OK   bool
		Data upResult
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil || !env.OK || env.Data.PID != os.Getpid() {
		h.t.Fatalf("ready = %q, %v", line, err)
	}
	return env.Data, func() (int, string) {
		h.t.Helper()
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			h.t.Fatal(err)
		}
		rest, _ := io.ReadAll(out)
		return <-exit, string(rest)
	}
}

// waitRun polls gm status until the run reaches the wanted state and returns
// its payload.
func (h *harness) waitRun(runID, state string) map[string]any {
	h.t.Helper()
	var d map[string]any
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		d = h.run("status", "demo/"+runID, "--json").data(h.t)
		if d["state"] == state {
			return d
		}
		if d["state"] == "error" || d["state"] == "failed" || d["state"] == "cancelled" {
			break
		}
	}
	// The caller still has to stop gm up, so the test goes on.
	h.t.Errorf("%s did not reach %s: %v", runID, state, d)
	return d
}

func TestUpRunsTicketToGate(t *testing.T) {
	h := newRunHarness(t)
	ready, stop := h.startUp("echo feature > feature.txt", passingReview)
	resp, err := http.Get("http://" + ready.Listen + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET / = %d", resp.StatusCode)
	}
	if r := h.run("up", "--listen", "127.0.0.1:0", "--json"); r.code != 1 || r.errorCode(t) != app.CodeDaemonRunning {
		t.Fatalf("second gm up: exit %d %s", r.code, r.stdout)
	}
	h.run("run", "new", "demo/ticket-001")
	h.waitRun("ticket-001-run-001", "passed")
	if code, rest := stop(); code != 0 || rest != "" {
		t.Fatalf("exit %d, extra stdout %q", code, rest)
	}
}

func TestUpServesWebpage(t *testing.T) {
	h := newRunHarness(t)
	h.env["GM_ALLOWED_ORIGIN"] = "https://gitomat.example"
	ready, stop := h.startUp("echo feature > feature.txt", passingReview)
	defer stop()
	h.run("run", "new", "demo/ticket-001")
	head, _ := h.waitRun("ticket-001-run-001", "passed")["head_sha"].(string)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	const runPath = "/projects/demo/runs/ticket-001-run-001"
	approve := func(origin string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://"+ready.Listen+runPath+"/approve", strings.NewReader("sha="+head))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location")
	}
	if code, _ := approve("https://evil.example"); code != http.StatusForbidden {
		t.Errorf("foreign origin: status %d", code)
	}
	// The second approval repeats the first and succeeds as idempotent.
	for _, origin := range []string{"https://gitomat.example", "http://" + ready.Listen} {
		if code, loc := approve(origin); code != http.StatusSeeOther || loc != runPath {
			t.Errorf("origin %s: status %d, redirect %q", origin, code, loc)
		}
	}
	h.waitRun("ticket-001-run-001", "merged")
}

// TestAssistantLoop is the CLI loop of intent success criterion 2.
func TestAssistantLoop(t *testing.T) {
	h := newRunHarness(t)
	delete(h.env, "GM_ACTOR")
	repo := h.run("status", "demo", "--json").data(t)["projects"].([]any)[0].(map[string]any)["repo_path"].(string)
	_, stop := h.startUp(`case "$*" in *"Say more"*) echo more >> feature.txt;; *) echo feature > feature.txt;; esac`, passingReview)
	defer stop()

	ticket := h.run("ticket", "new", "demo", "--title", "Loop", "--workflow", "quick", "--actor", "assistant", "--json").data(t)["ticket_id"].(string)
	first := h.run("run", "new", "demo/"+ticket, "--actor", "assistant", "--json").data(t)["run_id"].(string)
	d := h.waitRun(first, "passed")
	// The worker removes the worktree after it records the passed state.
	for deadline := time.Now().Add(10 * time.Second); d["worktree_present"] != false && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		d = h.run("status", "demo/"+first, "--json").data(t)
	}
	head, _ := d["head_sha"].(string)
	if len(head) != 40 || len(d["findings"].([]any)) != 1 || d["update_conflict"] != nil || d["worktree_present"] != false {
		t.Fatalf("status = %v", d)
	}
	diff := h.run("status", "--diff", "demo/"+first, "--json").data(t)["files"].([]any)
	if f := diff[0].(map[string]any); len(diff) != 1 || f["path"] != "feature.txt" || !strings.Contains(f["patch"].(string), "+feature") {
		t.Fatalf("diff = %v", diff)
	}

	revise := []string{"run", "revise", "demo/" + first, "--sha", head[:7], "--json"}
	if r := h.run(append(revise, "--comment", "x")...); r.code != 1 || r.errorCode(t) != "actor_required" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	revise = append(revise, "--actor", "assistant")
	for _, comment := range [][]string{nil, {"--comment", " \t"}, {"--comment="}, {"--comment", "-"}} {
		if r := h.run(append(revise, comment...)...); r.code != 1 || r.errorCode(t) != "comment_required" {
			t.Fatalf("%q: exit %d %s", comment, r.code, r.stdout)
		}
	}
	res := h.runStdin(strings.NewReader("Say more\nplease.\n"), append(revise, "--comment", "-")...).data(t)
	second, _ := res["run_id"].(string)
	if len(res) != 5 || second != ticket+"-run-002" || res["parent_run_id"] != first || res["state"] != "waiting" || res["ticket_id"] != ticket {
		t.Fatalf("revise = %v", res)
	}
	head = h.waitRun(second, "passed")["head_sha"].(string)

	approve := []string{"run", "approve", "demo/" + second, "--sha", head, "--actor", "assistant", "--json"}
	res = h.run(approve...).data(t)
	if len(res) != 4 || res["run_id"] != second || res["state"] != "merged" || res["idempotent"] != false ||
		res["merged_sha"] != gittest.Git(t, repo, "rev-parse", "main") {
		t.Fatalf("approve = %v", res)
	}
	if res = h.run(approve...).data(t); res["idempotent"] != true {
		t.Fatalf("repeated approve = %v", res)
	}
	if content := gittest.Git(t, repo, "show", "main:feature.txt"); content != "feature\nmore" {
		t.Fatalf("landed content = %q", content)
	}
	if r := h.run("run", "approve", "demo/"+first, "--sha", head, "--actor", "assistant", "--json"); r.code != 2 || r.errorCode(t) != "superseded" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	events := h.run("status", "demo/"+second, "--log", "--json").data(t)["events"].([]any)
	actors := map[string]any{}
	for _, e := range events {
		e := e.(map[string]any)
		if e["actor"] != nil {
			actors[e["event"].(string)] = e["actor"]
		}
	}
	if len(actors) != 2 || actors["run_queued"] != "assistant" || actors["land_requested"] != "assistant" {
		t.Fatalf("actors = %v", actors)
	}
	if comment := events[0].(map[string]any)["detail"].(map[string]any)["comment"]; comment != "Say more\nplease." {
		t.Fatalf("comment = %q", comment)
	}
}

// TestStatusShowsHarnessFailure covers claude reporting a usage limit on
// stdout while exiting with an error.
func TestStatusShowsHarnessFailure(t *testing.T) {
	h := newRunHarness(t)
	limit, err := os.ReadFile("../runner/testdata/claude_usage_limit.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "limit.json")
	if err := os.WriteFile(fixture, limit, 0o644); err != nil {
		t.Fatal(err)
	}
	_, stop := h.startUp("echo feature > feature.txt", `cat >/dev/null; cat "`+fixture+`"; exit 1`)
	defer stop()
	h.run("run", "new", "demo/ticket-001")
	d := h.waitRun("ticket-001-run-001", "error")
	msg, _ := d["message"].(string)
	if d["reason"] != "runner_error" || !strings.Contains(msg, "You've hit your 5-hour limit") || d["worktree_present"] != true {
		t.Fatalf("status = %v", d)
	}
	r := h.run("status", "demo/ticket-001-run-001")
	if !strings.Contains(r.stdout, "runner_error") || !strings.Contains(r.stdout, "You've hit your 5-hour limit") {
		t.Fatalf("plain status = %s", r.stdout)
	}
	if r := h.run("status", "demo"); !strings.Contains(r.stdout, "failed_worktrees  1\n") || !strings.Contains(r.stdout, "demo/001-001  error  ") {
		t.Fatalf("plain status = %s", r.stdout)
	}
}

func TestWorkflowCommands(t *testing.T) {
	h := newRunHarness(t)
	p := h.run("workflow", "explain", "demo", "quick", "--json").data(t)
	if len(p["rules"].([]any)) != 5 || len(p["steps"].([]any)) != 3 {
		t.Fatal(p)
	}
	out := h.run("workflow", "explain", "demo", "quick")
	for _, want := range []string{"max_rounds", "change", "check", "runner=claude", "timeout="} {
		if !strings.Contains(out.stdout, want) {
			t.Error(out)
		}
	}
	implement := p["steps"].([]any)[0].(map[string]any)["invocations"].([]any)[0].(map[string]any)
	if implement["prompt"] != "Implement it." {
		t.Errorf("implement = %v", implement)
	}
	if r := h.run("run", "revise", "demo/ticket-001-run-001", "--step", "review", "--json"); r.errorCode(t) != "usage_error" {
		t.Fatal(r)
	}

	if r := h.run("workflow", "list", "demo"); r.code != 0 || r.stdout != "NAME   PATH\nquick  .gitomat/workflows/quick.md\n" {
		t.Errorf("workflow list = %d %q", r.code, r.stdout)
	}
	if r := h.run("workflow", "show", "demo", "quick"); r.code != 0 || r.stdout != cliWorkflow || r.stderr != "" {
		t.Errorf("workflow show = %d %q %q", r.code, r.stdout, r.stderr)
	}
	s := h.run("workflow", "show", "demo", "quick", "--json").data(t)
	if s["name"] != "quick" || s["branch"] != "main" || s["text"] != cliWorkflow || s["plan"] == nil {
		t.Errorf("workflow show --json = %v", s)
	}
	h.run("run", "new", "demo/ticket-001")
	if r := h.run("workflow", "show", "demo/001-001"); r.code != 0 || r.stdout != cliWorkflow {
		t.Errorf("workflow show of a run = %d %q %q", r.code, r.stdout, r.stderr)
	}
	for _, args := range [][]string{{"demo"}, {"demo/ticket-001-run-001", "quick"}, {"Demo", "quick"}} {
		if r := h.run(append([]string{"workflow", "show", "--json"}, args...)...); r.errorCode(t) != "usage_error" {
			t.Errorf("workflow show %v = %s", args, r.stdout)
		}
	}
	if r := h.run("workflow", "show", "demo", "missing", "--json"); r.errorCode(t) != "not_found" {
		t.Errorf("workflow show of a missing workflow = %s", r.stdout)
	}
}
