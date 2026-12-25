package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
)

func TestValidPath(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{"", true},
		{"README.md", true},
		{"specs/0003-web-ui/spec.md", true},
		{"docs/a b.md", true},
		{"*", true},
		{"a:b", true},
		{"-rf", true},
		{"dir/-x", true},
		{"..", false},
		{".", false},
		{"../README.md", false},
		{"docs/../README.md", false},
		{"docs/./README.md", false},
		{"docs/..", false},
		{"/README.md", false},
		{"docs/", false},
		{"/", false},
		{"docs//README.md", false},
		{"a\x00b", false},
	} {
		if got := ValidPath(c.path); got != c.want {
			t.Errorf("ValidPath(%q) = %t, want %t", c.path, got, c.want)
		}
	}
}

func TestBinaryRule(t *testing.T) {
	for _, c := range []struct {
		name, data string
		binary     bool
		text       string
	}{
		{"empty", "", false, ""},
		{"text", "hello\n", false, "hello\n"},
		{"NUL first", "\x00abc", true, ""},
		{"NUL at 7999", strings.Repeat("a", 7999) + "\x00", true, ""},
		{"NUL at 8000", strings.Repeat("a", 8000) + "\x00b", false, strings.Repeat("a", 8000) + "\uFFFDb"},
		{"invalid UTF-8", "a\xffb\xc3", false, "a\uFFFDb\uFFFD"},
		{"valid UTF-8", "ü → ✓", false, "ü → ✓"},
	} {
		if got := IsBinary(c.data); got != c.binary {
			t.Errorf("%s: IsBinary = %t, want %t", c.name, got, c.binary)
		}
		if !c.binary {
			if got := TextOf(c.data); got != c.text {
				t.Errorf("%s: TextOf = %q, want %q", c.name, got, c.text)
			}
		}
	}
}

func TestSortEntries(t *testing.T) {
	got := SortEntries([]TreeEntry{
		{Name: "B.md", Kind: KindFile}, {Name: "a", Kind: KindFolder}, {Name: "link", Kind: KindSymlink},
		{Name: "Z", Kind: KindFolder}, {Name: "sub", Kind: KindSubmodule}, {Name: "a.txt", Kind: KindFile},
	})
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
	}
	if want := []string{"a", "Z", "B.md", "link", "sub", "a.txt"}; !slices.Equal(names, want) {
		t.Errorf("order = %q, want %q", names, want)
	}
}

func TestSplitLines(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"", nil},
		{"\n", []string{""}},
		{"a", []string{"a"}},
		{"a\n", []string{"a"}},
		{"a\nb", []string{"a", "b"}},
		{"a\n\nb\n", []string{"a", "", "b"}},
		{"a\n\n", []string{"a", ""}},
	} {
		if got := SplitLines(c.text); !slices.Equal(got, c.want) {
			t.Errorf("SplitLines(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func wantFileErr(t *testing.T, what string, err error, code string) {
	t.Helper()
	var appErr *Error
	if !errors.As(err, &appErr) || appErr.Code != code {
		t.Errorf("%s: err = %v, want %s", what, err, code)
	}
}

func TestProjectFile(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	f.commitOnMain("README.md", "# Demo\n")
	f.commitOnMain("docs/spec.md", "spec\n")
	f.commitOnMain("big.txt", strings.Repeat("x", MaxFileSize+1))
	if err := os.Symlink("docs", filepath.Join(f.repo, "docs-link")); err != nil {
		t.Fatal(err)
	}
	f.git("add", "docs-link")
	f.git("update-index", "--add", "--cacheinfo", "160000,"+f.git("rev-parse", "main")+",vendor")
	f.git("commit", "--quiet", "-m", "link and submodule")
	tip := f.git("rev-parse", "main")
	// A file in the checkout that is not committed is never shown.
	gittest.WriteFile(t, f.repo, "uncommitted.txt", "draft\n")

	ctx := context.Background()
	root, err := ProjectFile(ctx, f.st, f.getenv, "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if root.Kind != KindFolder || root.Commit != tip || root.Branch != "main" || root.Project != "demo" {
		t.Fatalf("root = %+v", root)
	}
	var listed []string
	for _, e := range root.Entries {
		listed = append(listed, e.Name+":"+e.Kind+":"+e.Path)
	}
	want := []string{
		".gitomat:folder:.gitomat", "docs:folder:docs",
		"README.md:file:README.md", "big.txt:file:big.txt", "docs-link:symlink:docs-link", "vendor:submodule:vendor",
	}
	if !slices.Equal(listed, want) {
		t.Errorf("root entries = %q, want %q", listed, want)
	}

	spec, err := ProjectFile(ctx, f.st, f.getenv, "demo", "docs/spec.md")
	if err != nil || spec.Kind != KindFile || spec.Text != "spec\n" || !spec.Markdown || spec.Size != 5 {
		t.Errorf("docs/spec.md = %+v, %v", spec, err)
	}
	big, err := ProjectFile(ctx, f.st, f.getenv, "demo", "big.txt")
	if err != nil || !big.TooLarge || big.Text != "" || big.Size != MaxFileSize+1 {
		t.Errorf("big.txt = %+v, %v", big, err)
	}
	docs, err := ProjectFile(ctx, f.st, f.getenv, "demo", "docs")
	if err != nil || docs.Kind != KindFolder || len(docs.Entries) != 1 || docs.Entries[0].Path != "docs/spec.md" {
		t.Errorf("docs = %+v, %v", docs, err)
	}

	for _, p := range []string{"missing", "docs/missing.md", "docs-link", "docs-link/spec.md", "vendor", "vendor/x", "README.md/x", "uncommitted.txt"} {
		_, err := ProjectFile(ctx, f.st, f.getenv, "demo", p)
		wantFileErr(t, p, err, CodeNotFound)
	}
	for _, p := range []string{"../README.md", "./README.md", "/README.md", "docs/", "a\x00b"} {
		_, err := ProjectFile(ctx, f.st, f.getenv, "demo", p)
		wantFileErr(t, p, err, CodeUsage)
	}
	_, err = ProjectFile(ctx, f.st, f.getenv, "other", "")
	wantFileErr(t, "unregistered project", err, CodeNotFound)
	_, err = ProjectFile(ctx, f.st, f.getenv, "Demo", "")
	wantFileErr(t, "invalid project", err, CodeUsage)
}

func TestRunFile(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	for _, name := range []string{"changed.md", "deleted.md", "unchanged.md", "replaced.md", "folder/x.txt"} {
		f.commitOnMain(name, "old\n")
	}
	r := f.execute(fakes(func(_ context.Context, req runner.Request) (runner.Result, error) {
		for name, content := range map[string]string{
			"changed.md": "# New\n", "docs/a & ü.md": "# Added\n", "notes.txt": "x\n",
			"binary.md": "a\x00b", "empty.txt": "",
		} {
			gittest.WriteFile(t, req.Worktree, name, content)
		}
		for _, name := range []string{"deleted.md", "replaced.md"} {
			if err := os.Remove(filepath.Join(req.Worktree, name)); err != nil {
				return runner.Result{}, err
			}
		}
		for name, target := range map[string]string{"link.md": "unchanged.md", "replaced.md": "unchanged.md", "dirlink": "folder"} {
			if err := os.Symlink(target, filepath.Join(req.Worktree, name)); err != nil {
				return runner.Result{}, err
			}
		}
		return runner.Result{}, nil
	}, say(passVerdict)))
	if r.state.Status != runstate.Passed {
		t.Fatalf("state = %+v", r.state)
	}
	head := r.state.HeadSHA
	// Neither the checkout nor a later commit may show through.
	f.commitOnMain("changed.md", "later\n")
	gittest.WriteFile(t, f.repo, "unchanged.md", "dirty\n")

	ctx := context.Background()
	ref := "demo/" + testRun
	for name, text := range map[string]string{
		"changed.md": "# New\n", "docs/a & ü.md": "# Added\n", "unchanged.md": "old\n", "notes.txt": "x\n", "folder/x.txt": "old\n",
	} {
		got, err := RunFile(ctx, f.st, f.getenv, ref, name)
		want := FileContent{Project: "demo", RunID: testRun, Commit: head, Path: name, Kind: KindFile,
			Size: int64(len(text)), Markdown: strings.HasSuffix(name, ".md"), Text: text}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, %v; want %+v", name, got, err, want)
		}
	}
	bin, err := RunFile(ctx, f.st, f.getenv, ref, "binary.md")
	if err != nil || !bin.Binary || !bin.Markdown || bin.Text != "" || bin.Size != 3 {
		t.Errorf("binary.md = %+v, %v", bin, err)
	}
	empty, err := RunFile(ctx, f.st, f.getenv, ref, "empty.txt")
	if err != nil || !empty.Empty() || empty.Binary || empty.Text != "" {
		t.Errorf("empty.txt = %+v, %v", empty, err)
	}

	for _, name := range []string{
		"", "deleted.md", "link.md", "replaced.md", "missing.md", "folder", "docs", "dirlink", "dirlink/x.txt", "changed.md/x",
	} {
		_, err := RunFile(ctx, f.st, f.getenv, ref, name)
		wantFileErr(t, name, err, CodeNotFound)
	}
	for _, name := range []string{"./changed.md", "docs/../changed.md", "../changed.md", "/changed.md", filepath.Join(f.repo, "changed.md"), "folder/"} {
		_, err := RunFile(ctx, f.st, f.getenv, ref, name)
		wantFileErr(t, name, err, CodeUsage)
	}
	_, err = RunFile(ctx, f.st, f.getenv, "demo/ticket-001-run-009", "changed.md")
	wantFileErr(t, "unknown run", err, CodeNotFound)

	diff, err := RunDiff(ctx, f.st, f.getenv, ref)
	if err != nil {
		t.Fatal(err)
	}
	regular := map[string]bool{"changed.md": true, "docs/a & ü.md": true, "notes.txt": true, "binary.md": true, "empty.txt": true}
	for _, file := range diff.Files {
		if file.IsRegular != regular[file.Path] {
			t.Errorf("%s: IsRegular = %t, want %t", file.Path, file.IsRegular, regular[file.Path])
		}
		if want := regular[file.Path] && strings.HasSuffix(file.Path, ".md"); file.IsMarkdown != want {
			t.Errorf("%s: IsMarkdown = %t, want %t", file.Path, file.IsMarkdown, want)
		}
	}
}

func TestRunFileWithoutHead(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	runID := f.runNew("ticket-001")
	path := f.st.EventsPath("demo", runID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		delete(e, "head_sha")
		out, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(out)+"\n")
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = RunFile(context.Background(), f.st, f.getenv, "demo/"+runID, ".gitomat/workflows/default.md")
	wantFileErr(t, "run without head_sha", err, CodeNotFound)
}
