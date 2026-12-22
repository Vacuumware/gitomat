package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/workflow"
)

// ActionRequest is an operator action on the gate of one run. SHA is the
// candidate the operator saw, as a full SHA or a prefix of at least 7
// characters. Comment is used by RunRevise only.
type ActionRequest struct {
	Run     string
	SHA     string
	Actor   string
	Comment string
}

// gateAction evaluates and performs actions on a run. Performing one requires
// the run's project.lock and run.lock.
type gateAction struct {
	st                     *store.Store
	getenv                 func(string) string
	req                    ActionRequest
	run                    *run
	project                store.Project
	repo                   string
	branchSHA, archivedSHA string
	ticketBusy             bool
}

// beginAction locks the run named by req. The caller must call the returned
// release function.
func beginAction(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (*gateAction, func(), error) {
	if !ids.ValidActor(req.Actor) {
		return nil, nil, actorRequired(req.Actor)
	}
	r, release, err := lockRun(ctx, st, getenv, req.Run)
	if err != nil {
		return nil, nil, err
	}
	p, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		release()
		return nil, nil, err
	}
	return &gateAction{st: st, getenv: getenv, req: req, run: r, project: p, repo: repo}, release, nil
}

// check decides whether the action is allowed and reports whether it repeats
// one that already took effect.
func (a *gateAction) check(ctx context.Context, action string) (idempotent bool, err error) {
	if err := a.loadFacts(ctx, action); err != nil {
		return false, err
	}
	d, err := a.decide(ctx, action)
	if err != nil {
		return false, err
	}
	if d.Code == "dirty_repo" {
		return false, decisionError(CodeRepoDirty, action, a.run)
	}
	if d.Code == CodeStaleBranch {
		return false, staleBranch(a.project.Branch, a.branchSHA)
	}
	if d.Code != "" {
		return false, decisionError(d.Code, action, a.run)
	}
	return d.Idempotent, nil
}

func (a *gateAction) loadFacts(ctx context.Context, action string) (err error) {
	if a.run.legacy() || a.run.state.Final() {
		return nil
	}
	if action != gate.Merge && !a.run.state.Busy() {
		ids, err := a.st.ListRunIDs(a.run.project)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if id == a.run.id || store.TicketOfRun(id) != a.run.ticketID() {
				continue
			}
			sibling, err := loadRun(a.st, a.run.project, id)
			if err != nil {
				return err
			}
			if sibling != nil && sibling.state.Busy() {
				a.ticketBusy = true
				break
			}
		}
	}

	if action == gate.Revise || action == gate.Resume {
		return nil
	}
	if a.run.state.Status != runstate.Accepted && a.run.state.Status != runstate.Unchecked {
		return nil
	}
	if a.archivedSHA, err = gitx.RefSHA(ctx, a.repo, gitx.ArchivedRef(a.run.id)); err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	a.branchSHA, err = branchTip(ctx, a.repo, a.run.project, a.project)
	return err
}

func (a *gateAction) decide(ctx context.Context, action string) (gate.Decision, error) {
	req := gate.Request{
		TicketBusy: a.ticketBusy, Action: action, SHA: a.req.SHA, Comment: a.req.Comment,
		ArchivedSHA: a.archivedSHA, BranchSHA: a.branchSHA,
	}
	if a.run.legacy() {
		return gate.Decision{Code: CodeInvalidState}, nil
	}
	if action == gate.Merge && a.branchSHA != "" {
		dirty, err := targetDirty(ctx, a.repo, a.project.Branch)
		if err != nil {
			return gate.Decision{}, Errorf(CodeIO, "%v", err)
		}
		req.RepoDirty = dirty
	}
	if action == gate.Revise {
		data, _ := os.ReadFile(a.st.WorkflowSnapshotPath(a.run.project, a.run.id))
		wf, _ := workflow.Parse(detailString(a.run.queued(), "workflow")+".md", data)
		req.HasChange = wf.HasChange()
	}
	if action == gate.Update && a.run.state.Stale(a.branchSHA) {
		var err error
		if req.WorkflowChanged, err = a.workflowChanged(ctx); err != nil {
			return gate.Decision{}, err
		}
	}
	return gate.Check(a.run.state, req), nil
}

// ActionOption is an operator action offered on a run. Blocked is the error
// code the action would currently fail with, or "" if it can be taken.
type ActionOption struct {
	Action  string `json:"action"`
	Blocked string `json:"blocked,omitempty"`
}

func (a *gateAction) options(ctx context.Context) ([]ActionOption, error) {
	// Stand-ins for the candidate and comment the operator will supply.
	a.req.SHA, a.req.Comment = a.run.state.HeadSHA, "-"
	opts := []ActionOption{}
	for _, action := range []string{gate.Merge, gate.Revise, gate.Update, gate.Resume, gate.Stop} {
		d, err := a.decide(ctx, action)
		if err != nil {
			return nil, err
		}
		if d == (gate.Decision{}) {
			opts = append(opts, ActionOption{Action: action, Blocked: d.Code})
		}
	}
	return opts, nil
}

// workflowChanged reports whether the target branch no longer has the exact
// workflow the run was frozen with.
func (a *gateAction) workflowChanged(ctx context.Context) (bool, error) {
	frozen, err := os.ReadFile(a.st.WorkflowSnapshotPath(a.run.project, a.run.id))
	if err != nil {
		return false, Errorf(CodeIO, "%v", err)
	}
	path := store.WorkflowsDir + "/" + detailString(a.run.queued(), "workflow") + ".md"
	latest, err := gitx.ShowFile(ctx, a.repo, a.branchSHA, path)
	if errors.Is(err, gitx.ErrPathNotFound) {
		return true, nil
	}
	if err != nil {
		return false, Errorf(CodeIO, "%v", err)
	}
	return !bytes.Equal(frozen, latest), nil
}

// decisionError explains why the gate rules rejected an action on r.
func decisionError(code, action string, r *run) error {
	why := "run is " + r.describeState()
	switch code {
	case CodeUsage:
		why = "--sha must be 7 to 40 lowercase hex characters"
	case CodeRepoDirty:
		why = "the registered repo has tracked changes"
	case "no_changes":
		why = "the run has no candidate changes"
	case "no_change_step":
		why = "the workflow has no change step"
	case CodeStaleSHA:
		why = "the sha does not match the run's candidate " + r.state.HeadSHA
	case CodeRefMismatch:
		why = gitx.ArchivedRef(r.id) + " no longer points to the candidate " + r.state.HeadSHA
	case CodeCommentRequired:
		why = "a non-empty comment is required"
	case CodeNotStale:
		why = "the target branch has not moved since the run's base"
	case CodeWorkflowChanged:
		why = "the workflow changed on the target branch; stop this run and start a new one"
	}
	return Errorf(code, "cannot %s %s: %s", action, r.handle(), why)
}

// RunApproveResult is the payload of `gm run approve`.
type RunApproveResult struct {
	RunID      string `json:"run_id"`
	State      string `json:"state"`
	MergedSHA  string `json:"merged_sha"`
	Idempotent bool   `json:"idempotent"`
}

func RunApprove(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (RunApproveResult, error) {
	return RunMerge(ctx, st, getenv, req)
}

type RunMergeResult = RunApproveResult

func RunMerge(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (RunApproveResult, error) {
	a, release, err := beginAction(ctx, st, getenv, req)
	if err != nil {
		return RunApproveResult{}, err
	}
	defer release()
	r := a.run
	bl, err := st.LockBranch(r.project)
	if err != nil {
		return RunApproveResult{}, Errorf(CodeIO, "%v", err)
	}
	defer bl.Release()

	idempotent, err := a.check(ctx, gate.Merge)
	if err == nil && !idempotent {
		err = a.land(ctx)
	}
	if hasCode(err, CodeStaleBranch) {
		var appErr *Error
		errors.As(err, &appErr)
		if err := r.append(runstate.Event{
			Event: runstate.LandBlocked, Reason: runstate.StaleBranch,
			Detail: map[string]any{"current_branch_sha": appErr.Detail["current_branch_sha"]},
		}); err != nil {
			return RunApproveResult{}, err
		}
	}
	if err != nil {
		return RunApproveResult{}, err
	}
	return RunApproveResult{RunID: r.id, State: r.state.Status, MergedSHA: r.state.MergedSHA, Idempotent: idempotent}, nil
}

// land records and performs the landing. The caller holds branch.lock.
func (a *gateAction) land(ctx context.Context) error {
	r := a.run
	ticket, err := r.frozenTicket()
	if err != nil {
		return err
	}
	wf, err := r.frozenWorkflow()
	if err != nil {
		return err
	}

	_, err = Land(ctx, a.st, a.getenv, LandRequest{
		Project: r.project, TicketID: r.ticketID(), Title: ticket.Title, RunID: r.id,
		BaseSHA: r.state.BaseSHA, CandidateSHA: r.state.HeadSHA, AllowProtectedPaths: wf.AllowProtectedPaths,
	}, LandHooks{
		Requested: func(l Landing) error {
			return r.append(runstate.Event{
				Event: runstate.LandRequested, Actor: a.req.Actor, CommitSHA: l.CandidateSHA,
				Detail: map[string]any{"expected_branch_sha": l.ExpectedBranchSHA, "squash_sha": l.SquashSHA},
			})
		},
		Merged: func(l Landing) error {
			return r.append(runstate.Event{Event: runstate.Merged, CommitSHA: l.CandidateSHA, MergedSHA: l.SquashSHA})
		},
	})
	switch {
	case r.state.Status == runstate.Merged:
		// Only the worktree removal can still have failed; reconciliation
		// retries it.
		return nil
	case r.state.Status == runstate.Landing && !hasCode(err, CodeStaleBranch) && !hasCode(err, CodeLandPending):
		return Errorf(CodeLandPending, "landing pending: %v", err)
	}
	return err
}

func hasCode(err error, code string) bool {
	var appErr *Error
	return errors.As(err, &appErr) && appErr.Code == code
}

// RunChildResult is the payload of `gm run revise` and `gm run update`.
type RunChildResult struct {
	Project     string `json:"project"`
	TicketID    string `json:"ticket_id"`
	RunID       string `json:"run_id"`
	ParentRunID string `json:"parent_run_id"`
	State       string `json:"state"`
}

func RunRevise(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (RunChildResult, error) {
	if strings.TrimSpace(req.Comment) == "" {
		return RunChildResult{}, Errorf(CodeCommentRequired, "a non-empty comment is required")
	}
	a, release, err := beginAction(ctx, st, getenv, req)
	if err != nil {
		return RunChildResult{}, err
	}
	defer release()
	if _, err := a.check(ctx, gate.Revise); err != nil {
		return RunChildResult{}, err
	}
	state := a.run.state
	return a.supersede(ctx, child{
		kind: gate.Revise, base: state.BaseSHA, comment: strings.TrimSpace(req.Comment),
		start: func(string) (string, error) { return state.HeadSHA, nil },
	})
}

func RunUpdate(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (RunChildResult, error) {
	a, release, err := beginAction(ctx, st, getenv, req)
	if err != nil {
		return RunChildResult{}, err
	}
	defer release()
	if _, err := a.check(ctx, gate.Update); err != nil {
		return RunChildResult{}, err
	}
	state, latest := a.run.state, a.branchSHA
	tree, conflicts, err := gitx.MergeTree(ctx, a.repo, state.BaseSHA, latest, state.HeadSHA)
	if err != nil {
		return RunChildResult{}, Errorf(CodeIO, "%v", err)
	}
	if tree == "" {
		return RunChildResult{}, a.recordConflict(latest, conflicts)
	}
	return a.supersede(ctx, child{
		kind: gate.Update, base: latest,
		start: func(runID string) (string, error) {
			return gitx.CommitTree(ctx, a.repo, tree, latest, fmt.Sprintf("gm: %s update onto %s", runID, latest[:7]))
		},
	})
}

func (a *gateAction) recordConflict(latest string, files []string) error {
	r := a.run
	if err := r.append(runstate.Event{
		Event: runstate.UpdateConflict, Actor: a.req.Actor,
		Detail: map[string]any{"latest_branch_sha": latest, "conflict_files": files},
	}); err != nil {
		return err
	}
	archived := gitx.ArchivedRef(r.id)
	return &Error{
		Code: CodeMergeConflict,
		Message: fmt.Sprintf("%s conflicts with branch %s in %s; its commits stay at %s",
			r.handle(), a.project.Branch, strings.Join(files, ", "), archived),
		Detail: map[string]any{"conflict_files": files, "archived_ref": archived},
	}
}

// child describes how a child run differs from the run it supersedes.
type child struct {
	kind    string
	base    string
	comment string
	start   func(runID string) (string, error)
}

// revisionFindings returns the evaluator findings a revision of parent should
// address. Only an errored run, whose head may never have been evaluated, falls
// back to feedback on an earlier commit.
func revisionFindings(parent *run) string {
	for _, verdict := range parent.state.CompletedVerdicts {
		if verdict.Outcome == workflow.Fail {
			data, _ := json.Marshal(parent.state.CompletedVerdicts)
			return "Latest findings:\n" + string(data)
		}
	}
	if parent.state.Status != runstate.Errored {
		return headFindings(parent)
	}
	if parent.state.PendingFeedback != "" {
		return parent.state.PendingFeedback
	}
	return olderFeedback(parent)
}

// headFindings returns the reports with findings on the run's head. A later
// report of an evaluator replaces its earlier one, because a round without
// edits evaluates the same commit again.
func headFindings(r *run) string {
	latest := map[string]map[string]any{}
	for _, ev := range r.events {
		if ev.Event != runstate.EvaluatorFinished || ev.CommitSHA != r.state.HeadSHA {
			continue
		}
		id := detailString(ev, "evaluator")
		delete(latest, id)
		if findings, _ := ev.Detail["findings"].([]any); len(findings) > 0 {
			latest[id] = ev.Detail
		}
	}
	if len(latest) == 0 {
		return ""
	}
	data, _ := json.Marshal(latest)
	return "Latest findings:\n" + string(data)
}

// olderFeedback returns the most recent failure report of a step that has not
// accepted a commit since, labelled with the round and commit it is about.
func olderFeedback(r *run) string {
	accepted := map[string]bool{}
	for _, ev := range slices.Backward(r.events) {
		if accepted[ev.Step] {
			continue
		}
		feedback := ""
		switch ev.Event {
		case runstate.Decision:
			accepted[ev.Step] = detailString(ev, "rule") == workflow.RuleAllAccepted
			feedback = detailString(ev, "feedback")
		case runstate.EvaluatorFinished:
			if detailString(ev, "outcome") == workflow.Fail {
				data, _ := json.Marshal(ev.Detail)
				feedback = string(data)
			}
		}
		if feedback != "" {
			return fmt.Sprintf("Older findings (round %d, commit %s):\n%s", ev.Round, ev.CommitSHA, feedback)
		}
	}
	return ""
}

// supersede queues a child run with the frozen inputs of the current run and
// then cancels the current run.
func (a *gateAction) supersede(ctx context.Context, c child) (RunChildResult, error) {
	parent := a.run
	ticketData, err := os.ReadFile(a.st.TicketSnapshotPath(parent.project, parent.id))
	if err != nil {
		return RunChildResult{}, Errorf(CodeIO, "%v", err)
	}
	workflowData, err := os.ReadFile(a.st.WorkflowSnapshotPath(parent.project, parent.id))
	if err != nil {
		return RunChildResult{}, Errorf(CodeIO, "%v", err)
	}
	wf, err := workflow.Parse(detailString(parent.queued(), "workflow")+".md", workflowData)
	if err != nil {
		return RunChildResult{}, Errorf(CodeValidation, "frozen workflow of %s: %v", parent.handle(), err)
	}
	detail := map[string]any{"workflow": wf.Name, "initial_context": "The prior candidate is already updated onto the moved target branch. Make no edits unless needed to adapt to the new base."}
	if c.comment != "" {
		detail["comment"] = c.comment
		ticketData = fmt.Appendf(ticketData, "\n\n## Revision Comment\n\nFrom %s:\n\n%s\n", a.req.Actor, c.comment)
		note := c.comment
		if findings := revisionFindings(parent); findings != "" {
			note += "\n" + findings
		}
		detail["initial_context"] = note
	}
	r, err := queueRun(ctx, a.st, a.repo, ids.Ref{Project: parent.project, ID: parent.ticketID()},
		runSource{ticket: ticketData, workflow: workflowData, start: c.start},
		runstate.Event{Actor: a.req.Actor, ParentRunID: parent.id, ParentKind: c.kind, BaseSHA: c.base, Detail: detail})
	if err != nil {
		return RunChildResult{}, err
	}

	// The queued child already supersedes its parent. Reconciliation repeats
	// whatever fails here before either run can be acted on.
	if err := parent.append(supersededBy(r)); err == nil {
		_ = RemoveRunWorktree(ctx, a.st, a.getenv, parent.project, parent.id)
	}
	return RunChildResult{
		Project: r.project, TicketID: r.ticketID(), RunID: r.id, ParentRunID: parent.id, State: r.state.Status,
	}, nil
}

func supersededBy(child *run) runstate.Event {
	return runstate.Event{Event: runstate.RunSuperseded, Actor: child.queued().Actor, SupersededBy: child.id, Reason: runstate.Superseded}
}

type RunResumeResult struct {
	RunID string `json:"run_id"`
	State string `json:"state"`
}

func RunResume(ctx context.Context, st *store.Store, getenv func(string) string, ref, actor string) (RunResumeResult, error) {
	a, release, err := beginAction(ctx, st, getenv, ActionRequest{Run: ref, Actor: actor})
	if err != nil {
		return RunResumeResult{}, err
	}
	defer release()
	if _, err = a.check(ctx, gate.Resume); err != nil {
		return RunResumeResult{}, err
	}
	if err = a.run.append(runstate.Event{Event: runstate.RunResumed, Actor: actor}); err != nil {
		return RunResumeResult{}, err
	}
	return RunResumeResult{a.run.id, a.run.state.Status}, nil
}
