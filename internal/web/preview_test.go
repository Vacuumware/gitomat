package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
)

const hostileMarkdown = `# Plan

| left | right |
|:-----|------:|
| **1** | 2 |

<script>alert(1)</script>
<p style="color:red" onmouseover="alert(1)">text</p>
<meta http-equiv="x">

[relative](docs/other.md) [script](javascript:alert(1)) ![chart](https://example.com/x.png)
`

func TestPreview(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.post(firstRunPath+"/stop", nil)
	f.commit("deleted.md", "old\n")
	f.commit("unchanged.md", "old\n")
	run := f.newRun("Write docs")
	f.startDaemon(func(req runner.Request) error {
		gittest.WriteFile(t, req.Worktree, "README.md", "changed *readme*\n")
		gittest.WriteFile(t, req.Worktree, "docs/a & b+c.md", hostileMarkdown)
		gittest.WriteFile(t, req.Worktree, "empty.md", "")
		gittest.WriteFile(t, req.Worktree, "notes.txt", "notes\n")
		if err := os.Remove(filepath.Join(req.Worktree, "deleted.md")); err != nil {
			return err
		}
		return os.Symlink("README.md", filepath.Join(req.Worktree, "link.md"))
	})
	f.waitFor(run, runstate.Accepted)

	previews := map[string]string{}
	var paths []string
	// The diff quotes the hostile source, which the checks of page would refuse.
	runPage := f.get(pathOf(run)).Body.String()
	for _, m := range regexp.MustCompile(`href="([^"]*/preview\?[^"]*)">Preview</a>`).FindAllStringSubmatch(runPage, -1) {
		u, err := url.Parse(m[1])
		if err != nil {
			t.Fatal(err)
		}
		path := u.Query().Get("path")
		paths = append(paths, path)
		previews[path] = m[1]
	}
	if want := []string{"README.md", "docs/a & b+c.md", "empty.md"}; !slices.Equal(paths, want) {
		t.Fatalf("Preview links for %q, want %q", paths, want)
	}

	wantContains(t, f.page(previews["README.md"]), `<h1 class="sb-headline-md">README.md</h1>`,
		`href="`+pathOf(run)+`">Back to run demo/002-001</a>`, "<p>changed <em>readme</em></p>")
	wantContains(t, f.page(previews["empty.md"]), "This file is empty.")
	body := f.page(previews["docs/a & b+c.md"])
	wantContains(t, body, "docs/a &amp; b&#43;c.md</h1>", "<h1>Plan</h1>", `<td align="left"><strong>1</strong></td>`, `<td align="right">2</td>`,
		"&lt;script&gt;alert(1)&lt;/script&gt;", "relative script chart")
	wantMissing(t, body, "<img", "docs/other.md", "example.com")

	for _, path := range []string{
		"unchanged.md", "deleted.md", "notes.txt", "link.md", "missing.md", "../README.md", "docs/../README.md", f.repo + "/README.md",
	} {
		if rec := f.get(pathOf(run) + "/preview?path=" + url.QueryEscape(path)); rec.Code != http.StatusNotFound {
			t.Errorf("preview of %s = %d, want 404", path, rec.Code)
		}
	}
}
