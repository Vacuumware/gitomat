package gitx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

var ctx = context.Background()

func TestEnvStripsInheritedGitVariables(t *testing.T) {
	env := gitx.Env([]string{"PATH=/bin", "GIT_DIR=/x", "GIT_WORK_TREE=/y", "LC_ALL=de_DE", "HOME=/h"})
	for _, kv := range env {
		if kv == "GIT_DIR=/x" || kv == "GIT_WORK_TREE=/y" || kv == "LC_ALL=de_DE" {
			t.Errorf("inherited %s not removed", kv)
		}
	}
	for _, want := range []string{"PATH=/bin", "HOME=/h", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "LC_ALL=C", "GIT_AUTHOR_NAME=gitomat", "GIT_COMMITTER_EMAIL=gm@localhost"} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestDiscoverCheckout(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	sub := filepath.Join(repo, "sub")
	os.MkdirAll(sub, 0o755)

	// Stray GIT_DIR in gm's own environment must not redirect discovery.
	t.Setenv("GIT_DIR", t.TempDir())

	for _, dir := range []string{repo, sub} {
		r, err := gitx.Discover(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if r.Bare || !sameDir(t, r.Path, repo) {
			t.Errorf("Discover(%s) = %+v, want checkout %s", dir, r, repo)
		}
	}
}

func TestDiscoverBare(t *testing.T) {
	bare := gittest.NewBare(t, "demo.git", "main")
	r, err := gitx.Discover(ctx, bare)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Bare || !sameDir(t, r.Path, bare) {
		t.Fatalf("Discover = %+v, want bare %s", r, bare)
	}
}

func TestDiscoverNotRepo(t *testing.T) {
	if _, err := gitx.Discover(ctx, t.TempDir()); !errors.Is(err, gitx.ErrNotRepo) {
		t.Fatalf("err = %v, want ErrNotRepo", err)
	}
	repo := gittest.NewRepo(t, "demo", "main")
	if _, err := gitx.Discover(ctx, filepath.Join(repo, ".git")); !errors.Is(err, gitx.ErrNotRepo) {
		t.Fatalf("inside .git: err = %v, want ErrNotRepo", err)
	}
}

func TestCurrentBranchAndDetached(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "trunk")
	b, err := gitx.CurrentBranch(ctx, repo)
	if err != nil || b != "trunk" {
		t.Fatalf("CurrentBranch = %q, %v", b, err)
	}
	gittest.Git(t, repo, "checkout", "--quiet", "--detach")
	if _, err := gitx.CurrentBranch(ctx, repo); !errors.Is(err, gitx.ErrDetachedHead) {
		t.Fatalf("err = %v, want ErrDetachedHead", err)
	}
}

func TestBranchSHA(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	want := gittest.Git(t, repo, "rev-parse", "HEAD")
	got, err := gitx.BranchSHA(ctx, repo, "main")
	if err != nil || got != want || len(got) != 40 {
		t.Fatalf("BranchSHA = %q, %v; want %q", got, err, want)
	}
	if _, err := gitx.BranchSHA(ctx, repo, "missing"); !errors.Is(err, gitx.ErrBranchNotFound) {
		t.Fatalf("err = %v, want ErrBranchNotFound", err)
	}

	bare := gittest.NewBare(t, "demo.git", "main")
	if _, err := gitx.BranchSHA(ctx, bare, "main"); err != nil {
		t.Fatalf("bare BranchSHA: %v", err)
	}
}

func TestBranchSHAIgnoresTagNamedLikeBranchRef(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "tag", "refs/heads/missing")
	if _, err := gitx.BranchSHA(ctx, repo, "missing"); !errors.Is(err, gitx.ErrBranchNotFound) {
		t.Fatalf("err = %v, want ErrBranchNotFound", err)
	}
}

func TestBranchSHAExactRef(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	head := gittest.Git(t, repo, "rev-parse", "HEAD")
	gittest.Git(t, repo, "branch", "feature/a")
	gittest.Git(t, repo, "symbolic-ref", "refs/heads/alias", "refs/heads/main")

	if _, err := gitx.BranchSHA(ctx, repo, "feature"); !errors.Is(err, gitx.ErrBranchNotFound) {
		t.Fatalf("parent of a branch: err = %v, want ErrBranchNotFound", err)
	}
	if _, err := gitx.BranchSHA(ctx, repo, "mai"); !errors.Is(err, gitx.ErrBranchNotFound) {
		t.Fatalf("prefix of a branch: err = %v, want ErrBranchNotFound", err)
	}
	for _, branch := range []string{"feature/a", "alias"} {
		if got, err := gitx.BranchSHA(ctx, repo, branch); err != nil || got != head {
			t.Fatalf("BranchSHA(%s) = %q, %v; want %q", branch, got, err, head)
		}
	}
}

func TestBranchSHARejectsNonCommit(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	blob := gittest.Git(t, repo, "hash-object", "-w", "--", "README.md")
	writeRef(t, repo, "blob", blob)
	_, err := gitx.BranchSHA(ctx, repo, "blob")
	if err == nil || errors.Is(err, gitx.ErrBranchNotFound) || !strings.Contains(err.Error(), "does not point to a commit") {
		t.Fatalf("err = %v, want a non-commit error", err)
	}

	writeRef(t, repo, "dangling", strings.Repeat("1", 40))
	if _, err := gitx.BranchSHA(ctx, repo, "dangling"); err == nil || errors.Is(err, gitx.ErrBranchNotFound) {
		t.Fatalf("ref to a missing object: err = %v, want an error other than ErrBranchNotFound", err)
	}
}

// writeRef writes a loose branch ref directly, as Git refuses to point a
// branch at anything but a commit.
func writeRef(t *testing.T, repo, branch, sha string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", branch), []byte(sha+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowFiles(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	files, err := gitx.WorkflowFiles(ctx, repo, "main")
	if err != nil || len(files) != 0 {
		t.Fatalf("no workflows: %v, %v", files, err)
	}
	gittest.WriteFile(t, repo, ".gitomat/workflows/default.md", "x")
	gittest.WriteFile(t, repo, ".gitomat/workflows/feature.md", "x")
	gittest.WriteFile(t, repo, ".gitomat/workflows/notes.txt", "x")
	gittest.WriteFile(t, repo, ".gitomat/workflows/nested/deep.md", "x")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "wf")
	files, err = gitx.WorkflowFiles(ctx, repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitomat/workflows/default.md", ".gitomat/workflows/feature.md"}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", files, want)
	}
}

func TestRunErrorIncludesStderr(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	_, err := gitx.Run(ctx, repo, "rev-parse", "--verify", "nope")
	var gerr *gitx.Error
	if !errors.As(err, &gerr) || gerr.ExitCode == 0 || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

func TestDiscoverKeepsTrailingWhitespaceInPath(t *testing.T) {
	repo := gittest.NewRepo(t, "demo ", "main")
	r, err := gitx.Discover(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(r.Path, "demo ") || !sameDir(t, r.Path, repo) {
		t.Fatalf("checkout path = %q, want %q", r.Path, repo)
	}

	bare := gittest.NewBare(t, "demo.git ", "main")
	r, err = gitx.Discover(ctx, bare)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(r.Path, "demo.git ") || !sameDir(t, r.Path, bare) {
		t.Fatalf("bare path = %q, want %q", r.Path, bare)
	}
}
