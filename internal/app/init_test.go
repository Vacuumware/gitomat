package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/workflow"
)

func newStore(t *testing.T) (*store.Store, func(string) string) {
	t.Helper()
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	return store.New(filepath.Join(t.TempDir(), "state"), getenv), getenv
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
}

func TestInitCheckoutDefaults(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	headBefore := gittest.Git(t, repo, "rev-parse", "HEAD")

	res, err := Init(context.Background(), st, getenv, InitRequest{Path: repo})
	if err != nil {
		t.Fatal(err)
	}
	if res.Project != "demo" || res.Branch != "main" || res.BranchSHA != headBefore || res.Bare {
		t.Fatalf("result = %+v", res)
	}
	if real, _ := filepath.EvalSymlinks(repo); res.RepoPath != real && res.RepoPath != repo {
		t.Fatalf("repo_path = %q, want %q", res.RepoPath, repo)
	}
	if !res.WorkflowScaffolded || res.HasWorkflows {
		t.Fatalf("scaffold flags = %+v", res)
	}

	c, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	p := c.Projects["demo"]
	if p.RepoPath != res.RepoPath || p.Branch != "main" || p.DefaultWorkflow != "" {
		t.Fatalf("config project = %+v", p)
	}
	for _, d := range []string{st.TicketsDir("demo"), st.RunsDir("demo"), filepath.Join(st.Root, ".gitignore")} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("missing %s: %v", d, err)
		}
	}

	// The starter workflow is written to the working tree only: no commit, nothing staged.
	if data, _ := os.ReadFile(filepath.Join(repo, ".gitomat/workflows/default.md")); string(data) != store.StarterWorkflow {
		t.Fatal("starter workflow not written")
	}
	if head := gittest.Git(t, repo, "rev-parse", "HEAD"); head != headBefore {
		t.Fatal("init must never commit")
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "?? .gitomat/" {
		t.Fatalf("status = %q, want only untracked .gitomat/", status)
	}
	if cfg := gittest.Git(t, repo, "config", "--local", "--list"); strings.Contains(cfg, "gitomat") {
		t.Fatalf("init wrote Git config: %s", cfg)
	}
}

func TestStarterWorkflowRequiresChosenTestCommand(t *testing.T) {
	_, err := workflow.Parse("default.md", []byte(store.StarterWorkflow))
	if err == nil || !strings.Contains(err.Error(), "step test: check[0]: run requires an executable") {
		t.Fatalf("starter workflow must fail until a test command is chosen, got %v", err)
	}

	for _, cmd := range []string{`["go", "test", "./..."]`, `["pytest"]`, `["npm", "test"]`, `["cargo", "test"]`} {
		example := "#   run: " + cmd + "\n"
		if !strings.Contains(store.StarterWorkflow, example) {
			t.Errorf("starter workflow lacks commented example %q", example)
		}
		chosen := strings.Replace(store.StarterWorkflow, `- run: [""]`, "- run: "+cmd, 1)
		wf, err := workflow.Parse("default.md", []byte(chosen))
		if err != nil {
			t.Fatalf("starter with %s: %v", cmd, err)
		}
		if got := wf.Steps[1].Check[0].Run; got[0] == "" {
			t.Fatalf("starter with %s: run = %q", cmd, got)
		}
	}
}

func TestInitFromSubdirAndHomePath(t *testing.T) {
	st, _ := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	home := filepath.Dir(repo)
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	res, err := Init(context.Background(), st, getenv, InitRequest{Path: "~/demo/sub"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Project != "demo" || filepath.Base(res.RepoPath) != "demo" {
		t.Fatalf("result = %+v", res)
	}
}

func TestInitExplicitNameAndBranch(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "branch", "release")

	res, err := Init(context.Background(), st, getenv, InitRequest{Path: repo, Name: "demo-release", Branch: "release"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Project != "demo-release" || res.Branch != "release" {
		t.Fatalf("result = %+v", res)
	}
	// Same repo, another branch, under another name.
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: repo}); err != nil {
		t.Fatal(err)
	}
	c, _ := st.LoadConfig()
	if len(c.Projects) != 2 || c.Projects["demo"].Branch != "main" {
		t.Fatalf("projects = %+v", c.Projects)
	}
}

func TestInitDoesNotOverwriteExistingWorkflows(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/feature.md", "mine")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "wf")

	res, err := Init(context.Background(), st, getenv, InitRequest{Path: repo})
	if err != nil {
		t.Fatal(err)
	}
	if res.WorkflowScaffolded || !res.HasWorkflows {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitomat/workflows/default.md")); !os.IsNotExist(err) {
		t.Fatal("default.md must not be scaffolded when workflows exist")
	}
}

func TestInitBareRepo(t *testing.T) {
	st, getenv := newStore(t)
	bare := gittest.NewBare(t, "demo.git", "main")
	before := listDir(t, bare)

	res, err := Init(context.Background(), st, getenv, InitRequest{Path: bare})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Bare || res.Project != "demo.git" || res.Branch != "main" || res.WorkflowScaffolded || res.HasWorkflows {
		t.Fatalf("result = %+v", res)
	}
	if after := listDir(t, bare); after != before {
		t.Fatalf("init wrote into bare repo:\nbefore %s\nafter  %s", before, after)
	}
}

func TestInitDetachedHeadRequiresBranch(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "checkout", "--quiet", "--detach")

	_, err := Init(context.Background(), st, getenv, InitRequest{Path: repo})
	wantCode(t, err, CodeBranchRequired)
	if _, err := os.Stat(st.ConfigPath()); !os.IsNotExist(err) {
		t.Fatal("failed init must not write config.yaml")
	}

	res, err := Init(context.Background(), st, getenv, InitRequest{Path: repo, Branch: "main"})
	if err != nil || res.Branch != "main" {
		t.Fatalf("with --branch: %+v, %v", res, err)
	}
}

func TestInitDuplicateProjectName(t *testing.T) {
	st, getenv := newStore(t)
	a := gittest.NewRepo(t, "demo", "main")
	b := gittest.NewRepo(t, "demo", "main")
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: a}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(st.ConfigPath())
	_, err := Init(context.Background(), st, getenv, InitRequest{Path: b})
	wantCode(t, err, CodeProjectExists)
	if after, _ := os.ReadFile(st.ConfigPath()); string(after) != string(before) {
		t.Fatal("duplicate init changed config.yaml")
	}
	if _, err := os.Stat(filepath.Join(b, ".gitomat")); !os.IsNotExist(err) {
		t.Fatal("duplicate init must not scaffold into the second repo")
	}
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: b, Name: "demo2"}); err != nil {
		t.Fatalf("--name should resolve the conflict: %v", err)
	}
}

func TestInitErrors(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "Demo", "main")
	ctx := context.Background()

	_, err := Init(ctx, st, getenv, InitRequest{Path: t.TempDir()})
	wantCode(t, err, CodeNotFound)
	_, err = Init(ctx, st, getenv, InitRequest{Path: filepath.Join(t.TempDir(), "missing")})
	wantCode(t, err, CodeNotFound)
	_, err = Init(ctx, st, getenv, InitRequest{Path: repo})
	wantCode(t, err, CodeValidation) // basename "Demo" is not a valid project name
	_, err = Init(ctx, st, getenv, InitRequest{Path: repo, Name: "bad/name"})
	wantCode(t, err, CodeValidation)
	_, err = Init(ctx, st, getenv, InitRequest{Path: repo, Name: "demo", Branch: "a..b"})
	wantCode(t, err, CodeValidation)
	_, err = Init(ctx, st, getenv, InitRequest{Path: repo, Name: "demo", Branch: "missing"})
	wantCode(t, err, CodeNotFound)

	os.MkdirAll(st.Root, 0o755)
	os.WriteFile(st.ConfigPath(), []byte("schema_version: 1\nbogus: true\n"), 0o644)
	_, err = Init(ctx, st, getenv, InitRequest{Path: repo, Name: "demo"})
	wantCode(t, err, CodeInvalidConfig)
}

func listDir(t *testing.T, dir string) string {
	t.Helper()
	var out string
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			out += p + "\n"
		}
		return nil
	})
	return out
}

func TestInitRejectsSymlinkedGitomatDir(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".gitomat")); err != nil {
		t.Fatal(err)
	}

	_, err := Init(context.Background(), st, getenv, InitRequest{Path: repo})
	wantCode(t, err, CodeIO)
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("init created files outside the checkout: %v", entries)
	}
	if _, err := os.Stat(st.ConfigPath()); !os.IsNotExist(err) {
		t.Fatal("failed init must not write config.yaml")
	}
}

func TestInitFailedScaffoldCanBeRetried(t *testing.T) {
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	blocker := filepath.Join(repo, ".gitomat")
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	_, err := Init(ctx, st, getenv, InitRequest{Path: repo})
	wantCode(t, err, CodeIO)
	if c, err := st.LoadConfig(); err == nil {
		if _, ok := c.Projects["demo"]; ok {
			t.Fatal("failed init registered the project")
		}
	}
	if _, err := os.Stat(st.ProjectDir("demo")); !os.IsNotExist(err) {
		t.Fatal("failed init created project directories")
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	res, err := Init(ctx, st, getenv, InitRequest{Path: repo})
	if err != nil {
		t.Fatalf("retry after fixing the repo: %v", err)
	}
	if res.Project != "demo" || !res.WorkflowScaffolded {
		t.Fatalf("result = %+v", res)
	}
}
