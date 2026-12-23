package app

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

const testRun = "ticket-001-run-001"

// runFixture is a registered project "demo" with one ticket whose workflow is
// implement (codex) → test (exec) → review (claude) → approve.
type runFixture struct {
	t      *testing.T
	st     *store.Store
	getenv func(string) string
	repo   string
}

const testWorkflow = `---
schema_version: 2
name: default
max_rounds: 2
steps:
  - name: implement
    change: {runner: codex, model: writer-model}
  - name: test
    check:
      - run: CMD
    on_reject: implement
  - name: review
    check:
      - runner: claude
    on_reject: implement
---

## implement
Implement it.

## review
Review it.
`

func workflowWithCmd(cmd string) string { return strings.Replace(testWorkflow, "CMD", cmd, 1) }

func newRunFixture(t *testing.T, workflow string) *runFixture {
	t.Helper()
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/default.md", workflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add workflow")
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: repo}); err != nil {
		t.Fatal(err)
	}
	f := &runFixture{t: t, st: st, getenv: getenv, repo: repo}
	f.newTicket("Add feature")
	return f
}

func (f *runFixture) newTicket(title string) string {
	f.t.Helper()
	tk, err := TicketNew(context.Background(), f.st, f.getenv, TicketNewRequest{
		Project: "demo", Title: title, Body: "The ticket body.", Actor: "alice"})
	if err != nil {
		f.t.Fatal(err)
	}
	return tk.TicketID
}

func (f *runFixture) runNew(ticket string) string {
	f.t.Helper()
	res, err := RunNew(context.Background(), f.st, f.getenv, "demo/"+ticket, "alice")
	if err != nil {
		f.t.Fatal(err)
	}
	return res.RunID
}

func (f *runFixture) stop(runID string) (RunStopResult, error) {
	return RunStop(context.Background(), f.st, f.getenv, "demo/"+runID, "bob")
}

func (f *runFixture) load(runID string) *run {
	f.t.Helper()
	r, err := loadRun(f.st, "demo", runID)
	if err != nil {
		f.t.Fatal(err)
	}
	if r == nil {
		f.t.Fatalf("run %s has no events", runID)
	}
	return r
}

// appendEvents advances a run by hand, as if a daemon had done it.
func (f *runFixture) appendEvents(runID string, events ...runstate.Event) {
	f.t.Helper()
	r := f.load(runID)
	if err := appendAll(r, events); err != nil {
		f.t.Fatal(err)
	}
}

// waitAtGate takes a waiting run to passed with its start commit as candidate
// and a worktree on disk.
func (f *runFixture) waitAtGate(runID string) {
	f.t.Helper()
	head := f.load(runID).state.HeadSHA
	f.accept(runID, head)
	f.addWorktree(runID)
}

func (f *runFixture) addWorktree(runID string) {
	f.t.Helper()
	if err := gitx.AddWorktree(context.Background(), f.repo, f.st.WorktreePath("demo", runID), "main"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *runFixture) worktreePresent(runID string) bool {
	f.t.Helper()
	ok, err := f.st.WorktreePresent("demo", runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func TestRunNewFreezesInputs(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	base := gittest.Git(t, f.repo, "rev-parse", "main")
	// Uncommitted edits must not leak into the frozen workflow.
	gittest.WriteFile(t, f.repo, ".gitomat/workflows/default.md", "broken")

	res, err := RunNew(context.Background(), f.st, f.getenv, "demo/ticket-001", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if res != (RunNewResult{Project: "demo", TicketID: "ticket-001", RunID: testRun, State: "waiting"}) {
		t.Fatalf("result = %+v", res)
	}
	wf, _ := os.ReadFile(f.st.WorkflowSnapshotPath("demo", testRun))
	if string(wf) != workflowWithCmd(`["true"]`) {
		t.Fatalf("frozen workflow = %q", wf)
	}
	ticket, _ := os.ReadFile(f.st.TicketSnapshotPath("demo", testRun))
	original, _ := os.ReadFile(f.st.TicketPath("demo", "ticket-001"))
	if string(ticket) != string(original) || len(ticket) == 0 {
		t.Fatalf("frozen ticket = %q", ticket)
	}
	if ref := gittest.Git(t, f.repo, "rev-parse", gitx.ArchivedRef(testRun)); ref != base {
		t.Fatalf("archived ref = %s, want %s", ref, base)
	}
	q := f.load(testRun).queued()
	if q.Event != runstate.RunQueued || q.Actor != "alice" || q.BaseSHA != base || q.HeadSHA != base ||
		q.TicketID != "ticket-001" || q.Detail["workflow"] != "default" || q.Detail["start_step"] != nil {
		t.Fatalf("run_queued = %+v", q)
	}
}

func TestRunNewRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	_, err := RunNew(ctx, f.st, f.getenv, "demo/ticket-001", "")
	wantCode(t, err, CodeActorRequired)
	_, err = RunNew(ctx, f.st, f.getenv, "ticket-001", "alice")
	wantCode(t, err, CodeUsage)
	_, err = RunNew(ctx, f.st, f.getenv, "demo/ticket-009", "alice")
	wantCode(t, err, CodeNotFound)

	f.runNew("ticket-001")
	_, err = RunNew(ctx, f.st, f.getenv, "demo/ticket-001", "alice")
	wantCode(t, err, CodeTicketBusy)

	second := f.newTicket("Deleted")
	if _, err := TicketDelete(ctx, f.st, f.getenv, "demo/"+second); err != nil {
		t.Fatal(err)
	}
	_, err = RunNew(ctx, f.st, f.getenv, "demo/"+second, "alice")
	wantCode(t, err, CodeTicketDeleted)
}

func TestRunNewInvalidOrMissingWorkflow(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, "---\nschema_version: 1\nname: default\n---\n")
	_, err := RunNew(context.Background(), f.st, f.getenv, "demo/ticket-001", "alice")
	wantCode(t, err, CodeValidation)
	gittest.Git(t, f.repo, "rm", "--quiet", ".gitomat/workflows/default.md")
	gittest.Git(t, f.repo, "commit", "--quiet", "-m", "Remove workflow")
	_, err = RunNew(context.Background(), f.st, f.getenv, "demo/ticket-001", "alice")
	wantCode(t, err, CodeNotFound)
	if runIDs, _ := f.st.ListRunIDs("demo"); len(runIDs) != 0 {
		t.Fatalf("refused runs reserved %v", runIDs)
	}
}

func TestRunNewConcurrentDuplicates(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = RunNew(context.Background(), f.st, f.getenv, "demo/ticket-001", "alice")
		}()
	}
	wg.Wait()
	created := 0
	for _, err := range errs {
		if err == nil {
			created++
		} else {
			wantCode(t, err, CodeTicketBusy)
		}
	}
	if runIDs, _ := f.st.ListRunIDs("demo"); created != 1 || len(runIDs) != 1 {
		t.Fatalf("created = %d, runs = %v", created, runIDs)
	}
}

func TestCrashBeforeRunQueuedIsIgnored(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	base := gittest.Git(t, f.repo, "rev-parse", "main")
	if err := f.st.CreateRunDir("demo", testRun); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.repo, "update-ref", gitx.ArchivedRef(testRun), base)
	// A ref alone, left by a lost state directory, also reserves its ID.
	gittest.Git(t, f.repo, "update-ref", gitx.ArchivedRef("ticket-001-run-002"), base)

	_, err := f.stop(testRun)
	wantCode(t, err, CodeNotFound)
	if id := f.runNew("ticket-001"); id != "ticket-001-run-003" {
		t.Fatalf("run ID = %s", id)
	}
}

func TestTicketDeleteWithActiveRun(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	_, err := TicketDelete(context.Background(), f.st, f.getenv, "demo/ticket-001")
	wantCode(t, err, CodeTicketHasActiveRun)
	if _, err := f.stop(testRun); err != nil {
		t.Fatal(err)
	}
	if _, err := TicketDelete(context.Background(), f.st, f.getenv, "demo/ticket-001"); err != nil {
		t.Fatal(err)
	}
}

func TestRunStopStates(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	_, err := RunStop(context.Background(), f.st, f.getenv, "demo/"+testRun, "")
	wantCode(t, err, CodeActorRequired)

	res, err := f.stop(testRun)
	if err != nil || res != (RunStopResult{RunID: testRun, State: "cancelled"}) {
		t.Fatalf("stop waiting = %+v, %v", res, err)
	}
	last := f.load(testRun).events[1]
	if last.Event != runstate.RunStopped || last.Actor != "bob" || last.Reason != runstate.Stopped {
		t.Fatalf("event = %+v", last)
	}
	res, err = f.stop(testRun)
	if err != nil || !res.Idempotent || len(f.load(testRun).events) != 2 {
		t.Fatalf("repeated stop = %+v, %v", res, err)
	}

	waiting := f.runNew("ticket-001")
	f.waitAtGate(waiting)
	if _, err := f.stop(waiting); err != nil {
		t.Fatal(err)
	}
	if f.worktreePresent(waiting) {
		t.Fatal("stopping a waiting run must remove its worktree")
	}
}

func TestRunStopLandingRejected(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	f.waitAtGate(testRun)
	f.requestLanding(testRun)
	// Tracked changes keep the interrupted landing pending.
	gittest.WriteFile(t, f.repo, "README.md", "dirty\n")
	_, err := f.stop(testRun)
	wantCode(t, err, CodeInvalidState)
	if s := f.load(testRun).state.Status; s != runstate.Merging {
		t.Fatalf("state = %s", s)
	}
}

func TestCorruptLogIsReported(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.runNew("ticket-001")
	if err := os.WriteFile(f.st.EventsPath("demo", testRun), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := RunNew(context.Background(), f.st, f.getenv, "demo/ticket-001", "alice")
	wantCode(t, err, CodeCorruptLog)
	_, err = f.stop(testRun)
	wantCode(t, err, CodeCorruptLog)
	// Another ticket of the project is unaffected.
	f.runNew(f.newTicket("Other"))
}

// accept takes a waiting run through every step of testWorkflow with head as
// the passed commit.
func (f *runFixture) accept(id, head string) {
	f.t.Helper()
	pass := func(step string, decision map[string]any) []runstate.Event {
		return []runstate.Event{
			{Event: runstate.EvaluatorStarted, Step: step, Round: 1, CommitSHA: head, Detail: map[string]any{"evaluator": step}},
			{Event: runstate.EvaluatorFinished, Step: step, Round: 1, CommitSHA: head, Detail: map[string]any{"evaluator": step, "outcome": "pass"}},
			{Event: runstate.Decision, Step: step, Round: 1, CommitSHA: head, Detail: decision},
		}
	}
	f.appendEvents(id,
		runstate.Event{Event: runstate.ChangeStarted, Step: "implement", Round: 1, CommitSHA: f.load(id).state.HeadSHA},
		runstate.Event{Event: runstate.ChangeFinished, Step: "implement", Round: 1, HeadSHA: head})
	f.appendEvents(id, pass("test", map[string]any{"rule": "all_accepted", "next_step": "review", "next_round": 1})...)
	f.appendEvents(id, pass("review", map[string]any{"rule": "all_accepted", "outcome": "passed"})...)
}

// fail takes a waiting run through both rounds of testWorkflow with a failing
// test check, so the run ends as failed.
func (f *runFixture) fail(id string) {
	f.t.Helper()
	head := f.load(id).state.HeadSHA
	round := func(n int, decision map[string]any) []runstate.Event {
		return []runstate.Event{
			{Event: runstate.ChangeStarted, Step: "implement", Round: n, CommitSHA: head},
			{Event: runstate.ChangeFinished, Step: "implement", Round: n, HeadSHA: head},
			{Event: runstate.EvaluatorStarted, Step: "test", Round: n, CommitSHA: head, Detail: map[string]any{"evaluator": "test"}},
			{Event: runstate.EvaluatorFinished, Step: "test", Round: n, CommitSHA: head, Detail: map[string]any{"evaluator": "test", "outcome": "fail", "summary": "broken"}},
			{Event: runstate.Decision, Step: "test", Round: n, CommitSHA: head, Detail: decision},
		}
	}
	f.appendEvents(id, round(1, map[string]any{"rule": "loop_back", "next_step": "implement", "next_round": 2, "feedback": "broken"})...)
	f.appendEvents(id, round(2, map[string]any{"rule": "budget_exhausted", "outcome": runstate.Failed})...)
	if s := f.load(id).state.Status; s != runstate.Failed {
		f.t.Fatalf("state = %s, want failed", s)
	}
}
