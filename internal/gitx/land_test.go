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

	if dir, err := gitx.BranchCheckout(ctx, repo, "main"); err != nil || dir == "" {
		t.Fatalf("BranchCheckout = %q, %v", dir, err)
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
	if dir, err := gitx.BranchCheckout(ctx, repo, "main"); err != nil || dir != "" {
		t.Fatalf("bare BranchCheckout = %q, %v", dir, err)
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

	if dir, err := gitx.BranchCheckout(ctx, repo, "release"); err != nil || dir != "" {
		t.Fatalf("BranchCheckout(release) = %q, %v", dir, err)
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

// linkedCheckout returns repo, checked out on main, and a linked worktree of
// it checked out on release.
func linkedCheckout(t *testing.T) (repo, linked string) {
	t.Helper()
	repo = gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "branch", "release")
	linked = filepath.Join(t.TempDir(), "release")
	gittest.Git(t, repo, "worktree", "add", "--quiet", linked, "release")
	return repo, linked
}

func TestBranchCheckoutFindsLinkedWorktree(t *testing.T) {
	repo, linked := linkedCheckout(t)
	dir, err := gitx.BranchCheckout(ctx, repo, "release")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(linked); dir != want && dir != linked {
		t.Fatalf("BranchCheckout(release) = %q, want %q", dir, linked)
	}
	if dir, err := gitx.BranchCheckout(ctx, linked, "main"); err != nil || dir == "" {
		t.Fatalf("BranchCheckout(main) from linked worktree = %q, %v", dir, err)
	}
	if dir, err := gitx.BranchCheckout(ctx, repo, "nope"); err != nil || dir != "" {
		t.Fatalf("BranchCheckout(nope) = %q, %v", dir, err)
	}
}

func TestLandBranchLinkedWorktreeFastForwards(t *testing.T) {
	repo, linked := linkedCheckout(t)
	base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
	gittest.WriteFile(t, linked, "notes.txt", "unrelated untracked file\n")
	mainBefore := gittest.Git(t, repo, "rev-parse", "main")

	if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "refs/heads/release"); tip != squash {
		t.Fatalf("release = %s, want %s", tip, squash)
	}
	if head := gittest.Git(t, linked, "rev-parse", "HEAD"); head != squash {
		t.Fatalf("linked HEAD = %s, want %s", head, squash)
	}
	if data, err := os.ReadFile(filepath.Join(linked, "r.go")); err != nil || string(data) != "package r\n" {
		t.Fatalf("linked working tree not updated: %q, %v", data, err)
	}
	if status := gittest.Git(t, linked, "status", "--porcelain"); status != "?? notes.txt" {
		t.Fatalf("linked status = %q", status)
	}
	if gittest.Git(t, repo, "rev-parse", "main") != mainBefore {
		t.Fatal("main moved")
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("main checkout status = %q", status)
	}
	if _, err := os.Stat(filepath.Join(repo, "r.go")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("main working tree was touched")
	}
}

func TestLandBranchFromDetachedRepoUpdatesLinkedCheckout(t *testing.T) {
	repo, linked := linkedCheckout(t)
	base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
	gittest.Git(t, repo, "checkout", "--quiet", "--detach")
	if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if head := gittest.Git(t, linked, "rev-parse", "HEAD"); head != squash {
		t.Fatalf("linked HEAD = %s, want %s", head, squash)
	}
	if status := gittest.Git(t, linked, "status", "--porcelain"); status != "" {
		t.Fatalf("linked status = %q", status)
	}
}

func TestLandBranchDirtyLinkedWorktree(t *testing.T) {
	for name, dirty := range map[string]func(t *testing.T, repo, linked string){
		"tracked change": func(t *testing.T, _, linked string) {
			gittest.WriteFile(t, linked, "README.md", "uncommitted\n")
		},
		"staged change": func(t *testing.T, _, linked string) {
			gittest.WriteFile(t, linked, "staged.txt", "x\n")
			gittest.Git(t, linked, "add", "staged.txt")
		},
		"colliding untracked file": func(t *testing.T, _, linked string) {
			gittest.WriteFile(t, linked, "r.go", "operator's own\n")
		},
		"colliding ignored file": func(t *testing.T, repo, linked string) {
			gittest.WriteFile(t, repo, ".git/info/exclude", "r.go\n")
			gittest.WriteFile(t, linked, "r.go", "operator's own\n")
			if st := gittest.Git(t, linked, "status", "--porcelain", "--ignored"); st != "!! r.go" {
				t.Fatalf("fixture: status = %q, want r.go ignored", st)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, linked := linkedCheckout(t)
			base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
			dirty(t, repo, linked)
			before := gittest.Git(t, linked, "status", "--porcelain", "--ignored")

			if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); !errors.Is(err, gitx.ErrRepoDirty) {
				t.Fatalf("err = %v, want ErrRepoDirty", err)
			}
			if tip := gittest.Git(t, repo, "rev-parse", "refs/heads/release"); tip != base {
				t.Fatal("dirty landing moved the branch")
			}
			if after := gittest.Git(t, linked, "status", "--porcelain", "--ignored"); after != before {
				t.Fatalf("linked status changed from %q to %q", before, after)
			}
			if strings.HasPrefix(name, "colliding") {
				if data, _ := os.ReadFile(filepath.Join(linked, "r.go")); string(data) != "operator's own\n" {
					t.Fatalf("operator file overwritten: %q", data)
				}
			}
		})
	}
}

func TestLandBranchMissingLinkedWorktree(t *testing.T) {
	for name, remove := range map[string]func(t *testing.T, repo, linked string){
		"missing": func(t *testing.T, _, linked string) {
			if err := os.RemoveAll(linked); err != nil {
				t.Fatal(err)
			}
		},
		"locked and missing": func(t *testing.T, repo, linked string) {
			gittest.Git(t, repo, "worktree", "lock", linked)
			if err := os.RemoveAll(linked); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, linked := linkedCheckout(t)
			base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
			remove(t, repo, linked)

			if _, err := gitx.BranchCheckout(ctx, repo, "release"); !errors.Is(err, gitx.ErrCheckoutMissing) {
				t.Fatalf("BranchCheckout err = %v, want ErrCheckoutMissing", err)
			}
			if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); !errors.Is(err, gitx.ErrCheckoutMissing) {
				t.Fatalf("err = %v, want ErrCheckoutMissing", err)
			}
			if tip := gittest.Git(t, repo, "rev-parse", "refs/heads/release"); tip != base {
				t.Fatal("landing moved the branch of a missing worktree")
			}
		})
	}
}

func TestLandBranchMultipleCheckouts(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, repo, linked string){
		"two linked worktrees": func(t *testing.T, repo, _ string) {
			gittest.Git(t, repo, "worktree", "add", "--quiet", "--force", filepath.Join(t.TempDir(), "release2"), "release")
		},
		"main and linked worktree": func(t *testing.T, repo, _ string) {
			gittest.Git(t, repo, "checkout", "--quiet", "--ignore-other-worktrees", "release")
		},
		"second holder missing": func(t *testing.T, repo, _ string) {
			second := filepath.Join(t.TempDir(), "release2")
			gittest.Git(t, repo, "worktree", "add", "--quiet", "--force", second, "release")
			if err := os.RemoveAll(second); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, linked := linkedCheckout(t)
			base, _, squash := candidate(t, repo, "release", map[string]string{"r.go": "package r\n"})
			setup(t, repo, linked)

			if _, err := gitx.BranchCheckout(ctx, repo, "release"); !errors.Is(err, gitx.ErrMultipleCheckouts) {
				t.Fatalf("BranchCheckout err = %v, want ErrMultipleCheckouts", err)
			}
			if err := gitx.LandBranch(ctx, repo, "release", squash, base, "gm land"); !errors.Is(err, gitx.ErrMultipleCheckouts) {
				t.Fatalf("err = %v, want ErrMultipleCheckouts", err)
			}
			if tip := gittest.Git(t, repo, "rev-parse", "refs/heads/release"); tip != base {
				t.Fatal("landing moved a branch held by several worktrees")
			}
			if status := gittest.Git(t, linked, "status", "--porcelain"); status != "" {
				t.Fatalf("linked status = %q", status)
			}
		})
	}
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
