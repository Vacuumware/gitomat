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
		return !r.state.Busy() && (r.state.Status == runstate.Error || !f.worktreePresent(runID))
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
	if r.state.Status != runstate.Error || r.state.Reason != reason {
		t.Fatalf("state = %s (%s), want error (%s)\nevents = %v", r.state.Status, r.state.Reason, reason, eventNames(r))
	}
}

func TestCrossModelWorkflowReachesGate(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["sh", "-c", "echo built > build.out; mkdir -p obj; echo x > obj/a.o"]`))
	reviews := 0
	r := f.execute(fakes(
		func(_ context.Context, req runner.Request) (runner.Result, error) {
			name := "feature.go"
			if strings.Contains(req.Prompt, "Change Context") {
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

	if r.state.Status != runstate.Passed || r.state.Round != 2 {
		t.Fatal(eventNames(r))
	}
	started := r.events[1]
	if started.Runner != "codex" || started.Model != "writer-model" || started.Detail["runner_version"] != "fake" {
		t.Fatal(started)
	}
	for _, e := range r.events {
		switch e.Event {
		case runstate.ChangeFinished:
			if fmt.Sprint(e.Detail["guards"]) != "[ancestry protected_paths]" {
				t.Errorf("change_finished guards = %v", e.Detail["guards"])
			}
		case runstate.EvaluatorStarted:
			if _, ok := e.Detail["cmd"]; e.Step == "test" && !ok {
				t.Errorf("exec evaluator_started lacks cmd: %+v", e)
			}
		case runstate.EvaluatorFinished:
			if _, ok := e.Detail["exit_code"]; !ok {
				t.Errorf("evaluator_finished lacks exit_code: %+v", e)
			}
		}
	}
	head := r.state.HeadSHA
	if ref := gittest.Git(t, f.repo, "rev-parse", gitx.ArchivedRef(testRun)); ref != head {
		t.Fatalf("archived ref = %s, candidate = %s", ref, head)
	}
	if log := gittest.Git(t, f.repo, "log", "--format=%s", "main.."+head); log != "gm: "+testRun+" implement r2\ngm: "+testRun+" implement r1" {
		t.Fatalf("commits = %q", log)
	}
	if files := gittest.Git(t, f.repo, "diff", "--name-only", "main", head); files != "feature.go\nfix.go" {
		t.Fatalf("changed files = %q", files)
	}

	prompt := f.stepFile(testRun, "implement-r2-a1.prompt.md")
	for _, s := range []string{"Implement it.", "The ticket body.", "run_id: " + testRun, "Change Context", "Needs a fix.", "missing docs"} {
		if !strings.Contains(prompt, s) {
			t.Errorf("implement prompt lacks %q:\n%s", s, prompt)
		}
	}
	prompt = f.stepFile(testRun, "review-r2-a1.prompt.md")
	for _, s := range []string{"Review it.", "The ticket body.", "fix.go", "feature.go", "git diff " + r.state.BaseSHA + ".." + head, `"verdict"`} {
		if !strings.Contains(prompt, s) {
			t.Errorf("review prompt lacks %q", s)
		}
	}
	if strings.Contains(prompt, "+++ b/fix.go") {
		t.Error("review prompt embeds the diff")
	}
	if strings.Contains(prompt, "missing docs") || strings.Contains(prompt, "Change Context") {
		t.Error("review prompt contains the failure context")
	}
	if !strings.Contains(f.stepFile(testRun, "review-r1-a1.verdict.json"), "missing docs") {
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
	if r.state.Status != runstate.Passed {
		t.Fatalf("state = %+v", r.state)
	}
	prompt := f.stepFile(testRun, "implement-r2-a1.prompt.md")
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

		"exec cannot start": {`["gm-no-such-command"]`, writeFile("a"), pass, runstate.RunnerError},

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
				i := slices.IndexFunc(r.events, func(e runstate.Event) bool { return e.Event == runstate.RunEnded })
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
		res runner.Result
		err error
	}{
		"prose":          {runner.Result{FinalMessage: "Looks good to me"}, nil},
		"duplicate keys": {runner.Result{FinalMessage: `{"verdict":"fail","verdict":"pass","summary":"s","findings":[]}`}, nil},
		"non-zero exit":  {runner.Result{ExitCode: 1, FinalMessage: passVerdict}, nil},
		"harness error":  {runner.Result{FinalMessage: passVerdict}, &runner.HarnessError{Msg: "usage limit hit"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			r := f.execute(fakes(writes(t, "a", "x"), func(context.Context, runner.Request) (runner.Result, error) { return c.res, c.err }))
			wantFailed(t, r, runstate.RunnerError)
			if msg := detailString(r.events[len(r.events)-2], "summary"); msg == "" || c.err != nil && !strings.Contains(msg, "usage limit hit") {
				t.Errorf("run_failed message = %q", msg)
			}
		})
	}
}

func TestBlockerExhaustsRounds(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	r := f.execute(fakes(writes(t, "a", "x"), say(`{"verdict":"pass","summary":"s","findings":[{"severity":"blocker","message":"no"}]}`)))
	if r.state.Status != runstate.Failed || lastOf(r).Detail["rule"] != "budget_exhausted" {
		t.Fatal(eventNames(r))
	}
	loops := 0
	for _, e := range r.events {
		if e.Detail["rule"] == "loop_back" {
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
			if r.state.Status != runstate.Failed || lastOf(r).Detail["rule"] != "budget_exhausted" {
				t.Fatal(eventNames(r))
			}
			loops := 0
			for _, e := range r.events {
				if e.Detail["rule"] == "loop_back" {
					loops++
				}
			}
			if attempts != c.maxRounds || loops != c.wantLoops || r.state.Round != c.maxRounds {
				t.Fatalf("attempts = %d, loops = %d, round = %d", attempts, loops, r.state.Round)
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
	t.Run("exec without on_reject", func(t *testing.T) {
		t.Parallel()
		wf := strings.Replace(workflowWithCmd(`["sleep", "300"]`), "    on_reject: implement", "        timeout: 50ms", 1)
		f := newRunFixture(t, wf)
		if r := f.execute(fakes(say(""), say(passVerdict))); r.state.Status != runstate.Failed {
			t.Fatal(eventNames(r))
		}
	})
	t.Run("exec follows on_reject", func(t *testing.T) {
		t.Parallel()
		wf := strings.Replace(workflowWithCmd(`["sleep", "300"]`), "    on_reject: implement", "        timeout: 50ms\n    on_reject: implement", 1)
		f := newRunFixture(t, wf)
		if r := f.execute(fakes(say(""), say(passVerdict))); r.state.Status != runstate.Failed {
			t.Fatal(eventNames(r))
		}
		if p := f.stepFile(testRun, "implement-r2-a1.prompt.md"); !strings.Contains(p, "timed out after 50ms") {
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
			pidFile := "test-r1-a1/pid"
			if agent {
				pidFile = "pid"
				bin := filepath.Join(t.TempDir(), "codex")
				if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = --version ] && exit 0\n"+script+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				cmd, runners["codex"] = `["true"]`, runner.Codex{Bin: bin}
			}
			f := newRunFixture(t, workflowWithCmd(cmd))
			f.runNew("ticket-001")
			f.startDaemon(runners)
			pid := readPID(t, filepath.Join(f.st.ArtifactsDir("demo", testRun), pidFile))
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
		if r := f.waitSettled(id); r.state.Status != runstate.Passed {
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
	if s := f.load(testRun).state.Status; s != runstate.Passed {
		t.Fatalf("parent = %s, want the supersede to have failed", s)
	}
	if s := f.load(child).state.Status; s != runstate.Waiting {
		t.Fatalf("child = %s while its parent is not superseded", s)
	}
	if s := f.load(unrelated).state.Status; s != runstate.Passed {
		t.Fatalf("unrelated run = %s, want it to be executed", s)
	}

	unblock()
	schedule()
	if s := f.load(testRun).state; s.SupersededBy != child {
		t.Fatalf("parent = %+v", s)
	}
	if s := f.load(child).state.Status; s != runstate.Passed {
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
	if s := f.load(child).state.Status; s != runstate.Waiting {
		t.Fatalf("child = %s", s)
	}

	unblock()
	if e, err := d.claim(context.Background(), "demo", child); e == nil || err != nil {
		t.Fatalf("claim = %v, %v", e, err)
	}
	if s := f.load(testRun).state; s.SupersededBy != child || f.worktreePresent(testRun) {
		t.Fatalf("parent = %+v, want it superseded before the child started", s)
	}
	if s := f.load(child).state.Status; s != runstate.Waiting {
		t.Fatalf("child = %s", s)
	}
}

func TestClaimErrorKeepsRunQueued(t *testing.T) {
	t.Parallel()
	for name, path := range map[string]func(*runFixture) string{
		"settings": func(f *runFixture) string { return f.st.ConfigPath() },
		"ticket":   func(f *runFixture) string { return f.st.TicketSnapshotPath("demo", testRun) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			f.runNew("ticket-001")
			d := f.idleDaemon(nil)
			file := path(f)
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			// A directory in place of the file makes reading it fail.
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(file, 0o755); err != nil {
				t.Fatal(err)
			}
			if e, err := d.claim(context.Background(), "demo", testRun); e != nil || err == nil {
				t.Fatalf("claim = %v, %v, want an error", e, err)
			}
			if r := f.load(testRun); r.state.Status != runstate.Waiting || len(r.events) != 1 {
				t.Fatalf("state = %+v, events = %v", r.state, eventNames(r))
			}

			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if e, err := d.claim(context.Background(), "demo", testRun); e == nil || err != nil {
				t.Fatalf("claim after the repair = %v, %v", e, err)
			}
		})
	}
}

func TestEvaluatorsGetOwnArtifactsDir(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: review
    check:
      - {id: first, runner: codex}
      - {id: second, runner: claude}
---
## first
Review it.
## second
Review it.
`)
	dirs := map[string]string{}
	runDirs := map[string]string{}
	review := func(id string) stepFunc {
		return func(_ context.Context, req runner.Request) (runner.Result, error) {
			dirs[id] = req.ArtifactsDir
			runDirs[id] = req.RunArtifactsDir
			if !slices.Contains(req.Env, "GM_ARTIFACTS_DIR="+req.ArtifactsDir) || !strings.Contains(req.Prompt, "GM_ARTIFACTS_DIR: "+req.ArtifactsDir+"\n") {
				t.Errorf("%s: env = %q, prompt = %s", id, req.Env, req.Prompt)
			}
			if entries, err := os.ReadDir(req.ArtifactsDir); err != nil || len(entries) != 0 {
				t.Errorf("%s: artifacts = %v, %v, want an empty directory", id, entries, err)
			}
			gittest.WriteFile(t, req.ArtifactsDir, "shot.png", id)
			return runner.Result{FinalMessage: passVerdict}, nil
		}
	}
	f.runNew("ticket-001")
	stop := f.startDaemon(fakes(review("first"), review("second")))
	r := f.waitSettled(testRun)
	stop()
	if r.state.Status != runstate.Passed {
		t.Fatal(eventNames(r))
	}
	root := f.st.ArtifactsDir("demo", testRun)
	if dirs["first"] != filepath.Join(root, "first-r1-a1") || dirs["second"] != filepath.Join(root, "second-r1-a1") {
		t.Fatalf("artifact directories = %v", dirs)
	}
	if runDirs["first"] != root || runDirs["second"] != root {
		t.Fatalf("run artifact directories = %v, want %s", runDirs, root)
	}
	if got := f.runStatus(testRun).Artifacts; !slices.Equal(got, []string{"first-r1-a1/shot.png", "second-r1-a1/shot.png"}) {
		t.Fatalf("listed artifacts = %q", got)
	}
}

func TestEvaluatorRejectsPlantedArtifactsDir(t *testing.T) {
	const planted = "review-r1-a1"
	for _, c := range []struct {
		name      string
		plant     func(root, outside string) error
		resumable bool
	}{
		{"directory", func(root, _ string) error {
			return os.Mkdir(filepath.Join(root, planted), 0o755)
		}, true},
		{"symlink", func(root, outside string) error {
			return os.Symlink(outside, filepath.Join(root, planted))
		}, true},
		{"dangling symlink", func(root, outside string) error {
			return os.Symlink(filepath.Join(outside, "missing"), filepath.Join(root, planted))
		}, true},
		{"symlinked parent", func(root, outside string) error {
			if err := os.Remove(root); err != nil {
				return err
			}
			return os.Symlink(outside, root)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: edit
    change: {runner: codex}
  - name: review
    check: [{runner: claude}]
---
## edit
Edit.
## review
Review it.
`)
			outside := t.TempDir()
			edit := func(_ context.Context, req runner.Request) (runner.Result, error) {
				gittest.WriteFile(t, req.Worktree, "feature.txt", "feature")
				return runner.Result{}, c.plant(req.ArtifactsDir, outside)
			}
			var reviewed []string
			review := func(_ context.Context, req runner.Request) (runner.Result, error) {
				reviewed = append(reviewed, filepath.Base(req.ArtifactsDir))
				return runner.Result{FinalMessage: passVerdict}, nil
			}
			f.runNew("ticket-001")
			stop := f.startDaemon(fakes(edit, review))
			r := f.waitSettled(testRun)
			stop()
			wantFailed(t, r, runstate.RunnerError)
			if !slices.Contains(eventNames(r), runstate.ChangeFinished+":edit:1") || len(reviewed) != 0 {
				t.Fatalf("events = %v, reviewed in %q", eventNames(r), reviewed)
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("symlink target = %v, %v, want it untouched", entries, err)
			}
			if !c.resumable {
				return
			}
			if _, err := RunResume(t.Context(), f.st, f.getenv, "demo/"+testRun, "alice"); err != nil {
				t.Fatal(err)
			}
			stop = f.startDaemon(fakes(edit, review))
			r = f.waitSettled(testRun)
			stop()
			if r.state.Status != runstate.Passed || !slices.Equal(reviewed, []string{"review-r1-a2"}) {
				t.Fatalf("events = %v, reviewed in %q", eventNames(r), reviewed)
			}
		})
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
	passed := f.runNew(f.newTicket("Passed"))
	f.waitAtGate(passed)
	f.runNew("ticket-001")
	started := make(chan struct{})
	stop := f.startDaemon(fakes(func(ctx context.Context, _ runner.Request) (runner.Result, error) {
		close(started)
		<-ctx.Done()
		return runner.Result{}, ctx.Err()
	}, nil))
	<-started
	stop()
	if s := f.load(testRun).state.Status; s != runstate.Working {
		t.Fatalf("state after shutdown = %s", s)
	}
	waiting := f.runNew(f.newTicket("Waiting"))

	d, err := StartDaemon(context.Background(), f.st, f.getenv, DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	r := f.load(testRun)
	wantFailed(t, r, runstate.Interrupted)
	if last := r.events[len(r.events)-1]; last.Event != runstate.RunEnded {
		t.Fatalf("last event = %+v", last)
	}
	if !f.worktreePresent(testRun) || f.worktreePresent(passed) {
		t.Fatal("only the worktree of the interrupted run must be kept")
	}
	if f.load(waiting).state.Status != runstate.Waiting || f.load(passed).state.Status != runstate.Passed {
		t.Fatal("waiting and passed runs must survive a restart")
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
	f.appendEvents(testRun, runstate.Event{Event: runstate.ChangeStarted, Round: 1, CommitSHA: f.load(testRun).state.HeadSHA, Step: "implement", Detail: map[string]any{"pid": child.Pid}})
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
func TestReviewOnlyResume(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: review
    check:
      - {id: first, runner: codex}
      - {id: second, runner: claude}
---
## first
Inspect the ticket.
## second
Check correctness.
`)
	plan, err := ExplainWorkflow(t.Context(), f.st, "demo", "default")
	if err != nil || len(plan.Steps) != 1 || len(plan.Steps[0].Invocations) != 2 {
		t.Fatal(plan, err)
	}
	first := func(_ context.Context, req runner.Request) (runner.Result, error) {
		gittest.WriteFile(t, req.Worktree, "README.md", "dirty")
		gittest.WriteFile(t, req.Worktree, "junk", "dirty")
		return runner.Result{FinalMessage: `{"verdict":"pass","summary":"private report","findings":[]}`}, nil
	}
	second := func(_ context.Context, req runner.Request) (runner.Result, error) {
		if strings.Contains(req.Prompt, "private report") || strings.Contains(req.Prompt, "git diff") || strings.Contains(req.Prompt, "Inspect the ticket") {
			t.Error(req.Prompt)
		}
		if status := gittest.Git(t, req.Worktree, "status", "--porcelain"); status != "" {
			t.Error(status)
		}
		return runner.Result{FinalMessage: "invalid"}, nil
	}
	f.runNew("ticket-001")
	stop := f.startDaemon(fakes(first, second))
	r := f.waitSettled(testRun)
	stop()
	if r.state.Status != runstate.Error || !f.worktreePresent(testRun) {
		t.Fatal(r.state)
	}
	f.git("update-ref", "-d", gitx.ArchivedRef(testRun))
	sibling := f.runNew("ticket-001")
	resume := func() error { _, err := RunResume(t.Context(), f.st, f.getenv, "demo/"+testRun, "alice"); return err }
	wantCode(t, resume(), CodeTicketBusy)
	if _, err := f.stop(sibling); err != nil {
		t.Fatal(err)
	}
	if err := resume(); err != nil {
		t.Fatal(err)
	}
	f.startDaemon(fakes(nil, say(passVerdict)))
	r = f.waitSettled(testRun)
	if r.state.Status != runstate.Passed || r.state.HeadSHA != r.state.BaseSHA || f.git("rev-parse", gitx.ArchivedRef(testRun)) != r.state.HeadSHA {
		t.Fatal(r.state)
	}
	if got := f.runStatus(testRun); len(got.Verdicts) != 3 || len(got.Actions) != 1 || got.Actions[0].Action != "stop" {
		t.Fatal(got)
	}
	f.stepFile(testRun, "second-r1-a2.verdict.json")
}

func TestChangeResume(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: edit
    change: {runner: codex}
---
## edit
Edit.
`)
	f.runNew("ticket-001")
	stop := f.startDaemon(fakes(writes(t, ".gitomat/bad", "x"), nil))
	r := f.waitSettled(testRun)
	stop()
	wantFailed(t, r, runstate.ProtectedPath)
	ref := gitx.ArchivedRef(testRun)
	if r.state.HeadSHA != r.state.BaseSHA || f.git("rev-parse", ref) != r.state.BaseSHA {
		t.Fatal(r.state)
	}
	wt := f.st.WorktreePath("demo", testRun)
	f.git("update-ref", ref, gittest.Git(t, wt, "rev-parse", "HEAD"))
	if _, err := RunResume(t.Context(), f.st, f.getenv, "demo/"+testRun, "alice"); err != nil {
		t.Fatal(err)
	}
	f.startDaemon(fakes(writes(t, "ok", "yes"), nil))
	r = f.waitSettled(testRun)
	if r.state.Status != runstate.Unvalidated || f.git("diff", "--name-only", "main", ref) != "ok" {
		t.Fatal(r.state)
	}
}

func TestResumeAfterEvaluatorCrash(t *testing.T) {
	for _, finished := range []bool{false, true} {
		t.Run("finished="+strconv.FormatBool(finished), func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: review
    check: [{runner: claude}]
---
## review
Review it.
`)
			id := f.runNew("ticket-001")
			head := f.load(id).state.HeadSHA
			f.appendEvents(id, runstate.Event{Event: runstate.EvaluatorStarted, Step: "review", Round: 1, CommitSHA: head, Detail: map[string]any{"evaluator": "review", "attempt": 1}})
			if finished {
				f.appendEvents(id, runstate.Event{Event: runstate.EvaluatorFinished, Step: "review", Round: 1, CommitSHA: head, Detail: map[string]any{"evaluator": "review", "outcome": "pass"}})
			}
			f.startDaemon(fakes(nil, say(passVerdict)))
			wantFailed(t, f.load(id), runstate.Interrupted)
			if _, err := RunResume(t.Context(), f.st, f.getenv, "demo/"+id, "alice"); err != nil {
				t.Fatal(err)
			}
			r := f.waitSettled(id)
			if r.state.Status != runstate.Passed || lastOf(r).Event != runstate.Decision {
				t.Fatal(eventNames(r))
			}
			if finished {
				if r.events[len(r.events)-2].Event != runstate.RunResumed {
					t.Fatal(eventNames(r))
				}
			} else {
				f.stepFile(id, "review-r1-a2.verdict.json")
			}
		})
	}
}
