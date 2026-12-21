package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/verdict"
)

// The status functions are read-only: they take no locks and repair nothing.

// RunSummary is the state of a run as listed per project. Reason and Message
// say why a run failed or was cancelled. WorktreePath is set while the
// worktree exists.
type RunSummary struct {
	Project         string    `json:"project"`
	TicketID        string    `json:"ticket_id"`
	RunID           string    `json:"run_id"`
	ParentRunID     string    `json:"parent_run_id,omitempty"`
	State           string    `json:"state"`
	Reason          string    `json:"reason,omitempty"`
	Message         string    `json:"message,omitempty"`
	SupersededBy    string    `json:"superseded_by,omitempty"`
	Step            string    `json:"step,omitempty"`
	Workflow        string    `json:"workflow"`
	QueuedAt        time.Time `json:"queued_at"`
	BaseSHA         string    `json:"base_sha"`
	HeadSHA         string    `json:"head_sha"`
	MergedSHA       string    `json:"merged_sha,omitempty"`
	Stale           bool      `json:"stale"`
	WorktreePresent bool      `json:"worktree_present"`
	WorktreePath    string    `json:"worktree_path,omitempty"`
}

// ProjectStatus is one project of `gm status`. Problems lists what could not
// be read, such as a corrupt run log, so one broken run or repo does not hide
// everything else.
type ProjectStatus struct {
	Project         string        `json:"project"`
	RepoPath        string        `json:"repo_path"`
	Branch          string        `json:"branch"`
	BranchSHA       string        `json:"branch_sha"`
	Workflows       []WorkflowRef `json:"workflows"`
	FailedWorktrees int           `json:"failed_worktrees"`
	Runs            []RunSummary  `json:"runs"`
	Problems        []string      `json:"problems,omitempty"`
}

// StatusResult is the payload of `gm status [<project>]`.
type StatusResult struct {
	Projects []ProjectStatus `json:"projects"`
}

// Status reports one project, or every registered project in name order when
// project is empty, with its active runs, newest first. all includes finished
// runs.
func Status(ctx context.Context, st *store.Store, getenv func(string) string, project string, all bool) (StatusResult, error) {
	names, err := projectNames(st, project)
	if err != nil {
		return StatusResult{}, err
	}
	res := StatusResult{Projects: []ProjectStatus{}}
	for _, name := range names {
		p, err := projectStatus(ctx, st, getenv, name, all)
		if err != nil {
			return StatusResult{}, err
		}
		res.Projects = append(res.Projects, p)
	}
	return res, nil
}

func projectStatus(ctx context.Context, st *store.Store, getenv func(string) string, name string, all bool) (ProjectStatus, error) {
	p, repo, err := projectRepo(st, getenv, name)
	if err != nil {
		return ProjectStatus{}, err
	}
	res := ProjectStatus{Project: name, RepoPath: repo, Branch: p.Branch, Workflows: []WorkflowRef{}, Runs: []RunSummary{}}
	problem := func(err error) { res.Problems = append(res.Problems, err.Error()) }

	if res.BranchSHA, err = branchTip(ctx, repo, name, p); err != nil {
		problem(err)
	} else if refs, err := listWorkflows(ctx, repo, res.BranchSHA); err != nil {
		problem(err)
	} else {
		res.Workflows = refs
	}

	runIDs, err := st.ListRunIDs(name)
	if err != nil {
		return ProjectStatus{}, Errorf(CodeIO, "%v", err)
	}
	for _, id := range runIDs {
		r, err := loadRun(st, name, id)
		if err != nil {
			problem(err)
			continue
		}
		if r == nil {
			continue
		}
		s, err := summarize(r, res.BranchSHA)
		if err != nil {
			problem(err)
			continue
		}
		if s.State == runstate.Failed && s.WorktreePresent {
			res.FailedWorktrees++
		}
		if all || !r.state.Terminal() {
			res.Runs = append(res.Runs, s)
		}
	}
	slices.SortStableFunc(res.Runs, func(a, b RunSummary) int { return b.QueuedAt.Compare(a.QueuedAt) })
	return res, nil
}

// summarize describes a run given the target branch tip, which is "" if it is
// unknown.
func summarize(r *run, branchSHA string) (RunSummary, error) {
	q := r.queued()
	s := RunSummary{
		Project: r.project, TicketID: r.ticketID(), RunID: r.id, ParentRunID: q.ParentRunID,
		State: r.state.Status, Reason: r.state.Reason, SupersededBy: r.state.SupersededBy, Step: r.state.Step,
		Workflow: detailString(q, "workflow"), QueuedAt: q.TS,
		BaseSHA: r.state.BaseSHA, HeadSHA: r.state.HeadSHA, MergedSHA: r.state.MergedSHA,
		Stale: branchSHA != "" && r.state.Stale(branchSHA),
	}
	if e, ok := lastEvent(r, runstate.RunFailed); ok {
		s.Message = detailString(e, "message")
	}
	present, err := r.st.WorktreePresent(r.project, r.id)
	if err != nil {
		return RunSummary{}, Errorf(CodeIO, "%v", err)
	}
	if present {
		s.WorktreePresent, s.WorktreePath = true, r.st.WorktreePath(r.project, r.id)
	}
	return s, nil
}

func lastEvent(r *run, name string) (runstate.Event, bool) {
	for _, e := range slices.Backward(r.events) {
		if e.Event == name {
			return e, true
		}
	}
	return runstate.Event{}, false
}

// Conflict is the latest failed Update & re-check of a run. ArchivedRef keeps
// the run's commits.
type Conflict struct {
	LatestBranchSHA string   `json:"latest_branch_sha"`
	ConflictFiles   []string `json:"conflict_files"`
	ArchivedRef     string   `json:"archived_ref"`
}

// RunDetail is the payload of `gm status <project>/<run-id>`. Findings are
// those of the reviews of the current head.
type RunDetail struct {
	RunSummary
	Findings       []verdict.Finding `json:"findings"`
	UpdateConflict *Conflict         `json:"update_conflict"`
	Artifacts      []string          `json:"artifacts"`
}

// RunStatus reports one run in detail.
func RunStatus(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (RunDetail, error) {
	r, err := openRun(st, ref)
	if err != nil {
		return RunDetail{}, err
	}
	branchSHA := ""
	// Only a waiting run can be stale; any other stays viewable even when its
	// repo or target branch is gone.
	if r.state.Status == runstate.WaitingGate {
		p, repo, err := projectRepo(st, getenv, r.project)
		if err != nil {
			return RunDetail{}, err
		}
		if branchSHA, err = branchTip(ctx, repo, r.project, p); err != nil {
			return RunDetail{}, err
		}
	}
	summary, err := summarize(r, branchSHA)
	if err != nil {
		return RunDetail{}, err
	}
	res := RunDetail{RunSummary: summary}
	if res.Findings, err = findings(r); err != nil {
		return RunDetail{}, err
	}
	if e, ok := lastEvent(r, runstate.UpdateConflict); ok {
		res.UpdateConflict = &Conflict{
			LatestBranchSHA: detailString(e, "latest_branch_sha"), ConflictFiles: []string{}, ArchivedRef: gitx.ArchivedRef(r.id),
		}
		if err := decodeDetail(r, e, "conflict_files", &res.UpdateConflict.ConflictFiles); err != nil {
			return RunDetail{}, err
		}
	}
	if res.Artifacts, err = artifacts(st.ArtifactsDir(r.project, r.id)); err != nil {
		return RunDetail{}, Errorf(CodeIO, "%v", err)
	}
	return res, nil
}

// findings collects the findings of the latest verdict of each review step on
// the run's current head.
func findings(r *run) ([]verdict.Finding, error) {
	latest := map[string]runstate.Event{}
	var steps []string
	for _, e := range r.events {
		if e.Event != runstate.ReviewVerdict || e.CommitSHA != r.state.HeadSHA {
			continue
		}
		if _, seen := latest[e.Step]; !seen {
			steps = append(steps, e.Step)
		}
		latest[e.Step] = e
	}
	all := []verdict.Finding{}
	for _, step := range steps {
		var found []verdict.Finding
		if err := decodeDetail(r, latest[step], "findings", &found); err != nil {
			return nil, err
		}
		all = append(all, found...)
	}
	return all, nil
}

// decodeDetail converts the generic JSON value of a detail field into out.
func decodeDetail(r *run, e runstate.Event, key string, out any) error {
	data, err := json.Marshal(e.Detail[key])
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err != nil {
		return Errorf(CodeCorruptLog, "%s/%s: seq %d: detail.%s: %v", r.project, r.id, e.Seq, key, err)
	}
	return nil
}

// artifacts lists the regular files directly inside dir.
func artifacts(dir string) ([]string, error) {
	names := []string{}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// RunDiffResult is the payload of `gm status <project>/<run-id> --diff`.
type RunDiffResult struct {
	Files []gitx.FilePatch `json:"files"`
}

// RunDiff returns the per-file patches of base_sha..head_sha.
func RunDiff(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (RunDiffResult, error) {
	r, err := openRun(st, ref)
	if err != nil {
		return RunDiffResult{}, err
	}
	_, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		return RunDiffResult{}, err
	}
	files, err := gitx.DiffFiles(ctx, repo, r.state.BaseSHA, r.state.HeadSHA)
	if err != nil {
		return RunDiffResult{}, Errorf(CodeIO, "%v", err)
	}
	return RunDiffResult{Files: files}, nil
}

// RunLogResult is the payload of `gm status <project>/<run-id> --log`.
type RunLogResult struct {
	Events []runstate.Event `json:"events"`
}

// RunLog returns every event of the run.
func RunLog(st *store.Store, ref string) (RunLogResult, error) {
	r, err := openRun(st, ref)
	if err != nil {
		return RunLogResult{}, err
	}
	return RunLogResult{Events: r.events}, nil
}

// openRun loads the run named by a qualified <project>/<run-id>.
func openRun(st *store.Store, ref string) (*run, error) {
	runRef, err := parseRunRef(st, ref)
	if err != nil {
		return nil, err
	}
	r, err := loadRun(st, runRef.Project, runRef.ID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, runNotFound(runRef)
	}
	return r, nil
}

// projectNames returns project if it is registered, or the names of every
// registered project in order when it is empty.
func projectNames(st *store.Store, project string) ([]string, error) {
	if project != "" {
		if !ids.ValidProject(project) {
			return nil, Errorf(CodeUsage, "invalid project name %q", project)
		}
		if _, err := lookupProject(st, project); err != nil {
			return nil, err
		}
		return []string{project}, nil
	}
	c, err := st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		return nil, nil
	}
	if err != nil {
		return nil, configError(err)
	}
	var names []string
	for name := range c.Projects {
		names = append(names, name)
	}
	slices.SortFunc(names, strings.Compare)
	return names, nil
}
