package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	workflows "github.com/vacuumware/gitomat/internal/workflow"
)

const (
	firstRun  = "ticket-001-run-001"
	secondRun = "ticket-001-run-002"

	// deadline bounds every wait for the daemon or a subprocess.
	deadline = 60 * time.Second

	workflow = `---
schema_version: 2
name: default
steps:
  - {name: implement, change: {runner: codex}}
  - {name: test, check: [{run: ["test", "-f", "README.md"]}]}
  - {name: review, check: [{runner: claude}]}
---

## implement
Implement it.

## review
Review it.
`

	// fakeCodex picks its work from the prompt, which it gets as an argument.
	fakeCodex = `#!/bin/sh
if [ "$1" = --version ]; then echo "codex 1.0"; exit; fi
case "$*" in
*"Say more"*) echo more >> feature.txt ;;
*"Write other"*) echo other > other.txt ;;
*"Hang"*) echo $$ > "$GM_ARTIFACTS_DIR/pid"; exec sleep 120 ;;
*) echo feature > feature.txt ;;
esac
`
	// fakeClaude can fail a marked review once. Every attempt has its own
	// artifacts directory, so the marker is kept in their parent.
	fakeClaude = `#!/bin/sh
if [ "$1" = --version ]; then echo "claude 1.0"; exit; fi
if grep -q "Fail once" && mkdir "$GM_ARTIFACTS_DIR/../attempt" 2>/dev/null; then exit 1; fi
echo '{"type":"result","subtype":"success","is_error":false,"result":"{\"verdict\":\"pass\",\"summary\":\"Good.\",\"findings\":[]}"}'
`
)

// TestEndToEnd drives the built gm binary with shell scripts on PATH standing
// in for the harness CLIs.
func TestEndToEnd(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "gm"), "./cmd/gm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for name, script := range map[string]string{"codex": fakeCodex, "claude": fakeClaude} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, scenario := range map[string]func(*factory){
		"review": reviewOnly, "resume": resumeReview, "CLI loop": cliLoop, "phone loop": phoneLoop, "stale branch": staleBranch, "stop running run": stopRunningRun,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scenario(newFactory(t, bin))
		})
	}
}

// TestVersionLdflags checks that a release build's -ldflags override reaches
// gm --version alongside the build info go build embeds.
func TestVersionLdflags(t *testing.T) {
	t.Parallel()
	gm := filepath.Join(t.TempDir(), "gm")
	build := exec.Command("go", "build", "-o", gm,
		"-ldflags", "-X github.com/vacuumware/gitomat/internal/version.override=v9.9.9-test", "./cmd/gm")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(gm, "--version", "--json").Output()
	if err != nil {
		t.Fatalf("gm --version: %v", err)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Version   string `json:"version"`
			GoVersion string `json:"go_version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !env.OK || env.Data.Version != "v9.9.9-test" || env.Data.GoVersion == "" {
		t.Fatalf("version payload = %s", out)
	}
}

// factory is one state directory with the project "demo", driven only through
// the gm binary in bin.
type factory struct {
	t     *testing.T
	bin   string
	state string
	repo  string
	// base is the tip of the target branch before any run lands.
	base string
	env  []string
	// origin is the http://host:port of the daemon once up has returned.
	origin string
}

func newFactory(t *testing.T, bin string) *factory {
	t.Helper()
	f := &factory{t: t, bin: bin, state: filepath.Join(t.TempDir(), "state"), repo: gittest.NewRepo(t, "demo", "main")}
	gittest.WriteFile(t, f.repo, ".gitomat/workflows/default.md", workflow)
	gittest.Git(t, f.repo, "add", ".gitomat")
	gittest.Git(t, f.repo, "commit", "--quiet", "-m", "Add workflow")
	f.base = f.git("rev-parse", "main")
	// The environment is built from scratch because the tests themselves may
	// run inside a gm step, whose GM_WORKER_RUN makes gm refuse mutations.
	f.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GM_STATE_DIR=" + f.state,
	}
	f.gm(nil, "init", f.repo)
	return f
}

func (f *factory) git(args ...string) string {
	f.t.Helper()
	return gittest.Git(f.t, f.repo, args...)
}

// exec runs gm with --json and returns its exit code, payload, and error code.
func (f *factory) exec(args ...string) (exit int, data json.RawMessage, errCode string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "gm"), append(args, "--json")...)
	cmd.Env = f.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		f.t.Fatalf("gm %v: %v", args, err)
	}
	var res struct {
		OK    bool
		Data  json.RawMessage
		Error struct{ Code string }
	}
	if err := json.Unmarshal(out, &res); err != nil {
		f.t.Fatalf("gm %v: %v\n%s%s", args, err, out, &stderr)
	}
	exit = cmd.ProcessState.ExitCode()
	if res.OK != (exit == 0) {
		f.t.Fatalf("gm %v: exit %d with %s", args, exit, out)
	}
	return exit, res.Data, res.Error.Code
}

// gm runs a command that must succeed and decodes its payload into out.
func (f *factory) gm(out any, args ...string) {
	f.t.Helper()
	_, data, errCode := f.exec(args...)
	if errCode != "" {
		f.t.Fatalf("gm %v: %s", args, errCode)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			f.t.Fatalf("gm %v: %v", args, err)
		}
	}
}

// newRun creates a ticket and queues its first run.
func (f *factory) newRun(title, actor string) string {
	f.t.Helper()
	var ticket app.Ticket
	f.gm(&ticket, "ticket", "new", "demo", "--title", title, "--body", "The body.", "--actor", actor)
	if ticket.Title != title || ticket.CreatedBy != actor {
		f.t.Fatalf("ticket new = %+v", ticket)
	}
	var run app.RunNewResult
	f.gm(&run, "run", "new", "demo/"+ticket.TicketID, "--actor", actor)
	if run.State != runstate.Waiting {
		f.t.Fatalf("run new = %+v", run)
	}
	return run.RunID
}

// up starts gm up and stops it when the test ends.
func (f *factory) up() {
	f.t.Helper()
	cmd := exec.Command(filepath.Join(f.bin, "gm"), "up", "--listen", "127.0.0.1:0", "--json")
	cmd.Env = f.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		f.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		kill := time.AfterFunc(deadline, func() { cmd.Process.Kill() })
		defer kill.Stop()
		if err := cmd.Wait(); err != nil {
			f.t.Errorf("gm up: %v", err)
		}
		if f.t.Failed() {
			f.t.Logf("stderr of gm up:\n%s", &stderr)
		}
	})

	kill := time.AfterFunc(deadline, func() { cmd.Process.Kill() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	kill.Stop()
	if err != nil {
		f.t.Fatalf("gm up printed no readiness line: %v", err)
	}
	var ready struct {
		OK   bool
		Data struct {
			Listen string
			PID    int
		}
	}
	if err := json.Unmarshal([]byte(line), &ready); err != nil || !ready.OK || ready.Data.PID != cmd.Process.Pid {
		f.t.Fatalf("readiness line = %q, %v", line, err)
	}
	f.origin = "http://" + ready.Data.Listen
}

// eventually polls cond until it holds.
func (f *factory) eventually(what string, cond func() bool) {
	f.t.Helper()
	for end := time.Now().Add(deadline); !cond(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			f.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (f *factory) status(runID string) app.RunDetail {
	f.t.Helper()
	var d app.RunDetail
	f.gm(&d, "status", "demo/"+runID)
	return d
}

// waitGate waits until the run waits for its operator.
func (f *factory) waitGate(runID string) app.RunDetail {
	f.t.Helper()
	var d app.RunDetail
	f.eventually(runID+" to reach its gate", func() bool {
		d = f.status(runID)
		if d.State == runstate.Error || d.State == runstate.Cancelled {
			f.t.Fatalf("%s is %s: %s %s", runID, d.State, d.Reason, d.Message)
		}
		return d.State == runstate.Passed
	})
	return d
}

func (f *factory) events(runID string) []runstate.Event {
	f.t.Helper()
	var log app.RunLogResult
	f.gm(&log, "status", "demo/"+runID, "--log")
	return log.Events
}

// wantActors checks which events of the run carry which actor, as "event actor".
func (f *factory) wantActors(runID string, want ...string) {
	f.t.Helper()
	var got []string
	for _, e := range f.events(runID) {
		if e.Actor != "" {
			got = append(got, e.Event+" "+e.Actor)
		}
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("%s actors = %q, want %q", runID, got, want)
	}
}

// wantSquashed checks that main is one commit on parent with candidate's tree.
func (f *factory) wantSquashed(parent, candidate string) {
	f.t.Helper()
	if got := f.git("log", "-1", "--format=%P", "main"); got != parent {
		f.t.Errorf("parents of main = %q, want %s", got, parent)
	}
	if f.git("rev-parse", "main^{tree}") != f.git("rev-parse", candidate+"^{tree}") {
		f.t.Errorf("main does not have the tree of the candidate %s", candidate)
	}
}

func cliLoop(f *factory) {
	t := f.t
	if run := f.newRun("Add feature", "assistant"); run != firstRun {
		t.Fatalf("run ID = %s", run)
	}
	f.up()
	head := f.waitGate(firstRun).HeadSHA

	var child app.RunChildResult
	f.gm(&child, "run", "revise", "demo/"+firstRun, "--sha", head, "--comment", "Say more.", "--actor", "reviewer")
	if child.RunID != secondRun || child.ParentRunID != firstRun {
		t.Fatalf("run revise = %+v", child)
	}
	if d := f.status(firstRun); d.State != runstate.Cancelled || d.SupersededBy != secondRun {
		t.Errorf("revised run is %s, superseded by %q", d.State, d.SupersededBy)
	}

	head = f.waitGate(secondRun).HeadSHA
	var approved app.RunApproveResult
	f.gm(&approved, "run", "merge", "demo/"+secondRun, "--sha", head, "--actor", "alice")
	if approved.State != runstate.Merged || approved.MergedSHA != f.git("rev-parse", "main") {
		t.Errorf("run approve = %+v", approved)
	}
	f.wantSquashed(f.base, head)
	if content := f.git("show", "main:feature.txt"); content != "feature\nmore" {
		t.Errorf("feature.txt = %q", content)
	}
	if d := f.status(secondRun); d.State != runstate.Merged || d.WorktreePresent {
		t.Errorf("approved run is %s, worktree present: %t", d.State, d.WorktreePresent)
	}
	f.wantActors(firstRun, "run_queued assistant", "run_superseded reviewer")
	f.wantActors(secondRun, "run_queued reviewer", "land_requested alice")
}

var client = &http.Client{
	Timeout:       deadline,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// page fetches a run page and returns it with the SHA hidden in its forms.
func (f *factory) page(runPath string) (body, sha string) {
	f.t.Helper()
	resp, err := client.Get(f.origin + runPath)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		f.t.Fatalf("GET %s = %d, %v\n%s", runPath, resp.StatusCode, err, data)
	}
	if m := regexp.MustCompile(`name="sha" value="([0-9a-f]{40})"`).FindSubmatch(data); m != nil {
		sha = string(m[1])
	}
	return string(data), sha
}

// post submits a form of the run page and returns where it redirects to.
func (f *factory) post(target string, form url.Values) string {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.origin+target, strings.NewReader(form.Encode()))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", f.origin)
	resp, err := client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		f.t.Fatalf("POST %s = %d", target, resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

func phoneLoop(f *factory) {
	t := f.t
	const (
		firstPath  = "/projects/demo/runs/" + firstRun
		secondPath = "/projects/demo/runs/" + secondRun
	)
	f.newRun("Add feature", "alice")
	f.up()
	head := f.waitGate(firstRun).HeadSHA
	_, sha := f.page(firstPath)
	if sha != head {
		t.Fatalf("the forms carry sha %q, want %s", sha, head)
	}
	if loc := f.post(firstPath+"/revise", url.Values{"sha": {sha}, "comment": {"Say more."}}); loc != secondPath {
		t.Fatalf("revise redirects to %s", loc)
	}

	head = f.waitGate(secondRun).HeadSHA
	if _, sha = f.page(secondPath); sha != head {
		t.Fatalf("the forms carry sha %q, want %s", sha, head)
	}
	if loc := f.post(secondPath+"/merge", url.Values{"sha": {sha}}); loc != secondPath {
		t.Fatalf("approve redirects to %s", loc)
	}
	if body, _ := f.page(secondPath); !strings.Contains(body, "Merged as") || strings.Contains(body, "<form") {
		t.Errorf("page of the merged run:\n%s", body)
	}
	f.wantSquashed(f.base, head)
	f.wantActors(firstRun, "run_queued alice", "run_superseded web")
	f.wantActors(secondRun, "run_queued web", "land_requested web")
}

func staleBranch(f *factory) {
	t := f.t
	first, second := f.newRun("Add feature", "alice"), f.newRun("Write other", "alice")
	f.up()
	firstHead, secondHead := f.waitGate(first).HeadSHA, f.waitGate(second).HeadSHA
	f.gm(nil, "run", "approve", "demo/"+first, "--sha", firstHead, "--actor", "alice")
	landed := f.git("rev-parse", "main")

	exit, _, errCode := f.exec("run", "approve", "demo/"+second, "--sha", secondHead, "--actor", "alice")
	if exit != 2 || errCode != app.CodeStaleBranch {
		t.Fatalf("approving the stale run: exit %d, %s", exit, errCode)
	}
	if d := f.status(second); d.State != runstate.Passed || !d.Stale {
		t.Fatalf("stale run is %s, stale: %t", d.State, d.Stale)
	}

	var child app.RunChildResult
	f.gm(&child, "run", "update", "demo/"+second, "--sha", secondHead, "--actor", "alice")
	d := f.waitGate(child.RunID)
	if d.ParentRunID != second || d.BaseSHA != landed || d.Stale {
		t.Errorf("updated run = %+v", d.RunSummary)
	}
	var steps []string
	for _, e := range f.events(child.RunID) {
		if e.Event == runstate.ChangeFinished || e.Event == runstate.EvaluatorFinished {
			steps = append(steps, e.Step)
		}
	}
	if !slices.Equal(steps, []string{"implement", "test", "review"}) {
		t.Errorf("the update ran %v, want all steps", steps)
	}

	f.gm(nil, "run", "approve", "demo/"+child.RunID, "--sha", d.HeadSHA, "--actor", "alice")
	if state := f.status(child.RunID).State; state != runstate.Merged {
		t.Errorf("approved update is %s", state)
	}
	f.wantSquashed(landed, d.HeadSHA)
	if files := f.git("diff", "--name-only", f.base, "main"); files != "feature.txt\nother.txt" {
		t.Errorf("files landed on main = %q", files)
	}
}

func stopRunningRun(f *factory) {
	t := f.t
	f.newRun("Hang", "alice")
	f.up()
	pidFile := filepath.Join(store.New(f.state, os.Getenv).ArtifactsDir("demo", firstRun), "pid")
	pid := 0
	f.eventually("the agent to start", func() bool {
		data, err := os.ReadFile(pidFile)
		if err != nil || !bytes.HasSuffix(data, []byte("\n")) {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	})
	if d := f.status(firstRun); d.State != runstate.Working || !d.WorktreePresent {
		t.Fatalf("run is %s, worktree present: %t", d.State, d.WorktreePresent)
	}

	var stopped app.RunStopResult
	f.gm(&stopped, "run", "stop", "demo/"+firstRun, "--actor", "alice")
	if stopped.State != runstate.Cancelled || stopped.Idempotent {
		t.Errorf("run stop = %+v", stopped)
	}
	// The daemon removes the worktree only after the agent has exited.
	f.eventually("the worktree to be removed", func() bool { return !f.status(firstRun).WorktreePresent })
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the agent process %d still exists: %v", pid, err)
	}
	events := f.events(firstRun)
	if last := events[len(events)-1]; last.Event != runstate.RunStopped {
		t.Errorf("last event = %+v", last)
	}
	f.wantActors(firstRun, "run_queued alice", "run_stopped alice")
	if got := f.git("rev-parse", "main"); got != f.base {
		t.Errorf("main moved to %s", got)
	}
}

func reviewOnly(f *factory)   { runReview(f, false) }
func resumeReview(f *factory) { runReview(f, true) }

func runReview(f *factory, resume bool) {
	review := `---
schema_version: 2
name: review
steps:
  - name: inspect
    check:
      - {id: first, runner: claude}
      - {id: second, runner: claude}
---

## first
Check correctness.

## second
Check readability.
`
	if resume {
		review += "Fail once.\n"
	}
	gittest.WriteFile(f.t, f.repo, ".gitomat/workflows/review.md", review)
	f.git("add", ".gitomat")
	f.git("commit", "-m", "Add review")
	var plan workflows.Plan
	f.gm(&plan, "workflow", "explain", "demo", "review")
	if len(plan.Rules) != 5 || len(plan.Steps) != 1 || len(plan.Steps[0].Invocations) != 2 || plan.Steps[0].Invocations[1].Timeout == "" {
		f.t.Fatal(plan)
	}
	f.gm(nil, "ticket", "new", "demo", "--title", "Inspect", "--workflow", "review", "--actor", "alice")
	f.gm(nil, "run", "new", "demo/ticket-001", "--actor", "alice")
	f.up()
	if resume {
		f.eventually("evaluator error", func() bool { return f.status(firstRun).State == runstate.Error })
		f.gm(nil, "run", "resume", "demo/"+firstRun, "--actor", "alice")
	}
	d := f.waitGate(firstRun)
	if d.HeadSHA != d.BaseSHA {
		f.t.Fatal(d)
	}
	for _, a := range d.Actions {
		if a.Action == "merge" || a.Action == "revise" {
			f.t.Fatal(d.Actions)
		}
	}
	if len(d.Decisions) == 0 || d.Decisions[len(d.Decisions)-1].Detail["rule"] != workflows.RuleAllAccepted {
		f.t.Fatal(d.Decisions)
	}
	page, sha := f.page("/projects/demo/runs/" + firstRun)
	if sha != "" || strings.Contains(page, "/merge") || !strings.Contains(page, `<span class="sb-badge sb-badge--ok">passed</span>`) {
		f.t.Fatal(page)
	}
	counts := map[string]int{}
	for _, e := range f.events(firstRun) {
		if e.Event == runstate.EvaluatorStarted {
			counts[e.Detail["evaluator"].(string)]++
		}
	}
	second := 1
	if resume {
		second++
	}
	if counts["first"] != 1 || counts["second"] != second {
		f.t.Fatal(counts)
	}
}
