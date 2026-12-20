package gitx_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

// candidate builds a run candidate on top of the tip of branch in repo via a
// detached worktree and returns base, candidate, and the squash commit.
func candidate(t *testing.T, repo, branch string, files map[string]string) (base, cand, squash string) {
	t.Helper()
	base = gittest.Git(t, repo, "rev-parse", "refs/heads/"+branch)
	wt := filepath.Join(t.TempDir(), "wt")
	if err := gitx.AddWorktree(ctx, repo, wt, base); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		gittest.WriteFile(t, wt, name, content)
	}
	head, err := gitx.CommitStep(ctx, wt, base, "gm: ticket-001-run-001 implement r1")
	if err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, wt, "second.txt", "2\n")
	if cand, err = gitx.CommitStep(ctx, wt, head, "gm: ticket-001-run-001 implement r2"); err != nil {
		t.Fatal(err)
	}
	msg := gitx.SquashMessage("Add feature", "ticket-001", "ticket-001-run-001", cand)
	if squash, err = gitx.SquashCommit(ctx, repo, cand, base, msg); err != nil {
		t.Fatal(err)
	}
	return base, cand, squash
}

func TestSquashCommit(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base, cand, squash := candidate(t, repo, "main", map[string]string{"feature.go": "package f\n"})

	if got := gittest.Git(t, repo, "rev-parse", squash+"^{tree}"); got != gittest.Git(t, repo, "rev-parse", cand+"^{tree}") {
		t.Fatal("squash tree differs from candidate tree")
	}
	if parents := gittest.Git(t, repo, "log", "-1", "--format=%P", squash); parents != base {
		t.Fatalf("parents = %q, want only %s", parents, base)
	}
	want := "Add feature (ticket-001)\n\nGitomat-Run: ticket-001-run-001\nGitomat-Ticket: ticket-001\nGitomat-Candidate: " + cand
	if msg := gittest.Git(t, repo, "log", "-1", "--format=%B", squash); msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
	trailers := gittest.Git(t, repo, "log", "-1", "--format=%(trailers:only,unfold)", squash)
	if trailers != "Gitomat-Run: ticket-001-run-001\nGitomat-Ticket: ticket-001\nGitomat-Candidate: "+cand {
		t.Fatalf("trailers = %q", trailers)
	}
	if ident := gittest.Git(t, repo, "log", "-1", "--format=%an <%ae>", squash); ident != "gitomat <gm@localhost>" {
		t.Fatalf("author = %q", ident)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != base {
		t.Fatal("SquashCommit moved the branch")
	}
}

func TestLandBranchCheckoutFastForwards(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base, _, squash := candidate(t, repo, "main", map[string]string{"feature.go": "package f\n"})
	gittest.WriteFile(t, repo, "notes.txt", "unrelated untracked file\n")

	if on, err := gitx.CheckedOutOn(ctx, repo, "main"); err != nil || !on {
		t.Fatalf("CheckedOutOn = %v, %v", on, err)
	}
	if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land ticket-001-run-001"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != squash {
		t.Fatalf("main = %s, want %s", tip, squash)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "feature.go")); err != nil || string(data) != "package f\n" {
		t.Fatalf("working tree not updated: %q, %v", data, err)
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "?? notes.txt" {
		t.Fatalf("status = %q", status)
	}
}

func TestLandBranchNonMainCheckout(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "trunk")
	base, _, squash := candidate(t, repo, "trunk", map[string]string{"x.go": "package x\n"})
	if err := gitx.LandBranch(ctx, repo, "trunk", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "trunk"); tip != squash {
		t.Fatalf("trunk = %s, want %s", tip, squash)
	}
	if _, err := os.Stat(filepath.Join(repo, "x.go")); err != nil {
		t.Fatal("working tree not updated")
	}
}

func TestLandBranchBareUsesCAS(t *testing.T) {
	repo := gittest.NewBare(t, "demo.git", "main")
	base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
	if on, err := gitx.CheckedOutOn(ctx, repo, "main"); err != nil || on {
		t.Fatalf("bare CheckedOutOn = %v, %v", on, err)
	}
	if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land ticket-001-run-001"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != squash {
		t.Fatalf("main = %s, want %s", tip, squash)
	}
}

func TestLandBranchOtherCheckedOutBranchUsesCAS(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "branch", "release")
	base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
	// Tracked changes on the checked-out branch are irrelevant to another branch.
	gittest.WriteFile(t, repo, "README.md", "local edit\n")
	mainBefore := gittest.Git(t, repo, "rev-parse", "main")

	if on, _ := gitx.CheckedOutOn(ctx, repo, "release"); on {
		t.Fatal("CheckedOutOn(release) = true")
	}
	if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "release"); tip != squash {
		t.Fatalf("release = %s, want %s", tip, squash)
	}
	if gittest.Git(t, repo, "rev-parse", "main") != mainBefore {
		t.Fatal("checked-out branch moved")
	}
	if _, err := os.Stat(filepath.Join(repo, "r.go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("working tree of another branch was touched")
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "M README.md" {
		t.Fatalf("status = %q", status)
	}
}

func TestLandBranchDetachedCheckoutUsesCAS(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
	gittest.Git(t, repo, "checkout", "--quiet", "--detach")
	if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != squash {
		t.Fatalf("main = %s, want %s", tip, squash)
	}
	if head := gittest.Git(t, repo, "rev-parse", "HEAD"); head != base {
		t.Fatal("detached HEAD moved")
	}
}

func moveBranch(t *testing.T, repo, branch string) string {
	t.Helper()
	gittest.Git(t, repo, "checkout", "--quiet", branch)
	gittest.WriteFile(t, repo, "other.txt", "landed by someone else\n")
	gittest.Git(t, repo, "add", "other.txt")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "other")
	return gittest.Git(t, repo, "rev-parse", "HEAD")
}

func TestLandBranchStale(t *testing.T) {
	t.Run("checkout", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
		moved := moveBranch(t, repo, "main")
		if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); !errors.Is(err, gitx.ErrStaleBranch) {
			t.Fatalf("err = %v, want ErrStaleBranch", err)
		}
		if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != moved {
			t.Fatal("stale landing moved the branch")
		}
	})
	t.Run("other branch", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		gittest.Git(t, repo, "branch", "release")
		base, _, squash := candidate(t, repo, "release", map[string]string{"a.go": "package a\n"})
		moved := moveBranch(t, repo, "release")
		gittest.Git(t, repo, "checkout", "--quiet", "main")
		if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); !errors.Is(err, gitx.ErrStaleBranch) {
			t.Fatalf("err = %v, want ErrStaleBranch", err)
		}
		if tip := gittest.Git(t, repo, "rev-parse", "release"); tip != moved {
			t.Fatal("stale landing moved the branch")
		}
	})
}

func TestLandBranchDirtyCheckout(t *testing.T) {
	t.Run("tracked change", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
		gittest.WriteFile(t, repo, "README.md", "uncommitted\n")
		if clean, err := gitx.TrackedClean(ctx, repo); err != nil || clean {
			t.Fatalf("TrackedClean = %v, %v", clean, err)
		}
		if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); !errors.Is(err, gitx.ErrRepoDirty) {
			t.Fatalf("err = %v, want ErrRepoDirty", err)
		}
		if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != base {
			t.Fatal("dirty landing moved the branch")
		}
	})
	t.Run("staged change", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
		gittest.WriteFile(t, repo, "staged.txt", "x\n")
		gittest.Git(t, repo, "add", "staged.txt")
		if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); !errors.Is(err, gitx.ErrRepoDirty) {
			t.Fatalf("err = %v, want ErrRepoDirty", err)
		}
	})
	t.Run("colliding untracked file", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		base, _, squash := candidate(t, repo, "main", map[string]string{"a.go": "package a\n"})
		gittest.WriteFile(t, repo, "a.go", "operator's own untracked a.go\n")
		if clean, _ := gitx.TrackedClean(ctx, repo); !clean {
			t.Fatal("untracked file must not count as tracked change")
		}
		if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); !errors.Is(err, gitx.ErrRepoDirty) {
			t.Fatalf("err = %v, want ErrRepoDirty", err)
		}
		if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != base {
			t.Fatal("blocked landing moved the branch")
		}
		if data, _ := os.ReadFile(filepath.Join(repo, "a.go")); string(data) != "operator's own untracked a.go\n" {
			t.Fatal("untracked file overwritten")
		}
	})
	t.Run("colliding ignored file", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		base, cand, squash := candidate(t, repo, "main", map[string]string{"local.env": "candidate\n"})
		if _, err := gitx.Run(ctx, repo, "cat-file", "-e", cand+":local.env"); err != nil {
			t.Fatalf("fixture: candidate lacks local.env: %v", err)
		}
		gittest.WriteFile(t, repo, ".git/info/exclude", "local.env\n")
		gittest.WriteFile(t, repo, "local.env", "operator secret\n")
		if ignored := gittest.Git(t, repo, "status", "--porcelain", "--ignored"); ignored != "!! local.env" {
			t.Fatalf("fixture: status = %q, want local.env ignored", ignored)
		}
		if clean, _ := gitx.TrackedClean(ctx, repo); !clean {
			t.Fatal("ignored file must not count as tracked change")
		}
		if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); !errors.Is(err, gitx.ErrRepoDirty) {
			t.Fatalf("err = %v, want ErrRepoDirty", err)
		}
		if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != base {
			t.Fatal("blocked landing moved the branch")
		}
		if data, _ := os.ReadFile(filepath.Join(repo, "local.env")); string(data) != "operator secret\n" {
			t.Fatalf("ignored file overwritten: %q", data)
		}
	})
}

func TestLandBranchCheckoutIgnoresConfiguredMergeOptions(t *testing.T) {
	for _, opts := range []string{"--squash", "--no-ff", "--squash --no-commit"} {
		t.Run(opts, func(t *testing.T) {
			repo := gittest.NewRepo(t, "demo", "trunk")
			base, _, squash := candidate(t, repo, "trunk", map[string]string{"x.go": "package x\n"})
			gittest.Git(t, repo, "config", "--local", "branch.trunk.mergeOptions", opts)
			gittest.Git(t, repo, "config", "--local", "merge.ff", "false")

			if err := gitx.LandBranch(ctx, repo, "trunk", squash, base, "gm land"); err != nil {
				t.Fatal(err)
			}
			if tip := gittest.Git(t, repo, "rev-parse", "refs/heads/trunk"); tip != squash {
				t.Fatalf("trunk = %s, want %s", tip, squash)
			}
			if head := gittest.Git(t, repo, "rev-parse", "HEAD"); head != squash {
				t.Fatalf("HEAD = %s, want %s", head, squash)
			}
			if st := gittest.Git(t, repo, "status", "--porcelain"); st != "" {
				t.Fatalf("checkout not clean after landing: %q", st)
			}
		})
	}
}
