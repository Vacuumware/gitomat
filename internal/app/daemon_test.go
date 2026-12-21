package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

type stepFunc = func(ctx context.Context, req runner.Request) (runner.Result, error)

const passVerdict = `{"verdict":"pass","summary":"Good.","findings":[]}`

func say(msg string) stepFunc {
	return func(context.Context, runner.Request) (runner.Result, error) {
		return runner.Result{FinalMessage: msg}, nil
	}
}

func writes(t *testing.T, name, content string) stepFunc {
	return func(_ context.Context, req runner.Request) (runner.Result, error) {
		gittest.WriteFile(t, req.Worktree, name, content)
		return runner.Result{}, nil
	}
}

func fakes(write, review stepFunc) map[string]runner.Runner {
	return map[string]runner.Runner{
		"codex":  runner.Fake{Label: "codex", Fn: write},
		"claude": runner.Fake{Label: "claude", Fn: review},
	}
}

// startDaemon runs a daemon until the returned function or test cleanup stops it.
func (f *runFixture) startDaemon(runners map[string]runner.Runner) (stop func()) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d, err := StartDaemon(ctx, f.st, f.getenv, DaemonOptions{Runners: runners, PollInterval: 10 * time.Millisecond})
	if err != nil {
		f.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Run(ctx)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		<-done
		d.Close()
	})
	f.t.Cleanup(stop)
	return stop
}

func (f *runFixture) setConfig(fn func(*store.Config)) {
	f.t.Helper()
	if err := f.st.UpdateConfig(func(c *store.Config) error { fn(c); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// waitSettled waits until the run is waiting at the gate or terminal.
func (f *runFixture) waitSettled(runID string) *run {
	f.t.Helper()
	var r *run
	eventually(f.t, runID+" to settle", func() bool {
		r = f.load(runID)
		return r.state.Terminal() || r.state.Status == runstate.WaitingGate
	})
	return r
}

func (f *runFixture) execute(runners map[string]runner.Runner) *run {
	f.t.Helper()
	runID := f.runNew("ticket-001")
	f.startDaemon(runners)
	return f.waitSettled(runID)
}

func eventNames(r *run) []string {
	var names []string
	for _, e := range r.events {
		name := e.Event
		if e.Step != "" {
			name += ":" + e.Step + ":" + strconv.Itoa(e.Round)
		}
		names = append(names, name)
	}
	return names
}

func (f *runFixture) stepFile(runID, name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.st.StepsDir("demo", runID), name))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func wantFailed(t *testing.T, r *run, reason string) {
	t.Helper()
	if r.state.Status != runstate.Failed || r.state.Reason != reason {
		t.Fatalf("state = %s (%s), want failed (%s)\nevents = %v", r.state.Status, r.state.Reason, reason, eventNames(r))
	}
}

func TestCrossModelWorkflowReachesGate(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["sh", "-c", "echo built > build.out; mkdir -p obj; echo x > obj/a.o"]`))
	reviews := 0
	r := f.execute(fakes(
		func(_ context.Context, req runner.Request) (runner.Result, error) {
			name := "feature.go"
			if strings.Contains(req.Prompt, "Prior Failure Context") {
				name = "fix.go"
			}
			gittest.WriteFile(t, req.Worktree, name, "package feature\n")
			return runner.Result{}, nil
		},
		func(_ context.Context, req runner.Request) (runner.Result, error) {
			if _, err := os.Stat(filepath.Join(req.Worktree, "build.out")); !os.IsNotExist(err) {
				t.Error("untracked build output reached the reviewer")
			}
			reviews++
			if reviews == 1 {
				return runner.Result{FinalMessage: `{"verdict":"fail","summary":"Needs a fix.","findings":[{"severity":"major","file":"feature.go","line":1,"message":"missing docs"}]}`}, nil
			}
			return runner.Result{FinalMessage: "```json\n" + passVerdict + "\n```"}, nil
		}))

	want := []string{
		"run_queued", "run_started",
		"step_started:implement:1", "step_finished:implement:1", "check_passed",
		"step_started:test:1", "step_finished:test:1",
		"step_started:review:1", "review_verdict:review:1", "step_failed:review:1", "loop_back:review:2",
		"step_started:implement:2", "step_finished:implement:2", "check_passed",
		"step_started:test:2", "step_finished:test:2",
		"step_started:review:2", "review_verdict:review:2", "step_finished:review:2",
		"check_passed", "gate_waiting:approve:2",
	}
	if got := eventNames(r); !slices.Equal(got, want) {
		t.Fatalf("events = %v\nwant %v", got, want)
	}

	started := r.events[2]
	if started.Runner != "codex" || started.Model != "writer-model" || started.StepType != "agent" || started.Detail["runner_version"] != "fake" {
		t.Fatalf("step_started = %+v", started)
	}
	head := r.state.CandidateSHA
	if ref := gittest.Git(t, f.repo, "rev-parse", gitx.ArchivedRef(testRun)); ref != head {
		t.Fatalf("archived ref = %s, candidate = %s", ref, head)
	}
	if log := gittest.Git(t, f.repo, "log", "--format=%s", "main.."+head); log != "gm: "+testRun+" implement r2\ngm: "+testRun+" implement r1" {
		t.Fatalf("commits = %q", log)
	}
	if files := gittest.Git(t, f.repo, "diff", "--name-only", "main", head); files != "feature.go\nfix.go" {
		t.Fatalf("changed files = %q", files)
	}

	prompt := f.stepFile(testRun, "implement-r2.prompt.md")
	for _, s := range []string{"Implement it.", "The ticket body.", "run_id: " + testRun, "Prior Failure Context", "failing step: review", "Needs a fix.", "missing docs"} {
		if !strings.Contains(prompt, s) {
			t.Errorf("implement prompt lacks %q:\n%s", s, prompt)
		}
	}
	prompt = f.stepFile(testRun, "review-r2.prompt.md")
	for _, s := range []string{"Review it.", "The ticket body.", "+++ b/fix.go", "+++ b/feature.go", `"verdict"`} {
		if !strings.Contains(prompt, s) {
			t.Errorf("review prompt lacks %q", s)
		}
	}
	if strings.Contains(prompt, "Prior Failure Context") {
		t.Error("review prompt contains the failure context")
	}
	if !strings.Contains(f.stepFile(testRun, "review-r1.verdict.json"), "missing docs") {
		t.Error("verdict not stored")
	}
}

func TestExecFailureLoopsBackWithOutput(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["sh", "-c", "test -f fix.txt || { echo assertion-out; echo assertion-err >&2; touch junk; exit 7; }"]`))
	r := f.execute(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		if strings.Contains(req.Prompt, "exit code: 7") {
			if _, err := os.Stat(filepath.Join(req.Worktree, "junk")); !os.IsNotExist(err) {
				t.Error("untracked output of the failed step was not cleaned")
			}
			gittest.WriteFile(t, req.Worktree, "fix.txt", "fixed")
		}
		return runner.Result{}, nil
	}, say(passVerdict)))
	if r.state.Status != runstate.WaitingGate {
		t.Fatalf("state = %+v", r.state)
	}
	prompt := f.stepFile(testRun, "implement-r2.prompt.md")
	for _, s := range []string{"failing step: test", "test -f fix.txt", "assertion-out", "assertion-err"} {
		if !strings.Contains(prompt, s) {
			t.Errorf("prompt lacks %q", s)
		}
	}
}

func TestStepGuardsFailTheRun(t *testing.T) {
	t.Parallel()
	ok := `["true"]`
	writeFile := func(name string) func(*testing.T) stepFunc {
		return func(t *testing.T) stepFunc { return writes(t, name, "x\n") }
	}
	gitThen := func(msg string, args ...string) func(*testing.T) stepFunc {
		return func(t *testing.T) stepFunc {
			return func(_ context.Context, req runner.Request) (runner.Result, error) {
				gittest.Git(t, req.Worktree, args...)
				return runner.Result{FinalMessage: msg}, nil
			}
		}
	}
	pass := func(*testing.T) stepFunc { return say(passVerdict) }
	for name, c := range map[string]struct {
		cmd           string
		write, review func(*testing.T) stepFunc
		reason        string
	}{
		"exec edits tracked file":  {`["sh", "-c", "echo x >> README.md"]`, writeFile("a"), pass, runstate.ReadonlyViolation},
		"exec commits":             {`["git", "-c", "user.name=a", "-c", "user.email=a@b", "commit", "--allow-empty", "-m", "x"]`, writeFile("a"), pass, runstate.ReadonlyViolation},
		"exec attaches HEAD":       {`["git", "checkout", "-q", "-b", "other"]`, writeFile("a"), pass, runstate.ReadonlyViolation},
		"exec cannot start":        {`["gm-no-such-command"]`, writeFile("a"), pass, runstate.RunnerError},
		"reviewer writes a file":   {ok, writeFile("a"), func(t *testing.T) stepFunc { return writes(t, "dir/note", "x") }, runstate.ReadonlyViolation},
		"writer attaches HEAD":     {ok, gitThen("", "checkout", "-q", "-b", "other"), pass, runstate.ReadonlyViolation},
		"writer rewrites history":  {ok, gitThen("", "reset", "-q", "--hard", "HEAD~1"), pass, runstate.AncestryViolation},
		"writer edits a workflow":  {ok, writeFile(".gitomat/workflows/default.md"), pass, runstate.ProtectedPath},
		"writer renames protected": {ok, gitThen("", "mv", ".gitomat/workflows/default.md", "moved.md"), pass, runstate.ProtectedPath},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(c.cmd))
			r := f.execute(fakes(c.write(t), c.review(t)))
			wantFailed(t, r, c.reason)
			if !f.worktreePresent(testRun) {
				t.Error("worktree of a failed run must be kept")
			}
			if c.reason == runstate.ProtectedPath {
				i := slices.IndexFunc(r.events, func(e runstate.Event) bool { return e.Event == runstate.CheckFailed })
				if i < 0 || !strings.Contains(strings.Join(anyStrings(r.events[i].Detail["paths"]), ","), ".gitomat/workflows/default.md") {
					t.Errorf("check_failed does not list the path: %+v", r.events)
				}
			}
		})
	}
}

func anyStrings(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, item := range list {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

func TestReviewsFailClosed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		res    runner.Result
		err    error
		reason string
	}{
		"prose":          {runner.Result{FinalMessage: "Looks good to me"}, nil, runstate.InvalidVerdict},
		"duplicate keys": {runner.Result{FinalMessage: `{"verdict":"fail","verdict":"pass","summary":"s","findings":[]}`}, nil, runstate.InvalidVerdict},
		"non-zero exit":  {runner.Result{ExitCode: 1, FinalMessage: passVerdict}, nil, runstate.RunnerError},
		"harness error":  {runner.Result{FinalMessage: passVerdict}, &runner.HarnessError{Msg: "usage limit hit"}, runstate.RunnerError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			r := f.execute(fakes(writes(t, "a", "x"), func(context.Context, runner.Request) (runner.Result, error) { return c.res, c.err }))
			wantFailed(t, r, c.reason)
			if msg := detailString(r.events[len(r.events)-1], "message"); msg == "" || c.err != nil && !strings.Contains(msg, "usage limit hit") {
				t.Errorf("run_failed message = %q", msg)
			}
		})
	}
}

func TestBlockerExhaustsRounds(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	r := f.execute(fakes(writes(t, "a", "x"), say(`{"verdict":"pass","summary":"s","findings":[{"severity":"blocker","message":"no"}]}`)))
	wantFailed(t, r, runstate.RoundsExhausted)
	loops := 0
	for _, e := range r.events {
		if e.Event == runstate.LoopBack {
			loops++
		}
	}
	// max_rounds: 2 allows 2 attempts, so 1 loop-back.
	if loops != 1 || r.state.Round != 2 {
		t.Fatalf("loops = %d, round = %d", loops, r.state.Round)
	}
}

// TestMaxRoundsCountsAttempts checks that max_rounds: N allows N attempts in
// total: max_rounds: 1 never loops back, and max_rounds: 3 loops back twice.
func TestMaxRoundsCountsAttempts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ maxRounds, wantLoops int }{{1, 0}, {3, 2}} {
		t.Run(strconv.Itoa(c.maxRounds), func(t *testing.T) {
			t.Parallel()
			wf := strings.Replace(workflowWithCmd(`["true"]`), "max_rounds: 2", "max_rounds: "+strconv.Itoa(c.maxRounds), 1)
			f := newRunFixture(t, wf)
			attempts := 0
			r := f.execute(fakes(writes(t, "a", "x"), func(context.Context, runner.Request) (runner.Result, error) {
				attempts++
				return runner.Result{FinalMessage: `{"verdict":"fail","summary":"s","findings":[]}`}, nil
			}))
			wantFailed(t, r, runstate.RoundsExhausted)
			loops := 0
			for _, e := range r.events {
				if e.Event == runstate.LoopBack {
					loops++
				}
			}
			if attempts != c.maxRounds || loops != c.wantLoops || r.state.Round != c.maxRounds {
				t.Fatalf("attempts = %d, loops = %d, round = %d", attempts, loops, r.state.Round)
			}
		})
	}
}

// TestIncludePriorFindings checks that a review step with
// include_prior_findings: true sees its previous failed verdict from round 2 on,
// while the default keeps every review prompt fresh.
func TestIncludePriorFindings(t *testing.T) {
	t.Parallel()
	for _, include := range []bool{true, false} {
		t.Run(strconv.FormatBool(include), func(t *testing.T) {
			t.Parallel()
			wf := strings.Replace(workflowWithCmd(`["true"]`), "max_rounds: 2", "max_rounds: 3", 1)
			if include {
				wf = strings.Replace(wf, "readonly: true", "readonly: true\n    include_prior_findings: true", 1)
			}
			f := newRunFixture(t, wf)
			reviews := 0
			r := f.execute(fakes(writes(t, "a", "x"), func(context.Context, runner.Request) (runner.Result, error) {
				reviews++
				if reviews < 3 {
					return runner.Result{FinalMessage: fmt.Sprintf(`{"verdict":"fail","summary":"Round %d needs work.","findings":[{"severity":"major","message":"finding of round %d"}]}`, reviews, reviews)}, nil
				}
				return runner.Result{FinalMessage: passVerdict}, nil
			}))
			if r.state.Status != runstate.WaitingGate {
				t.Fatalf("state = %+v\nevents = %v", r.state, eventNames(r))
			}
			r1 := f.stepFile(testRun, "review-r1.prompt.md")
			if strings.Contains(r1, "Prior Review Findings") {
				t.Errorf("round 1 review prompt contains prior findings:\n%s", r1)
			}
			for round, want := range map[int]string{2: "finding of round 1", 3: "finding of round 2"} {
				prompt := f.stepFile(testRun, "review-r"+strconv.Itoa(round)+".prompt.md")
				has := strings.Contains(prompt, "## Prior Review Findings")
				if has != include {
					t.Errorf("round %d: prior findings present = %v, want %v\n%s", round, has, include, prompt)
				}
				if include && (!strings.Contains(prompt, want) || !strings.Contains(prompt, "previous round: "+strconv.Itoa(round-1)) || !strings.Contains(prompt, "summary: Round "+strconv.Itoa(round-1)+" needs work.")) {
					t.Errorf("round %d: prior findings lack %q or its round:\n%s", round, want, prompt)
				}
				if include && strings.Contains(prompt, "\nverdict:") {
					t.Errorf("round %d prior findings contain a verdict line:\n%s", round, prompt)
				}
				if include && round == 3 && strings.Contains(prompt, "finding of round 1") {
					t.Errorf("round 3 shows round 1 findings instead of the previous round:\n%s", prompt)
				}
				if strings.Contains(prompt, "Prior Failure Context") {
					t.Errorf("round %d review prompt contains the failure context", round)
				}
			}
		})
	}
}

func TestStepTimeouts(t *testing.T) {
	t.Parallel()
	hang := func(ctx context.Context, _ runner.Request) (runner.Result, error) {
		<-ctx.Done()
		return runner.Result{}, ctx.Err()
	}
	t.Run("agent", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t, workflowWithCmd(`["true"]`))
		f.setConfig(func(c *store.Config) { c.Defaults.StepTimeout = store.Duration(50 * time.Millisecond) })
		wantFailed(t, f.execute(fakes(hang, say(passVerdict))), runstate.Timeout)
	})
	t.Run("exec without on_fail", func(t *testing.T) {
		t.Parallel()
		wf := strings.Replace(workflowWithCmd(`["sleep", "300"]`), "on_fail: implement", "timeout: 50ms", 1)
		f := newRunFixture(t, wf)
		wantFailed(t, f.execute(fakes(say(""), say(passVerdict))), runstate.Timeout)
	})
	t.Run("exec follows on_fail", func(t *testing.T) {
		t.Parallel()
		wf := strings.Replace(workflowWithCmd(`["sleep", "300"]`), "on_fail: implement", "on_fail: implement\n    timeout: 50ms", 1)
		f := newRunFixture(t, wf)
		wantFailed(t, f.execute(fakes(say(""), say(passVerdict))), runstate.RoundsExhausted)
		if p := f.stepFile(testRun, "implement-r2.prompt.md"); !strings.Contains(p, "timed out after 50ms") {
			t.Errorf("prompt = %s", p)
		}
	})
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	eventually(t, path, func() bool {
		data, _ := os.ReadFile(path)
		var err error
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil && strings.HasSuffix(string(data), "\n")
	})
	return pid
}

// TestStopKillsGrandchildren uses the real process supervisor for both kinds
// of step; the agent is a script standing in for the codex CLI.
func TestStopKillsGrandchildren(t *testing.T) {
	t.Parallel()
	const script = `sleep 300 & echo $! > "$GM_ARTIFACTS_DIR/pid"; wait`
	for name, agent := range map[string]bool{"agent": true, "exec": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd, runners := `["sh", "-c", 'sleep 300 & echo $! > "$GM_ARTIFACTS_DIR/pid"; wait']`, fakes(say(""), say(passVerdict))
			if agent {
				bin := filepath.Join(t.TempDir(), "codex")
				if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = --version ] && exit 0\n"+script+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				cmd, runners["codex"] = `["true"]`, runner.Codex{Bin: bin}
			}
			f := newRunFixture(t, workflowWithCmd(cmd))
			f.runNew("ticket-001")
			f.startDaemon(runners)
			pid := readPID(t, filepath.Join(f.st.ArtifactsDir("demo", testRun), "pid"))
			if _, err := f.stop(testRun); err != nil {
				t.Fatal(err)
			}
			eventually(t, "grandchild to die", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
			eventually(t, "worktree removal", func() bool { return !f.worktreePresent(testRun) })
			if r := f.load(testRun); r.state.Status != runstate.Cancelled || r.events[len(r.events)-1].Event != runstate.RunStopped {
				t.Fatalf("events = %v", eventNames(r))
			}
		})
	}
}

// launchHook runs fn while the step is being launched, before OnStart.
type launchHook struct {
	runner.Fake
	fn func()
}

func (h launchHook) Run(ctx context.Context, req runner.Request) (runner.Result, error) {
	h.fn()
	return h.Fake.Run(ctx, req)
}

func TestStopDuringLaunch(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	stopped, killed := make(chan error, 1), make(chan struct{})
	runners := fakes(nil, say(passVerdict))
	runners["codex"] = launchHook{
		Fake: runner.Fake{Label: "codex", Fn: func(ctx context.Context, _ runner.Request) (runner.Result, error) {
			<-ctx.Done()
			close(killed)
			return runner.Result{}, ctx.Err()
		}},
		fn: func() {
			go func() {
				_, err := f.stop(testRun)
				stopped <- err
			}()
			select {
			case err := <-stopped:
				t.Errorf("stop completed during launch: %v", err)
				stopped <- err
			case <-time.After(50 * time.Millisecond):
			}
		},
	}
	f.startDaemon(runners)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	<-killed
	eventually(t, "worktree removal", func() bool { return !f.worktreePresent(testRun) })
	if r := f.load(testRun); r.state.Status != runstate.Cancelled {
		t.Fatalf("state = %+v", r.state)
	}
}

func TestStopBeforeLaunchNeverStartsStep(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	runners := fakes(func(context.Context, runner.Request) (runner.Result, error) {
		t.Error("step started after the stop")
		return runner.Result{}, nil
	}, say(passVerdict))
	runners["codex"] = versionHook{runners["codex"], func() {
		if _, err := f.stop(testRun); err != nil {
			t.Error(err)
		}
	}}
	f.startDaemon(runners)
	if r := f.waitSettled(testRun); r.state.Status != runstate.Cancelled {
		t.Fatalf("state = %+v", r.state)
	}
	eventually(t, "worktree removal", func() bool { return !f.worktreePresent(testRun) })
}

// versionHook runs fn between the claim of a run and its first launch.
type versionHook struct {
	runner.Runner
	fn func()
}

func (h versionHook) Version(ctx context.Context) (string, error) {
	h.fn()
	return h.Runner.Version(ctx)
}

func TestConcurrentClaimAndStop(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.startDaemon(fakes(writes(t, "a", "x"), say(passVerdict)))
	for i := range 6 {
		runID := f.runNew("ticket-001")
		time.Sleep(time.Duration(i) * 4 * time.Millisecond)
		if _, err := f.stop(runID); err != nil {
			t.Fatal(err)
		}
		eventually(t, "worktree removal", func() bool { return !f.worktreePresent(runID) })
	}
	runIDs, _ := f.st.ListRunIDs("demo")
	for _, id := range runIDs {
		r := f.load(id)
		if r.state.Status != runstate.Cancelled || r.events[len(r.events)-1].Event != runstate.RunStopped {
			t.Errorf("%s: %v", id, eventNames(r))
		}
	}
}

func TestSchedulerRespectsConcurrencyAndFIFO(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	one := 1
	f.setConfig(func(c *store.Config) { c.Limits.MaxConcurrentSteps = &one })
	second := f.runNew(f.newTicket("Second"))
	first := f.runNew("ticket-001")

	var mu sync.Mutex
	running, order := 0, []string{}
	f.startDaemon(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		mu.Lock()
		running++
		if running > 1 {
			t.Error("more than max_concurrent_steps steps are running")
		}
		order = append(order, filepath.Base(req.Worktree))
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return runner.Result{}, nil
	}, say(passVerdict)))
	for _, id := range []string{first, second} {
		if r := f.waitSettled(id); r.state.Status != runstate.WaitingGate {
			t.Fatalf("%s: %+v", id, r.state)
		}
	}
	if !slices.Equal(order, []string{second, first}) {
		t.Fatalf("order = %v", order)
	}
}

// blockRunLock makes every append to a run fail until the returned function
// is called.
func (f *runFixture) blockRunLock(runID string) (unblock func()) {
	f.t.Helper()
	path := filepath.Join(f.st.RunDir("demo", runID), "run.lock")
	if err := os.RemoveAll(path); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *runFixture) idleDaemon(runners map[string]runner.Runner) *Daemon {
	f.t.Helper()
	d, err := StartDaemon(context.Background(), f.st, f.getenv, DaemonOptions{Runners: runners, PollInterval: 10 * time.Millisecond})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { d.Close() })
	return d
}

func TestChildWaitsUntilParentIsSuperseded(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	unrelated := f.runNew(f.newTicket("Unrelated"))
	child := f.queueRevision(testRun)
	unblock := f.blockRunLock(testRun)
	d := f.idleDaemon(fakes(writes(t, "a", "x"), say(passVerdict)))

	schedule := func() {
		var wg sync.WaitGroup
		d.schedule(context.Background(), &wg)
		wg.Wait()
	}
	schedule()
	if s := f.load(testRun).state.Status; s != runstate.WaitingGate {
		t.Fatalf("parent = %s, want the supersede to have failed", s)
	}
	if s := f.load(child).state.Status; s != runstate.Queued {
		t.Fatalf("child = %s while its parent is not superseded", s)
	}
	if s := f.load(unrelated).state.Status; s != runstate.WaitingGate {
		t.Fatalf("unrelated run = %s, want it to be executed", s)
	}

	unblock()
	schedule()
	if s := f.load(testRun).state; s.SupersededBy != child {
		t.Fatalf("parent = %+v", s)
	}
	if s := f.load(child).state.Status; s != runstate.WaitingGate {
		t.Fatalf("child = %s after the repair", s)
	}
}

// TestClaimReconcilesFirst covers a project that changed between the
// scheduler's poll and the claim.
func TestClaimReconcilesFirst(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	d := f.idleDaemon(nil)
	child := f.queueRevision(testRun)

	unblock := f.blockRunLock(testRun)
	if e, err := d.claim(context.Background(), "demo", child); e != nil || err != nil {
		t.Fatalf("claim = %v, %v while the parent cannot be repaired", e, err)
	}
	if s := f.load(child).state.Status; s != runstate.Queued {
		t.Fatalf("child = %s", s)
	}

	unblock()
	if e, err := d.claim(context.Background(), "demo", child); e == nil || err != nil {
		t.Fatalf("claim = %v, %v", e, err)
	}
	if s := f.load(testRun).state; s.SupersededBy != child || f.worktreePresent(testRun) {
		t.Fatalf("parent = %+v, want it superseded before the child started", s)
	}
	if s := f.load(child).state.Status; s != runstate.Running {
		t.Fatalf("child = %s", s)
	}
}

func TestInvalidFrozenWorkflow(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	if err := os.WriteFile(f.st.WorkflowSnapshotPath("demo", testRun), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.startDaemon(fakes(say(""), say(passVerdict)))
	wantFailed(t, f.waitSettled(testRun), runstate.WorkflowInvalid)
}

func TestDaemonRestart(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	waiting := f.runNew(f.newTicket("Waiting"))
	f.waitAtGate(waiting)
	f.runNew("ticket-001")
	started := make(chan struct{})
	stop := f.startDaemon(fakes(func(ctx context.Context, _ runner.Request) (runner.Result, error) {
		close(started)
		<-ctx.Done()
		return runner.Result{}, ctx.Err()
	}, nil))
	<-started
	stop()
	if s := f.load(testRun).state.Status; s != runstate.Running {
		t.Fatalf("state after shutdown = %s", s)
	}
	queued := f.runNew(f.newTicket("Queued"))

	d, err := StartDaemon(context.Background(), f.st, f.getenv, DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	r := f.load(testRun)
	wantFailed(t, r, runstate.Interrupted)
	if last := r.events[len(r.events)-1]; last.Event != runstate.RunInterrupted {
		t.Fatalf("last event = %+v", last)
	}
	if !f.worktreePresent(testRun) || !f.worktreePresent(waiting) {
		t.Fatal("worktrees of interrupted and waiting runs must be kept")
	}
	if f.load(queued).state.Status != runstate.Queued || f.load(waiting).state.Status != runstate.WaitingGate {
		t.Fatal("queued and waiting runs must survive a restart")
	}
}

// TestInterruptedRunProcessIsNotKilled covers a daemon that crashed: startup
// must not signal processes on the basis of anything recorded on disk.
func TestInterruptedRunProcessIsNotKilled(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	child, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "sleep 300"}, &os.ProcAttr{Sys: &syscall.SysProcAttr{Setpgid: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		syscall.Kill(-child.Pid, syscall.SIGKILL)
		child.Wait()
	}()
	f.appendEvents(testRun, runstate.Event{Event: runstate.RunStarted},
		runstate.Event{Event: runstate.StepStarted, Step: "implement", Detail: map[string]any{"pid": child.Pid}})
	d, err := StartDaemon(context.Background(), f.st, f.getenv, DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	wantFailed(t, f.load(testRun), runstate.Interrupted)
	var status syscall.WaitStatus
	if pid, err := syscall.Wait4(child.Pid, &status, syscall.WNOHANG, nil); err != nil || pid != 0 {
		t.Fatalf("process ended: pid %d, %v, %v", pid, status, err)
	}
}

func TestDaemonSingleInstance(t *testing.T) {
	t.Parallel()
	st, getenv := newStore(t)
	d, err := StartDaemon(context.Background(), st, getenv, DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = StartDaemon(context.Background(), st, getenv, DaemonOptions{})
	wantCode(t, err, CodeDaemonRunning)
	d.Close()
	d, err = StartDaemon(context.Background(), st, getenv, DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

func TestRevisionRunPrompts(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	base := gittest.Git(t, f.repo, "rev-parse", "main")
	gittest.Git(t, f.repo, "update-ref", gitx.ArchivedRef(testRun), base)
	if err := f.st.CreateRunDir("demo", testRun); err != nil {
		t.Fatal(err)
	}
	ticket, _ := os.ReadFile(f.st.TicketPath("demo", "ticket-001"))
	for path, data := range map[string]string{
		f.st.TicketSnapshotPath("demo", testRun):   string(ticket),
		f.st.WorkflowSnapshotPath("demo", testRun): workflowWithCmd(`["true"]`),
	} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := &run{st: f.st, project: "demo", id: testRun}
	if err := r.append(runstate.Event{
		Event: runstate.RunQueued, Actor: "carol", ParentKind: "revise", BaseSHA: base, HeadSHA: base,
		Detail: map[string]any{"workflow": "default", "start_step": "implement", "comment": "Rename the flag."},
	}); err != nil {
		t.Fatal(err)
	}
	f.startDaemon(fakes(writes(t, "a.txt", "x\n"), say(passVerdict)))
	if got := f.waitSettled(testRun); got.state.Status != runstate.WaitingGate {
		t.Fatalf("state = %+v", got.state)
	}
	prompt := f.stepFile(testRun, "implement-r1.prompt.md")
	for _, s := range []string{"From carol:", "Rename the flag.", "Limit your changes to the requested revision."} {
		if !strings.Contains(prompt, s) {
			t.Errorf("prompt lacks %q", s)
		}
	}
	if !strings.Contains(f.stepFile(testRun, "review-r1.prompt.md"), "Changes Since the Parent Run") {
		t.Error("review prompt lacks the incremental diff")
	}
}

// TestPriorFindingsClearedAfterPass checks that a review step which passed
// and is run again because a later step looped back does not see its earlier
// passing verdict, even with include_prior_findings: true.
func TestPriorFindingsClearedAfterPass(t *testing.T) {
	t.Parallel()
	wf := `---
schema_version: 1
name: default
max_rounds: 3
steps:
  - id: implement
    type: agent
    runner: codex
  - id: review
    type: agent
    runner: claude
    readonly: true
    include_prior_findings: true
    on_fail: implement
  - id: test
    type: exec
    cmd: ["sh", "-c", "test -f pass-test"]
    on_fail: implement
  - id: approve
    type: gate
---

## implement
Implement it.

## review
Review it.
`
	f := newRunFixture(t, wf)
	r := f.execute(fakes(
		func(_ context.Context, req runner.Request) (runner.Result, error) {
			gittest.WriteFile(t, req.Worktree, "a.txt", "x\n")
			if strings.Contains(req.Prompt, "Prior Failure Context") {
				gittest.WriteFile(t, req.Worktree, "pass-test", "x\n")
			}
			return runner.Result{}, nil
		},
		say(passVerdict)))
	if r.state.Status != runstate.WaitingGate {
		t.Fatalf("state = %+v\nevents = %v", r.state, eventNames(r))
	}
	if names := eventNames(r); !slices.Contains(names, "loop_back:test:2") || !slices.Contains(names, "step_started:review:2") {
		t.Fatalf("expected the test step to loop back and the review to run again: %v", names)
	}
	for _, round := range []string{"1", "2"} {
		if prompt := f.stepFile(testRun, "review-r"+round+".prompt.md"); strings.Contains(prompt, "Prior Review Findings") {
			t.Errorf("review round %s prompt contains prior findings after a passing review:\n%s", round, prompt)
		}
	}
}
