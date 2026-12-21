package gitx_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

// divergedRepo returns a checkout of main plus a base commit, a commit on
// main, and a commit on another branch, both on top of base.
func divergedRepo(t *testing.T, ours, theirs map[string]string) (repo, base, onto, head string) {
	t.Helper()
	repo = gittest.NewRepo(t, "demo", "main")
	base = gittest.Git(t, repo, "rev-parse", "HEAD")
	gittest.Git(t, repo, "checkout", "--quiet", "--detach")
	for name, content := range theirs {
		gittest.WriteFile(t, repo, name, content)
	}
	head = commitAll(t, repo)
	gittest.Git(t, repo, "checkout", "--quiet", "main")
	for name, content := range ours {
		gittest.WriteFile(t, repo, name, content)
	}
	return repo, base, commitAll(t, repo), head
}

func TestMergeTreeClean(t *testing.T) {
	repo, base, onto, head := divergedRepo(t, map[string]string{"a.txt": "a\n"}, map[string]string{"b.txt": "b\n"})
	ctx := context.Background()
	tree, conflicts, err := gitx.MergeTree(ctx, repo, base, onto, head)
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("conflicts = %v, %v", conflicts, err)
	}
	commit, err := gitx.CommitTree(ctx, repo, tree, onto, "update")
	if err != nil {
		t.Fatal(err)
	}
	if files := gittest.Git(t, repo, "ls-tree", "--name-only", commit); files != "README.md\na.txt\nb.txt" {
		t.Fatalf("files = %q", files)
	}
	if parents := gittest.Git(t, repo, "log", "-1", "--format=%P", commit); parents != onto {
		t.Fatalf("parents = %q", parents)
	}
}

func TestMergeTreeConflicts(t *testing.T) {
	repo, base, onto, head := divergedRepo(t,
		map[string]string{"README.md": "ours\n", "é x.txt": "1\n", "same.txt": "s\n"},
		map[string]string{"README.md": "theirs\n", "é x.txt": "2\n", "same.txt": "s\n"})
	tree, conflicts, err := gitx.MergeTree(context.Background(), repo, base, onto, head)
	if err != nil || tree != "" || !slices.Equal(conflicts, []string{"README.md", "é x.txt"}) {
		t.Fatalf("tree = %q, conflicts = %q, err = %v", tree, conflicts, err)
	}
	if status := gittest.Git(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("checkout touched: %q", status)
	}
	if _, _, err := gitx.MergeTree(context.Background(), repo, base, onto, strings.Repeat("0", 40)); err == nil {
		t.Fatal("a missing commit must be an error, not a conflict")
	}
}

func TestDiffFiles(t *testing.T) {
	repo, base := protectedRepo(t)
	// Local config that changes how patches look must not break splitting.
	gittest.Git(t, repo, "config", "diff.noprefix", "true")
	gittest.Git(t, repo, "rm", "--quiet", "docs/guide.md")
	gittest.Git(t, repo, "rm", "--quiet", "VISION.md")
	symlink(t, repo, "README.md", "VISION.md")
	gittest.WriteFile(t, repo, "bin.dat", "\x00\x01")
	gittest.WriteFile(t, repo, "é.txt", "diff --git a/fake b/fake\n")
	head := commitAll(t, repo)

	files, err := gitx.DiffFiles(context.Background(), repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"VISION.md": "+README.md", "bin.dat": "Binary files", "docs/guide.md": "-guide", "é.txt": "+diff --git a/fake b/fake",
	}
	counts := map[string][2]int{"VISION.md": {1, 1}, "docs/guide.md": {0, 1}, "é.txt": {1, 0}}
	var joined string
	for _, f := range files {
		if got := [2]int{f.Added, f.Deleted}; got != counts[f.Path] {
			t.Errorf("%s: added and deleted = %v, want %v", f.Path, got, counts[f.Path])
		}
		if want[f.Path] == "" || !strings.HasPrefix(f.Patch, "diff --git ") || !strings.Contains(f.Patch, want[f.Path]) {
			t.Errorf("%s: %q", f.Path, f.Patch)
		}
		delete(want, f.Path)
		joined += f.Patch
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
	if diff, err := gitx.Diff(context.Background(), repo, base, head); err != nil || diff != joined {
		t.Errorf("patches do not add up to the full diff: %v", err)
	}
	if files, err := gitx.DiffFiles(context.Background(), repo, base, base); err != nil || files == nil || len(files) != 0 {
		t.Errorf("empty diff = %v, %v", files, err)
	}
}

func TestPatchLinesTellsHeadersFromContent(t *testing.T) {
	repo, _ := protectedRepo(t)
	gittest.WriteFile(t, repo, "q.sql", "-- old\nkeep\n")
	base := commitAll(t, repo)
	gittest.WriteFile(t, repo, "q.sql", "++ new\nkeep")
	head := commitAll(t, repo)
	files, err := gitx.DiffFiles(context.Background(), repo, base, head)
	if err != nil || len(files) != 1 {
		t.Fatalf("files = %+v, %v", files, err)
	}
	var got []string
	for _, l := range files[0].Lines() {
		if l.Kind != gitx.LineMeta && l.Kind != gitx.LineHunk {
			got = append(got, string(l.Kind)+" "+l.Text)
		}
	}
	if want := []string{"del --- old\n", "del -keep\n", "add +++ new\n", "add +keep\n"}; !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if files[0].Added != 2 || files[0].Deleted != 2 {
		t.Fatalf("added %d, deleted %d", files[0].Added, files[0].Deleted)
	}
}
