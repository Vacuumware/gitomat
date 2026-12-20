package gitx_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

func TestAddWorktreeIsDetached(t *testing.T) {
	for _, bare := range []bool{false, true} {
		var repo string
		if bare {
			repo = gittest.NewBare(t, "demo.git", "main")
		} else {
			repo = gittest.NewRepo(t, "demo", "main")
		}
		base := gittest.Git(t, repo, "rev-parse", "main")
		wt := filepath.Join(t.TempDir(), "worktrees", "ticket-001-run-001")

		if err := gitx.AddWorktree(ctx, repo, wt, base); err != nil {
			t.Fatalf("bare=%v: %v", bare, err)
		}
		head, detached, err := gitx.Head(ctx, wt)
		if err != nil || !detached || head != base {
			t.Fatalf("bare=%v: Head = %s, %v, %v; want detached %s", bare, head, detached, err, base)
		}
		if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
			t.Fatalf("bare=%v: worktree not checked out: %v", bare, err)
		}
		if b := gittest.Git(t, repo, "rev-parse", "main"); b != base {
			t.Fatalf("bare=%v: target branch moved", bare)
		}
	}
}

func TestHeadAttached(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	if _, detached, err := gitx.Head(ctx, repo); err != nil || detached {
		t.Fatalf("detached = %v, %v; want attached", detached, err)
	}
}

func TestRemoveWorktree(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base := gittest.Git(t, repo, "rev-parse", "HEAD")
	wt := filepath.Join(t.TempDir(), "wt")
	if err := gitx.AddWorktree(ctx, repo, wt, base); err != nil {
		t.Fatal(err)
	}
	// Dirty and untracked files must not block removal of a finished run.
	gittest.WriteFile(t, wt, "README.md", "changed\n")
	gittest.WriteFile(t, wt, "build/out.bin", "x")

	if err := gitx.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree still present: %v", err)
	}
	if list := gittest.Git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, wt) {
		t.Fatalf("admin entry not pruned:\n%s", list)
	}
	if err := gitx.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatalf("repeat removal: %v", err)
	}
}

func TestRemoveWorktreePrunesAfterManualDelete(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	wt := filepath.Join(t.TempDir(), "wt")
	if err := gitx.AddWorktree(ctx, repo, wt, "HEAD"); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(wt)
	if err := gitx.RemoveWorktree(ctx, repo, wt); err != nil {
		t.Fatal(err)
	}
	if list := gittest.Git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, wt) {
		t.Fatalf("admin entry not pruned:\n%s", list)
	}
}

func TestCreateRefMustNotExist(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base := gittest.Git(t, repo, "rev-parse", "HEAD")
	ref := gitx.ArchivedRef("ticket-001-run-001")
	if ref != "refs/gm/runs/ticket-001-run-001" {
		t.Fatalf("ArchivedRef = %s", ref)
	}
	if sha, err := gitx.RefSHA(ctx, repo, ref); err != nil || sha != "" {
		t.Fatalf("missing ref: %q, %v", sha, err)
	}
	if err := gitx.CreateRef(ctx, repo, ref, base, "gm queue"); err != nil {
		t.Fatal(err)
	}
	if sha, err := gitx.RefSHA(ctx, repo, ref); err != nil || sha != base {
		t.Fatalf("RefSHA = %q, %v; want %s", sha, err, base)
	}

	gittest.WriteFile(t, repo, "b.txt", "b")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "b")
	other := gittest.Git(t, repo, "rev-parse", "HEAD")
	if err := gitx.CreateRef(ctx, repo, ref, other, "gm queue"); !errors.Is(err, gitx.ErrRefExists) {
		t.Fatalf("err = %v, want ErrRefExists", err)
	}
	if sha, _ := gitx.RefSHA(ctx, repo, ref); sha != base {
		t.Fatal("existing ref was overwritten")
	}
}

func TestUpdateRefExpectedOld(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base := gittest.Git(t, repo, "rev-parse", "HEAD")
	ref := gitx.ArchivedRef("ticket-001-run-001")
	if err := gitx.CreateRef(ctx, repo, ref, base, "gm queue"); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, repo, "b.txt", "b")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "b")
	next := gittest.Git(t, repo, "rev-parse", "HEAD")

	if err := gitx.UpdateRef(ctx, repo, ref, next, next, "gm step"); !errors.Is(err, gitx.ErrRefMoved) {
		t.Fatalf("wrong old: err = %v, want ErrRefMoved", err)
	}
	if err := gitx.UpdateRef(ctx, repo, ref, next, base, "gm step"); err != nil {
		t.Fatal(err)
	}
	if sha, _ := gitx.RefSHA(ctx, repo, ref); sha != next {
		t.Fatalf("ref = %s, want %s", sha, next)
	}
	if err := gitx.UpdateRef(ctx, repo, gitx.ArchivedRef("ticket-009-run-001"), next, base, "gm step"); !errors.Is(err, gitx.ErrRefMoved) {
		t.Fatalf("missing ref: err = %v, want ErrRefMoved", err)
	}
}

// newRunWorktree creates a checkout, an archived ref, and a detached worktree
// at the branch tip, as queueing and starting a run does.
func newRunWorktree(t *testing.T) (repo, wt, base string) {
	t.Helper()
	repo = gittest.NewRepo(t, "demo", "main")
	base = gittest.Git(t, repo, "rev-parse", "HEAD")
	if err := gitx.CreateRef(ctx, repo, gitx.ArchivedRef("ticket-001-run-001"), base, "gm queue"); err != nil {
		t.Fatal(err)
	}
	wt = filepath.Join(t.TempDir(), "ticket-001-run-001")
	if err := gitx.AddWorktree(ctx, repo, wt, base); err != nil {
		t.Fatal(err)
	}
	return repo, wt, base
}

func TestCommitStepAndArchivedRefCAS(t *testing.T) {
	repo, wt, base := newRunWorktree(t)
	ref := gitx.ArchivedRef("ticket-001-run-001")

	gittest.WriteFile(t, wt, "README.md", "edited\n")
	gittest.WriteFile(t, wt, "new/file.go", "package new\n")
	head, err := gitx.CommitStep(ctx, wt, base, "gm: ticket-001-run-001 implement r1")
	if err != nil {
		t.Fatal(err)
	}
	if head == base {
		t.Fatal("no commit created")
	}
	if parent := gittest.Git(t, wt, "rev-parse", head+"^"); parent != base {
		t.Fatalf("parent = %s, want %s", parent, base)
	}
	if msg := gittest.Git(t, wt, "log", "-1", "--format=%s", head); msg != "gm: ticket-001-run-001 implement r1" {
		t.Fatalf("message = %q", msg)
	}
	if files := gittest.Git(t, wt, "show", "--name-only", "--format=", head); files != "README.md\nnew/file.go" {
		t.Fatalf("committed files = %q", files)
	}
	if _, detached, _ := gitx.Head(ctx, wt); !detached {
		t.Fatal("HEAD no longer detached")
	}
	if err := gitx.UpdateRef(ctx, repo, ref, head, base, "gm step"); err != nil {
		t.Fatal(err)
	}
	if sha, _ := gitx.RefSHA(ctx, repo, ref); sha != head {
		t.Fatalf("archived ref = %s, want %s", sha, head)
	}

	same, err := gitx.CommitStep(ctx, wt, head, "gm: ticket-001-run-001 implement r2")
	if err != nil || same != head {
		t.Fatalf("no changes: head = %s, %v; want unchanged %s", same, err, head)
	}
}

func TestCommitStepKeepsAgentCommits(t *testing.T) {
	_, wt, base := newRunWorktree(t)
	gittest.WriteFile(t, wt, "a.txt", "a")
	gittest.Git(t, wt, "add", ".")
	gittest.Git(t, wt, "commit", "--quiet", "-m", "agent commit")
	agent := gittest.Git(t, wt, "rev-parse", "HEAD")
	gittest.WriteFile(t, wt, "b.txt", "b")

	head, err := gitx.CommitStep(ctx, wt, base, "gm: step")
	if err != nil {
		t.Fatal(err)
	}
	if parent := gittest.Git(t, wt, "rev-parse", head+"^"); parent != agent {
		t.Fatalf("agent commit not preserved: parent = %s, want %s", parent, agent)
	}
}

func TestCommitStepRejectsRewrittenHistory(t *testing.T) {
	_, wt, base := newRunWorktree(t)
	gittest.WriteFile(t, wt, "a.txt", "a")
	head, err := gitx.CommitStep(ctx, wt, base, "gm: step 1")
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, wt, "commit", "--quiet", "--amend", "-m", "rewritten")
	if _, err := gitx.CommitStep(ctx, wt, head, "gm: step 2"); !errors.Is(err, gitx.ErrHistoryRewritten) {
		t.Fatalf("err = %v, want ErrHistoryRewritten", err)
	}
}

func TestCommitStepRejectsAttachedHead(t *testing.T) {
	_, wt, base := newRunWorktree(t)
	gittest.Git(t, wt, "checkout", "--quiet", "-b", "agent-branch")
	if _, err := gitx.CommitStep(ctx, wt, base, "gm: step"); !errors.Is(err, gitx.ErrNotDetached) {
		t.Fatalf("err = %v, want ErrNotDetached", err)
	}
}

func TestIsolationEnvIdentityHooksAndSigning(t *testing.T) {
	repo, wt, base := newRunWorktree(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := "#!/bin/sh\necho ran >> " + marker + "\nexit 1\n"
	for _, name := range []string{"pre-commit", "commit-msg", "post-commit", "post-checkout", "reference-transaction"} {
		p := filepath.Join(repo, ".git", "hooks", name)
		if err := os.WriteFile(p, []byte(hook), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, repo, "config", "--local", "commit.gpgSign", "true")
	gittest.Git(t, repo, "config", "--local", "gpg.program", "/bin/false")
	gittest.Git(t, repo, "config", "--local", "user.name", "Local User")
	gittest.Git(t, repo, "config", "--local", "user.email", "local@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Intruder")
	t.Setenv("GIT_COMMITTER_EMAIL", "intruder@example.com")
	t.Setenv("GIT_DIR", t.TempDir())

	gittest.WriteFile(t, wt, "a.txt", "a")
	head, err := gitx.CommitStep(ctx, wt, base, "gm: step")
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt2"), head); err != nil {
		t.Fatal(err)
	}
	if err := gitx.UpdateRef(ctx, repo, gitx.ArchivedRef("ticket-001-run-001"), head, base, "gm step"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a user hook ran inside gm's own Git command")
	}
	ident := gittest.Git(t, repo, "log", "-1", "--format=%an <%ae>|%cn <%ce>|%G?", head)
	if ident != "gitomat <gm@localhost>|gitomat <gm@localhost>|N" {
		t.Fatalf("identity/signature = %q", ident)
	}
}

func TestCommitStepStagedChangeRevertedInWorkingTree(t *testing.T) {
	_, wt, base := newRunWorktree(t)
	readme := filepath.Join(wt, "README.md")
	original, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, wt, "README.md", "staged edit\n")
	gittest.Git(t, wt, "add", "README.md")
	if err := os.WriteFile(readme, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if status := gittest.Git(t, wt, "status", "--porcelain"); status == "" {
		t.Fatal("fixture: want a staged change that status reports")
	}

	head, err := gitx.CommitStep(ctx, wt, base, "gm: ticket-001-run-001 implement r1")
	if err != nil || head != base {
		t.Fatalf("CommitStep = %s, %v; want unchanged %s", head, err, base)
	}
	if status := gittest.Git(t, wt, "status", "--porcelain"); status != "" {
		t.Fatalf("status after CommitStep = %q", status)
	}
}

func TestCommitStepRejectsSymbolicHeadOutsideBranches(t *testing.T) {
	repo, wt, base := newRunWorktree(t)
	ref := gitx.ArchivedRef("ticket-001-run-001")
	gittest.Git(t, wt, "symbolic-ref", "HEAD", ref)

	if _, detached, err := gitx.Head(ctx, wt); err != nil || detached {
		t.Fatalf("Head: detached = %v, err = %v; want attached", detached, err)
	}
	gittest.WriteFile(t, wt, "a.txt", "a")
	if _, err := gitx.CommitStep(ctx, wt, base, "gm: step"); !errors.Is(err, gitx.ErrNotDetached) {
		t.Fatalf("err = %v, want ErrNotDetached", err)
	}
	if sha, _ := gitx.RefSHA(ctx, repo, ref); sha != base {
		t.Fatalf("archived ref advanced to %s without CAS, want %s", sha, base)
	}
}
