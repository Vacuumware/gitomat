package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/store"
)

type landFixture struct {
	st     *store.Store
	getenv func(string) string
	repo   string
	req    LandRequest
}

// newLandFixture registers repo as project "demo" targeting branch, then
// queues and runs ticket-001-run-001 by hand: run dir, archived ref, detached
// worktree, one step commit with files, and the archived ref advanced by CAS.
func newLandFixture(t *testing.T, repo, branch string, files map[string]string, protected ...string) *landFixture {
	t.Helper()
	ctx := context.Background()
	st, getenv := newStore(t)
	if err := st.EnsureRoot(); err != nil {
		t.Fatal(err)
	}
	err := st.UpdateConfig(func(c *store.Config) error {
		c.Projects = map[string]store.Project{"demo": {RepoPath: repo, Branch: branch, ProtectedPaths: protected}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	const runID = "ticket-001-run-001"
	if err := st.CreateRunDir("demo", runID); err != nil {
		t.Fatal(err)
	}
	base := gittest.Git(t, repo, "rev-parse", "refs/heads/"+branch)
	ref := gitx.ArchivedRef(runID)
	if err := gitx.CreateRef(ctx, repo, ref, base, "gm queue "+runID); err != nil {
		t.Fatal(err)
	}
	wt := st.WorktreePath("demo", runID)
	if err := gitx.AddWorktree(ctx, repo, wt, base); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		gittest.WriteFile(t, wt, name, content)
	}
	head, err := gitx.CommitStep(ctx, wt, base, "gm: "+runID+" implement r1")
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.UpdateRef(ctx, repo, ref, head, base, "gm step"); err != nil {
		t.Fatal(err)
	}
	return &landFixture{st: st, getenv: getenv, repo: repo, req: LandRequest{
		Project: "demo", TicketID: "ticket-001", Title: "Add feature", RunID: runID,
		BaseSHA: base, CandidateSHA: head,
	}}
}

func (f *landFixture) land(t *testing.T) (Landing, error) {
	t.Helper()
	return Land(context.Background(), f.st, f.getenv, f.req, LandHooks{})
}

func (f *landFixture) branchSHA(t *testing.T, branch string) string {
	t.Helper()
	return gittest.Git(t, f.repo, "rev-parse", "refs/heads/"+branch)
}

func (f *landFixture) worktreePresent(t *testing.T) bool {
	t.Helper()
	ok, err := f.st.WorktreePresent("demo", f.req.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func (f *landFixture) assertLanded(t *testing.T, l Landing, branch string) {
	t.Helper()
	if l.ExpectedBranchSHA != f.req.BaseSHA || l.CandidateSHA != f.req.CandidateSHA || l.Branch != branch {
		t.Fatalf("landing = %+v", l)
	}
	if tip := f.branchSHA(t, branch); tip != l.SquashSHA {
		t.Fatalf("%s = %s, want squash %s", branch, tip, l.SquashSHA)
	}
	if parents := gittest.Git(t, f.repo, "log", "-1", "--format=%P", l.SquashSHA); parents != f.req.BaseSHA {
		t.Fatalf("squash parents = %q, want %s", parents, f.req.BaseSHA)
	}
	if gittest.Git(t, f.repo, "rev-parse", l.SquashSHA+"^{tree}") != gittest.Git(t, f.repo, "rev-parse", f.req.CandidateSHA+"^{tree}") {
		t.Fatal("squash tree differs from candidate tree")
	}
	want := "Add feature (ticket-001)\n\nGitomat-Run: ticket-001-run-001\nGitomat-Ticket: ticket-001\nGitomat-Candidate: " + f.req.CandidateSHA
	if msg := gittest.Git(t, f.repo, "log", "-1", "--format=%B", l.SquashSHA); msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
	if f.worktreePresent(t) {
		t.Fatal("worktree not removed after merge")
	}
	if archived := gittest.Git(t, f.repo, "rev-parse", gitx.ArchivedRef(f.req.RunID)); archived != f.req.CandidateSHA {
		t.Fatalf("archived ref = %s, want candidate %s", archived, f.req.CandidateSHA)
	}
}

func TestLandCheckoutOnTargetBranch(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"feature.go": "package feature\n"})
	gittest.WriteFile(t, repo, "scratch.txt", "unrelated untracked file\n")

	var calls []string
	l, err := Land(context.Background(), f.st, f.getenv, f.req, LandHooks{
		Requested: func(l Landing) error {
			if f.branchSHA(t, "main") != l.ExpectedBranchSHA || l.SquashSHA == "" {
				t.Error("land_requested must be recorded before the branch moves")
			}
			calls = append(calls, "requested")
			return nil
		},
		Merged: func(l Landing) error {
			if f.branchSHA(t, "main") != l.SquashSHA || !f.worktreePresent(t) {
				t.Error("merged must be recorded after landing and before worktree removal")
			}
			calls = append(calls, "merged")
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "requested" || calls[1] != "merged" {
		t.Fatalf("hook calls = %v", calls)
	}
	f.assertLanded(t, l, "main")
	// --ff-only moved the working tree and index with the branch.
	if data, err := os.ReadFile(filepath.Join(repo, "feature.go")); err != nil || string(data) != "package feature\n" {
		t.Fatalf("checkout not updated: %q, %v", data, err)
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "?? scratch.txt" {
		t.Fatalf("status = %q", status)
	}
}

func TestLandBareRepo(t *testing.T) {
	repo := gittest.NewBare(t, "demo.git", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"feature.go": "package feature\n"})
	l, err := f.land(t)
	if err != nil {
		t.Fatal(err)
	}
	f.assertLanded(t, l, "main")
}

func TestLandOtherCheckedOutBranch(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "branch", "release")
	f := newLandFixture(t, repo, "release", map[string]string{"feature.go": "package feature\n"})
	// Tracked changes on the checked-out main do not block landing on release.
	gittest.WriteFile(t, repo, "README.md", "operator edit\n")
	mainBefore := f.branchSHA(t, "main")

	l, err := f.land(t)
	if err != nil {
		t.Fatal(err)
	}
	f.assertLanded(t, l, "release")
	if f.branchSHA(t, "main") != mainBefore {
		t.Fatal("checked-out branch moved")
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "M README.md" {
		t.Fatalf("operator's checkout touched: status = %q", status)
	}
}

func TestLandNonMainTargetBranch(t *testing.T) {
	for _, bare := range []bool{false, true} {
		var repo string
		if bare {
			repo = gittest.NewBare(t, "demo.git", "develop")
		} else {
			repo = gittest.NewRepo(t, "demo", "develop")
		}
		f := newLandFixture(t, repo, "develop", map[string]string{"pkg/x.go": "package x\n"})
		l, err := f.land(t)
		if err != nil {
			t.Fatalf("bare=%v: %v", bare, err)
		}
		f.assertLanded(t, l, "develop")
		if !bare {
			if _, err := os.Stat(filepath.Join(repo, "pkg/x.go")); err != nil {
				t.Fatal("checkout on develop not updated")
			}
		}
	}
}

func requestedHook(called *bool) LandHooks {
	return LandHooks{Requested: func(Landing) error { *called = true; return nil }}
}

func TestLandRepoDirty(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"feature.go": "package feature\n"})
	gittest.WriteFile(t, repo, "README.md", "uncommitted tracked change\n")

	var requested bool
	_, err := Land(context.Background(), f.st, f.getenv, f.req, requestedHook(&requested))
	wantCode(t, err, CodeRepoDirty)
	if requested || f.branchSHA(t, "main") != f.req.BaseSHA || !f.worktreePresent(t) {
		t.Fatal("repo_dirty must change nothing")
	}

	gittest.Git(t, repo, "checkout", "--quiet", "--", "README.md")
	l, err := f.land(t)
	if err != nil {
		t.Fatal(err)
	}
	f.assertLanded(t, l, "main")
}

func TestLandStaleBranch(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"feature.go": "package feature\n"})
	gittest.WriteFile(t, repo, "other.txt", "landed by another run\n")
	gittest.Git(t, repo, "add", "other.txt")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "other")
	moved := f.branchSHA(t, "main")

	var requested bool
	_, err := Land(context.Background(), f.st, f.getenv, f.req, requestedHook(&requested))
	wantCode(t, err, CodeStaleBranch)
	var appErr *Error
	errors.As(err, &appErr)
	if appErr.Detail["current_branch_sha"] != moved {
		t.Fatalf("detail = %v, want current_branch_sha %s", appErr.Detail, moved)
	}
	if requested || f.branchSHA(t, "main") != moved || !f.worktreePresent(t) {
		t.Fatal("stale_branch must change nothing")
	}
}

func TestApplyLandingAfterPrepare(t *testing.T) {
	ctx := context.Background()
	t.Run("branch moved", func(t *testing.T) {
		for _, bare := range []bool{false, true} {
			var repo string
			if bare {
				repo = gittest.NewBare(t, "demo.git", "main")
			} else {
				repo = gittest.NewRepo(t, "demo", "main")
			}
			f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
			l, err := PrepareLanding(ctx, f.st, f.getenv, f.req)
			if err != nil {
				t.Fatal(err)
			}
			other, err := gitx.SquashCommit(ctx, repo, f.req.BaseSHA, f.req.BaseSHA, "other")
			if err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, repo, "update-ref", "refs/heads/main", other)

			err = ApplyLanding(ctx, l)
			wantCode(t, err, CodeStaleBranch)
			var appErr *Error
			errors.As(err, &appErr)
			if appErr.Detail["current_branch_sha"] != other || f.branchSHA(t, "main") != other {
				t.Fatalf("bare=%v: detail = %v", bare, appErr.Detail)
			}
		}
	})
	t.Run("checkout became dirty", func(t *testing.T) {
		repo := gittest.NewRepo(t, "demo", "main")
		f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
		l, err := PrepareLanding(ctx, f.st, f.getenv, f.req)
		if err != nil {
			t.Fatal(err)
		}
		gittest.WriteFile(t, repo, "README.md", "edited after approval\n")

		err = ApplyLanding(ctx, l)
		wantCode(t, err, CodeLandPending)
		var appErr *Error
		errors.As(err, &appErr)
		if appErr.Detail["reason"] != CodeRepoDirty || f.branchSHA(t, "main") != f.req.BaseSHA {
			t.Fatalf("detail = %v", appErr.Detail)
		}

		// Once the checkout is clean, retrying the same landing succeeds.
		gittest.Git(t, repo, "checkout", "--quiet", "--", "README.md")
		if err := ApplyLanding(ctx, l); err != nil {
			t.Fatal(err)
		}
		if f.branchSHA(t, "main") != l.SquashSHA {
			t.Fatal("retry did not land")
		}
	})
}

func TestLandRefusesProtectedPathChange(t *testing.T) {
	cases := map[string]map[string]string{
		"workflow":        {".gitomat/workflows/default.md": "weakened\n"},
		"configured path": {"VISION.md": "rewritten\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			repo := gittest.NewRepo(t, "demo", "main")
			f := newLandFixture(t, repo, "main", files, "VISION.md")
			_, err := f.land(t)
			wantCode(t, err, CodeProtectedPath)
			if f.branchSHA(t, "main") != f.req.BaseSHA {
				t.Fatal("protected change landed")
			}
		})
	}
}

func TestLandIgnoredFileCollisionStaysPending(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"local.env": "from candidate\n"})
	gittest.WriteFile(t, repo, ".git/info/exclude", "local.env\n")
	gittest.WriteFile(t, repo, "local.env", "operator secret\n")

	// The collision only surfaces when the fast-forward runs, after
	// land_requested, so the run stays landing (spec §4.6 step 8).
	l, err := f.land(t)
	wantCode(t, err, CodeLandPending)
	var appErr *Error
	errors.As(err, &appErr)
	if appErr.Detail["reason"] != CodeRepoDirty {
		t.Fatalf("detail = %v, want reason repo_dirty", appErr.Detail)
	}
	if f.branchSHA(t, "main") != f.req.BaseSHA || !f.worktreePresent(t) {
		t.Fatal("blocked landing must change nothing")
	}
	if data, _ := os.ReadFile(filepath.Join(repo, "local.env")); string(data) != "operator secret\n" {
		t.Fatalf("ignored file overwritten: %q", data)
	}

	if err := os.Rename(filepath.Join(repo, "local.env"), filepath.Join(repo, "local.env.bak")); err != nil {
		t.Fatal(err)
	}
	if err := ApplyLanding(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if f.branchSHA(t, "main") != l.SquashSHA {
		t.Fatal("retry did not land")
	}
}

func TestLandRefusesAbsoluteSymlinkIntoCheckout(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})

	ctx := context.Background()
	wt := f.st.WorktreePath("demo", f.req.RunID)
	if err := os.Symlink(filepath.Join(repo, ".gitomat"), filepath.Join(wt, "meta")); err != nil {
		t.Fatal(err)
	}
	head, err := gitx.CommitStep(ctx, wt, f.req.CandidateSHA, "gm: step 2")
	if err != nil {
		t.Fatal(err)
	}
	f.req.CandidateSHA = head

	_, err = f.land(t)
	wantCode(t, err, CodeProtectedPath)
	var appErr *Error
	errors.As(err, &appErr)
	if paths, _ := appErr.Detail["paths"].([]string); len(paths) != 1 || paths[0] != "meta" {
		t.Fatalf("paths = %v", appErr.Detail["paths"])
	}
	if f.branchSHA(t, "main") != f.req.BaseSHA {
		t.Fatal("protected symlink landed")
	}
}

func TestLandRefusesProtectedRename(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/default.md", "wf\n")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "workflow")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})

	// Move the workflow away in a second step commit on the run's worktree.
	ctx := context.Background()
	wt := f.st.WorktreePath("demo", f.req.RunID)
	gittest.Git(t, wt, "mv", ".gitomat/workflows/default.md", "default.md")
	head, err := gitx.CommitStep(ctx, wt, f.req.CandidateSHA, "gm: step 2")
	if err != nil {
		t.Fatal(err)
	}
	f.req.CandidateSHA = head

	_, err = f.land(t)
	wantCode(t, err, CodeProtectedPath)
	var appErr *Error
	errors.As(err, &appErr)
	if paths, _ := appErr.Detail["paths"].([]string); len(paths) != 1 || paths[0] != ".gitomat/workflows/default.md" {
		t.Fatalf("paths = %v", appErr.Detail["paths"])
	}
}

func TestLandAncestryViolation(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
	tree := gittest.Git(t, repo, "rev-parse", f.req.CandidateSHA+"^{tree}")
	f.req.CandidateSHA = gittest.Git(t, repo, "commit-tree", tree, "-m", "orphan")

	_, err := f.land(t)
	wantCode(t, err, CodeAncestryViolation)
	if f.branchSHA(t, "main") != f.req.BaseSHA {
		t.Fatal("unrelated history landed")
	}
}

func TestLandRequestedHookFailureLandsNothing(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
	boom := errors.New("append failed")
	_, err := Land(context.Background(), f.st, f.getenv, f.req, LandHooks{Requested: func(Landing) error { return boom }})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if f.branchSHA(t, "main") != f.req.BaseSHA || !f.worktreePresent(t) {
		t.Fatal("landing proceeded without land_requested")
	}
}

func TestRemoveRunWorktreeForCancelledRun(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
	wt := f.st.WorktreePath("demo", f.req.RunID)
	gittest.WriteFile(t, wt, "uncommitted.txt", "left behind by a stopped step\n")

	ctx := context.Background()
	if err := RemoveRunWorktree(ctx, f.st, f.getenv, "demo", f.req.RunID); err != nil {
		t.Fatal(err)
	}
	if f.worktreePresent(t) {
		t.Fatal("worktree still present")
	}
	if list := gittest.Git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, "worktrees/"+f.req.RunID) {
		t.Fatalf("worktree admin entry remains:\n%s", list)
	}
	if archived := gittest.Git(t, repo, "rev-parse", gitx.ArchivedRef(f.req.RunID)); archived != f.req.CandidateSHA {
		t.Fatal("archived ref lost")
	}
	if err := RemoveRunWorktree(ctx, f.st, f.getenv, "demo", f.req.RunID); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	wantCode(t, RemoveRunWorktree(ctx, f.st, f.getenv, "demo", "../../x"), CodeUsage)
	wantCode(t, RemoveRunWorktree(ctx, f.st, f.getenv, "nope", f.req.RunID), CodeNotFound)
}

func TestApplyLandingAlreadyLanded(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t, "demo", "main")
	f := newLandFixture(t, repo, "main", map[string]string{"a.go": "package a\n"})
	l, err := PrepareLanding(ctx, f.st, f.getenv, f.req)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ApplyLanding(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if f.branchSHA(t, "main") != l.SquashSHA {
		t.Fatal("squash commit not on the branch")
	}
}
