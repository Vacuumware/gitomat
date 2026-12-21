package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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
	st      *store.Store
	getenv  func(string) string
	req     ActionRequest
	run     *run
	project store.Project
	repo    string
	// branchSHA is the target branch tip the action is checked against and
	// archivedSHA the commit the run's archived ref points to. They are only
	// set for a run that is waiting at its gate.
	branchSHA, archivedSHA string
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
	if err := a.loadRefs(ctx); err != nil {
		return false, err
	}
	d, err := a.decide(ctx, action)
	if err != nil {
		return false, err
	}
	if d.Code == CodeStaleBranch {
		return false, staleBranch(a.project.Branch, a.branchSHA)
	}
	if d.Code != "" {
		return false, decisionError(d.Code, action, a.run)
	}
	return d.Idempotent, nil
}

// loadRefs reads the refs the gate rules compare a waiting run against.
func (a *gateAction) loadRefs(ctx context.Context) (err error) {
	if a.run.state.Status != runstate.WaitingGate {
		return nil
	}
	if a.archivedSHA, err = gitx.RefSHA(ctx, a.repo, gitx.ArchivedRef(a.run.id)); err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	a.branchSHA, err = branchTip(ctx, a.repo, a.run.project, a.project)
	return err
}

// decide applies the gate rules. The caller has called loadRefs.
func (a *gateAction) decide(ctx context.Context, action string) (gate.Decision, error) {
	req := gate.Request{
		Action: action, SHA: a.req.SHA, Comment: a.req.Comment,
		ArchivedSHA: a.archivedSHA, BranchSHA: a.branchSHA,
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

// options lists the actions offered on the run: all of them while it waits at
// its gate, and otherwise only those its state allows. The caller has called
// loadRefs.
func (a *gateAction) options(ctx context.Context) ([]ActionOption, error) {
	// Stand-ins for the candidate and comment the operator will supply.
	a.req.SHA, a.req.Comment = a.run.state.CandidateSHA, "-"
	opts := []ActionOption{}
	for _, action := range []string{gate.Approve, gate.Revise, gate.Update, gate.Stop} {
		d, err := a.decide(ctx, action)
		if err != nil {
			return nil, err
		}
		if a.run.state.Status == runstate.WaitingGate || d == (gate.Decision{}) {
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
	why := "run is " + describeState(r.state)
	switch code {
	case CodeUsage:
		why = "--sha must be 7 to 40 lowercase hex characters"
	case CodeStaleSHA:
		why = "the sha does not match the run's candidate " + r.state.CandidateSHA
	case CodeRefMismatch:
		why = gitx.ArchivedRef(r.id) + " no longer points to the candidate " + r.state.CandidateSHA
	case CodeCommentRequired:
		why = "a non-empty comment is required"
	case CodeNotStale:
		why = "the target branch has not moved since the run's base"
	case CodeWorkflowChanged:
		why = "the workflow changed on the target branch; stop this run and start a new one"
	}
	return Errorf(code, "cannot %s %s/%s: %s", action, r.project, r.id, why)
}

// RunApproveResult is the payload of `gm run approve`.
type RunApproveResult struct {
	RunID      string `json:"run_id"`
	State      string `json:"state"`
	MergedSHA  string `json:"merged_sha"`
	Idempotent bool   `json:"idempotent"`
}

// RunApprove lands the candidate of a waiting run on the target branch as one
// squash commit (spec §4.6). On success the code has already landed.
// Repeating an approval that landed succeeds as idempotent.
func RunApprove(ctx context.Context, st *store.Store, getenv func(string) string, req ActionRequest) (RunApproveResult, error) {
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

	idempotent, err := a.check(ctx, gate.Approve)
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

	_, err = Land(ctx, a.st, a.getenv, LandRequest{
		Project: r.project, TicketID: r.ticketID(), Title: ticket.Title, RunID: r.id,
		BaseSHA: r.state.BaseSHA, CandidateSHA: r.state.CandidateSHA,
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

// RunRevise supersedes a waiting run with a child run that starts at the
// waiting candidate and addresses the comment (spec §4.7).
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
		start:     func(string) (string, error) { return state.CandidateSHA, nil },
		startStep: func(wf workflow.Workflow) int { return wf.LastWritable },
	})
}

// RunUpdate merges the candidate of a stale waiting run onto the latest
// target branch in memory and supersedes the run with a child run that
// repeats the checks and reviews on the result (spec §4.8). On a conflict the
// run keeps waiting.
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
	tree, conflicts, err := gitx.MergeTree(ctx, a.repo, state.BaseSHA, latest, state.CandidateSHA)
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
		startStep: func(wf workflow.Workflow) int { return wf.LastWritable + 1 },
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
		Message: fmt.Sprintf("%s/%s conflicts with branch %s in %s; its commits stay at %s",
			r.project, r.id, a.project.Branch, strings.Join(files, ", "), archived),
		Detail: map[string]any{"conflict_files": files, "archived_ref": archived},
	}
}

// child describes how a child run differs from the run it supersedes.
type child struct {
	kind      string
	base      string
	comment   string
	start     func(runID string) (string, error)
	startStep func(workflow.Workflow) int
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
		return RunChildResult{}, Errorf(CodeValidation, "frozen workflow of %s: %v", parent.id, err)
	}
	detail := map[string]any{"workflow": wf.Name, "start_step": wf.Steps[c.startStep(wf)].ID}
	if c.comment != "" {
		detail["comment"] = c.comment
	}
	r, err := queueRun(ctx, a.st, a.repo, ids.Ref{Project: parent.project, ID: parent.ticketID()},
		runSource{ticket: ticketData, workflow: workflowData, start: c.start},
		runstate.Event{Actor: a.req.Actor, ParentRunID: parent.id, ParentKind: c.kind, BaseSHA: c.base, Detail: detail})
	if err != nil {
		return RunChildResult{}, err
	}

	// The queued child already supersedes its parent. Reconciliation repeats
	// whatever fails here before either run can be acted on.
	if err := parent.append(supersededBy(r.id)); err == nil {
		_ = RemoveRunWorktree(ctx, a.st, a.getenv, parent.project, parent.id)
	}
	return RunChildResult{
		Project: r.project, TicketID: r.ticketID(), RunID: r.id, ParentRunID: parent.id, State: r.state.Status,
	}, nil
}

func supersededBy(childID string) runstate.Event {
	return runstate.Event{Event: runstate.RunSuperseded, SupersededBy: childID, Reason: runstate.Superseded}
}
