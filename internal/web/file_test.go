package web_test

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

var (
	fileLinkPattern = regexp.MustCompile(`href="([^"]*/files\?[^"]*)">(Preview|View)</a>`)
	linePattern     = regexp.MustCompile(`(?s)<span class="gm-line">(.*?)</span>`)
)

// fileRun finishes a run that adds, changes, deletes, and links files, and
// returns its ID and head_sha.
func fileRun(t *testing.T) (*fixture, string, string) {
	t.Helper()
	f := newFixture(t)
	f.post(firstRunPath+"/stop", nil)
	f.commit("deleted.md", "old\n")
	f.commit("unchanged.txt", "same\n")
	f.commit("changed.go", "package old\n")
	f.commit("folder/x.txt", "x\n")
	f.commit("big.txt", strings.Repeat("x", 1<<20+1))
	run := f.newRun("Write docs")
	f.startDaemon(func(req runner.Request) error {
		for name, content := range map[string]string{
			"README.md":       "changed *readme*\n",
			"docs/a & b+c.md": hostileMarkdown,
			"empty.md":        "",
			"notes.txt":       "one\n\ntwo <script>alert(1)</script>\n",
			"changed.go":      "package changed\n",
			"binary.md":       "a\x00b",
		} {
			gittest.WriteFile(t, req.Worktree, name, content)
		}
		if err := os.Remove(filepath.Join(req.Worktree, "deleted.md")); err != nil {
			return err
		}
		for name, target := range map[string]string{"link.md": "README.md", "dirlink": "folder"} {
			if err := os.Symlink(target, filepath.Join(req.Worktree, name)); err != nil {
				return err
			}
		}
		return nil
	})
	return f, run, f.waitFor(run, runstate.Passed).HeadSHA
}

func filesPath(run, file string) string {
	return pathOf(run) + "/files?path=" + url.QueryEscape(file)
}

// lines returns the text of each gm-line of a page.
func lines(body string) []string {
	var texts []string
	for _, m := range linePattern.FindAllStringSubmatch(body, -1) {
		texts = append(texts, m[1])
	}
	return texts
}

func TestRunPageFileLinks(t *testing.T) {
	t.Parallel()
	f, run, _ := fileRun(t)
	// The diff quotes the hostile source, which the checks of page would refuse.
	runPage := f.get(pathOf(run)).Body.String()
	links := map[string][]string{}
	for _, m := range fileLinkPattern.FindAllStringSubmatch(runPage, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Path != pathOf(run)+"/files" || (m[2] == "Preview") != (q.Get("mode") == "preview") || (m[2] == "View" && q.Has("mode")) {
			t.Errorf("%s link %s", m[2], m[1])
		}
		links[q.Get("path")] = append(links[q.Get("path")], m[2])
	}
	want := map[string][]string{
		"README.md": {"Preview", "View"}, "docs/a & b+c.md": {"Preview", "View"}, "empty.md": {"Preview", "View"},
		"binary.md": {"Preview", "View"}, "notes.txt": {"View"}, "changed.go": {"View"},
	}
	if len(links) != len(want) {
		t.Errorf("links = %q, want %q", links, want)
	}
	for file, labels := range want {
		if !slices.Equal(links[file], labels) {
			t.Errorf("links of %s = %q, want %q", file, links[file], labels)
		}
	}
	for _, file := range []string{"deleted.md", "link.md", "dirlink"} {
		if _, ok := links[file]; ok {
			t.Errorf("%s has a link", file)
		}
	}
}

func TestRunFilePage(t *testing.T) {
	t.Parallel()
	f, run, head := fileRun(t)
	crumbs := `<nav class="gm-crumbs" aria-label="Breadcrumb"><ol class="gm-crumbs__list">` +
		`<li class="gm-crumbs__item"><a href="/projects/demo">demo</a></li>` +
		`<li class="gm-crumbs__item"><a href="/projects/demo/tickets/ticket-002">002</a></li>` +
		`<li class="gm-crumbs__item"><a href="` + pathOf(run) + `">001</a></li></ol></nav>`

	readme := f.page(filesPath(run, "README.md"))
	wantContains(t, readme, crumbs, `<h1 class="sb-headline-md">README.md</h1>`, `at <span class="sb-mono">`+short(head)+`</span>`,
		`<a class="gm-tap" href="`+pathOf(run)+`/files?path=README.md&amp;mode=preview">Preview</a>`,
		`<a class="gm-tap" href="`+pathOf(run)+`/files?path=README.md" aria-current="page">View</a>`,
		`<pre class="gm-code"><span class="gm-line">changed *readme*`+"\n</span></pre>")
	if got := f.page(filesPath(run, "README.md") + "&mode=view"); got != readme {
		t.Error("mode=view differs from the default mode")
	}
	preview := f.page(filesPath(run, "README.md") + "&mode=preview")
	wantContains(t, preview, crumbs, "<p>changed <em>readme</em></p>",
		`<a class="gm-tap" href="`+pathOf(run)+`/files?path=README.md&amp;mode=preview" aria-current="page">Preview</a>`,
		`<a class="gm-tap" href="`+pathOf(run)+`/files?path=README.md">View</a>`)
	wantMissing(t, preview, "gm-code", "gm-line")

	// Added, changed, and unchanged files all open at head_sha.
	notes := f.page(filesPath(run, "notes.txt"))
	if got, want := lines(notes), []string{"one\n", "\n", "two &lt;script&gt;alert(1)&lt;/script&gt;\n"}; !slices.Equal(got, want) {
		t.Errorf("lines of notes.txt = %q, want %q", got, want)
	}
	wantMissing(t, notes, "gm-toggle", ">Preview<", ">View<")
	for file, want := range map[string]string{
		"changed.go": "package changed\n", "unchanged.txt": "same\n", "folder/x.txt": "x\n",
	} {
		if got := lines(f.page(filesPath(run, file))); !slices.Equal(got, []string{want}) {
			t.Errorf("lines of %s = %q, want %q", file, got, want)
		}
	}

	hostile := f.get(filesPath(run, "docs/a & b+c.md") + "&mode=preview").Body.String()
	wantContains(t, hostile, "docs/a &amp; b&#43;c.md</h1>", "<h1>Plan</h1>", `<td align="left"><strong>1</strong></td>`,
		`<td align="right">2</td>`, "&lt;script&gt;alert(1)&lt;/script&gt;", "relative script chart")
	wantMissing(t, hostile, "<img", "docs/other.md", "example.com", "<script")
	source := f.get(filesPath(run, "docs/a & b+c.md")).Body.String()
	wantContains(t, source, `<span class="gm-line">&lt;script&gt;alert(1)&lt;/script&gt;`+"\n</span>")
	wantMissing(t, source, "<script", "<p style", "<meta http-equiv")
	if n := len(lines(source)); n != strings.Count(hostileMarkdown, "\n") {
		t.Errorf("docs/a & b+c.md has %d lines", n)
	}

	for _, target := range []string{filesPath(run, "empty.md"), filesPath(run, "empty.md") + "&mode=preview"} {
		body := f.page(target)
		wantContains(t, body, "<p>This file is empty.</p>")
		wantMissing(t, body, "gm-code", "gm-md")
	}
	for _, target := range []string{filesPath(run, "binary.md"), filesPath(run, "binary.md") + "&mode=preview"} {
		body := f.page(target)
		wantContains(t, body, "<p>Binary file (3 bytes), not shown.</p>", ">Preview</a>")
		wantMissing(t, body, "gm-code", "gm-md")
	}
	wantContains(t, f.page(filesPath(run, "big.txt")), "<p>Too large to show (1.0 MiB).</p>")

	for _, target := range []string{
		filesPath(run, ""), filesPath(run, "deleted.md"), filesPath(run, "link.md"), filesPath(run, "dirlink"),
		filesPath(run, "dirlink/x.txt"), filesPath(run, "README.md/x"), filesPath(run, "missing.md"), filesPath(run, "folder"),
		filesPath(run, "notes.txt") + "&mode=preview",
	} {
		body := f.pageWithStatus(target, http.StatusNotFound)
		wantContains(t, body, crumbs, `class="gm-notice gm-notice--error" role="alert"`)
	}
	for _, file := range []string{"../README.md", "docs/../README.md", "./README.md", "/README.md", "folder/", "a\x00b", f.repo + "/README.md"} {
		f.pageWithStatus(filesPath(run, file), http.StatusBadRequest)
	}
	for _, mode := range []string{"", "raw", "Preview"} {
		body := f.pageWithStatus(filesPath(run, "README.md")+"&mode="+mode, http.StatusBadRequest)
		wantContains(t, body, crumbs, `class="gm-notice gm-notice--error" role="alert"`, "invalid mode", "must be view or preview")
		wantMissing(t, body, "gm-code", "gm-md")
	}
}

func TestPreviewRedirect(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, c := range []struct{ target, location string }{
		{firstRunPath + "/preview?path=README.md", firstRunPath + "/files?path=README.md&mode=preview"},
		{firstRunPath + "/preview?path=" + url.QueryEscape("docs/a & b+c.md"), firstRunPath + "/files?path=docs%2Fa+%26+b%2Bc.md&mode=preview"},
		{firstRunPath + "/preview?path=../x", firstRunPath + "/files?path=..%2Fx&mode=preview"},
		{firstRunPath + "/preview", firstRunPath + "/files?path=&mode=preview"},
	} {
		rec := f.get(c.target)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != c.location {
			t.Errorf("GET %s = %d to %q, want 302 to %q", c.target, rec.Code, rec.Header().Get("Location"), c.location)
		}
	}
	wantContains(t, f.page(firstRunPath+"/files?path=README.md&mode=preview"), "<p>hello</p>")
	f.pageWithStatus(firstRunPath+"/files?path=&mode=preview", http.StatusNotFound)
	f.pageWithStatus(firstRunPath+"/files?path=..%2Fx&mode=preview", http.StatusBadRequest)
	for _, c := range []struct {
		target string
		want   int
	}{
		{"/projects/demo/runs/run-001/preview?path=README.md", http.StatusBadRequest},
		{"/projects/Demo/runs/" + firstRun + "/preview?path=README.md", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-001-run-009/preview?path=README.md", http.StatusNotFound},
		{"/projects/other/runs/" + firstRun + "/preview?path=README.md", http.StatusNotFound},
	} {
		if rec := f.get(c.target); rec.Code != c.want {
			t.Errorf("GET %s = %d, want %d", c.target, rec.Code, c.want)
		}
	}
}
