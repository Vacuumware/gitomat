package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

// InitRequest registers a local Git repository as a project. Empty Path means
// ".", empty Name means the repository directory's basename, and empty Branch
// means the currently checked-out branch.
type InitRequest struct {
	Path   string
	Name   string
	Branch string
}

// InitResult describes a newly registered project. Bare and HasWorkflows are
// hints for rendering next steps and are not part of the JSON payload.
type InitResult struct {
	Project            string `json:"project"`
	RepoPath           string `json:"repo_path"`
	Branch             string `json:"branch"`
	BranchSHA          string `json:"branch_sha"`
	WorkflowScaffolded bool   `json:"workflow_scaffolded"`
	Bare               bool   `json:"-"`
	HasWorkflows       bool   `json:"-"`
}

// Init registers a repository (spec §6 `gm init`). It creates the state root,
// its default .gitignore, and the project's tickets/ and runs/ directories,
// records the project in config.yaml under config.lock, and, for a checkout
// without .gitomat/workflows/, writes the starter default.md. It never commits
// and never writes Git config into the repository.
func Init(ctx context.Context, st *store.Store, getenv func(string) string, req InitRequest) (InitResult, error) {
	repo, err := discoverRepo(ctx, req.Path, getenv)
	if err != nil {
		return InitResult{}, err
	}

	name := req.Name
	if name == "" {
		name = filepath.Base(repo.Path)
	}
	if !ids.ValidProject(name) {
		hint := ""
		if req.Name == "" {
			hint = "; pass --name <project>"
		}
		return InitResult{}, Errorf(CodeValidation, "invalid project name %q: must match ^[a-z0-9][a-z0-9._-]{0,63}$%s", name, hint)
	}

	branch, err := targetBranch(ctx, repo, req.Branch)
	if err != nil {
		return InitResult{}, err
	}
	branchSHA, err := gitx.BranchSHA(ctx, repo.Path, branch)
	if errors.Is(err, gitx.ErrBranchNotFound) {
		return InitResult{}, Errorf(CodeNotFound, "branch %q does not exist in %s", branch, repo.Path)
	}
	if err != nil {
		return InitResult{}, Errorf(CodeIO, "%v", err)
	}

	// All fallible repository preparation runs before config.yaml is touched,
	// so a failed init leaves nothing registered and can simply be retried.
	// The early duplicate check keeps a conflicting name from scaffolding into
	// the repo; the check under config.lock below is the authoritative one.
	if err := checkNameFree(st, name); err != nil {
		return InitResult{}, err
	}
	res := InitResult{Project: name, RepoPath: repo.Path, Branch: branch, BranchSHA: branchSHA, Bare: repo.Bare}
	if !repo.Bare {
		res.WorkflowScaffolded, err = store.ScaffoldWorkflow(repo.Path)
		if err != nil {
			return InitResult{}, Errorf(CodeIO, "write starter workflow: %v", err)
		}
	}
	files, err := gitx.WorkflowFiles(ctx, repo.Path, branchSHA)
	if err != nil {
		return InitResult{}, Errorf(CodeIO, "list workflows: %v", err)
	}
	res.HasWorkflows = len(files) > 0

	if err := st.EnsureRoot(); err != nil {
		return InitResult{}, Errorf(CodeIO, "create state directory: %v", err)
	}
	err = st.UpdateConfig(func(c *store.Config) error {
		if _, exists := c.Projects[name]; exists {
			return projectExists(name)
		}
		if err := st.EnsureProjectDirs(name); err != nil {
			return Errorf(CodeIO, "create project directories: %v", err)
		}
		if c.Projects == nil {
			c.Projects = map[string]store.Project{}
		}
		c.Projects[name] = store.Project{RepoPath: repo.Path, Branch: branch}
		return nil
	})
	if err != nil {
		return InitResult{}, configError(err)
	}
	return res, nil
}

func checkNameFree(st *store.Store, name string) error {
	c, err := st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		return nil
	}
	if err != nil {
		return configError(err)
	}
	if _, exists := c.Projects[name]; exists {
		return projectExists(name)
	}
	return nil
}

func projectExists(name string) error {
	return Errorf(CodeProjectExists, "project %q is already registered; pass --name <project> to register under another name", name)
}

func discoverRepo(ctx context.Context, path string, getenv func(string) string) (gitx.Repo, error) {
	if path == "" {
		path = "."
	}
	path, err := store.ExpandHome(path, getenv)
	if err != nil {
		return gitx.Repo{}, Errorf(CodeIO, "%v", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return gitx.Repo{}, Errorf(CodeIO, "%v", err)
	}
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return gitx.Repo{}, Errorf(CodeNotFound, "%s is not a directory", abs)
	}
	repo, err := gitx.Discover(ctx, abs)
	if errors.Is(err, gitx.ErrNotRepo) {
		return gitx.Repo{}, Errorf(CodeNotFound, "%s is not a Git repository", abs)
	}
	if err != nil {
		return gitx.Repo{}, Errorf(CodeIO, "%v", err)
	}
	return repo, nil
}

func targetBranch(ctx context.Context, repo gitx.Repo, requested string) (string, error) {
	if requested != "" {
		if !ids.ValidBranch(requested) {
			return "", Errorf(CodeValidation, "invalid branch name %q", requested)
		}
		return requested, nil
	}
	branch, err := gitx.CurrentBranch(ctx, repo.Path)
	if errors.Is(err, gitx.ErrDetachedHead) {
		return "", Errorf(CodeBranchRequired, "HEAD of %s is detached; pass --branch <name>", repo.Path)
	}
	if err != nil {
		return "", Errorf(CodeIO, "%v", err)
	}
	return branch, nil
}

func configError(err error) error {
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr
	}
	var cfgErr *store.ConfigError
	if errors.As(err, &cfgErr) {
		return Errorf(CodeInvalidConfig, "%v", cfgErr)
	}
	return Errorf(CodeIO, "%v", err)
}
