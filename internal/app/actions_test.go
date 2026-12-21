package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
)

const wrongSHA = "0000000000000000000000000000000000000000"

func (f *runFixture) request(runID, sha, comment string) ActionRequest {
	return ActionRequest{Run: "demo/" + runID, SHA: sha, Actor: "assistant", Comment: comment}
}

func (f *runFixture) approve(runID, sha string) (RunApproveResult, error) {
	return RunApprove(context.Background(), f.st, f.getenv, f.request(runID, sha, ""))
}

func (f *runFixture) revise(runID, sha, comment string) (RunChildResult, error) {
	return RunRevise(context.Background(), f.st, f.getenv, f.request(runID, sha, comment))
}

func (f *runFixture) update(runID, sha string) (RunChildResult, error) {
	return RunUpdate(context.Background(), f.st, f.getenv, f.request(runID, sha, ""))
}

// candidate makes a queued run wait at its gate with a commit that writes
// files, and returns that commit.
func (f *runFixture) candidate(runID string, files map[string]string) string {
	f.t.Helper()
	ctx := context.Background()
	base, wt := f.load(runID).state.BaseSHA, f.st.WorktreePath("demo", runID)
	if err := gitx.AddWorktree(ctx, f.repo, wt, base); err != nil {
		f.t.Fatal(err)
	}
	for name, content := range files {
		gittest.WriteFile(f.t, wt, name, content)
	}
	head, err := gitx.CommitStep(ctx, wt, base, "gm: "+runID+" implement r1")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := gitx.UpdateRef(ctx, f.repo, gitx.ArchivedRef(runID), head, base, "gm step"); err != nil {
		f.t.Fatal(err)
	}
	f.accept(runID, head)
	return head
}

// waitingFixture has testRun waiting at its gate with feature.txt added.
func waitingFixture(t *testing.T) (f *runFixture, head string) {
	t.Helper()
	f = newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	return f, f.candidate(testRun, map[string]string{"feature.txt": "feature\n"})
}

func (f *runFixture) git(args ...string) string {
	f.t.Helper()
	return gittest.Git(f.t, f.repo, args...)
}

// commitOnMain moves the target branch as the operator or another run would.
func (f *runFixture) commitOnMain(name, content string) string {
	f.t.Helper()
	gittest.WriteFile(f.t, f.repo, name, content)
	f.git("add", name)
	f.git("commit", "--quiet", "-m", "change "+name)
	return f.git("rev-parse", "main")
}

func lastOf(r *run) runstate.Event { return r.events[len(r.events)-1] }

func TestApproveLandsSquashCommit(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	base := f.git("rev-parse", "main")

	res, err := f.approve(testRun, head[:7])
	if err != nil {
		t.Fatal(err)
	}
	tip := f.git("rev-parse", "main")
	if res != (RunApproveResult{RunID: testRun, State: "merged", MergedSHA: tip}) {
		t.Fatalf("result = %+v, main = %s", res, tip)
	}
	if f.git("rev-parse", "main^") != base || f.git("rev-parse", "main^{tree}") != f.git("rev-parse", head+"^{tree}") {
		t.Fatal("main is not one squash commit of the candidate on the base")
	}
	if subject := f.git("log", "-1", "--format=%s", "main"); subject != "Add feature (ticket-001)" {
		t.Fatalf("subject = %q", subject)
	}
	r := f.load(testRun)
	requested, merged := r.events[len(r.events)-2], lastOf(r)
	if requested.Event != runstate.LandRequested || requested.Actor != "assistant" || requested.CommitSHA != head ||
		requested.Detail["expected_branch_sha"] != base || requested.Detail["squash_sha"] != tip {
		t.Fatalf("land_requested = %+v", requested)
	}
	if merged.Event != runstate.Merged || merged.CommitSHA != head || merged.MergedSHA != tip {
		t.Fatalf("merged = %+v", merged)
	}
	if f.worktreePresent(testRun) || f.git("rev-parse", gitx.ArchivedRef(testRun)) != head {
		t.Fatal("worktree must be removed and the candidate stay archived")
	}

	// A repeat changes nothing, even after the branch moved on.
	moved := f.commitOnMain("later.txt", "x\n")
	again, err := f.approve(testRun, head)
	if err != nil || !again.Idempotent || again.MergedSHA != tip || again.State != "merged" {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	if f.git("rev-parse", "main") != moved || len(f.load(testRun).events) != len(r.events) {
		t.Fatal("repeat changed something")
	}
	_, err = f.approve(testRun, wrongSHA)
	wantCode(t, err, CodeGateDecided)
	_, err = f.revise(testRun, head, "more")
	wantCode(t, err, CodeGateDecided)
	_, err = f.update(testRun, head)
	wantCode(t, err, CodeGateDecided)
}

func TestGateActionRefusals(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	events := len(f.load(testRun).events)
	actions := map[string]func(runID, sha string) error{
		"approve": func(runID, sha string) error { _, err := f.approve(runID, sha); return err },
		"revise":  func(runID, sha string) error { _, err := f.revise(runID, sha, "Fix it."); return err },
		"update":  func(runID, sha string) error { _, err := f.update(runID, sha); return err },
	}
	refuse := func(what, runID, sha string, codes map[string]string) {
		t.Helper()
		for name, act := range actions {
			err := act(runID, sha)
			var appErr *Error
			if !errors.As(err, &appErr) || appErr.Code != codes[name] {
				t.Errorf("%s: %s = %v, want %s", what, name, err, codes[name])
			}
		}
	}
	all := func(code string) map[string]string {
		return map[string]string{"approve": code, "revise": code, "update": code}
	}

	refuse("wrong sha", testRun, wrongSHA, all(CodeStaleSHA))
	refuse("short sha", testRun, head[:6], all(CodeUsage))
	refuse("uppercase sha", testRun, "ABCDEF0", all(CodeUsage))
	refuse("unknown run", "ticket-001-run-009", head, all(CodeNotFound))
	_, err := f.update(testRun, head)
	wantCode(t, err, CodeNotStale)
	_, err = f.revise(testRun, head, " \n\t")
	wantCode(t, err, CodeCommentRequired)
	_, err = RunApprove(context.Background(), f.st, f.getenv, ActionRequest{Run: "demo/" + testRun, SHA: head})
	wantCode(t, err, CodeActorRequired)

	queued := f.runNew(f.newTicket("Queued"))
	busy := map[string]string{"approve": CodeInvalidState, "revise": CodeTicketBusy, "update": CodeTicketBusy}
	refuse("queued run", queued, head, busy)
	f.appendEvents(queued, runstate.Event{Event: runstate.RunStarted})
	refuse("legacy running run", queued, head, all(CodeInvalidState))
	f.appendEvents(queued, runstate.Event{Event: runstate.RunFailed, Reason: runstate.RunnerError})
	refuse("failed run", queued, head, all(CodeInvalidState))

	f.git("update-ref", gitx.ArchivedRef(testRun), "main")
	_, err = f.approve(testRun, head)
	wantCode(t, err, CodeRefMismatch)
	f.git("update-ref", gitx.ArchivedRef(testRun), head)
	if r := f.load(testRun); len(r.events) != events || f.worktreePresent(testRun) {
		t.Fatalf("refused actions changed the run: %v", eventNames(r))
	}

	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	refuse("stopped run", testRun, head, all(CodeStopped))
}

func TestApproveDirtyCheckoutChangesNothing(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	gittest.WriteFile(t, f.repo, "README.md", "edited\n")
	_, err := f.approve(testRun, head)
	wantCode(t, err, CodeRepoDirty)
	if s := f.load(testRun).state.Status; s != runstate.Accepted {
		t.Fatalf("state = %s", s)
	}
}

func TestApproveRequiresFrozenWorkflow(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	base := f.git("rev-parse", "main")
	path := f.st.WorkflowSnapshotPath("demo", testRun)
	if err := os.WriteFile(path, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.approve(testRun, head)
	wantCode(t, err, CodeCorruptLog)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err = f.approve(testRun, head)
	wantCode(t, err, CodeCorruptLog)
	if tip := f.git("rev-parse", "main"); tip != base {
		t.Fatalf("main moved to %s", tip)
	}
}

func TestApprovePendingLandingIsRecovered(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	// An untracked file in the way only surfaces once the landing started.
	gittest.WriteFile(t, f.repo, "feature.txt", "operator file\n")
	_, err := f.approve(testRun, head)
	wantCode(t, err, CodeLandPending)
	_, err = f.stop(testRun)
	wantCode(t, err, CodeInvalidState)
	_, err = f.revise(testRun, head, "more")
	wantCode(t, err, CodeInvalidState)

	if err := os.Remove(filepath.Join(f.repo, "feature.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := f.approve(testRun, head)
	if err != nil || !res.Idempotent || res.MergedSHA != f.git("rev-parse", "main") {
		t.Fatalf("approve after the obstacle is gone = %+v, %v", res, err)
	}
}

func TestReviseQueuesChildRun(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	base := f.git("rev-parse", "main")
	res, err := f.revise(testRun, head, "  Rename the flag.\n")
	if err != nil {
		t.Fatal(err)
	}
	const childID = "ticket-001-run-002"
	if res != (RunChildResult{Project: "demo", TicketID: "ticket-001", RunID: childID, ParentRunID: testRun, State: "queued"}) {
		t.Fatalf("result = %+v", res)
	}
	q := f.load(childID).queued()
	if q.Actor != "assistant" || q.ParentRunID != testRun || q.ParentKind != "revise" || q.BaseSHA != base || q.HeadSHA != head ||
		q.Detail["comment"] != "Rename the flag." || q.Detail["start_step"] != nil || q.Detail["workflow"] != "default" {
		t.Fatalf("run_queued = %+v", q)
	}
	if f.git("rev-parse", gitx.ArchivedRef(childID)) != head {
		t.Fatal("child ref does not start at the parent's head")
	}
	if s := f.load(testRun).state; s.Status != runstate.Cancelled || s.SupersededBy != childID || f.worktreePresent(testRun) {
		t.Fatalf("parent = %+v", s)
	}
	for _, act := range []func() error{
		func() error { _, err := f.approve(testRun, head); return err },
		func() error { _, err := f.revise(testRun, head, "again"); return err },
		func() error { _, err := f.update(testRun, head); return err },
	} {
		wantCode(t, act(), CodeSuperseded)
	}

	// The daemon revises from the parent's commit and the child can land.
	f.startDaemon(fakes(writes(t, "flag.txt", "renamed\n"), say(passVerdict)))
	r := f.waitSettled(childID)
	if r.state.Status != runstate.Accepted {
		t.Fatalf("child = %+v", r.state)
	}
	if p := f.stepFile(childID, "implement-r1-a1.prompt.md"); !strings.Contains(p, "From assistant:\n\nRename the flag.") {
		t.Fatalf("prompt = %s", p)
	}
	if _, err := f.approve(childID, r.state.HeadSHA); err != nil {
		t.Fatal(err)
	}
	if files := f.git("diff", "--name-only", base, "main"); files != "feature.txt\nflag.txt" {
		t.Fatalf("landed files = %q", files)
	}
}

func TestConcurrentApproveAndRevise(t *testing.T) {
	t.Parallel()
	for range 4 {
		f, head := waitingFixture(t)
		base := f.git("rev-parse", "main")
		var wg sync.WaitGroup
		var approveErr, reviseErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, approveErr = f.approve(testRun, head)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, reviseErr = f.revise(testRun, head, "Change it.")
		}()
		close(start)
		wg.Wait()

		s := f.load(testRun).state
		switch {
		case approveErr == nil:
			wantCode(t, reviseErr, CodeGateDecided)
			if s.Status != runstate.Merged || f.git("rev-parse", "main") != s.MergedSHA {
				t.Fatalf("state = %+v", s)
			}
		case reviseErr == nil:
			wantCode(t, approveErr, CodeSuperseded)
			if s.Status != runstate.Cancelled || f.git("rev-parse", "main") != base {
				t.Fatalf("state = %+v", s)
			}
		default:
			t.Fatalf("both failed: %v, %v", approveErr, reviseErr)
		}
	}
}

func TestStaleRunIsUpdatedAndLands(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	second := f.runNew(f.newTicket("Second"))
	secondHead := f.candidate(second, map[string]string{"second.txt": "second\n"})
	if _, err := f.approve(testRun, head); err != nil {
		t.Fatal(err)
	}
	tip := f.git("rev-parse", "main")

	_, err := f.approve(second, secondHead)
	wantCode(t, err, CodeStaleBranch)
	var appErr *Error
	errors.As(err, &appErr)
	if appErr.Detail["current_branch_sha"] != tip || f.git("rev-parse", "main") != tip {
		t.Fatalf("detail = %v", appErr.Detail)
	}
	r := f.load(second)
	if e := lastOf(r); r.state.Status != runstate.Accepted || e.Event != runstate.LandBlocked ||
		e.Reason != runstate.StaleBranch || e.Detail["current_branch_sha"] != tip {
		t.Fatalf("state = %s, last event = %+v", r.state.Status, e)
	}

	res, err := f.update(second, secondHead)
	if err != nil {
		t.Fatal(err)
	}
	child := f.load(res.RunID)
	q := child.queued()
	if q.ParentKind != "update" || q.ParentRunID != second || q.BaseSHA != tip || q.Actor != "assistant" || q.Detail["start_step"] != nil {
		t.Fatalf("run_queued = %+v", q)
	}
	if msg := f.git("log", "-1", "--format=%s %P", q.HeadSHA); msg != "gm: "+res.RunID+" update onto "+tip[:7]+" "+tip {
		t.Fatalf("update commit = %q", msg)
	}
	if s := f.load(second).state; s.SupersededBy != res.RunID || f.worktreePresent(second) {
		t.Fatalf("parent = %+v", s)
	}

	f.startDaemon(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		if !strings.Contains(req.Prompt, "already updated") {
			t.Error("missing update context")
		}
		return runner.Result{}, nil
	}, say(passVerdict)))
	child = f.waitSettled(res.RunID)
	if child.state.Status != runstate.Accepted || !slices.Contains(eventNames(child), "evaluator_finished:test:1") {
		t.Fatalf("child = %+v %v", child.state, eventNames(child))
	}
	if _, err := f.approve(res.RunID, child.state.HeadSHA); err != nil {
		t.Fatal(err)
	}
	if files := f.git("ls-tree", "--name-only", "main"); !strings.Contains(files, "feature.txt\nsecond.txt") {
		t.Fatalf("files on main = %q", files)
	}
}

func TestUpdateConflictLeavesRunWaiting(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	latest := f.commitOnMain("feature.txt", "other\n")
	_, err := f.update(testRun, head)
	wantCode(t, err, CodeMergeConflict)
	var appErr *Error
	errors.As(err, &appErr)
	files, _ := appErr.Detail["conflict_files"].([]string)
	if !slices.Equal(files, []string{"feature.txt"}) || appErr.Detail["archived_ref"] != "refs/gm/runs/"+testRun {
		t.Fatalf("detail = %v", appErr.Detail)
	}
	r := f.load(testRun)
	if e := lastOf(r); r.state.Status != runstate.Accepted || r.state.HeadSHA != head || f.worktreePresent(testRun) ||
		e.Event != runstate.UpdateConflict || e.Actor != "assistant" || e.Detail["latest_branch_sha"] != latest {
		t.Fatalf("state = %+v, last event = %+v", r.state, e)
	}
	if ids, _ := f.st.ListRunIDs("demo"); len(ids) != 1 {
		t.Fatalf("runs = %v", ids)
	}
	d, err := RunStatus(context.Background(), f.st, f.getenv, "demo/"+testRun)
	if err != nil {
		t.Fatal(err)
	}
	if c := d.UpdateConflict; c == nil || !slices.Equal(c.ConflictFiles, files) || c.LatestBranchSHA != latest ||
		c.ArchivedRef != "refs/gm/runs/"+testRun || !d.Stale {
		t.Fatalf("detail = %+v", d)
	}

	// The way out: stop the run and start a fresh one on the latest branch.
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	if fresh := f.load(f.runNew("ticket-001")); fresh.state.BaseSHA != latest {
		t.Fatalf("fresh run = %+v", fresh.state)
	}
}

func TestUpdateRefusesChangedWorkflow(t *testing.T) {
	t.Parallel()
	const path = ".gitomat/workflows/default.md"
	for name, change := range map[string]func(*runFixture){
		"edited": func(f *runFixture) { f.commitOnMain(path, workflowWithCmd(`["false"]`)) },
		"removed": func(f *runFixture) {
			f.git("rm", "--quiet", path)
			f.git("commit", "--quiet", "-m", "remove workflow")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, head := waitingFixture(t)
			change(f)
			_, err := f.update(testRun, head)
			wantCode(t, err, CodeWorkflowChanged)
			if s := f.load(testRun).state.Status; s != runstate.Accepted {
				t.Fatalf("state = %s", s)
			}
		})
	}
}

func TestUpdateAfterDivergedLanding(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	f.requestLanding(testRun)
	f.commitOnMain("other.txt", "x\n")
	res, err := f.update(testRun, head)
	if err != nil {
		t.Fatal(err)
	}
	if names := eventNames(f.load(testRun)); !slices.Equal(names[len(names)-3:], []string{"land_requested", "land_blocked", "run_superseded"}) {
		t.Fatalf("events = %v", names)
	}
	if s := f.load(res.RunID).state.Status; s != runstate.Queued {
		t.Fatalf("child = %s", s)
	}
}

func TestResolvedLandRequestIsNeverLanded(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	base := f.git("rev-parse", "main")
	f.requestLanding(testRun)
	f.appendEvents(testRun, runstate.Event{Event: runstate.LandBlocked, Reason: runstate.StaleBranch})
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	if problems := f.reconcile(); len(problems) != 0 {
		t.Fatalf("problems = %v", problems)
	}
	if f.git("rev-parse", "main") != base || f.load(testRun).state.Status != runstate.Cancelled {
		t.Fatal("a stopped run landed")
	}
}

// TestLandingDuringStep lands one run while a step of another is executing.
func TestLandingDuringStep(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	second := f.runNew(f.newTicket("Second"))
	f.startDaemon(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		if _, err := f.approve(testRun, head); err != nil {
			t.Error(err)
		}
		gittest.WriteFile(t, req.Worktree, "second.txt", "second\n")
		return runner.Result{}, nil
	}, say(passVerdict)))
	r := f.waitSettled(second)
	if r.state.Status != runstate.Accepted {
		t.Fatalf("state = %+v", r.state)
	}
	if s := f.load(testRun).state.Status; s != runstate.Merged {
		t.Fatalf("landed run = %s", s)
	}
	_, err := f.approve(second, r.state.HeadSHA)
	wantCode(t, err, CodeStaleBranch)
}

func TestReviseAfterConsumedFeedback(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	reviews := 0
	r := f.execute(fakes(writes(t, "a", "x"), func(context.Context, runner.Request) (runner.Result, error) {
		reviews++
		if reviews == 1 {
			return runner.Result{FinalMessage: `{"verdict":"fail","summary":"missing docs","findings":[]}`}, nil
		}
		return runner.Result{FinalMessage: "invalid"}, nil
	}))
	wantFailed(t, r, runstate.RunnerError)
	if r.state.PendingFeedback != "" || reviews != 2 {
		t.Fatal(r.state)
	}
	child, err := f.revise(testRun, r.state.HeadSHA, "Try again")
	if err != nil {
		t.Fatal(err)
	}
	if note := detailString(f.load(child.RunID).queued(), "initial_context"); !strings.Contains(note, "missing docs") || !strings.Contains(note, "Older findings (round 1, commit ") {
		t.Fatalf("initial context = %q", note)
	}
}

func TestReviseAcceptedDropsResolvedFindings(t *testing.T) {
	t.Parallel()
	// A fix without edits is evaluated on the same commit again.
	for name, edits := range map[string]bool{"fixed by an edit": true, "same commit": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, workflowWithCmd(`["true"]`))
			writeCount, reviews := 0, 0
			r := f.execute(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
				if writeCount == 0 || edits {
					gittest.WriteFile(t, req.Worktree, "a", strings.Repeat("x", writeCount+1))
				}
				writeCount++
				return runner.Result{}, nil
			}, func(context.Context, runner.Request) (runner.Result, error) {
				reviews++
				if reviews == 1 {
					return runner.Result{FinalMessage: `{"verdict":"fail","summary":"No.","findings":[{"severity":"major","message":"missing docs"}]}`}, nil
				}
				return runner.Result{FinalMessage: `{"verdict":"pass","summary":"Good.","findings":[{"severity":"nit","message":"typo"}]}`}, nil
			}))
			if r.state.Status != runstate.Accepted || r.state.Round != 2 {
				t.Fatal(eventNames(r))
			}
			child, err := f.revise(testRun, r.state.HeadSHA, "Rename the flag.")
			if err != nil {
				t.Fatal(err)
			}
			note := detailString(f.load(child.RunID).queued(), "initial_context")
			if strings.Contains(note, "missing docs") || !strings.Contains(note, "Rename the flag.") || !strings.Contains(note, "typo") {
				t.Fatalf("initial context = %q", note)
			}
		})
	}
}

func TestRevisionFindingsSkipsStepsAcceptedSince(t *testing.T) {
	parent := &run{state: runstate.State{Status: runstate.Errored}, events: []runstate.Event{
		{Event: runstate.EvaluatorFinished, Step: "review", Detail: map[string]any{"outcome": "fail", "summary": "missing docs"}},
		{Event: runstate.Decision, Step: "review", Detail: map[string]any{"rule": "loop_back", "feedback": "missing docs"}},
		{Event: runstate.Decision, Step: "review", Detail: map[string]any{"rule": "all_accepted"}},
	}}
	if got := revisionFindings(parent); got != "" {
		t.Fatalf("findings = %q", got)
	}
}

func TestRevisionFindingsUsesLatestFailure(t *testing.T) {
	parent := &run{state: runstate.State{Status: runstate.Errored}, events: []runstate.Event{
		{Event: runstate.Decision, Detail: map[string]any{"feedback": "older report"}},
		{Event: runstate.EvaluatorFinished, Detail: map[string]any{"outcome": "fail", "summary": "missing docs"}},
		{Event: runstate.EvaluatorFinished, Detail: map[string]any{"outcome": "pass", "summary": "tests passed"}},
	}}
	if got := revisionFindings(parent); !strings.Contains(got, "missing docs") {
		t.Fatalf("findings = %q", got)
	}
}
