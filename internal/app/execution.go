package app

import (
	"context"
	"encoding/json"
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

// errRunEnded means the run is no longer waiting, working, or validating,
// normally because it was stopped, so its execution must not record anything
// further.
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

	state  runstate.State
	events []runstate.Event
	grace  time.Duration
}

func (e *execution) execute(ctx context.Context) {
	defer func() { <-e.d.slots }()
	err := e.prepareWorktree(ctx)
	for err == nil && ctx.Err() == nil && (e.state.Executing() || e.state.Status == runstate.Waiting) {
		if e.state.StepIndex == len(e.wf.Steps) {
			err = e.record(runstate.Event{Event: runstate.RunEnded, Detail: map[string]any{"outcome": workflow.EndOutcome(e.state.HeadSHA, e.state.AcceptedSHA)}})
			break
		}
		step := e.wf.Steps[e.state.StepIndex]
		if step.Change != nil {
			err = e.change(ctx, step)
		} else {
			err = e.check(ctx, step)
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil && !errors.Is(err, errRunEnded) {
		var f *stepFailure
		if !errors.As(err, &f) {
			f = failf(runstate.RunnerError, "%v", err)
		}
		err = e.fail(f)
	}
	if errors.Is(err, errRunEnded) {
		err = nil
	}
	if err == nil && e.state.Status != runstate.Error {
		err = RemoveRunWorktree(ctx, e.d.st, e.d.getenv, e.project, e.runID)
	}
	e.d.report("execute "+runHandle(e.project, e.runID), err)
}

func (e *execution) prepareWorktree(ctx context.Context) error {
	_, repo, err := projectRepo(e.d.st, e.d.getenv, e.project)
	if err != nil {
		return err
	}
	e.repo = repo
	if err := gitx.RemoveWorktree(ctx, repo, e.wt); err != nil {
		return err
	}
	if err := gitx.AddWorktree(ctx, repo, e.wt, e.state.HeadSHA); err != nil {
		return err
	}
	if e.events[len(e.events)-1].Event == runstate.RunResumed {
		ref := gitx.ArchivedRef(e.runID)
		old, err := gitx.RefSHA(ctx, repo, ref)
		if err != nil {
			return err
		}
		return gitx.UpdateRef(ctx, repo, ref, e.state.HeadSHA, old, "gm resume")
	}
	return nil
}

// locked acquires project.lock → run.lock and verifies that the run is still
// waiting, working, or validating. The caller must call the returned release
// function.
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
	if err == nil && (r == nil || (!r.state.Executing() && r.state.Status != runstate.Waiting)) {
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
	err = appendAll(r, events)
	e.state, e.events = r.state, r.events
	return err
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
	detail := map[string]any{"message": f.msg, "outcome": runstate.Error}
	for k, v := range f.detail {
		detail[k] = v
	}
	return e.record(runstate.Event{Event: runstate.RunEnded, Reason: f.reason, Detail: detail})
}

type stepRun struct {
	workflow.Evaluator
	req    runner.Request
	res    runner.Result
	prefix string
}

func (e *execution) event(name, step string) runstate.Event {
	return runstate.Event{Event: name, Step: step, Round: e.state.Round, CommitSHA: e.state.HeadSHA, Detail: map[string]any{}}
}

func (e *execution) invoke(ctx context.Context, step string, v workflow.Evaluator, readonly bool) (*stepRun, error) {
	name := runstate.ChangeStarted
	if readonly {
		name = runstate.EvaluatorStarted
	}
	attempt := 1
	for _, ev := range e.events {
		if ev.Event == name && ev.Round == e.state.Round && ev.Step == step && (!readonly || detailString(ev, "evaluator") == v.ID) {
			attempt++
		}
	}
	started := e.event(name, step)
	started.Runner, started.Model = v.Runner, v.Model
	started.Detail["attempt"] = attempt
	if readonly {
		started.Detail["evaluator"] = v.ID
	}
	id := fmt.Sprintf("%s-r%d-a%d", v.ID, e.state.Round, attempt)
	runArtifacts := e.d.st.ArtifactsDir(e.project, e.runID)
	artifacts := runArtifacts
	if readonly {
		// Evaluators judge independently, so none is pointed at another's files.
		artifacts = filepath.Join(artifacts, id)
	}
	prefix := filepath.Join(e.d.st.StepsDir(e.project, e.runID), id)
	s := &stepRun{Evaluator: v, prefix: prefix}
	s.req = runner.Request{
		Worktree: e.wt, ArtifactsDir: artifacts, RunArtifactsDir: runArtifacts,
		ReadOnly: readonly, Model: v.Model,
		Timeout: v.Timeout, KillGrace: e.grace,
		StdoutPath: prefix + ".stdout", StderrPath: prefix + ".stderr",
		Env: []string{"GM_WORKER_RUN=1", "GM_RUN_ID=" + e.runID, "GM_ARTIFACTS_DIR=" + artifacts},
	}
	agent := e.d.opts.Runners[v.Runner]
	if v.Run != nil {
		agent = runner.Exec{Argv: v.Run}
		started.Detail["cmd"] = v.Run
	} else if agent != nil {
		started.Detail["runner_version"], _ = agent.Version(ctx)
		prompt, err := e.prompt(ctx, v, readonly, artifacts)
		if err != nil {
			return nil, err
		}
		s.req.Prompt = prompt
		s.req.LastMsgPath = prefix + ".last.txt"
		if err = os.WriteFile(prefix+".prompt.md", []byte(prompt), 0644); err != nil {
			return nil, err
		}
		if readonly {
			s.req.OutputSchemaPath = prefix + ".schema.json"
			if err = os.WriteFile(s.req.OutputSchemaPath, []byte(runner.VerdictSchema), 0644); err != nil {
				return nil, err
			}
		}
	}
	r, release, err := e.locked()
	if err != nil {
		return nil, err
	}
	defer release()
	if err = r.append(started); err != nil {
		return nil, err
	}
	e.events, e.state = r.events, r.state
	if agent == nil {
		return s, fmt.Errorf("unknown runner %q", v.Runner)
	}
	if readonly {
		// The attempt is already recorded, so a resume after a failure here
		// moves on to a new directory name.
		if err = e.d.st.CreateEvaluatorArtifacts(e.project, e.runID, id); err != nil {
			return s, fmt.Errorf("create artifacts directory of %s: %w", v.ID, err)
		}
	}
	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go e.cancelWhenEnded(stepCtx, cancel)
	s.req.OnStart = release
	s.res, err = agent.Run(stepCtx, s.req)
	switch {
	case ctx.Err() != nil:
		return s, ctx.Err()
	case s.res.TimedOut:
		return s, failf(runstate.Timeout, "%s timed out after %s", v.ID, v.Timeout)
	case err != nil:
		return s, err
	case s.res.ExitCode != 0:
		return s, fmt.Errorf("%s exited with status %d", v.ID, s.res.ExitCode)
	}
	return s, nil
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
			if err == nil && r != nil && r.state.Final() {
				cancel()
				return
			}
		}
	}
}

// changeGuards names gm's own checks that a change commit passed before
// change_finished is recorded, so the log tells them apart from workflow checks.
var changeGuards = []string{"ancestry", "protected_paths"}

func (e *execution) change(ctx context.Context, step workflow.Step) error {
	c := step.Change
	_, err := e.invoke(ctx, step.Name, workflow.Evaluator{ID: step.Name, Runner: c.Runner, Model: c.Model, Timeout: c.Timeout, Prompt: c.Prompt}, false)
	if err != nil {
		return err
	}
	r, release, err := e.locked()
	if err != nil {
		return err
	}
	defer release()
	msg := fmt.Sprintf("gm: %s %s r%d", e.runID, step.Name, e.state.Round)
	head, err := gitx.CommitStep(ctx, e.wt, e.state.BaseSHA, msg)
	switch {
	case errors.Is(err, gitx.ErrNotDetached):
		return failf(runstate.ReadonlyViolation, "%v", err)
	case errors.Is(err, gitx.ErrHistoryRewritten):
		return failf(runstate.AncestryViolation, "%v", err)
	case err != nil:
		return err
	}
	p, err := lookupProject(e.d.st, e.project)
	if err != nil {
		return err
	}
	err = checkProtected(ctx, e.repo, p, e.wf.AllowProtectedPaths, e.state.BaseSHA, head)
	var appErr *Error
	if errors.As(err, &appErr) && appErr.Code == CodeProtectedPath {
		return &stepFailure{runstate.ProtectedPath, appErr.Message, appErr.Detail}
	}
	if err != nil {
		return err
	}
	if err = gitx.UpdateRef(ctx, e.repo, gitx.ArchivedRef(e.runID), head, e.state.HeadSHA, msg); err != nil {
		return err
	}
	finished := e.event(runstate.ChangeFinished, step.Name)
	finished.HeadSHA = head
	finished.Detail["guards"] = changeGuards
	if err = r.append(finished); err != nil {
		return err
	}
	e.state, e.events = r.state, r.events
	return nil
}

func (e *execution) check(ctx context.Context, step workflow.Step) error {
	var outcomes []workflow.EvalOutcome
	for _, v := range step.Check {
		o, ok := e.state.CompletedVerdicts[v.ID]
		if !ok {
			if err := gitx.ResetEvaluator(ctx, e.wt, e.state.HeadSHA); err != nil {
				return err
			}
			s, err := e.invoke(ctx, step.Name, v, true)
			if s == nil {
				return err
			}
			if err := gitx.ResetEvaluator(ctx, e.wt, e.state.HeadSHA); err != nil {
				return err
			}
			o = e.result(s, err)
			ev := e.event(runstate.EvaluatorFinished, step.Name)
			ev.Runner, ev.Model = v.Runner, v.Model
			ev.Detail = map[string]any{
				"evaluator": v.ID, "outcome": o.Outcome, "summary": o.Summary, "findings": o.Findings,
				"exit_code": s.res.ExitCode, "duration_ms": s.res.Duration.Milliseconds(),
			}
			if err := e.record(ev); err != nil {
				return err
			}
		}
		outcomes = append(outcomes, o)
	}
	d := workflow.DecideCheck(e.wf, e.state.StepIndex, e.state.Round, e.state.HeadSHA, outcomes)
	ev := e.event(runstate.Decision, step.Name)
	ev.Detail["rule"] = d.Rule
	if d.Rule == workflow.RuleAnyError {
		for _, o := range outcomes {
			if o.Outcome == workflow.Error {
				ev.Reason = runstate.RunnerError
				ev.Detail["message"] = o.Summary
				break
			}
		}
	}
	if d.Outcome != "" {
		ev.Detail["outcome"] = d.Outcome
	} else {
		ev.Detail["next_step"] = e.wf.Steps[d.NextStep].Name
		ev.Detail["next_round"] = d.NextRound
	}
	if len(d.Feedback) > 0 {
		data, _ := json.MarshalIndent(d.Feedback, "", "  ")
		ev.Detail["feedback"] = string(data)
	}
	return e.record(ev)
}

func (e *execution) result(s *stepRun, err error) workflow.EvalOutcome {
	o := workflow.EvalOutcome{Evaluator: s.ID, Outcome: workflow.Pass}
	if s.Run != nil && (s.res.TimedOut || s.res.ExitCode > 0) {
		o.Outcome = workflow.Fail
		o.Summary = e.execFailureContext(s)
		o.Findings = []verdict.Finding{{Severity: "blocker", Message: o.Summary}}
	} else if err != nil {
		o.Outcome, o.Summary = workflow.Error, err.Error()
	} else if s.Run == nil {
		v, err := verdict.Parse(s.res.FinalMessage)
		if err == nil {
			err = store.WriteJSON(s.prefix+".verdict.json", v)
		}
		if err != nil {
			o.Outcome, o.Summary = workflow.Error, err.Error()
		} else {
			o.Outcome, o.Summary, o.Findings = v.Verdict, v.Summary, v.Findings
		}
	}
	return o
}
