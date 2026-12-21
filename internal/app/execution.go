package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

// errRunEnded means the run left the running state, normally by a stop, so
// its execution must not record anything further.
var errRunEnded = errors.New("run is no longer running")

// stepFailure ends a run with a machine-readable reason (spec §3.2).
type stepFailure struct {
	reason string
	msg    string
	detail map[string]any
}

func (f *stepFailure) Error() string { return f.msg }

func failf(reason, format string, args ...any) *stepFailure {
	return &stepFailure{reason: reason, msg: fmt.Sprintf(format, args...)}
}

// execution is one claimed run being executed by a daemon goroutine.
type execution struct {
	d              *Daemon
	project, runID string
	queued         runstate.Event
	wf             workflow.Workflow
	ticket         string
	wt             string
	repo           string

	head  string
	step  int
	round int
	// passed maps a check or review step to the commit it last passed on.
	passed map[string]string
	// failureContext describes the failure that looped back to the next step.
	failureContext string
	// priorReviews maps a review step to its latest failed verdict, cleared
	// when that step passes.
	priorReviews map[string]priorReview
}

type priorReview struct {
	round   int
	verdict verdict.Verdict
}

// execute runs steps until the run waits at its gate, fails, or is stopped.
// It is entered holding one step slot. When ctx is cancelled the run is left
// running for the next daemon to mark as interrupted.
func (e *execution) execute(ctx context.Context) {
	slotHeld := true
	release := func() {
		if slotHeld {
			<-e.d.slots
			slotHeld = false
		}
	}
	defer release()

	err := e.prepareWorktree(ctx)
	for err == nil {
		s := e.wf.Steps[e.step]
		if s.Type == "gate" {
			err = e.enterGate(ctx)
			break
		}
		if !slotHeld {
			select {
			case e.d.slots <- struct{}{}:
				slotHeld = true
			case <-ctx.Done():
				return
			}
		}
		err = e.runStep(ctx, s)
		release()
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil && !errors.Is(err, errRunEnded) {
		var failure *stepFailure
		if !errors.As(err, &failure) {
			failure = failf(runstate.RunnerError, "%v", err)
		}
		err = e.fail(failure)
	}
	if errors.Is(err, errRunEnded) {
		err = e.removeWorktreeIfCancelled(ctx)
	}
	e.d.report("execute "+e.project+"/"+e.runID, err)
}

func (e *execution) prepareWorktree(ctx context.Context) error {
	_, repo, err := projectRepo(e.d.st, e.d.getenv, e.project)
	if err != nil {
		return err
	}
	e.repo = repo
	return gitx.AddWorktree(ctx, repo, e.wt, e.head)
}

// removeWorktreeIfCancelled runs once no child process of the run is alive.
func (e *execution) removeWorktreeIfCancelled(ctx context.Context) error {
	l, err := e.d.st.LockProject(e.project)
	if err != nil {
		return err
	}
	defer l.Release()
	r, err := loadRun(e.d.st, e.project, e.runID)
	if err != nil || r == nil || r.state.Status != runstate.Cancelled {
		return err
	}
	return RemoveRunWorktree(ctx, e.d.st, e.d.getenv, e.project, e.runID)
}

// locked acquires project.lock → run.lock and verifies that the run is still
// running. The caller must call the returned release function.
func (e *execution) locked() (*run, func(), error) {
	pl, err := e.d.st.LockProject(e.project)
	if err != nil {
		return nil, nil, err
	}
	rl, err := e.d.st.LockRun(e.project, e.runID)
	if err != nil {
		pl.Release()
		return nil, nil, err
	}
	release := sync.OnceFunc(func() {
		rl.Release()
		pl.Release()
	})
	r, err := loadRun(e.d.st, e.project, e.runID)
	if err == nil && (r == nil || r.state.Status != runstate.Running) {
		err = errRunEnded
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return r, release, nil
}

// record appends events while the run is still running.
func (e *execution) record(events ...runstate.Event) error {
	r, release, err := e.locked()
	if err != nil {
		return err
	}
	defer release()
	return appendAll(r, events)
}

func appendAll(r *run, events []runstate.Event) error {
	for _, ev := range events {
		if err := r.append(ev); err != nil {
			return err
		}
	}
	return nil
}

func (e *execution) fail(f *stepFailure) error {
	detail := map[string]any{"message": f.msg}
	for k, v := range f.detail {
		detail[k] = v
	}
	return e.record(runstate.Event{Event: runstate.RunFailed, Reason: f.reason, Detail: detail})
}

// stepRun is one launch of a step: its runner, resolved settings, and result.
type stepRun struct {
	workflow.Step
	runner  runner.Runner
	model   string
	version string
	req     runner.Request
	// status is the worktree snapshot before a read-only step.
	status string
	res    runner.Result
	err    error
}

func (s *stepRun) event(name string, round int) runstate.Event {
	ev := runstate.Event{Event: name, Step: s.ID, StepType: s.Type, Round: round}
	if s.Type == "agent" {
		ev.Runner, ev.Model = s.runner.Name(), s.model
	}
	return ev
}

func (s *stepRun) outcomeDetail() map[string]any {
	return map[string]any{"exit_code": s.res.ExitCode, "duration_ms": s.res.Duration.Milliseconds()}
}

// runStep executes one step and advances e.step, either to the next step or
// back to the on_fail target.
func (e *execution) runStep(ctx context.Context, step workflow.Step) error {
	s, err := e.newStepRun(ctx, step)
	if err != nil {
		return err
	}
	if err := e.launch(ctx, s); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.guardStep(ctx, s); err != nil {
		return e.failStep(s, err, true)
	}
	switch {
	case s.Type == "exec":
		return e.finishExec(s)
	case s.res.TimedOut:
		return e.failStep(s, failf(runstate.Timeout, "step %s timed out after %s", s.ID, s.req.Timeout), false)
	case s.err != nil:
		return e.failStep(s, failf(runstate.RunnerError, "%s: %v", s.runner.Name(), s.err), false)
	case s.res.ExitCode != 0:
		return e.failStep(s, failf(runstate.RunnerError, "%s exited with status %d", s.runner.Name(), s.res.ExitCode), false)
	case s.Readonly:
		return e.finishReview(s)
	}
	return e.finishWritable(ctx, s)
}

func (e *execution) newStepRun(ctx context.Context, step workflow.Step) (*stepRun, error) {
	_, settings, err := LoadSettings(e.d.st, e.d.getenv)
	if err != nil {
		return nil, err
	}
	s := &stepRun{Step: step}
	artifacts := e.d.st.ArtifactsDir(e.project, e.runID)
	s.req = runner.Request{
		Worktree: e.wt, ArtifactsDir: artifacts, ReadOnly: step.Readonly,
		StdoutPath: e.stepFile(s, "stdout"), StderrPath: e.stepFile(s, "stderr"),
		Timeout: step.Timeout, KillGrace: settings.KillGrace,
		Env: []string{"GM_WORKER_RUN=1", "GM_RUN_ID=" + e.runID, "GM_ARTIFACTS_DIR=" + artifacts},
	}
	if s.req.Timeout == 0 {
		s.req.Timeout = settings.StepTimeout
	}
	if step.Type == "exec" {
		s.runner = runner.Exec{Argv: step.Cmd}
		return s, nil
	}

	name := step.Runner
	if name == "" {
		name = settings.Runner
	}
	s.runner = e.d.opts.Runners[name]
	if s.runner == nil {
		return nil, failf(runstate.RunnerError, "step %s: unknown runner %q", step.ID, name)
	}
	s.model = step.Model
	if s.model == "" {
		s.model = settings.Model
	}
	// The version is informational; a missing harness fails when it is run.
	s.version, _ = s.runner.Version(ctx)
	s.req.Model = s.model
	s.req.LastMsgPath = e.stepFile(s, "last.txt")
	if s.req.Prompt, err = e.prompt(ctx, step, artifacts); err != nil {
		return nil, err
	}
	if err := os.WriteFile(e.stepFile(s, "prompt.md"), []byte(s.req.Prompt), 0o644); err != nil {
		return nil, err
	}
	if step.Readonly {
		s.req.OutputSchemaPath = e.stepFile(s, "schema.json")
		if err := os.WriteFile(s.req.OutputSchemaPath, []byte(runner.VerdictSchema), 0o644); err != nil {
			return nil, err
		}
		if s.status, err = gitx.StatusSnapshot(ctx, e.wt); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (e *execution) stepFile(s *stepRun, suffix string) string {
	return filepath.Join(e.d.st.StepsDir(e.project, e.runID), fmt.Sprintf("%s-r%d.%s", s.ID, e.round, suffix))
}

// launch runs the step's child process. The locks are held from the final
// cancellation check through the process start, so a stop lands either before
// the launch, and the step never starts, or after it, and the watcher sees
// the event and kills the process group.
func (e *execution) launch(ctx context.Context, s *stepRun) error {
	r, release, err := e.locked()
	if err != nil {
		return err
	}
	defer release()
	started := s.event(runstate.StepStarted, e.round)
	started.CommitSHA = e.head
	if s.version != "" {
		started.Detail = map[string]any{"runner_version": s.version}
	}
	if err := r.append(started); err != nil {
		return err
	}

	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go e.cancelWhenEnded(stepCtx, cancel)
	s.req.OnStart = release
	s.res, s.err = s.runner.Run(stepCtx, s.req)
	return nil
}

// cancelWhenEnded polls the run log and cancels the step once the run ended.
func (e *execution) cancelWhenEnded(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(e.d.opts.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r, err := loadRun(e.d.st, e.project, e.runID)
			if err == nil && r != nil && r.state.Terminal() {
				cancel()
				return
			}
		}
	}
}

// guardStep verifies what a step was allowed to change, whatever its outcome.
// exec steps may leave harmless untracked build output, so only tracked files
// and HEAD count for them, and the output is removed before the next step.
func (e *execution) guardStep(ctx context.Context, s *stepRun) error {
	head, detached, err := gitx.Head(ctx, e.wt)
	if err != nil {
		return err
	}
	if !detached {
		return failf(runstate.ReadonlyViolation, "step %s left HEAD attached to a branch", s.ID)
	}
	if s.Type != "exec" && !s.Readonly {
		return nil
	}
	if head != e.head {
		return failf(runstate.ReadonlyViolation, "step %s moved HEAD from %s to %s", s.ID, e.head, head)
	}
	if s.Type == "exec" {
		clean, err := gitx.TrackedClean(ctx, e.wt)
		if err != nil {
			return err
		}
		if !clean {
			return failf(runstate.ReadonlyViolation, "step %s modified tracked files", s.ID)
		}
		return gitx.CleanUntracked(ctx, e.wt)
	}
	status, err := gitx.StatusSnapshot(ctx, e.wt)
	if err != nil {
		return err
	}
	if status != s.status {
		return failf(runstate.ReadonlyViolation, "read-only step %s changed the worktree", s.ID)
	}
	return nil
}

// failStep records step_failed and returns the failure that ends the run. A
// violated guard is additionally recorded as check_failed.
func (e *execution) failStep(s *stepRun, err error, guard bool) error {
	var f *stepFailure
	if !errors.As(err, &f) {
		f, guard = failf(runstate.RunnerError, "step %s: %v", s.ID, err), false
	}
	failed := s.event(runstate.StepFailed, e.round)
	failed.Reason = f.reason
	failed.Detail = s.outcomeDetail()
	failed.Detail["message"] = f.msg
	events := []runstate.Event{failed}
	if guard {
		events = append(events, checkFailed(f))
	}
	if err := e.record(events...); err != nil {
		return err
	}
	return f
}

func checkFailed(f *stepFailure) runstate.Event {
	detail := map[string]any{"message": f.msg}
	for k, v := range f.detail {
		detail[k] = v
	}
	return runstate.Event{Event: runstate.CheckFailed, Reason: f.reason, Detail: detail}
}

func (e *execution) finished(s *stepRun) runstate.Event {
	ev := s.event(runstate.StepFinished, e.round)
	ev.CommitSHA, ev.HeadSHA = e.head, e.head
	ev.Detail = s.outcomeDetail()
	return ev
}

// finishWritable commits the agent's work, advances the archived ref, and
// checks ancestry and protected paths. The commit is archived before the
// checks so a rejected change stays inspectable.
func (e *execution) finishWritable(ctx context.Context, s *stepRun) error {
	head, err := gitx.CommitStep(ctx, e.wt, e.head, fmt.Sprintf("gm: %s %s r%d", e.runID, s.ID, e.round))
	switch {
	case errors.Is(err, gitx.ErrHistoryRewritten):
		return e.failStep(s, failf(runstate.AncestryViolation, "step %s rewrote history: %v", s.ID, err), true)
	case err != nil:
		return e.failStep(s, err, false)
	}
	if err := e.advance(ctx, s, head); err != nil {
		return err
	}
	if err := e.checkCandidate(ctx); err != nil {
		var f *stepFailure
		if errors.As(err, &f) {
			if err := e.record(checkFailed(f)); err != nil {
				return err
			}
		}
		return err
	}
	e.failureContext = ""
	e.step++
	return e.record(runstate.Event{Event: runstate.CheckPassed, CommitSHA: e.head, HeadSHA: e.head})
}

func (e *execution) advance(ctx context.Context, s *stepRun, head string) error {
	r, release, err := e.locked()
	if err != nil {
		return err
	}
	defer release()
	msg := fmt.Sprintf("gm step %s r%d", s.ID, e.round)
	err = gitx.UpdateRef(ctx, e.repo, gitx.ArchivedRef(e.runID), head, e.head, msg)
	if errors.Is(err, gitx.ErrRefMoved) {
		return failf(runstate.AncestryViolation, "archived ref was changed outside gm: %v", err)
	}
	if err != nil {
		return err
	}
	e.head = head
	return r.append(e.finished(s))
}

// checkCandidate applies the ancestry and protected-path guards to the
// current head, using the project's current protected paths.
func (e *execution) checkCandidate(ctx context.Context) error {
	base := e.queued.BaseSHA
	ok, err := gitx.IsAncestor(ctx, e.repo, base, e.head)
	if err != nil {
		return err
	}
	if !ok {
		return failf(runstate.AncestryViolation, "base %s is not an ancestor of %s", base, e.head)
	}
	p, err := lookupProject(e.d.st, e.project)
	if err != nil {
		return err
	}
	err = checkProtected(ctx, e.repo, p, base, e.head)
	var appErr *Error
	if errors.As(err, &appErr) && appErr.Code == CodeProtectedPath {
		return &stepFailure{reason: runstate.ProtectedPath, msg: appErr.Message, detail: appErr.Detail}
	}
	return err
}

func (e *execution) finishExec(s *stepRun) error {
	switch {
	case s.res.TimedOut:
		return e.loopBack(s, runstate.Timeout, fmt.Sprintf("step %s timed out after %s", s.ID, s.req.Timeout), e.execFailureContext(s))
	case s.err != nil:
		// The command could not be started, which no code change is known to fix.
		return e.failStep(s, failf(runstate.RunnerError, "step %s: %v", s.ID, s.err), false)
	case s.res.ExitCode != 0:
		return e.loopBack(s, runstate.CheckFailed, fmt.Sprintf("step %s exited with status %d", s.ID, s.res.ExitCode), e.execFailureContext(s))
	}
	return e.passStep(s)
}

func (e *execution) finishReview(s *stepRun) error {
	v, err := verdict.Parse(s.res.FinalMessage)
	if err != nil {
		return e.failStep(s, failf(runstate.InvalidVerdict, "step %s returned an invalid verdict: %v", s.ID, err), false)
	}
	if err := store.WriteJSON(e.stepFile(s, "verdict.json"), v); err != nil {
		return err
	}
	reviewed := s.event(runstate.ReviewVerdict, e.round)
	reviewed.CommitSHA = e.head
	reviewed.Detail = map[string]any{"verdict": v.Verdict, "summary": v.Summary, "findings": v.Findings}
	if v.Verdict == "pass" {
		delete(e.priorReviews, s.ID)
		return e.passStep(s, reviewed)
	}
	if e.priorReviews == nil {
		e.priorReviews = map[string]priorReview{}
	}
	e.priorReviews[s.ID] = priorReview{e.round, v}
	return e.loopBack(s, runstate.CheckFailed, fmt.Sprintf("review %s failed: %s", s.ID, v.Summary), reviewFailureContext(s.ID, v), reviewed)
}

func (e *execution) passStep(s *stepRun, before ...runstate.Event) error {
	e.passed[s.ID] = e.head
	e.step++
	return e.record(append(before, e.finished(s))...)
}

// loopBack handles a failed check or review: it jumps to on_fail while rounds
// remain and otherwise ends the run.
func (e *execution) loopBack(s *stepRun, reason, msg, failureContext string, before ...runstate.Event) error {
	failed := s.event(runstate.StepFailed, e.round)
	failed.Reason = reason
	failed.Detail = s.outcomeDetail()
	failed.Detail["message"] = msg
	events := append(before, failed)

	var failure *stepFailure
	switch {
	case s.OnFail == "":
		failure = failf(reason, "%s", msg)
	case e.round >= e.wf.MaxRounds:
		failure = failf(runstate.RoundsExhausted, "%s; max_rounds (%d) exhausted", msg, e.wf.MaxRounds)
	default:
		events = append(events, runstate.Event{
			Event: runstate.LoopBack, Step: s.ID, StepType: s.Type, Round: e.round + 1,
			Detail: map[string]any{"to": s.OnFail},
		})
	}
	if err := e.record(events...); err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	e.round++
	e.step = stepIndex(e.wf, s.OnFail)
	e.failureContext = failureContext
	return nil
}

// enterGate verifies the gate preconditions (spec §4.5) and pauses the run.
// The locks are held throughout so the candidate that was checked is exactly
// the one recorded.
func (e *execution) enterGate(ctx context.Context) error {
	r, release, err := e.locked()
	if err != nil {
		return err
	}
	defer release()
	if err := e.checkGate(ctx); err != nil {
		var f *stepFailure
		if errors.As(err, &f) {
			if err := r.append(checkFailed(f)); err != nil {
				return err
			}
		}
		return err
	}
	return appendAll(r, []runstate.Event{
		{Event: runstate.CheckPassed, CommitSHA: e.head, HeadSHA: e.head},
		{Event: runstate.GateWaiting, Step: e.wf.Steps[e.step].ID, StepType: "gate", Round: e.round, CommitSHA: e.head, HeadSHA: e.head},
	})
}

func (e *execution) checkGate(ctx context.Context) error {
	head, detached, err := gitx.Head(ctx, e.wt)
	if err != nil {
		return err
	}
	archived, err := gitx.RefSHA(ctx, e.repo, gitx.ArchivedRef(e.runID))
	if err != nil {
		return err
	}
	clean, err := gitx.TrackedClean(ctx, e.wt)
	if err != nil {
		return err
	}
	if !detached || !clean || head != e.head || archived != e.head {
		return failf(runstate.ReadonlyViolation, "worktree or archived ref no longer matches the checked commit %s", e.head)
	}
	if err := e.checkCandidate(ctx); err != nil {
		return err
	}
	for _, s := range e.wf.Steps[e.wf.LastWritable+1 : len(e.wf.Steps)-1] {
		if e.passed[s.ID] != e.head {
			return failf(runstate.CheckFailed, "step %s has not passed on %s", s.ID, e.head)
		}
	}
	return nil
}
