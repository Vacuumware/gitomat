package gitx_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
)

func TestChangeIsRegular(t *testing.T) {
	for _, c := range []struct {
		change            gitx.Change
		regular, markdown bool
	}{
		{gitx.Change{Path: "a.go", NewMode: "100644"}, true, false},
		{gitx.Change{Path: "run.sh", NewMode: "100755"}, true, false},
		{gitx.Change{Path: "a.md", NewMode: "100644"}, true, true},
		{gitx.Change{Path: "a.md", NewMode: "000000", Status: "D"}, false, false},
		{gitx.Change{Path: "link.md", NewMode: "120000"}, false, false},
		{gitx.Change{Path: "sub", NewMode: "160000"}, false, false},
	} {
		if c.change.IsRegular() != c.regular || c.change.IsMarkdown() != c.markdown {
			t.Errorf("%+v: IsRegular %t, IsMarkdown %t", c.change, c.change.IsRegular(), c.change.IsMarkdown())
		}
	}
}

func TestListTree(t *testing.T) {
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, "docs/a b.md", "hello\n")
	gittest.WriteFile(t, repo, "-dash*:x", "12345")
	gittest.WriteFile(t, repo, "run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(repo, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, repo, "add", "-A")
	sub := gittest.Git(t, repo, "rev-parse", "HEAD")
	gittest.Git(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+sub+",sub")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "tree")
	head := gittest.Git(t, repo, "rev-parse", "HEAD")

	root, err := gitx.ListTree(ctx, repo, head, "")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, e := range root {
		kinds[e.Name] = e.Mode + " " + e.Type
		if (e.Type == "blob") != (e.Size > 0) {
			t.Errorf("%s: size %d", e.Name, e.Size)
		}
	}
	for name, want := range map[string]string{
		"-dash*:x": "100644 blob", "docs": "040000 tree", "run.sh": "100755 blob", "link": "120000 blob", "sub": "160000 commit",
	} {
		if kinds[name] != want {
			t.Errorf("%s = %q, want %q", name, kinds[name], want)
		}
	}
	if i := slices.IndexFunc(root, func(e gitx.TreeEntry) bool { return e.Name == "-dash*:x" }); i < 0 || root[i].Size != 5 {
		t.Errorf("root = %+v", root)
	}

	docs, err := gitx.ListTree(ctx, repo, head, "docs")
	if err != nil || len(docs) != 1 || docs[0].Name != "a b.md" || docs[0].Size != 6 {
		t.Fatalf("docs = %+v, %v", docs, err)
	}
	if _, err := gitx.ListTree(ctx, repo, head, "missing"); err == nil {
		t.Error("listing a missing folder succeeded")
	}
	if _, err := gitx.ListTree(ctx, repo, strings.Repeat("0", 40), ""); err == nil {
		t.Error("listing a missing commit succeeded")
	}
}
