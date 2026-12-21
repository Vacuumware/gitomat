package gitx_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

func TestStepHelpers(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t, "demo", "main")
	base := gittest.Git(t, repo, "rev-parse", "HEAD")

	data, err := gitx.ShowFile(ctx, repo, base, "README.md")
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("ShowFile = %q, %v", data, err)
	}
	if _, err := gitx.ShowFile(ctx, repo, base, "missing.md"); !errors.Is(err, gitx.ErrPathNotFound) {
		t.Fatalf("err = %v, want ErrPathNotFound", err)
	}

	gittest.WriteFile(t, repo, "a.go", "package a\n")
	gittest.Git(t, repo, "add", "a.go")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "add a")
	head := gittest.Git(t, repo, "rev-parse", "HEAD")

	diff, err := gitx.Diff(ctx, repo, base, head)
	if err != nil || !strings.Contains(diff, "+package a") {
		t.Fatalf("Diff = %q, %v", diff, err)
	}
	names, err := gitx.DiffNameStatus(ctx, repo, base, head)
	if err != nil || names != "A\ta.go\n" {
		t.Fatalf("DiffNameStatus = %q, %v", names, err)
	}
	log, err := gitx.LogOneline(ctx, repo, base, head)
	if err != nil || !strings.HasSuffix(log, " add a\n") {
		t.Fatalf("LogOneline = %q, %v", log, err)
	}

	gittest.WriteFile(t, repo, "out/build.bin", "x")
	snap, err := gitx.StatusSnapshot(ctx, repo)
	if err != nil || snap != "?? out/build.bin\n" {
		t.Fatalf("StatusSnapshot = %q, %v", snap, err)
	}
	if err := gitx.CleanUntracked(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if snap, _ := gitx.StatusSnapshot(ctx, repo); snap != "" {
		t.Fatalf("after clean = %q", snap)
	}
}

func TestResetEvaluator(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitignore", "cache/\n")
	gittest.Git(t, repo, "add", ".gitignore")
	gittest.Git(t, repo, "commit", "-m", "ignore cache")
	base := gittest.Git(t, repo, "rev-parse", "HEAD")
	gittest.Git(t, repo, "commit", "--allow-empty", "-m", "advance")
	tip := gittest.Git(t, repo, "rev-parse", "HEAD")
	for _, file := range []string{"README.md", "junk", "cache/build"} {
		gittest.WriteFile(t, repo, file, "dirty")
	}
	gittest.Git(t, repo, "init", "nested")
	if err := gitx.ResetEvaluator(t.Context(), repo, base); err != nil {
		t.Fatal(err)
	}
	sha, detached, err := gitx.Head(t.Context(), repo)
	if err != nil || !detached || sha != base || gittest.Git(t, repo, "rev-parse", "main") != tip || gittest.Git(t, repo, "status", "--porcelain", "--ignored") != "!! cache/" {
		t.Fatal(sha, detached, err)
	}
}
