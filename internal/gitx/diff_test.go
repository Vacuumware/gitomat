package gitx_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/protect"
)

// protectedRepo returns a checkout whose base commit holds protected and
// unprotected files, and its base SHA.
func protectedRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/default.md", "wf\n")
	gittest.WriteFile(t, repo, "VISION.md", "vision\n")
	gittest.WriteFile(t, repo, "docs/guide.md", "guide\n")
	gittest.WriteFile(t, repo, "src/main.go", "package main\n")
	gittest.Git(t, repo, "add", ".")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "base")
	return repo, gittest.Git(t, repo, "rev-parse", "HEAD")
}

func commitAll(t *testing.T, repo string) string {
	t.Helper()
	gittest.Git(t, repo, "add", "-A")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "change")
	return gittest.Git(t, repo, "rev-parse", "HEAD")
}

func symlink(t *testing.T, repo, target, name string) {
	t.Helper()
	p := filepath.Join(repo, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

func TestProtectedChanges(t *testing.T) {
	rules, err := protect.New([]string{"VISION.md"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(t *testing.T, repo string)
		want   []string
	}{
		{"unprotected edit", func(t *testing.T, repo string) {
			gittest.WriteFile(t, repo, "src/main.go", "package main // x\n")
		}, nil},
		{"modified protected file", func(t *testing.T, repo string) {
			gittest.WriteFile(t, repo, "VISION.md", "rewritten\n")
		}, []string{"VISION.md"}},
		{"modified file in protected dir", func(t *testing.T, repo string) {
			gittest.WriteFile(t, repo, ".gitomat/workflows/default.md", "weakened\n")
		}, []string{".gitomat/workflows/default.md"}},
		{"added file in protected dir", func(t *testing.T, repo string) {
			gittest.WriteFile(t, repo, ".gitomat/workflows/evil.md", "x\n")
		}, []string{".gitomat/workflows/evil.md"}},
		{"rename of protected file", func(t *testing.T, repo string) {
			gittest.Git(t, repo, "mv", "VISION.md", "docs/VISION-old.md")
		}, []string{"VISION.md"}},
		{"rename of protected dir", func(t *testing.T, repo string) {
			gittest.Git(t, repo, "mv", ".gitomat", "gitomat-disabled")
		}, []string{".gitomat/workflows/default.md"}},
		{"deleted protected file", func(t *testing.T, repo string) {
			gittest.Git(t, repo, "rm", "--quiet", "VISION.md")
		}, []string{"VISION.md"}},
		{"file replaced by directory", func(t *testing.T, repo string) {
			gittest.Git(t, repo, "rm", "--quiet", "VISION.md")
			gittest.WriteFile(t, repo, "VISION.md/README.md", "x\n")
		}, []string{"VISION.md", "VISION.md/README.md"}},
		{"symlink to protected file", func(t *testing.T, repo string) {
			symlink(t, repo, "../VISION.md", "docs/vision-link")
		}, []string{"docs/vision-link"}},
		{"symlink into protected dir", func(t *testing.T, repo string) {
			symlink(t, repo, "./.gitomat/workflows", "wf")
		}, []string{"wf"}},
		{"symlink to repo root", func(t *testing.T, repo string) {
			symlink(t, repo, "..", "docs/root")
		}, []string{"docs/root"}},
		{"symlink via intermediate symlink", func(t *testing.T, repo string) {
			symlink(t, repo, ".gitomat", "meta")
			symlink(t, repo, "../meta/workflows/default.md", "src/wf.md")
		}, []string{"meta", "src/wf.md"}},
		{"symlink to unprotected file", func(t *testing.T, repo string) {
			symlink(t, repo, "../docs/guide.md", "src/guide.md")
		}, nil},
		{"absolute symlink into protected dir of checkout", func(t *testing.T, repo string) {
			symlink(t, repo, filepath.Join(repo, ".gitomat", "workflows", "default.md"), "src/wf.md")
		}, []string{"src/wf.md"}},
		{"absolute symlink to protected file of checkout", func(t *testing.T, repo string) {
			symlink(t, repo, filepath.Join(repo, "VISION.md"), "vision")
		}, []string{"vision"}},
		{"absolute symlink outside repo", func(t *testing.T, repo string) {
			symlink(t, repo, "/etc/hosts", "hosts")
		}, []string{"hosts"}},
		{"relative symlink above repo root", func(t *testing.T, repo string) {
			symlink(t, repo, "../../"+filepath.Base(repo)+"/.gitomat", "docs/meta")
			symlink(t, repo, "../../outside", "docs/out")
		}, []string{"docs/meta", "docs/out"}},
		{"symlink via intermediate absolute symlink", func(t *testing.T, repo string) {
			symlink(t, repo, repo, "root")
			symlink(t, repo, "root/.gitomat", "meta")
		}, []string{"meta", "root"}},
		{"symlink loop", func(t *testing.T, repo string) {
			symlink(t, repo, "b", "a")
			symlink(t, repo, "a", "b")
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, base := protectedRepo(t)
			tt.change(t, repo)
			head := commitAll(t, repo)
			got, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("ProtectedChanges = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProtectedChangesSymlinkToProtectedPathOnBase(t *testing.T) {
	repo, _ := protectedRepo(t)
	symlink(t, repo, "src", "code")
	base := commitAll(t, repo)
	// An existing, harmless symlink retargeted at a protected path is caught.
	os.Remove(filepath.Join(repo, "code"))
	symlink(t, repo, ".gitomat", "code")
	head := commitAll(t, repo)

	rules, _ := protect.New(nil, nil)
	got, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil || strings.Join(got, ",") != "code" {
		t.Fatalf("ProtectedChanges = %q, %v", got, err)
	}

	// A new symlink reaching a protected path through a symlink already on
	// the base is caught too.
	symlink(t, repo, "code/workflows/default.md", "wf.md")
	next := commitAll(t, repo)
	got, err = gitx.ProtectedChanges(ctx, repo, head, next, rules)
	if err != nil || strings.Join(got, ",") != "wf.md" {
		t.Fatalf("ProtectedChanges = %q, %v", got, err)
	}
}

func TestDiffChangesNoRenames(t *testing.T) {
	repo, base := protectedRepo(t)
	gittest.Git(t, repo, "mv", "docs/guide.md", "docs/guide2.md")
	head := commitAll(t, repo)
	changes, err := gitx.DiffChanges(ctx, repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.Status+" "+c.Path)
	}
	if strings.Join(got, ",") != "D docs/guide.md,A docs/guide2.md" {
		t.Fatalf("changes = %q", got)
	}
	if none, err := gitx.DiffChanges(ctx, repo, head, head); err != nil || len(none) != 0 {
		t.Fatalf("empty diff = %v, %v", none, err)
	}
}

func TestDiffChangesIgnoresRepoRenameConfig(t *testing.T) {
	repo, base := protectedRepo(t)
	gittest.Git(t, repo, "config", "--local", "diff.renames", "copies")
	gittest.Git(t, repo, "mv", "VISION.md", "V.md")
	head := commitAll(t, repo)
	rules, _ := protect.New([]string{"VISION.md"}, nil)
	got, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil || strings.Join(got, ",") != "VISION.md" {
		t.Fatalf("ProtectedChanges = %q, %v", got, err)
	}
}

func TestDiffIgnoresRepoIgnoreSubmodulesConfig(t *testing.T) {
	repo, first := protectedRepo(t)
	second := gittest.Git(t, repo, "rev-parse", "HEAD~1")
	gitlink := func(sha string) string {
		gittest.Git(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+sha+",vendor/sub")
		gittest.Git(t, repo, "commit", "--quiet", "-m", "gitlink")
		return gittest.Git(t, repo, "rev-parse", "HEAD")
	}
	base := gitlink(first)
	head := gitlink(second)
	gittest.Git(t, repo, "config", "--local", "diff.ignoreSubmodules", "all")

	changes, err := gitx.DiffChanges(ctx, repo, base, head)
	if err != nil || len(changes) != 1 || changes[0].Path != "vendor/sub" || changes[0].NewMode != "160000" {
		t.Fatalf("DiffChanges = %+v, %v", changes, err)
	}
	files, err := gitx.DiffFiles(ctx, repo, base, head)
	if err != nil || len(files) != 1 || files[0].Path != "vendor/sub" || !strings.Contains(files[0].Patch, "Subproject commit") {
		t.Fatalf("DiffFiles = %+v, %v", files, err)
	}
	status, err := gitx.DiffNameStatus(ctx, repo, base, head)
	if err != nil || strings.TrimSpace(status) != "M\tvendor/sub" {
		t.Fatalf("DiffNameStatus = %q, %v", status, err)
	}
	rules, _ := protect.New([]string{"vendor/sub"}, nil)
	got, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil || strings.Join(got, ",") != "vendor/sub" {
		t.Fatalf("ProtectedChanges = %q, %v", got, err)
	}
}

func TestIsAncestor(t *testing.T) {
	repo, base := protectedRepo(t)
	gittest.WriteFile(t, repo, "src/a.go", "package main\n")
	head := commitAll(t, repo)

	for _, tc := range []struct {
		a, b string
		want bool
	}{{base, head, true}, {base, base, true}, {head, base, false}} {
		got, err := gitx.IsAncestor(ctx, repo, tc.a, tc.b)
		if err != nil || got != tc.want {
			t.Errorf("IsAncestor(%s, %s) = %v, %v; want %v", tc.a[:7], tc.b[:7], got, err, tc.want)
		}
	}

	// A sibling commit that does not descend from base violates the guard.
	gittest.Git(t, repo, "checkout", "--quiet", "--orphan", "rogue")
	gittest.WriteFile(t, repo, "rogue.txt", "x")
	rogue := commitAll(t, repo)
	if ok, err := gitx.IsAncestor(ctx, repo, base, rogue); err != nil || ok {
		t.Fatalf("unrelated history: %v, %v; want false", ok, err)
	}
	if _, err := gitx.IsAncestor(ctx, repo, base, strings.Repeat("0", 40)); err == nil {
		t.Fatal("missing commit: want error")
	}
}

// An absolute symlink already on the base that points into the checkout is
// harmless until a new in-tree symlink routes through it.
func TestProtectedChangesThroughExistingAbsoluteSymlink(t *testing.T) {
	repo, _ := protectedRepo(t)
	symlink(t, repo, repo, "self")
	base := commitAll(t, repo)
	symlink(t, repo, "self/.gitomat/workflows/default.md", "wf.md")
	head := commitAll(t, repo)

	rules, _ := protect.New(nil, nil)
	got, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil || strings.Join(got, ",") != "wf.md" {
		t.Fatalf("ProtectedChanges = %q, %v", got, err)
	}
}
