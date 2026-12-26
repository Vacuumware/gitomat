package app

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/workflow"
)

// WorkflowListResult is the payload of `gm workflow list`: the workflows
// committed on the project's target branch.
type WorkflowListResult struct {
	Project   string        `json:"project"`
	Branch    string        `json:"branch"`
	BranchSHA string        `json:"branch_sha"`
	Workflows []WorkflowRef `json:"workflows"`
}

// WorkflowList lists the workflows a new run of project can use.
func WorkflowList(ctx context.Context, st *store.Store, getenv func(string) string, project string) (WorkflowListResult, error) {
	if !ids.ValidProject(project) {
		return WorkflowListResult{}, Errorf(CodeUsage, "invalid project name %q", project)
	}
	p, repo, err := projectRepo(st, getenv, project)
	if err != nil {
		return WorkflowListResult{}, err
	}
	tip, err := branchTip(ctx, repo, project, p)
	if err != nil {
		return WorkflowListResult{}, err
	}
	refs, err := listWorkflows(ctx, repo, tip)
	if err != nil {
		return WorkflowListResult{}, err
	}
	return WorkflowListResult{Project: project, Branch: p.Branch, BranchSHA: tip, Workflows: refs}, nil
}

// WorkflowDefinition is a workflow file for reading: either as committed on
// the target branch (Branch and BranchSHA set), or as frozen when a run was
// queued (RunID set). Text is the file verbatim. Plan resolves unset models
// and timeouts with the current settings, and is nil if the file does not
// validate, which Problem then explains.
type WorkflowDefinition struct {
	Project   string         `json:"project"`
	Name      string         `json:"name"`
	Path      string         `json:"path"`
	Branch    string         `json:"branch,omitempty"`
	BranchSHA string         `json:"branch_sha,omitempty"`
	RunID     string         `json:"run_id,omitempty"`
	Text      string         `json:"text"`
	Plan      *workflow.Plan `json:"plan,omitempty"`
	Problem   string         `json:"problem,omitempty"`
}

// RunHandle is the short display form of the run, or "" for a branch file.
func (d WorkflowDefinition) RunHandle() string {
	if d.RunID == "" {
		return ""
	}
	return runHandle(d.Project, d.RunID)
}

// WorkflowShow reads .gitomat/workflows/<name>.md from the tip of project's
// target branch, which is what the next run of a ticket would freeze.
func WorkflowShow(ctx context.Context, st *store.Store, getenv func(string) string, project, name string) (WorkflowDefinition, error) {
	if !ids.ValidProject(project) || !ids.ValidWorkflow(name) {
		return WorkflowDefinition{}, Errorf(CodeUsage, "invalid project or workflow name")
	}
	p, repo, err := projectRepo(st, getenv, project)
	if err != nil {
		return WorkflowDefinition{}, err
	}
	tip, err := branchTip(ctx, repo, project, p)
	if err != nil {
		return WorkflowDefinition{}, err
	}
	d := WorkflowDefinition{Project: project, Name: name, Path: workflowPath(name), Branch: p.Branch, BranchSHA: tip}
	data, err := gitx.ShowFile(ctx, repo, tip, d.Path)
	if errors.Is(err, gitx.ErrPathNotFound) {
		return WorkflowDefinition{}, Errorf(CodeNotFound, "%s is not committed on branch %s of project %s", d.Path, p.Branch, project)
	}
	if err != nil {
		return WorkflowDefinition{}, Errorf(CodeIO, "%v", err)
	}
	if err := d.explain(st, getenv, data); err != nil {
		return WorkflowDefinition{}, err
	}
	return d, nil
}

// RunWorkflow reads the workflow a run was frozen with, so a past run shows
// exactly what it executed even after the branch has changed.
func RunWorkflow(st *store.Store, getenv func(string) string, ref string) (WorkflowDefinition, error) {
	r, err := openRun(nil, st, ref)
	if err != nil {
		return WorkflowDefinition{}, err
	}
	name := detailString(r.queued(), "workflow")
	d := WorkflowDefinition{Project: r.project, Name: name, Path: workflowPath(name), RunID: r.id}
	data, err := os.ReadFile(st.WorkflowSnapshotPath(r.project, r.id))
	if errors.Is(err, os.ErrNotExist) {
		return WorkflowDefinition{}, Errorf(CodeNotFound, "run %s has no frozen workflow", r.handle())
	}
	if err != nil {
		return WorkflowDefinition{}, Errorf(CodeIO, "%v", err)
	}
	if err := d.explain(st, getenv, data); err != nil {
		return WorkflowDefinition{}, err
	}
	return d, nil
}

// ExplainWorkflow returns the resolved plan of a workflow on the target
// branch, failing if it does not validate.
func ExplainWorkflow(ctx context.Context, st *store.Store, project, workflowName string) (workflow.Plan, error) {
	d, err := WorkflowShow(ctx, st, st.Getenv, project, workflowName)
	if err != nil {
		return workflow.Plan{}, err
	}
	if d.Plan == nil {
		return workflow.Plan{}, Errorf(CodeValidation, "%s", d.Problem)
	}
	return *d.Plan, nil
}

// explain fills in the text and plan of d from the file data. An invalid file
// is not an error: reading it is how an operator finds out what is wrong.
func (d *WorkflowDefinition) explain(st *store.Store, getenv func(string) string, data []byte) error {
	d.Text = string(data)
	wf, err := workflow.Parse(d.Path, data)
	if err != nil {
		d.Problem = err.Error()
		return nil
	}
	_, settings, err := LoadSettings(st, getenv)
	if err != nil {
		return err
	}
	plan := wf.Explain(defaults(settings))
	d.Plan = &plan
	return nil
}

func workflowPath(name string) string { return store.WorkflowsDir + "/" + name + ".md" }

// ShellCommand formats the argv of a command check for a POSIX shell.
func ShellCommand(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shellQuote(a)
	}
	return strings.Join(quoted, " ")
}
